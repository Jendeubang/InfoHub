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

// Enqueue 记录一次失败的上传。尽力而为：DLQ 写入失败
// 不应导致整个上传流程失败。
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

// List 返回某租户的 DLQ 记录，可按状态过滤。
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

// Resolve 将记录标记为已处理（按租户隔离，防止跨租户越权修改）。
func (r *DLQRepository) Resolve(ctx context.Context, tenantID uint64, id string) error {
	res := r.db.WithContext(ctx).Table("upload_dlq").
		Where("id = ? AND tenant_id = ?", id, tenantID).
		Updates(map[string]any{"status": "resolved", "resolved_at": time.Now(), "updated_at": time.Now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("DLQ entry %s not found", id)
	}
	return nil
}
