package docreview

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

// ActorDeptIDsFromContext 从当前登录用户解析其企微部门 ID 列表。
// 前端/IM 不掌握用户部门信息，审批人部门校验必须在服务端自动补齐。
func (r *Repository) ActorDeptIDsFromContext(ctx context.Context) []int64 {
	if r == nil || r.db == nil {
		return nil
	}
	userID, ok := types.UserIDFromContext(ctx)
	if !ok || userID == "" {
		if bound, boundOK := types.BoundLocalUserIDFromContext(ctx); boundOK {
			userID = bound
		}
	}
	if userID == "" {
		return nil
	}
	var ids []int64
	// 登录上下文里可能是 WeKnora 用户 UUID（local_user_id）、企微 userid 或
	// wecom_user.id，三种身份都要能解析到部门（SPEC-ID-03 账号绑定）。
	err := r.db.WithContext(ctx).Table("user_dept_map m").
		Joins("JOIN wecom_user u ON u.id = m.user_id").
		Where("(u.userid = ? OR u.id = ? OR u.local_user_id = ?) AND u.status = ? AND u.deleted_at IS NULL",
			userID, userID, userID, "active").
		Pluck("m.dept_id", &ids).Error
	if err != nil {
		return nil
	}
	return ids
}

// CreateInitial 为新上传的文档插入一条 draft 生命周期记录。
// doc_no/version 由调用方从文件名解析（与 T-19 一致）。
func (r *Repository) CreateInitial(
	ctx context.Context, knowledgeID, kbID string, tenantID uint64, docNo, version string, ownerDept *int64,
) error {
	now := time.Now()
	return r.db.WithContext(ctx).Table("doc_lifecycle").Create(&map[string]any{
		"id":               uuid.New().String(),
		"knowledge_id":     knowledgeID,
		"knowledge_base_id": kbID,
		"tenant_id":        tenantID,
		"doc_no":           docNo,
		"doc_version":      version,
		"status":           StatusDraft,
		"owner_dept_id":    ownerDept,
		"created_at":       now,
		"updated_at":       now,
	}).Error
}

// Get 按文档 ID（带租户隔离）读取生命周期记录。
func (r *Repository) Get(ctx context.Context, tenantID uint64, knowledgeID string) (*LifecycleRow, error) {
	var row LifecycleRow
	q := r.db.WithContext(ctx).Table("doc_lifecycle").
		Where("knowledge_id = ?", knowledgeID)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if err := q.Scan(&row).Error; err != nil {
		return nil, err
	}
	if row.KnowledgeID == "" {
		return nil, fmt.Errorf("lifecycle not found for %s", knowledgeID)
	}
	return &row, nil
}

// Transition 在单个事务内执行带守卫的状态转换及副作用。
// 批准发布的副作用：同 doc_no 的旧发布版本自动置为 superseded。
func (r *Repository) Transition(ctx context.Context, tenantID uint64, req TransitionRequest) (*LifecycleRow, error) {
	var out *LifecycleRow
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row LifecycleRow
		q := tx.Table("doc_lifecycle").
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("knowledge_id = ?", req.KnowledgeID)
		if tenantID > 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		if e := q.Scan(&row).Error; e != nil {
			return e
		}
		if row.KnowledgeID == "" {
			return fmt.Errorf("lifecycle not found for %s", req.KnowledgeID)
		}
		to, e := NextState(row.Status, req.Event)
		if e != nil {
			return e
		}
		if e := validateGuard(&row, req); e != nil {
			return e
		}

		now := time.Now()
		updates := map[string]any{"status": to, "updated_at": now}
		switch req.Event {
		case EventReject:
			updates["reject_reason"] = req.Reason
		case EventApprove:
			updates["reviewed_by"] = req.ActorID
			updates["reviewed_at"] = now
			updates["published_at"] = now
			updates["effective_from"] = req.EffectiveFrom
			// DG-02：将同 doc_no 的旧发布版本标记为已被替代。
			if e := tx.Table("doc_lifecycle").
				Where("tenant_id = ? AND doc_no = ? AND status = ? AND knowledge_id <> ?",
					row.TenantID, row.DocNo, StatusPublished, req.KnowledgeID).
				Updates(map[string]any{"status": StatusSuperseded, "updated_at": now}).Error; e != nil {
				return fmt.Errorf("supersede older versions: %w", e)
			}
			if req.SupersedesKnowledgeID != "" {
				updates["supersedes_id"] = req.SupersedesKnowledgeID
			}
		case EventDeactivate:
			updates["deactivate_reason"] = req.Reason
		}

		upd := tx.Table("doc_lifecycle").Where("knowledge_id = ?", req.KnowledgeID)
		if tenantID > 0 {
			upd = upd.Where("tenant_id = ?", tenantID)
		}
		if e := upd.Updates(updates).Error; e != nil {
			return e
		}
		row.Status = to
		out = &row
		return nil
	})
	return out, err
}

