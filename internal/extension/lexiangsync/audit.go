package lexiangsync

import (
	"context"
	"fmt"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	AuditActionEntryCreated = "lexiangsync.entry_created"
	AuditActionEntrySkipped = "lexiangsync.sync_skipped"
	AuditActionSyncDenied   = "lexiangsync.sync_denied"
	AuditActionSyncFailed   = "lexiangsync.sync_failed"
)

// MemoryAuditSink is the test/injection default. It records the exact same
// fields the GORM sink writes, minus the database round trip.
type MemoryAuditSink struct {
	mu      sync.Mutex
	records []AuditRecord
}

// NewMemoryAuditSink creates an empty sink.
func NewMemoryAuditSink() *MemoryAuditSink { return &MemoryAuditSink{} }

// Record implements AuditSink.
func (s *MemoryAuditSink) Record(_ context.Context, rec *AuditRecord) error {
	if rec == nil {
		return fmt.Errorf("%w: nil audit record", ErrInvalidParam)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *rec
	cp.Details = cloneDetails(rec.Details)
	s.records = append(s.records, cp)
	return nil
}

// Records returns a copied snapshot.
func (s *MemoryAuditSink) Records() []AuditRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditRecord, 0, len(s.records))
	for _, r := range s.records {
		cp := r
		cp.Details = cloneDetails(r.Details)
		out = append(out, cp)
	}
	return out
}

// Count returns the number of recorded decisions.
func (s *MemoryAuditSink) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records)
}

func cloneDetails(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// GormAuditSink writes to the existing audit_logs table (details JSON).
// It deliberately skips the CL-11 watermark: that integration is a later
// workstream and this slice only needs the basic decision/result trail.
type GormAuditSink struct {
	db *gorm.DB
}

// NewGormAuditSink creates the persistent sink.
func NewGormAuditSink(db *gorm.DB) *GormAuditSink { return &GormAuditSink{db: db} }

var _ AuditSink = (*GormAuditSink)(nil)

type auditRow struct {
	ID          uint64        `gorm:"column:id;primaryKey;autoIncrement"`
	TenantID    uint64        `gorm:"column:tenant_id"`
	ActorUserID string        `gorm:"column:actor_user_id"`
	Action      string        `gorm:"column:action"`
	ScopeType   string        `gorm:"column:scope_type"`
	ScopeID     string        `gorm:"column:scope_id"`
	TargetType  string        `gorm:"column:target_type"`
	TargetID    string        `gorm:"column:target_id"`
	Outcome     string        `gorm:"column:outcome"`
	RequestID   string        `gorm:"column:request_id"`
	Details     types.JSONMap `gorm:"column:details"`
	CreatedAt   time.Time     `gorm:"column:created_at"`
}

// Record implements AuditSink.
func (s *GormAuditSink) Record(ctx context.Context, rec *AuditRecord) error {
	return s.RecordTx(ctx, s.db, rec)
}

// RecordTx writes an audit row inside a caller-owned transaction so the WAL
// T1 pending audit and its state row lock commit atomically.
func (s *GormAuditSink) RecordTx(ctx context.Context, tx *gorm.DB, rec *AuditRecord) error {
	if rec == nil {
		return fmt.Errorf("%w: nil audit record", ErrInvalidParam)
	}
	if tx == nil {
		return fmt.Errorf("%w: nil transaction", ErrInvalidParam)
	}
	details := types.JSONMap{
		"decision":                 string(rec.Decision),
		"result":                   string(rec.Result),
		"operator":                 "system",
		"trigger":                  string(rec.Trigger),
		"status":                   auditStatus(rec),
		"conflict_policy":          FixedConflictPolicy,
		"source_type":              string(rec.SourceType),
		"source_id":                rec.SourceID,
		"override_existing_target": false,
		"state":                    string(rec.State),
	}
	for k, v := range rec.Details {
		details[k] = v
	}
	if rec.Reason != "" {
		details["reason"] = rec.Reason
	}
	if rec.Watermark != "" {
		details["watermark"] = rec.Watermark
	}
	if rec.CredentialFingerprint != "" {
		details["credential_fingerprint"] = rec.CredentialFingerprint
	}
	if rec.AlertID != "" {
		details["alert_id"] = rec.AlertID
	}
	if rec.AuditID != nil {
		details["audit_id"] = *rec.AuditID
	}
	outcome := string(types.AuditOutcomeSuccess)
	if rec.Decision == DecisionDeny {
		outcome = string(types.AuditOutcomeDenied)
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	row := auditRow{
		TenantID: 0, ActorUserID: "", Action: rec.Action,
		ScopeType: string(rec.SourceType), ScopeID: rec.SourceID,
		TargetType: rec.TargetType, TargetID: rec.TargetID,
		Outcome: outcome, RequestID: rec.RequestID,
		Details: details, CreatedAt: rec.CreatedAt,
	}
	res := tx.WithContext(ctx).Table("audit_logs").Create(&row)
	if res.Error != nil {
		return res.Error
	}
	if row.ID > 0 {
		id := row.ID
		rec.AuditID = &id
	}
	return nil
}

func auditStatus(rec *AuditRecord) string {
	if rec.Status != "" {
		return rec.Status
	}
	return "committed"
}

var _ TxAuditSink = (*GormAuditSink)(nil)
