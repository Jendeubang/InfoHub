package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// attachmentRow is the GORM projection of sync_attachment (PG 000157 /
// SQLite 000063). The DDL has no reason column: a fixed, sanitized reason
// token is carried in last_error, while the semantic reason lives in
// ContentResult.Reason / audit details.
type attachmentRow struct {
	ID            uint64     `gorm:"column:id;primaryKey;autoIncrement"`
	TenantID      uint64     `gorm:"column:tenant_id"`
	KBID          string     `gorm:"column:knowledge_base_id"`
	SourceType    string     `gorm:"column:source_type"`
	SourceID      string     `gorm:"column:source_id"`
	AttachmentID  string     `gorm:"column:attachment_id"`
	Position      int        `gorm:"column:position"`
	MappingID     string     `gorm:"column:mapping_id"`
	PageKey       string     `gorm:"column:page_key"`
	TargetEntryID string     `gorm:"column:target_entry_id"`
	TargetFileID  string     `gorm:"column:target_file_id"`
	FileName      string     `gorm:"column:file_name"`
	FileType      string     `gorm:"column:file_type"`
	FileSize      int64      `gorm:"column:file_size"`
	FileHash      string     `gorm:"column:file_hash"`
	TargetHash    string     `gorm:"column:target_hash"`
	SourceVersion string     `gorm:"column:source_version"`
	State         string     `gorm:"column:state"`
	Trigger       string     `gorm:"column:trigger"`
	Conflict      string     `gorm:"column:conflict_policy"`
	Result        string     `gorm:"column:result"`
	Decision      string     `gorm:"column:decision"`
	LastAuditID   *uint64    `gorm:"column:last_audit_id"`
	LastError     string     `gorm:"column:last_error"`
	RetryCount    int        `gorm:"column:retry_count"`
	AttemptCount  int        `gorm:"column:attempt_count"`
	LastSyncAt    *time.Time `gorm:"column:last_sync_at"`
	CreatedAt     time.Time  `gorm:"column:created_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at"`
	FinishedAt    *time.Time `gorm:"column:finished_at"`
	DeletedAt     *time.Time `gorm:"column:deleted_at"`
}

func attachmentFromRow(r attachmentRow) *AttachmentRecord {
	return &AttachmentRecord{
		ID: r.ID, TenantID: r.TenantID, KBID: r.KBID,
		SourceType: SourceType(r.SourceType), SourceID: r.SourceID,
		AttachmentID: r.AttachmentID, Position: r.Position, MappingID: r.MappingID,
		PageKey: r.PageKey, TargetEntryID: r.TargetEntryID, TargetFileID: r.TargetFileID,
		FileName: r.FileName, FileType: r.FileType, FileSize: r.FileSize,
		FileHash: r.FileHash, TargetHash: r.TargetHash, SourceVersion: r.SourceVersion,
		State: State(r.State), Trigger: Trigger(r.Trigger), Result: Result(r.Result),
		Decision: Decision(r.Decision), LastAuditID: r.LastAuditID,
		LastError: r.LastError, RetryCount: r.RetryCount, AttemptCount: r.AttemptCount,
		LastSyncAt: r.LastSyncAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		FinishedAt: r.FinishedAt,
	}
}

func (a *AttachmentRecord) toRow() attachmentRow {
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	if a.State == "" {
		a.State = StatePending
	}
	if a.Trigger == "" {
		a.Trigger = TriggerReplay
	}
	return attachmentRow{
		ID: a.ID, TenantID: a.TenantID, KBID: a.KBID,
		SourceType: string(a.SourceType), SourceID: a.SourceID,
		AttachmentID: a.AttachmentID, Position: a.Position, MappingID: a.MappingID,
		PageKey: a.PageKey, TargetEntryID: a.TargetEntryID, TargetFileID: a.TargetFileID,
		FileName: a.FileName, FileType: a.FileType, FileSize: a.FileSize,
		FileHash: a.FileHash, TargetHash: a.TargetHash, SourceVersion: a.SourceVersion,
		State: string(a.State), Trigger: string(a.Trigger), Conflict: FixedConflictPolicy,
		Result: string(a.Result), Decision: string(a.Decision),
		LastAuditID: a.LastAuditID, LastError: a.LastError,
		RetryCount: a.RetryCount, AttemptCount: a.AttemptCount,
		LastSyncAt: a.LastSyncAt, CreatedAt: a.CreatedAt, UpdatedAt: now,
		FinishedAt: a.FinishedAt,
	}
}

var _ AttachmentStore = (*SQLStore)(nil)

// GetAttachment reads one row by the source unique key. It returns (nil,nil)
// for a missing row so callers can decide between create and update.
func (s *SQLStore) GetAttachment(ctx context.Context, tenantID uint64, sType SourceType,
	sourceID, attachmentID string) (*AttachmentRecord, error) {
	var row attachmentRow
	err := s.db.WithContext(ctx).Table("sync_attachment").
		Where("tenant_id = ? AND source_type = ? AND source_id = ? AND attachment_id = ? AND deleted_at IS NULL",
			tenantID, string(sType), sourceID, attachmentID).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return attachmentFromRow(row), nil
}

// UpsertAttachment inserts or updates by the source unique key. last_error is
// always stored sanitized by the caller; no URL, handle, session or token is
// ever written here.
func (s *SQLStore) UpsertAttachment(ctx context.Context, rec *AttachmentRecord) error {
	if rec == nil || rec.SourceID == "" || rec.AttachmentID == "" {
		return fmt.Errorf("%w: attachment key required", ErrInvalidParam)
	}
	row := rec.toRow()
	return s.db.WithContext(ctx).Table("sync_attachment").Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "tenant_id"}, {Name: "source_type"},
			{Name: "source_id"}, {Name: "attachment_id"},
		},
		UpdateAll: true,
	}).Create(&row).Error
}

var _ AttachmentStore = (*MemoryStore)(nil)

func (s *MemoryStore) GetAttachment(_ context.Context, tenantID uint64, sType SourceType,
	sourceID, attachmentID string) (*AttachmentRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec := s.attachments[attachmentKey{tenantID, sType, sourceID, attachmentID}]; rec != nil {
		cp := *rec
		return &cp, nil
	}
	return nil, nil
}

func (s *MemoryStore) UpsertAttachment(_ context.Context, rec *AttachmentRecord) error {
	if rec == nil || rec.SourceID == "" || rec.AttachmentID == "" {
		return fmt.Errorf("%w: attachment key required", ErrInvalidParam)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attachments == nil {
		s.attachments = make(map[attachmentKey]*AttachmentRecord)
	}
	cp := *rec
	now := time.Now().UTC()
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	s.attachments[attachmentKey{cp.TenantID, cp.SourceType, cp.SourceID, cp.AttachmentID}] = &cp
	return nil
}

// SnapshotAttachments returns all in-memory attachment rows.
func (s *MemoryStore) SnapshotAttachments() []AttachmentRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AttachmentRecord, 0, len(s.attachments))
	for _, rec := range s.attachments {
		out = append(out, *rec)
	}
	return out
}

type attachmentKey struct {
	tenantID     uint64
	sourceType   SourceType
	sourceID     string
	attachmentID string
}
