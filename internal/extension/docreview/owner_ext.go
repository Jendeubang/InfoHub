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
	ddl := `CREATE TABLE IF NOT EXISTS doc_owner_assignments (
		knowledge_id TEXT PRIMARY KEY,
		tenant_id BIGINT NOT NULL DEFAULT 0,
		owner_wecom_userid TEXT NOT NULL DEFAULT '',
		owner_name TEXT NOT NULL DEFAULT '',
		updated_by TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`
	if err := db.Exec(ddl).Error; err != nil {
		return fmt.Errorf("ensure doc_owner_assignments: %w", err)
	}
	docOwnerTableOnce.Store(db, true)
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
	_ = db.WithContext(ctx).Table("doc_owner_assignments").Where("knowledge_id = ?", knowledgeID).Count(&cnt).Error
	if cnt > 0 {
		return db.WithContext(ctx).Table("doc_owner_assignments").
			Where("knowledge_id = ?", knowledgeID).
			Updates(map[string]any{
				"tenant_id":          tenantID,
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
	ownerByDoc := make(map[string]struct {
		uid  string
		name string
	})
	if db != nil {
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
