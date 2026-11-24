package docreview

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

// CreateInitial inserts a draft lifecycle row for a newly uploaded document.
// doc_no/version are parsed from the filename by the caller (T-19 parity).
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

// Get reads a lifecycle row by knowledge id.
func (r *Repository) Get(ctx context.Context, knowledgeID string) (*LifecycleRow, error) {
	var row LifecycleRow
	err := r.db.WithContext(ctx).Table("doc_lifecycle").
		Where("knowledge_id = ?", knowledgeID).
		Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.KnowledgeID == "" {
		return nil, fmt.Errorf("lifecycle not found for %s", knowledgeID)
	}
	return &row, nil
}

// Transition applies a guarded state change with side effects in one transaction.
// Approve side effect: older published versions of the same doc_no -> superseded.
func (r *Repository) Transition(ctx context.Context, req TransitionRequest) (*LifecycleRow, error) {
	var out *LifecycleRow
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row LifecycleRow
		if e := tx.Table("doc_lifecycle").
			Where("knowledge_id = ? FOR UPDATE", req.KnowledgeID).Scan(&row).Error; e != nil {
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
			// DG-02: supersede older published versions of the same doc_no.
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

		if e := tx.Table("doc_lifecycle").Where("knowledge_id = ?", req.KnowledgeID).Updates(updates).Error; e != nil {
			return e
		}
		row.Status = to
		out = &row
		return nil
	})
	return out, err
}

// ListByStatus supports the document ledger (DG-04) and expiry sweeps.
func (r *Repository) ListByStatus(ctx context.Context, status string) ([]LifecycleRow, error) {
	var rows []LifecycleRow
	err := r.db.WithContext(ctx).Table("doc_lifecycle").
		Where("status = ?", status).Scan(&rows).Error
	return rows, err
}
