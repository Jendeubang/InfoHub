package admission

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type DLQEntry struct {
	ID              string    `json:"id"`
	TenantID        uint64    `json:"tenant_id"`
	KnowledgeBaseID string    `json:"knowledge_base_id"`
	FileName        string    `json:"file_name"`
	FileHash        string    `json:"file_hash"`
	FileSize        int64     `json:"file_size"`
	FailureType     string    `json:"failure_type"`
	ErrorMessage    string    `json:"error_message"`
	UploaderID      string    `json:"uploader_id"`
	Status          string    `json:"status"`
	RetryCount      int       `json:"retry_count"`
	CreatedAt       time.Time `json:"created_at"`
}

type DLQRepository struct{ db *gorm.DB }

func NewDLQRepository(db *gorm.DB) *DLQRepository { return &DLQRepository{db: db} }

// Enqueue records a failed upload. Best-effort: callers must not fail the
// whole upload because DLQ write failed.
func (r *DLQRepository) Enqueue(ctx context.Context, e *DLQEntry) error {
	if e.ID == "" {
		e.ID = uuid.New().String()
	}
	if e.Status == "" {
		e.Status = "pending"
	}
	now := time.Now()
	return r.db.WithContext(ctx).Table("upload_dlq").Create(&map[string]any{
		"id": e.ID, "tenant_id": e.TenantID, "knowledge_base_id": e.KnowledgeBaseID,
		"file_name": e.FileName, "file_hash": e.FileHash, "file_size": e.FileSize,
		"failure_type": e.FailureType, "error_message": e.ErrorMessage,
		"uploader_id": e.UploaderID, "status": e.Status,
		"retry_count": e.RetryCount, "created_at": now, "updated_at": now,
	}).Error
}

// List returns DLQ entries for a tenant, optionally filtered by status.
func (r *DLQRepository) List(ctx context.Context, tenantID uint64, status string, limit int) ([]DLQEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := r.db.WithContext(ctx).Table("upload_dlq").Where("tenant_id = ?", tenantID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var rows []DLQEntry
	err := q.Order("created_at DESC").Limit(limit).Scan(&rows).Error
	return rows, err
}

// Resolve marks an entry resolved (called after a successful retry/reupload).
func (r *DLQRepository) Resolve(ctx context.Context, id string) error {
	res := r.db.WithContext(ctx).Table("upload_dlq").
		Where("id = ?", id).
		Updates(map[string]any{"status": "resolved", "resolved_at": time.Now(), "updated_at": time.Now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("DLQ entry %s not found", id)
	}
	return nil
}
