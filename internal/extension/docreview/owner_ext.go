package docreview

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/extension/chataudit"
	"github.com/Tencent/WeKnora/internal/types"
)

var (
	docOwnerTableMu   sync.Mutex
	docOwnerTableOnce sync.Map
)

func ensureDocOwnerTable(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if _, ok := docOwnerTableOnce.Load(db); ok {
		return nil
	}
	docOwnerTableMu.Lock()
	defer docOwnerTableMu.Unlock()
	if _, ok := docOwnerTableOnce.Load(db); ok {
		return nil
	}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS doc_owner_assignments (
			knowledge_id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL DEFAULT 0,
			owner_wecom_userid TEXT NOT NULL DEFAULT '',
			owner_name TEXT NOT NULL DEFAULT '',
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS doc_folder_owners (
			kb_id TEXT NOT NULL,
			folder_path TEXT NOT NULL DEFAULT '',
			tenant_id BIGINT NOT NULL DEFAULT 0,
			owner_wecom_userid TEXT NOT NULL DEFAULT '',
			owner_name TEXT NOT NULL DEFAULT '',
			include_subfolders BOOLEAN NOT NULL DEFAULT TRUE,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (kb_id, folder_path)
		)`,
	}
	for _, ddl := range ddls {
		if err := db.Exec(ddl).Error; err != nil {
			return fmt.Errorf("ensure doc_owner tables: %w", err)
		}
	}
	docOwnerTableOnce.Store(db, true)
	return nil
}

type batchAssignOwnerBody struct {
	KnowledgeIDs     []string `json:"knowledge_ids" binding:"required"`
	OwnerWecomUserID string   `json:"owner_wecom_userid"`
	OwnerName        string   `json:"owner_name"`
}

type folderAssignOwnerBody struct {
	KBID              string `json:"kb_id" binding:"required"`
	FolderPath        string `json:"folder_path"`
	IncludeSubfolders *bool  `json:"include_subfolders"`
	OwnerWecomUserID  string `json:"owner_wecom_userid"`
	OwnerName         string `json:"owner_name"`
}

// FolderOwnerRule 描述知识库文件夹级默认知识 Owner 规则。
type FolderOwnerRule struct {
	KBID              string    `json:"kb_id" gorm:"column:kb_id"`
	KBName            string    `json:"kb_name,omitempty" gorm:"-"`
	FolderPath        string    `json:"folder_path" gorm:"column:folder_path"`
	OwnerWecomUserID  string    `json:"owner_wecom_userid" gorm:"column:owner_wecom_userid"`
	OwnerName         string    `json:"owner_name" gorm:"column:owner_name"`
	IncludeSubfolders bool      `json:"include_subfolders" gorm:"column:include_subfolders"`
	UpdatedBy         string    `json:"updated_by,omitempty" gorm:"column:updated_by"`
	UpdatedAt         time.Time `json:"updated_at" gorm:"column:updated_at"`
}

func resolveOwnerDisplayName(ctx context.Context, db *gorm.DB, ownerUID, ownerName string) (string, string) {
	ownerUID = strings.TrimSpace(ownerUID)
	ownerName = strings.TrimSpace(ownerName)
	if ownerUID != "" && ownerName == "" && db != nil && db.Migrator().HasTable("wecom_user") {
		_ = db.WithContext(ctx).Table("wecom_user").
			Where("userid = ? AND deleted_at IS NULL", ownerUID).
			Limit(1).Pluck("name", &ownerName).Error
	}
	if ownerName == "" {
		ownerName = ownerUID
	}
	return ownerUID, ownerName
}

// BatchAssignOwner 批量指派或清除多篇文档的知识 Owner。
// POST /api/v1/ext/doc/owners/batch
func (h *Handler) BatchAssignOwner(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	var body batchAssignOwnerBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "knowledge_ids required"})
		return
	}
	ids := dedupeTrimIDs(body.KnowledgeIDs)
	if len(ids) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "请选择至少一篇文档"})
		return
	}
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	if err := ensureDocOwnerTable(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if tenantID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	if h.repo.db.Migrator().HasTable("knowledges") {
		var ownedCnt int64
		if err := h.repo.db.WithContext(ctx).Table("knowledges").
			Where("tenant_id = ? AND id IN ?", tenantID, ids).
			Count(&ownedCnt).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
			return
		}
		if int(ownedCnt) != len(ids) {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "存在不属于当前租户的文档，拒绝批量指派"})
			return
		}
	}
	ownerUID, ownerName := resolveOwnerDisplayName(ctx, h.repo.db, body.OwnerWecomUserID, body.OwnerName)
	actor, _ := types.UserIDFromContext(ctx)

	err := h.repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, kid := range ids {
			if e := upsertDocOwnerDB(ctx, tx, tenantID, kid, ownerUID, ownerName, actor); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	chataudit.EmitEvent(ctx, types.AuditAction("doc.owner.batch_assign"), "tenant", fmt.Sprintf("%d", tenantID), map[string]any{
		"count":              len(ids),
		"owner_wecom_userid": ownerUID,
		"owner_name":         ownerName,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"updated":            len(ids),
			"owner_wecom_userid": ownerUID,
			"owner_name":         ownerName,
		},
	})
}

// AssignFolderOwner 按知识库文件夹批量指派知识 Owner，并保存为该文件夹的默认继承 Owner 规则。
// POST /api/v1/ext/doc/owners/by-folder
func (h *Handler) AssignFolderOwner(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	var body folderAssignOwnerBody
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.KBID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "kb_id required"})
		return
	}
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	if err := ensureDocOwnerTable(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	kbID := strings.TrimSpace(body.KBID)
	if tenantID == 0 || !verifyKBOwnedByTenant(ctx, h.repo.db, tenantID, kbID) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "知识库不存在或无权操作"})
		return
	}
	folderPath := types.NormalizeKnowledgeFolderPath(body.FolderPath)
	includeSub := true
	if body.IncludeSubfolders != nil {
		includeSub = *body.IncludeSubfolders
	}
	ownerUID, ownerName := resolveOwnerDisplayName(ctx, h.repo.db, body.OwnerWecomUserID, body.OwnerName)
	actor, _ := types.UserIDFromContext(ctx)
	now := time.Now().UTC()

	// 先补录历史文档台账，确保目录下所有文档都能立即在台账展示新 Owner
	_ = h.repo.BackfillMissingLifecycle(ctx, tenantID)

	var docIDs []string
	if h.repo.db.Migrator().HasTable("knowledges") {
		q := h.repo.db.WithContext(ctx).Table("knowledges").
			Where("knowledge_base_id = ? AND deleted_at IS NULL", kbID)
		if tenantID > 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		if folderPath == "" {
			if !includeSub {
				q = q.Where("(folder_path = '' OR folder_path IS NULL)")
			}
		} else {
			if includeSub {
				q = q.Where("(folder_path = ? OR folder_path LIKE ?)", folderPath, folderPath+"/%")
			} else {
				q = q.Where("folder_path = ?", folderPath)
			}
		}
		if err := q.Pluck("id", &docIDs).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
			return
		}
	}

	err := h.repo.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 保存或清除文件夹默认 Owner 规则
		if ownerUID == "" {
			if e := tx.Table("doc_folder_owners").Where("tenant_id = ? AND kb_id = ? AND folder_path = ?", tenantID, kbID, folderPath).Delete(nil).Error; e != nil {
				return e
			}
		} else {
			var cnt int64
			if e := tx.Table("doc_folder_owners").Where("tenant_id = ? AND kb_id = ? AND folder_path = ?", tenantID, kbID, folderPath).Count(&cnt).Error; e != nil {
				return e
			}
			if cnt > 0 {
				if e := tx.Table("doc_folder_owners").
					Where("tenant_id = ? AND kb_id = ? AND folder_path = ?", tenantID, kbID, folderPath).
					Updates(map[string]any{
						"tenant_id":          tenantID,
						"owner_wecom_userid": ownerUID,
						"owner_name":         ownerName,
						"include_subfolders": includeSub,
						"updated_by":         actor,
						"updated_at":         now,
					}).Error; e != nil {
					return e
				}
			} else {
				if e := tx.Table("doc_folder_owners").Create(&map[string]any{
					"kb_id":              kbID,
					"folder_path":        folderPath,
					"tenant_id":          tenantID,
					"owner_wecom_userid": ownerUID,
					"owner_name":         ownerName,
					"include_subfolders": includeSub,
					"updated_by":         actor,
					"updated_at":         now,
				}).Error; e != nil {
					return e
				}
			}
		}
		// 2. 批量同步更新该目录下所有现有文档的 Owner
		for _, kid := range docIDs {
			if e := upsertDocOwnerDB(ctx, tx, tenantID, kid, ownerUID, ownerName, actor); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	chataudit.EmitEvent(ctx, types.AuditAction("doc.owner.folder_assign"), "knowledge_base", kbID, map[string]any{
		"folder_path":        folderPath,
		"include_subfolders": includeSub,
		"updated_docs":       len(docIDs),
		"owner_wecom_userid": ownerUID,
		"owner_name":         ownerName,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"kb_id":              kbID,
			"folder_path":        folderPath,
			"include_subfolders": includeSub,
			"updated_docs":       len(docIDs),
			"owner_wecom_userid": ownerUID,
			"owner_name":         ownerName,
		},
	})
}

// ListFolderOwners 查询文件夹级默认 Owner 规则及指定知识库下已有的真实文件夹列表。
// GET /api/v1/ext/doc/folder-owners?kb_id=...
func (h *Handler) ListFolderOwners(c *gin.Context) {
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	ctx := c.Request.Context()
	if err := ensureDocOwnerTable(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	kbID := strings.TrimSpace(c.Query("kb_id"))

	q := h.repo.db.WithContext(ctx).Table("doc_folder_owners")
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if kbID != "" {
		q = q.Where("kb_id = ?", kbID)
	}
	var rules []FolderOwnerRule
	if err := q.Order("kb_id ASC, folder_path ASC").Scan(&rules).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	if len(rules) > 0 && h.repo.db.Migrator().HasTable("knowledge_bases") {
		var kbRows []struct {
			ID   string `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		kbQ := h.repo.db.WithContext(ctx).Table("knowledge_bases").Select("id, name")
		if tenantID > 0 {
			kbQ = kbQ.Where("tenant_id = ?", tenantID)
		}
		_ = kbQ.Scan(&kbRows).Error
		kbNames := make(map[string]string, len(kbRows))
		for _, k := range kbRows {
			kbNames[k.ID] = k.Name
		}
		for i := range rules {
			rules[i].KBName = kbNames[rules[i].KBID]
		}
	}

	folders := make([]string, 0)
	if kbID != "" && h.repo.db.Migrator().HasTable("knowledges") {
		var rawFolders []string
		fq := h.repo.db.WithContext(ctx).Table("knowledges").
			Where("knowledge_base_id = ? AND deleted_at IS NULL AND folder_path IS NOT NULL AND folder_path <> ''", kbID)
		if tenantID > 0 {
			fq = fq.Where("tenant_id = ?", tenantID)
		}
		_ = fq.Distinct("folder_path").Order("folder_path ASC").Pluck("folder_path", &rawFolders).Error
		seen := make(map[string]bool)
		for _, f := range rawFolders {
			norm := types.NormalizeKnowledgeFolderPath(f)
			if norm == "" {
				continue
			}
			// 展开所有祖先文件夹路径，方便按父目录一次性指派
			parts := strings.Split(norm, "/")
			for i := 1; i <= len(parts); i++ {
				p := strings.Join(parts[:i], "/")
				if !seen[p] {
					seen[p] = true
					folders = append(folders, p)
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"rules":   rules,
			"folders": folders,
		},
	})
}

// ApplyInheritedFolderOwner 在新文档上传或补录台账时，自动继承所属目录（或祖先目录）的默认知识 Owner。
func ApplyInheritedFolderOwner(ctx context.Context, db *gorm.DB, knowledge *types.Knowledge) error {
	if db == nil || knowledge == nil || strings.TrimSpace(knowledge.ID) == "" || strings.TrimSpace(knowledge.KnowledgeBaseID) == "" {
		return nil
	}
	if err := ensureDocOwnerTable(db); err != nil {
		return err
	}
	// 若文档已有显式指派的 Owner 则不覆盖
	var existingCnt int64
	_ = db.WithContext(ctx).Table("doc_owner_assignments").
		Where("knowledge_id = ? AND owner_wecom_userid <> ''", knowledge.ID).
		Count(&existingCnt).Error
	if existingCnt > 0 {
		return nil
	}

	normPath := types.NormalizeKnowledgeFolderPath(knowledge.FolderPath)
	candidates := folderCandidatePaths(normPath)
	var rules []FolderOwnerRule
	if err := db.WithContext(ctx).Table("doc_folder_owners").
		Where("kb_id = ? AND folder_path IN ? AND owner_wecom_userid <> ''", knowledge.KnowledgeBaseID, candidates).
		Scan(&rules).Error; err != nil || len(rules) == 0 {
		return err
	}
	byPath := make(map[string]FolderOwnerRule, len(rules))
	for _, r := range rules {
		byPath[r.FolderPath] = r
	}
	for _, cand := range candidates {
		rule, ok := byPath[cand]
		if !ok {
			continue
		}
		if cand != normPath && !rule.IncludeSubfolders {
			continue
		}
		return upsertDocOwnerDB(ctx, db, knowledge.TenantID, knowledge.ID, rule.OwnerWecomUserID, rule.OwnerName, "folder-inherit")
	}
	return nil
}

type assignOwnerBody struct {
	OwnerWecomUserID string `json:"owner_wecom_userid"`
	OwnerName        string `json:"owner_name"`
}

// AssignOwner 指派或变更单篇文档的知识 Owner（具体企微责任人）。
// PUT /api/v1/ext/doc/:knowledge_id/owner
func (h *Handler) AssignOwner(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	knowledgeID := strings.TrimSpace(c.Param("knowledge_id"))
	if knowledgeID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "knowledge_id required"})
		return
	}
	var body assignOwnerBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid body"})
		return
	}
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	if err := ensureDocOwnerTable(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	if tenantID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	if h.repo.db.Migrator().HasTable("knowledges") {
		var ownedCnt int64
		if err := h.repo.db.WithContext(ctx).Table("knowledges").
			Where("tenant_id = ? AND id = ?", tenantID, knowledgeID).
			Count(&ownedCnt).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
			return
		}
		if ownedCnt == 0 {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "文档不存在或无权操作"})
			return
		}
	}
	ownerUID := strings.TrimSpace(body.OwnerWecomUserID)
	ownerName := strings.TrimSpace(body.OwnerName)
	if ownerUID != "" && ownerName == "" && h.repo.db.Migrator().HasTable("wecom_user") {
		_ = h.repo.db.WithContext(ctx).Table("wecom_user").
			Where("userid = ? AND deleted_at IS NULL", ownerUID).
			Limit(1).Pluck("name", &ownerName).Error
	}
	if ownerName == "" {
		ownerName = ownerUID
	}
	actor, _ := types.UserIDFromContext(ctx)
	if err := upsertDocOwnerDB(ctx, h.repo.db, tenantID, knowledgeID, ownerUID, ownerName, actor); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"knowledge_id":       knowledgeID,
			"owner_wecom_userid": ownerUID,
			"owner_name":         ownerName,
		},
	})
}

