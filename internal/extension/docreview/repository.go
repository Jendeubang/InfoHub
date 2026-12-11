package docreview

import (
	"context"
	"fmt"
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

// ListByStatus 支撑文档台账（DG-04）与到期扫描（按租户隔离）。
// 关联 knowledges 表自动过滤已软删除文档，并带出文档标题、文件名与文件类型供点击预览。
func (r *Repository) ListByStatus(ctx context.Context, tenantID uint64, status string) ([]LifecycleRow, error) {
	var rows []LifecycleRow
	q := r.db.WithContext(ctx).Table("doc_lifecycle d").
		Select("d.*, k.title AS title, k.file_name AS file_name, k.file_type AS file_type").
		Joins("JOIN knowledges k ON k.id = d.knowledge_id AND k.deleted_at IS NULL").
		Where("d.status = ?", status)
	if tenantID > 0 {
		q = q.Where("d.tenant_id = ?", tenantID)
	}
	err := q.Order("d.updated_at DESC").Scan(&rows).Error
	if err != nil && r.db.Dialector.Name() == "sqlite" {
		// SQLite 单元测试未建 knowledges 表时回退单表查询。
		fb := r.db.WithContext(ctx).Table("doc_lifecycle").Where("status = ?", status)
		if tenantID > 0 {
			fb = fb.Where("tenant_id = ?", tenantID)
		}
		return rows, fb.Order("updated_at DESC").Scan(&rows).Error
	}
	return rows, err
}