// EnsurePublishedLifecycle 为普通文件名（无 WI- 受控编号）的新上传文档自动建立 published 生命周期台账记录。
// 幂等：若该 knowledge_id 已存在台账行则直接返回。
func (r *Repository) EnsurePublishedLifecycle(ctx context.Context, knowledge *types.Knowledge) error {
	if r == nil || r.db == nil || knowledge == nil || strings.TrimSpace(knowledge.ID) == "" {
		return nil
	}
	if !r.db.Migrator().HasTable("doc_lifecycle") {
		return nil
	}
	var cnt int64
	_ = r.db.WithContext(ctx).Table("doc_lifecycle").Where("knowledge_id = ?", knowledge.ID).Count(&cnt).Error
	if cnt > 0 {
		return nil
	}
	shortID := knowledge.ID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	docNo := "DOC-" + strings.ToUpper(shortID)
	version := "A/0"
	if parsedNo, parsedVer, _ := ParseFilename(knowledge.FileName); parsedNo != "" {
		docNo = parsedNo
		if parsedVer != "" {
			version = parsedVer
		}
	}
	now := time.Now().UTC()
	return r.db.WithContext(ctx).Table("doc_lifecycle").Create(&map[string]any{
		"id":                uuid.New().String(),
		"knowledge_id":      knowledge.ID,
		"knowledge_base_id": knowledge.KnowledgeBaseID,
		"tenant_id":         knowledge.TenantID,
		"doc_no":            docNo,
		"doc_version":       version,
		"status":            StatusPublished,
		"published_at":      now,
		"created_at":        now,
		"updated_at":        now,
	}).Error
}

// BackfillMissingLifecycle 将知识库中历史已上传但尚未登记在 doc_lifecycle 的正常文档自动补录为 published 台账，
// 保障所有上传文档（不论是否按 WI- 编号命名）都能在「文档治理 → 文档台账」中统一展示并指派知识 Owner。
func (r *Repository) BackfillMissingLifecycle(ctx context.Context, tenantID uint64) error {
	if r == nil || r.db == nil {
		return nil
	}
	if !r.db.Migrator().HasTable("knowledges") || !r.db.Migrator().HasTable("doc_lifecycle") {
		return nil
	}
	var missing []struct {
		ID              string    `gorm:"column:id"`
		KnowledgeBaseID string    `gorm:"column:knowledge_base_id"`
		TenantID        uint64    `gorm:"column:tenant_id"`
		FileName        string    `gorm:"column:file_name"`
		FolderPath      string    `gorm:"column:folder_path"`
		CreatedAt       time.Time `gorm:"column:created_at"`
	}
	q := r.db.WithContext(ctx).Table("knowledges k").
		Select("k.id, k.knowledge_base_id, k.tenant_id, k.file_name, k.folder_path, k.created_at").
		Joins("LEFT JOIN doc_lifecycle d ON d.knowledge_id = k.id").
		Where("k.deleted_at IS NULL AND d.knowledge_id IS NULL")
	if tenantID > 0 {
		q = q.Where("k.tenant_id = ?", tenantID)
	}
	if err := q.Limit(2000).Scan(&missing).Error; err != nil || len(missing) == 0 {
		return err
	}

	now := time.Now().UTC()
	for _, m := range missing {
		shortID := m.ID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		docNo := "DOC-" + strings.ToUpper(shortID)
		version := "A/0"
		if parsedNo, parsedVer, _ := ParseFilename(m.FileName); parsedNo != "" {
			docNo = parsedNo
			if len(parsedVer) == 2 && (parsedVer[0] == 'A' || parsedVer[0] == 'B') {
				version = parsedVer[:1] + "/" + parsedVer[1:]
			} else if parsedVer != "" {
				version = parsedVer
			}
		}
		created := m.CreatedAt
		if created.IsZero() {
			created = now
		}
		_ = r.db.WithContext(ctx).Table("doc_lifecycle").Create(&map[string]any{
			"id":                uuid.New().String(),
			"knowledge_id":      m.ID,
			"knowledge_base_id": m.KnowledgeBaseID,
			"tenant_id":         m.TenantID,
			"doc_no":            docNo,
			"doc_version":       version,
			"status":            StatusPublished,
			"published_at":      created,
			"created_at":        created,
			"updated_at":        now,
		}).Error
		_ = ApplyInheritedFolderOwner(ctx, r.db, &types.Knowledge{
			ID:              m.ID,
			TenantID:        m.TenantID,
			KnowledgeBaseID: m.KnowledgeBaseID,
			FolderPath:      m.FolderPath,
		})
	}
	return nil
}

// ListByStatus 支撑文档台账（DG-04）与到期扫描（按租户隔离）。
// 自动补录未入台账的知识库历史文档，关联 knowledges 表过滤已软删除文档，并带出文档标题、文件名、文件类型与所在目录。
func (r *Repository) ListByStatus(ctx context.Context, tenantID uint64, status string) ([]LifecycleRow, error) {
	_ = r.BackfillMissingLifecycle(ctx, tenantID)
	var rows []LifecycleRow
	q := r.db.WithContext(ctx).Table("doc_lifecycle d").
		Select("d.*, k.title AS title, k.file_name AS file_name, k.file_type AS file_type, k.folder_path AS folder_path").
		Joins("JOIN knowledges k ON k.id = d.knowledge_id AND k.deleted_at IS NULL")
	if status != "" && status != "all" {
		q = q.Where("d.status = ?", status)
	}
	if tenantID > 0 {
		q = q.Where("d.tenant_id = ?", tenantID)
	}
	err := q.Order("d.updated_at DESC").Scan(&rows).Error
	if err != nil && r.db.Dialector.Name() == "sqlite" {
		// SQLite 单元测试未建 knowledges 表时回退单表查询。
		fb := r.db.WithContext(ctx).Table("doc_lifecycle")
		if status != "" && status != "all" {
			fb = fb.Where("status = ?", status)
		}
		if tenantID > 0 {
			fb = fb.Where("tenant_id = ?", tenantID)
		}
		return rows, fb.Order("updated_at DESC").Scan(&rows).Error
	}
	return rows, err
}