func upsertDocOwnerDB(ctx context.Context, db *gorm.DB, tenantID uint64, knowledgeID, ownerUID, ownerName, actor string) error {
	if err := ensureDocOwnerTable(db); err != nil {
		return err
	}
	now := time.Now().UTC()
	var cnt int64
	if err := db.WithContext(ctx).Table("doc_owner_assignments").
		Where("tenant_id = ? AND knowledge_id = ?", tenantID, knowledgeID).
		Count(&cnt).Error; err != nil {
		return err
	}
	if cnt > 0 {
		return db.WithContext(ctx).Table("doc_owner_assignments").
			Where("tenant_id = ? AND knowledge_id = ?", tenantID, knowledgeID).
			Updates(map[string]any{
				"owner_wecom_userid": ownerUID,
				"owner_name":         ownerName,
				"updated_by":         actor,
				"updated_at":         now,
			}).Error
	}
	return db.WithContext(ctx).Table("doc_owner_assignments").Create(&map[string]any{
		"knowledge_id":       knowledgeID,
		"tenant_id":          tenantID,
		"owner_wecom_userid": ownerUID,
		"owner_name":         ownerName,
		"updated_by":         actor,
		"updated_at":         now,
	}).Error
}

func (h *Handler) enrichLedgerRows(ctx context.Context, rows []LifecycleRow) {
	if len(rows) == 0 {
		return
	}
	now := time.Now()
	var db *gorm.DB
	if h.repo != nil {
		db = h.repo.db
	}
	deptNames := make(map[int64]string)
	kbNames := make(map[string]string)
	ownerByDoc := make(map[string]struct {
		uid  string
		name string
	})
	if db != nil {
		if db.Migrator().HasTable("knowledge_bases") {
			var krows []struct {
				ID   string `gorm:"column:id"`
				Name string `gorm:"column:name"`
			}
			_ = db.WithContext(ctx).Table("knowledge_bases").Select("id, name").Scan(&krows).Error
			for _, k := range krows {
				kbNames[k.ID] = k.Name
			}
		}
		if db.Migrator().HasTable("wecom_department") {
			var drows []struct {
				DeptID int64  `gorm:"column:dept_id"`
				Name   string `gorm:"column:name"`
			}
			_ = db.WithContext(ctx).Table("wecom_department").Select("dept_id, name").Scan(&drows).Error
			for _, d := range drows {
				deptNames[d.DeptID] = d.Name
			}
		}
		if ensureDocOwnerTable(db) == nil {
			ids := make([]string, 0, len(rows))
			for _, r := range rows {
				ids = append(ids, r.KnowledgeID)
			}
			var orows []struct {
				KnowledgeID      string `gorm:"column:knowledge_id"`
				OwnerWecomUserID string `gorm:"column:owner_wecom_userid"`
				OwnerName        string `gorm:"column:owner_name"`
			}
			_ = db.WithContext(ctx).Table("doc_owner_assignments").
				Where("knowledge_id IN ?", ids).
				Select("knowledge_id, owner_wecom_userid, owner_name").
				Scan(&orows).Error
			for _, o := range orows {
				ownerByDoc[o.KnowledgeID] = struct {
					uid  string
					name string
				}{uid: o.OwnerWecomUserID, name: o.OwnerName}
			}
		}
	}

	for i := range rows {
		r := &rows[i]
		if kbNames[r.KnowledgeBaseID] != "" {
			r.KBName = kbNames[r.KnowledgeBaseID]
		}
		if r.OwnerDeptID != nil && deptNames[*r.OwnerDeptID] != "" {
			r.OwnerDeptName = deptNames[*r.OwnerDeptID]
		}
		if o, ok := ownerByDoc[r.KnowledgeID]; ok {
			r.OwnerWecomUserID = o.uid
			r.OwnerName = o.name
		}
		r.Retrievable = IsRetrievable(r, now)
		r.RetrievalStatusLabel = buildRetrievalBadge(r, now)
	}
}

func buildRetrievalBadge(r *LifecycleRow, now time.Time) string {
	if IsRetrievable(r, now) {
		return "正常参与检索"
	}
	if r.Status == StatusPublished && r.EffectiveTo != nil && now.After(*r.EffectiveTo) {
		return "已自动退出检索（已过期）"
	}
	switch r.Status {
	case StatusExpired:
		return "已自动退出检索（已过期）"
	case StatusSuperseded:
		return "已自动退出检索（已被替代）"
	case StatusArchived:
		return "已自动退出检索（已归档）"
	case StatusDraft:
		return "未发布（不参与检索）"
	case StatusInReview:
		return "审核中（不参与检索）"
	default:
		return "已自动退出检索"
	}
}
