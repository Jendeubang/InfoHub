package lexiangsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Store is the thin persistence port used by the service. It exposes exactly
// the primitives required by the minimal slice; no AutoMigrate and no complex
// migration logic lives here (the DDL migrations are owned by the data model
// workstream).
type Store interface {
	GetMapping(ctx context.Context, sType SourceType) (*SyncTarget, error)
	GetState(ctx context.Context, sType SourceType, sourceID string) (*SyncState, error)
	UpsertPending(ctx context.Context, sType SourceType, sourceID, sourceVersion string,
		target SyncTarget, trigger Trigger, requestID string) (*SyncState, error)
	InsertJob(ctx context.Context, job *SyncJob) error
	// GetPendingJob returns the oldest pending job, or (nil, nil) when the
	// queue is empty. It is used for worker restart recovery.
	GetPendingJob(ctx context.Context) (*SyncJob, error)
	// CASClaim atomically moves one job pending -> syncing. It returns true
	// only when RowsAffected == 1 (id + state + row_version all match).
	CASClaim(ctx context.Context, job *SyncJob) (bool, error)
	MarkDone(ctx context.Context, job *SyncJob, state *SyncState) error
}

// ExtendedStore adds the M1-M4 primitives. It is kept separate so a narrow
// test double can still implement the original Store surface.
type ExtendedStore interface {
	Store
	ResolveMapping(ctx context.Context, tenantID uint64, kbID string, sType SourceType, sourceID string) (*SyncTarget, error)
	ListMappings(ctx context.Context) ([]SyncTarget, error)
	ListJobsByState(ctx context.Context, states []State, limit int) ([]SyncJob, error)
	ListStates(ctx context.Context, limit int) ([]SyncState, error)
	UpdateJobRetry(ctx context.Context, jobID string, next State, errorCode string) error
	MarkChecked(ctx context.Context, sType SourceType, sourceID string) error
	BeginOverwrite(ctx context.Context, st *SyncState, beforeHash, afterHash string) error
	PendingOverwrites(ctx context.Context, limit int) ([]SyncState, error)
	CommitOverwrite(ctx context.Context, sType SourceType, sourceID, afterHash string, auditID *uint64) error
}

// ----------------------------- SQL implementation ----------------------------

type mappingRow struct {
	ID            uint64    `gorm:"column:id;primaryKey;autoIncrement"`
	MappingID     string    `gorm:"column:mapping_id"`
	SourceType    string    `gorm:"column:source_type"`
	SpaceID       string    `gorm:"column:space_id"`
	ParentEntryID string    `gorm:"column:parent_entry_id"`
	DisplayName   string    `gorm:"column:display_name"`
	TenantID      uint64    `gorm:"column:tenant_id"`
	KBID          string    `gorm:"column:knowledge_base_id"`
	SyncConfirmed bool      `gorm:"column:sync_confirmed"`
	ContentTypes  string    `gorm:"column:content_sections"`
	ClassPath     string    `gorm:"column:description"`
	Enabled       bool      `gorm:"column:enabled"`
	RowVersion    int64     `gorm:"column:row_version"`
	CreatedAt     time.Time `gorm:"column:created_at"`
	UpdatedAt     time.Time `gorm:"column:updated_at"`
}

type stateRow struct {
	ID              uint64     `gorm:"column:id;primaryKey;autoIncrement"`
	SourceType      string     `gorm:"column:source_type"`
	SourceID        string     `gorm:"column:source_id"`
	MappingID       string     `gorm:"column:mapping_id"`
	SourceVersion   string     `gorm:"column:source_version"`
	SourceHash      string     `gorm:"column:source_hash"`
	TargetHash      string     `gorm:"column:target_hash"`
	ChecksumAlgo    string     `gorm:"column:checksum_algorithm"`
	PayloadVersion  string     `gorm:"column:payload_version"`
	TargetSpaceID   string     `gorm:"column:target_space_id"`
	TargetParentID  string     `gorm:"column:target_parent_id"`
	TargetEntryID   string     `gorm:"column:target_entry_id"`
	OverwriteBefore string     `gorm:"column:overwrite_before_hash"`
	OverwriteAfter  string     `gorm:"column:overwrite_after_hash"`
	State           string     `gorm:"column:state"`
	Trigger         string     `gorm:"column:trigger"`
	ConflictPolicy  string     `gorm:"column:conflict_policy"`
	Result          string     `gorm:"column:result"`
	Decision        string     `gorm:"column:decision"`
	LastError       string     `gorm:"column:last_error"`
	LastAuditID     *uint64    `gorm:"column:last_audit_id"`
	RetryCount      int        `gorm:"column:retry_count"`
	AttemptCount    int        `gorm:"column:attempt_count"`
	RetryAt         *time.Time `gorm:"column:retry_at"`
	LastSyncAt      *time.Time `gorm:"column:last_sync_at"`
	LastCheckedAt   *time.Time `gorm:"column:last_checked_at"`
	RowVersion      int64      `gorm:"column:row_version"`
	CreatedAt       time.Time  `gorm:"column:created_at"`
	UpdatedAt       time.Time  `gorm:"column:updated_at"`
}

type jobRow struct {
	ID             uint64     `gorm:"column:id;primaryKey;autoIncrement"`
	JobID          string     `gorm:"column:job_id"`
	SourceType     string     `gorm:"column:source_type"`
	SourceID       string     `gorm:"column:source_id"`
	MappingID      string     `gorm:"column:mapping_id"`
	SourceVersion  string     `gorm:"column:source_version"`
	TargetEntryID  string     `gorm:"column:target_entry_id"`
	Action         string     `gorm:"column:action"`
	Trigger        string     `gorm:"column:trigger"`
	ConflictPolicy string     `gorm:"column:conflict_policy"`
	State          string     `gorm:"column:state"`
	Attempt        int        `gorm:"column:attempt"`
	RetryCount     int        `gorm:"column:retry_count"`
	SourceHash     string     `gorm:"column:source_hash"`
	TargetHash     string     `gorm:"column:target_hash"`
	Result         string     `gorm:"column:result"`
	Decision       string     `gorm:"column:decision"`
	AuditID        *uint64    `gorm:"column:audit_id"`
	RequestID      string     `gorm:"column:request_id"`
	ErrorCode      string     `gorm:"column:error_code"`
	LastError      string     `gorm:"column:last_error"`
	CostMS         int64      `gorm:"column:cost_ms"`
	RowVersion     int64      `gorm:"column:row_version"`
	CreatedAt      time.Time  `gorm:"column:created_at"`
	UpdatedAt      time.Time  `gorm:"column:updated_at"`
	FinishedAt     *time.Time `gorm:"column:finished_at"`
}

func stateFromRow(r stateRow) *SyncState {
	return &SyncState{
		ID: r.ID, SourceType: SourceType(r.SourceType), SourceID: r.SourceID,
		MappingID: r.MappingID, SourceVersion: r.SourceVersion, SourceHash: r.SourceHash,
		TargetHash: r.TargetHash, TargetSpaceID: r.TargetSpaceID,
		TargetParentID: r.TargetParentID, TargetEntryID: r.TargetEntryID,
		State: State(r.State), Trigger: Trigger(r.Trigger),
		ConflictPolicy: r.ConflictPolicy, Result: Result(r.Result),
		Decision: Decision(r.Decision), OverwriteBefore: r.OverwriteBefore,
		LastError: r.LastError, LastAuditID: r.LastAuditID,
		LastSyncAt: r.LastSyncAt, RowVersion: r.RowVersion,
		RetryCount: r.RetryCount, AttemptCount: r.AttemptCount,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func jobFromRow(r jobRow) *SyncJob {
	return &SyncJob{
		ID: r.ID, JobID: r.JobID, SourceType: SourceType(r.SourceType),
		SourceID: r.SourceID, MappingID: r.MappingID, SourceVersion: r.SourceVersion,
		TargetEntryID: r.TargetEntryID, Action: r.Action, Trigger: Trigger(r.Trigger),
		State: State(r.State), Result: Result(r.Result), Decision: Decision(r.Decision),
		Attempt: r.Attempt, RetryCount: r.RetryCount,
		SourceHash: r.SourceHash, TargetHash: r.TargetHash, LastError: r.LastError,
		ErrorCode: r.ErrorCode, RequestID: r.RequestID, CostMS: r.CostMS,
		RowVersion: r.RowVersion, CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt,
	}
}

func jobToRow(j *SyncJob) jobRow {
	return jobRow{
		ID: j.ID, JobID: j.JobID, SourceType: string(j.SourceType),
		SourceID: j.SourceID, MappingID: j.MappingID, SourceVersion: j.SourceVersion,
		TargetEntryID: j.TargetEntryID, Action: j.Action, Trigger: string(j.Trigger),
		ConflictPolicy: FixedConflictPolicy, State: string(j.State),
		Attempt: j.Attempt, RetryCount: j.RetryCount,
		SourceHash: j.SourceHash, TargetHash: j.TargetHash,
		Result: string(j.Result), Decision: string(j.Decision), AuditID: nil, RequestID: j.RequestID,
		ErrorCode: j.ErrorCode, LastError: j.LastError, CostMS: j.CostMS,
		RowVersion: j.RowVersion, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt(),
		FinishedAt: j.FinishedAt,
	}
}

// hasColumn keeps the thin repository compatible with the pre-M1 DDL: when a
// new column has not landed yet (data migration runs in parallel), callers
// fall back to the seeded fixed mapping instead of failing every query.
func (s *SQLStore) hasColumn(table, column string) bool {
	if s.db == nil {
		return false
	}
	names, err := s.db.Migrator().ColumnTypes(table)
	if err != nil {
		return false
	}
	for _, name := range names {
		if strings.EqualFold(name.Name(), column) {
			return true
		}
	}
	return false
}

func mappingDescription(target *SyncTarget) string {
	if target == nil {
		return ""
	}
	payload := map[string]any{
		"classification_path":   target.ClassificationPath,
		"sync_confirmed_by":     target.SyncConfirmedBy,
		"sync_confirmed_at":     target.SyncConfirmedAt,
		"sync_confirm_basis":    target.SyncConfirmBasis,
		"compliance_conclusion": target.ComplianceConclusion,
		"cl02_signed":           target.CL02Signed,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return target.ClassificationPath
	}
	return string(raw)
}

func applyMappingDescription(target *SyncTarget, raw string) {
	if target == nil || strings.TrimSpace(raw) == "" {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		target.ClassificationPath = raw
		return
	}
	if v, ok := payload["classification_path"].(string); ok {
		target.ClassificationPath = v
	}
	if v, ok := payload["sync_confirmed_by"].(string); ok {
		target.SyncConfirmedBy = v
	}
	if v, ok := payload["sync_confirmed_at"].(string); ok {
		target.SyncConfirmedAt = v
	}
	if v, ok := payload["sync_confirm_basis"].(string); ok {
		target.SyncConfirmBasis = v
	}
	if v, ok := payload["compliance_conclusion"].(string); ok {
		target.ComplianceConclusion = v
	}
	if v, ok := payload["cl02_signed"].(bool); ok {
		target.CL02Signed = v
	}
}

func parseContentSections(raw string) []ContentType {
	text := strings.TrimSpace(raw)
	if text == "" || text == "{}" || text == "[]" {
		return nil
	}
	if strings.HasPrefix(text, "{") {
		raw = strings.Trim(text, "{}")
		parts := strings.Split(raw, ",")
		out := make([]ContentType, 0, len(parts))
		for _, part := range parts {
			kv := strings.SplitN(part, ":", 2)
			if len(kv) != 2 || !strings.EqualFold(strings.TrimSpace(kv[1]), "true") {
				continue
			}
			ct := ContentType(strings.Trim(strings.TrimSpace(kv[0]), "\""))
			if ct != "" {
				out = append(out, ct)
			}
		}
		return out
	}
	var types []ContentType
	for _, item := range strings.Split(strings.Trim(text, "[]\" "), ",") {
		ct := ContentType(strings.TrimSpace(strings.Trim(item, "\"")))
		if ct != "" {
			types = append(types, ct)
		}
	}
	return types
}

func (r mappingRow) toTarget() SyncTarget {
	target := SyncTarget{
		MappingID: r.MappingID, SpaceID: r.SpaceID, ParentEntryID: r.ParentEntryID,
		SourceType: SourceType(r.SourceType), KBName: r.DisplayName,
		TenantID: r.TenantID, KBID: r.KBID, SyncConfirmed: r.SyncConfirmed,
		Enabled: r.Enabled, ContentTypes: parseContentSections(r.ContentTypes),
		RowVersion: r.RowVersion,
	}
	applyMappingDescription(&target, r.ClassPath)
	return target
}

func contentSectionsJSON(types []ContentType) string {
	selected := make(map[ContentType]bool, len(types))
	for _, ct := range types {
		selected[ct] = true
	}
	parts := make([]string, 0, len(AllContentTypes))
	for _, ct := range AllContentTypes {
		parts = append(parts, strconv.Quote(string(ct))+":"+strconv.FormatBool(selected[ct]))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// UpdatedAt is derived from FinishedAt so jobToRow never needs a hidden clock.
func (j *SyncJob) UpdatedAt() time.Time {
	if j.FinishedAt != nil {
		return *j.FinishedAt
	}
	return j.CreatedAt
}

// SQLStore is a GORM thin repository over the three authoritative tables.
type SQLStore struct {
	db *gorm.DB
}

// NewSQLStore creates the GORM-backed store.
func NewSQLStore(db *gorm.DB) *SQLStore { return &SQLStore{db: db} }

var _ Store = (*SQLStore)(nil)

// GetMapping returns the enabled fixed mapping for a source type.
func (s *SQLStore) GetMapping(ctx context.Context, sType SourceType) (*SyncTarget, error) {
	if err := ValidateSourceType(sType); err != nil {
		return nil, err
	}
	var row mappingRow
	err := s.db.WithContext(ctx).Table("sync_target_mapping").
		Where("source_type = ? AND enabled = ? AND deleted_at IS NULL", string(sType), true).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: %s", ErrMappingNotFound, sType)
		}
		return nil, err
	}
	target := &SyncTarget{MappingID: row.MappingID, SpaceID: row.SpaceID,
		ParentEntryID: row.ParentEntryID, SourceType: sType}
	if err := ValidateTarget(*target); err != nil {
		return nil, err
	}
	return target, nil
}

// GetState reads the single current-state row for the mapping key.
func (s *SQLStore) GetState(ctx context.Context, sType SourceType, sourceID string) (*SyncState, error) {
	var row stateRow
	err := s.db.WithContext(ctx).Table("sync_state").
		Where("source_type = ? AND source_id = ? AND deleted_at IS NULL", string(sType), sourceID).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: %s/%s", ErrStateNotFound, sType, sourceID)
		}
		return nil, err
	}
	return stateFromRow(row), nil
}

// UpsertPending inserts the current-state row if absent; an existing row is
// left untouched so a later trigger cannot resurrect a terminal state.
func (s *SQLStore) UpsertPending(ctx context.Context, sType SourceType, sourceID, sourceVersion string,
	target SyncTarget, trigger Trigger, requestID string) (*SyncState, error) {
	now := time.Now().UTC()
	row := stateRow{
		SourceType: string(sType), SourceID: sourceID, SourceVersion: sourceVersion,
		MappingID: target.MappingID, TargetSpaceID: target.SpaceID,
		TargetParentID: target.ParentEntryID, State: string(StatePending),
		Trigger: string(trigger), ConflictPolicy: FixedConflictPolicy,
		Result: string(ResultNone), ChecksumAlgo: ChecksumAlgorithm,
		PayloadVersion: PayloadVersion, RowVersion: 0,
		CreatedAt: now, UpdatedAt: now,
	}
	err := s.db.WithContext(ctx).Table("sync_state").Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "source_type"}, {Name: "source_id"}},
		DoNothing: true,
	}).Create(&row).Error
	if err != nil {
		return nil, err
	}
	return s.GetState(ctx, sType, sourceID)
}

// InsertJob appends one execution-flow row.
func (s *SQLStore) InsertJob(ctx context.Context, job *SyncJob) error {
	if job == nil || job.JobID == "" {
		return fmt.Errorf("%w: nil job or empty job_id", ErrInvalidParam)
	}
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	if job.State == "" {
		job.State = StatePending
	}
	row := jobToRow(job)
	if err := s.db.WithContext(ctx).Table("sync_job").Create(&row).Error; err != nil {
		return err
	}
	// The worker CAS uses the physical id, so propagate the generated key.
	job.ID = row.ID
	return nil
}

// GetPendingJob returns the oldest pending job for worker recovery.
func (s *SQLStore) GetPendingJob(ctx context.Context) (*SyncJob, error) {
	var row jobRow
	err := s.db.WithContext(ctx).Table("sync_job").
		Where("state = ? AND deleted_at IS NULL", string(StatePending)).
		Order("created_at ASC").First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	job := jobFromRow(row)
	return job, nil
}

// CASClaim atomically moves pending -> syncing only when the physical id,
// state and optimistic-lock version still match. True iff RowsAffected == 1.
func (s *SQLStore) CASClaim(ctx context.Context, job *SyncJob) (bool, error) {
	if job == nil || job.ID == 0 {
		return false, fmt.Errorf("%w: job id required for CAS", ErrInvalidParam)
	}
	res := s.db.WithContext(ctx).Table("sync_job").
		Where("id = ? AND state = ? AND row_version = ? AND deleted_at IS NULL",
			job.ID, string(StatePending), job.RowVersion).
		Updates(map[string]any{
			"state":       string(StateSyncing),
			"row_version": gorm.Expr("row_version + 1"),
			"updated_at":  time.Now().UTC(),
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// MarkDone writes the terminal job and state rows under optimistic locking.
func (s *SQLStore) MarkDone(ctx context.Context, job *SyncJob, state *SyncState) error {
	if job == nil || state == nil {
		return fmt.Errorf("%w: nil job/state", ErrInvalidParam)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		job.FinishedAt = &now
		jres := tx.Table("sync_job").
			Where("job_id = ? AND row_version = ? AND deleted_at IS NULL", job.JobID, job.RowVersion).
			Updates(map[string]any{
				"state": string(job.State), "result": string(job.Result),
				"decision":       string(job.Decision),
				"source_version": job.SourceVersion, "source_hash": job.SourceHash,
				"target_hash": job.TargetHash, "target_entry_id": job.TargetEntryID,
				"attempt": job.Attempt, "retry_count": job.RetryCount,
				"last_error": job.LastError, "error_code": job.ErrorCode,
				"finished_at": now, "updated_at": now,
				"row_version": gorm.Expr("row_version + 1"),
			})
		if jres.Error != nil {
			return jres.Error
		}
		if jres.RowsAffected == 0 {
			return ErrConflict
		}
		for attempt := 0; attempt < 2; attempt++ {
			sres := tx.Table("sync_state").
				Where("source_type = ? AND source_id = ? AND row_version = ? AND deleted_at IS NULL",
					string(state.SourceType), state.SourceID, state.RowVersion).
				Updates(map[string]any{
					"state": string(state.State), "result": string(state.Result),
					"decision":       string(state.Decision),
					"source_version": state.SourceVersion, "source_hash": state.SourceHash,
					"target_hash": state.TargetHash, "target_entry_id": state.TargetEntryID,
					"attempt_count": state.AttemptCount, "retry_count": state.RetryCount,
					"last_error": state.LastError, "last_audit_id": state.LastAuditID,
					"last_sync_at": state.LastSyncAt, "updated_at": now,
					"row_version": gorm.Expr("row_version + 1"),
				})
			if sres.Error != nil {
				return sres.Error
			}
			if sres.RowsAffected > 0 {
				state.RowVersion++
				job.RowVersion++
				return nil
			}
			// Another writer won the state CAS: re-read and retry once.
			var fresh stateRow
			if err := tx.Table("sync_state").
				Where("source_type = ? AND source_id = ? AND deleted_at IS NULL",
					string(state.SourceType), state.SourceID).First(&fresh).Error; err != nil {
				return err
			}
			state.RowVersion = fresh.RowVersion
		}
		return ErrConflict
	})
}

// mappingSpecificity ranks a candidate against the requested tenant/KB.
// Exact tenant+KB wins over wildcard/fixed rows; two equally specific rows
// remain a conflict. A negative score means the row is not a candidate.
func mappingSpecificity(tenantID uint64, kbID string, rowTenantID uint64, rowKBID string) int {
	if rowTenantID != 0 && rowTenantID != tenantID {
		return -1
	}
	if rowKBID != "" && rowKBID != kbID {
		return -1
	}
	score := 0
	if rowTenantID == tenantID && tenantID != 0 {
		score += 2
	}
	if rowKBID == kbID && kbID != "" {
		score += 2
	}
	return score
}

// ResolveMapping resolves the KB-dimension mapping. It is fail-closed: a
// unconfirmed, conflicting or missing mapping never falls back to a fixed
// target in real mode. The legacy DDL (without tenant/kb columns) keeps the
// fixed seed behaviour for compatibility.
func (s *SQLStore) ResolveMapping(ctx context.Context, tenantID uint64, kbID string, sType SourceType, _ string) (*SyncTarget, error) {
	if err := ValidateSourceType(sType); err != nil {
		return nil, err
	}
	if !s.hasColumn("sync_target_mapping", "sync_confirmed") {
		return s.GetMapping(ctx, sType)
	}
	var rows []mappingRow
	err := s.db.WithContext(ctx).Table("sync_target_mapping").
		Where("source_type = ? AND enabled = ? AND deleted_at IS NULL", string(sType), true).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	bestScore := -1
	matches := make([]mappingRow, 0, len(rows))
	for _, row := range rows {
		score := mappingSpecificity(tenantID, kbID, row.TenantID, row.KBID)
		if score < 0 {
			continue
		}
		if score > bestScore {
			bestScore = score
			matches = append(matches[:0], row)
			continue
		}
		if score == bestScore {
			matches = append(matches, row)
		}
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: %s kb=%s tenant=%d", ErrMappingNotFound, sType, kbID, tenantID)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("%w: %s kb=%s has %d candidates", ErrMappingConflict, sType, kbID, len(matches))
	}
	target := matches[0].toTarget()
	if !target.SyncConfirmed {
		return nil, fmt.Errorf("%w: %s kb=%s mapping=%s", ErrMappingUnconfirmed, sType, kbID, target.MappingID)
	}
	if err := validateConfiguredTarget(target); err != nil {
		return nil, err
	}
	return &target, nil
}

// ListMappings projects all enabled mappings for the mapping API.
func (s *SQLStore) ListMappings(ctx context.Context) ([]SyncTarget, error) {
	var rows []mappingRow
	query := s.db.WithContext(ctx).Table("sync_target_mapping").
		Where("enabled = ? AND deleted_at IS NULL", true)
	if !s.hasColumn("sync_target_mapping", "sync_confirmed") {
		query = query.Select("mapping_id, source_type, space_id, parent_entry_id, enabled, row_version, created_at, updated_at")
	}
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]SyncTarget, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.toTarget())
	}
	return out, nil
}

// UpsertMapping writes one KB-dimension mapping. It keeps the fixed target
// whitelist and uses row_version for optimistic locking.
func (s *SQLStore) UpsertMapping(ctx context.Context, target *SyncTarget, expectedRowVersion int64) error {
	if target == nil {
		return fmt.Errorf("%w: nil mapping", ErrInvalidParam)
	}
	if err := validateConfiguredTarget(*target); err != nil {
		return err
	}
	var existing mappingRow
	err := s.db.WithContext(ctx).Table("sync_target_mapping").
		Where("mapping_id = ? AND deleted_at IS NULL", target.MappingID).Take(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	now := time.Now().UTC()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row := mappingRow{
			MappingID: target.MappingID, SourceType: string(target.SourceType),
			SpaceID: target.SpaceID, ParentEntryID: target.ParentEntryID,
			TenantID: target.TenantID, KBID: target.KBID, DisplayName: target.KBName,
			SyncConfirmed: target.SyncConfirmed, ContentTypes: contentSectionsJSON(target.ContentTypes),
			ClassPath: mappingDescription(target), Enabled: true,
			RowVersion: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.db.WithContext(ctx).Table("sync_target_mapping").Create(&row).Error; err != nil {
			return err
		}
		target.RowVersion = row.RowVersion
		return nil
	}
	if expectedRowVersion > 0 && existing.RowVersion != expectedRowVersion {
		return ErrConflict
	}
	next := existing.RowVersion + 1
	err = s.db.WithContext(ctx).Table("sync_target_mapping").
		Where("id = ? AND row_version = ?", existing.ID, existing.RowVersion).
		Updates(map[string]any{
			"source_type": string(target.SourceType), "tenant_id": target.TenantID,
			"knowledge_base_id": target.KBID, "display_name": target.KBName, "space_id": target.SpaceID,
			"parent_entry_id": target.ParentEntryID, "sync_confirmed": target.SyncConfirmed,
			"content_sections": contentSectionsJSON(target.ContentTypes),
			"description":      mappingDescription(target), "enabled": true,
			"row_version": next, "updated_at": now,
		}).Error
	if err != nil {
		return err
	}
	target.RowVersion = next
	return nil
}

// ListJobsByState returns jobs in any of the given states, newest first.
func (s *SQLStore) ListJobsByState(ctx context.Context, states []State, limit int) ([]SyncJob, error) {
	if len(states) == 0 || limit <= 0 {
		return nil, nil
	}
	raw := make([]string, 0, len(states))
	for _, state := range states {
		raw = append(raw, string(state))
	}
	var rows []jobRow
	err := s.db.WithContext(ctx).Table("sync_job").
		Where("state IN ? AND deleted_at IS NULL", raw).
		Order("created_at DESC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]SyncJob, 0, len(rows))
	for _, row := range rows {
		out = append(out, *jobFromRow(row))
	}
	return out, nil
}

// ListStates returns current state rows for the checksum reaper.
func (s *SQLStore) ListStates(ctx context.Context, limit int) ([]SyncState, error) {
	var rows []stateRow
	err := s.db.WithContext(ctx).Table("sync_state").
		Where("deleted_at IS NULL AND state IN ?",
			[]string{string(StateSynced), string(StateFailed), string(StateSkipped)}).
		Order("last_checked_at ASC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]SyncState, 0, len(rows))
	for _, row := range rows {
		out = append(out, *stateFromRow(row))
	}
	return out, nil
}

// UpdateJobRetry moves a job back to a retryable state without touching the
// state row (which owns the authoritative terminal decision).
func (s *SQLStore) UpdateJobRetry(ctx context.Context, jobID string, next State, errorCode string) error {
	res := s.db.WithContext(ctx).Table("sync_job").
		Where("job_id = ? AND deleted_at IS NULL", jobID).
		Updates(map[string]any{"state": string(next), "error_code": errorCode, "updated_at": time.Now().UTC()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: job %s", ErrJobNotFound, jobID)
	}
	return nil
}

// MarkChecked stamps a reaper pass on the state row.
func (s *SQLStore) MarkChecked(ctx context.Context, sType SourceType, sourceID string) error {
	return s.db.WithContext(ctx).Table("sync_state").
		Where("source_type = ? AND source_id = ? AND deleted_at IS NULL", string(sType), sourceID).
		Update("last_checked_at", time.Now().UTC()).Error
}

// BeginOverwrite is WAL T1: lock the state row with an optimistic CAS and
// persist the before-hash. The pending audit row is written by WALCoordinator.
func (s *SQLStore) BeginOverwrite(ctx context.Context, st *SyncState, beforeHash, afterHash string) error {
	if st == nil {
		return fmt.Errorf("%w: nil state", ErrInvalidParam)
	}
	res := s.db.WithContext(ctx).Table("sync_state").
		Where("source_type = ? AND source_id = ? AND row_version = ? AND deleted_at IS NULL",
			string(st.SourceType), st.SourceID, st.RowVersion).
		Updates(map[string]any{
			"overwrite_before_hash": beforeHash,
			"overwrite_after_hash":  "",
			"source_hash":           afterHash,
			"row_version":           gorm.Expr("row_version + 1"),
			"updated_at":            time.Now().UTC(),
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrConflict
	}
	st.RowVersion++
	st.OverwriteBefore = beforeHash
	st.SourceHash = afterHash
	return nil
}

// BeginOverwriteTx is the transactional T1 seam used by WALCoordinator. The
// pending audit row and the sync_state row lock commit together; a failure of
// either leaves no half-written WAL entry.
func (s *SQLStore) BeginOverwriteTx(ctx context.Context, st *SyncState, beforeHash, afterHash string,
	writeAudit func(tx *gorm.DB) error) error {
	if st == nil {
		return fmt.Errorf("%w: nil state", ErrInvalidParam)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Table("sync_state").
			Where("source_type = ? AND source_id = ? AND row_version = ? AND deleted_at IS NULL",
				string(st.SourceType), st.SourceID, st.RowVersion).
			Updates(map[string]any{
				"overwrite_before_hash": beforeHash,
				"overwrite_after_hash":  "",
				"source_hash":           afterHash,
				"row_version":           gorm.Expr("row_version + 1"),
				"updated_at":            time.Now().UTC(),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrConflict
		}
		if writeAudit != nil {
			if err := writeAudit(tx); err != nil {
				return err
			}
		}
		st.RowVersion++
		st.OverwriteBefore = beforeHash
		st.SourceHash = afterHash
		return nil
	})
}

var _ WALTxStore = (*SQLStore)(nil)

// PendingOverwrites finds rows that committed T1 but never committed T3.
func (s *SQLStore) PendingOverwrites(ctx context.Context, limit int) ([]SyncState, error) {
	var rows []stateRow
	err := s.db.WithContext(ctx).Table("sync_state").
		Where("overwrite_before_hash <> '' AND deleted_at IS NULL").
		Order("updated_at ASC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]SyncState, 0, len(rows))
	for _, row := range rows {
		out = append(out, *stateFromRow(row))
	}
	return out, nil
}

// CommitOverwrite is WAL T3: clear the pending marker and stamp the audit id.
func (s *SQLStore) CommitOverwrite(ctx context.Context, sType SourceType, sourceID, afterHash string, auditID *uint64) error {
	res := s.db.WithContext(ctx).Table("sync_state").
		Where("source_type = ? AND source_id = ? AND deleted_at IS NULL", string(sType), sourceID).
		Updates(map[string]any{
			"overwrite_before_hash": "",
			"overwrite_after_hash":  afterHash,
			"last_audit_id":         auditID,
			"updated_at":            time.Now().UTC(),
		})
	return res.Error
}

// --------------------------- in-memory implementation ------------------------

type memoryKey struct {
	sType    SourceType
	sourceID string
}

// MemoryStore implements Store without a database. It is the default choice
// for unit tests and for a runner started without persistence.
type MemoryStore struct {
	mu          sync.Mutex
	states      map[memoryKey]*SyncState
	jobs        map[string]*SyncJob
	jobOrder    []string
	nextJobID   uint64
	mappings    []SyncTarget
	attachments map[attachmentKey]*AttachmentRecord
}

// NewMemoryStore creates an empty in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{states: make(map[memoryKey]*SyncState), jobs: make(map[string]*SyncJob)}
}

var _ Store = (*MemoryStore)(nil)

func copyState(s *SyncState) *SyncState {
	if s == nil {
		return nil
	}
	c := *s
	return &c
}

func copyJob(j *SyncJob) *SyncJob {
	if j == nil {
		return nil
	}
	c := *j
	return &c
}

func (s *MemoryStore) GetMapping(_ context.Context, sType SourceType) (*SyncTarget, error) {
	target, err := FixedTarget(sType)
	if err != nil {
		return nil, err
	}
	return &target, nil
}

func (s *MemoryStore) GetState(_ context.Context, sType SourceType, sourceID string) (*SyncState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[memoryKey{sType, sourceID}]
	if !ok {
		return nil, fmt.Errorf("%w: %s/%s", ErrStateNotFound, sType, sourceID)
	}
	return copyState(st), nil
}

func (s *MemoryStore) UpsertPending(_ context.Context, sType SourceType, sourceID, sourceVersion string,
	target SyncTarget, trigger Trigger, _ string) (*SyncState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := memoryKey{sType, sourceID}
	if st, ok := s.states[key]; ok {
		return copyState(st), nil
	}
	now := time.Now().UTC()
	st := &SyncState{
		SourceType: sType, SourceID: sourceID, SourceVersion: sourceVersion,
		MappingID: target.MappingID, TargetSpaceID: target.SpaceID,
		TargetParentID: target.ParentEntryID, State: StatePending,
		Trigger: trigger, ConflictPolicy: FixedConflictPolicy,
		Result: ResultNone, RowVersion: 0, CreatedAt: now, UpdatedAt: now,
	}
	s.states[key] = st
	return copyState(st), nil
}

func (s *MemoryStore) InsertJob(_ context.Context, job *SyncJob) error {
	if job == nil || job.JobID == "" {
		return fmt.Errorf("%w: nil job or empty job_id", ErrInvalidParam)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	if job.State == "" {
		job.State = StatePending
	}
	j := copyJob(job)
	s.nextJobID++
	j.ID = s.nextJobID
	s.jobs[j.JobID] = j
	s.jobOrder = append(s.jobOrder, j.JobID)
	job.ID = j.ID
	return nil
}

func (s *MemoryStore) GetPendingJob(_ context.Context) (*SyncJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.jobOrder {
		j := s.jobs[id]
		if j != nil && j.State == StatePending {
			return copyJob(j), nil
		}
	}
	return nil, nil
}

func (s *MemoryStore) CASClaim(_ context.Context, job *SyncJob) (bool, error) {
	if job == nil || job.ID == 0 {
		return false, fmt.Errorf("%w: job id required for CAS", ErrInvalidParam)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[job.JobID]
	if !ok || j.ID != job.ID || j.State != StatePending || j.RowVersion != job.RowVersion {
		return false, nil
	}
	j.State = StateSyncing
	j.RowVersion++
	return true, nil
}

func (s *MemoryStore) MarkDone(_ context.Context, job *SyncJob, state *SyncState) error {
	if job == nil || state == nil {
		return fmt.Errorf("%w: nil job/state", ErrInvalidParam)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	storedJob, ok := s.jobs[job.JobID]
	if !ok || storedJob.RowVersion != job.RowVersion {
		return ErrConflict
	}
	storedState, ok := s.states[memoryKey{state.SourceType, state.SourceID}]
	if !ok || storedState.RowVersion != state.RowVersion {
		return ErrConflict
	}
	now := time.Now().UTC()
	job.FinishedAt = &now
	*storedJob = *copyJob(job)
	storedJob.RowVersion++
	*storedState = *copyState(state)
	storedState.RowVersion++
	job.RowVersion++
	state.RowVersion++
	return nil
}

// SetMappings replaces the in-memory mapping table. It is a test/injection
// seam; production uses the SQL store.
func (s *MemoryStore) SetMappings(mappings []SyncTarget) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mappings = append([]SyncTarget(nil), mappings...)
}

// ResolveMapping implements ExtendedStore with the same fail-closed rules as
// SQLStore.ResolveMapping.
func (s *MemoryStore) ResolveMapping(_ context.Context, tenantID uint64, kbID string, sType SourceType, _ string) (*SyncTarget, error) {
	if err := ValidateSourceType(sType); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bestScore := -1
	matches := make([]SyncTarget, 0, 2)
	for _, m := range s.mappings {
		if m.SourceType != "" && m.SourceType != sType {
			continue
		}
		score := mappingSpecificity(tenantID, kbID, m.TenantID, m.KBID)
		if score < 0 {
			continue
		}
		if score > bestScore {
			bestScore = score
			matches = append(matches[:0], m)
			continue
		}
		if score == bestScore {
			matches = append(matches, m)
		}
	}
	if len(matches) == 0 {
		// No new-style mapping installed: keep the legacy fixed seed.
		return s.GetMapping(context.Background(), sType)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("%w: %s kb=%s has %d candidates", ErrMappingConflict, sType, kbID, len(matches))
	}
	target := matches[0]
	if !target.SyncConfirmed {
		return nil, fmt.Errorf("%w: %s kb=%s mapping=%s", ErrMappingUnconfirmed, sType, kbID, target.MappingID)
	}
	if err := validateConfiguredTarget(target); err != nil {
		return nil, err
	}
	return &target, nil
}

// ListMappings implements ExtendedStore.
func (s *MemoryStore) ListMappings(_ context.Context) ([]SyncTarget, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.mappings) == 0 {
		out := make([]SyncTarget, 0, 2)
		for _, sType := range []SourceType{SourceKBDocument, SourceArtifact} {
			target, err := FixedTarget(sType)
			if err == nil {
				out = append(out, target)
			}
		}
		return out, nil
	}
	return append([]SyncTarget(nil), s.mappings...), nil
}

// UpsertMapping implements the narrow mappingWriter seam for tests.
func (s *MemoryStore) UpsertMapping(_ context.Context, target *SyncTarget, expectedRowVersion int64) error {
	if target == nil {
		return fmt.Errorf("%w: nil mapping", ErrInvalidParam)
	}
	if err := validateConfiguredTarget(*target); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.mappings {
		if s.mappings[i].MappingID != target.MappingID {
			continue
		}
		if expectedRowVersion > 0 && s.mappings[i].RowVersion != expectedRowVersion {
			return ErrConflict
		}
		next := s.mappings[i].RowVersion + 1
		cp := *target
		cp.RowVersion = next
		s.mappings[i] = cp
		target.RowVersion = next
		return nil
	}
	if expectedRowVersion > 0 {
		return ErrConflict
	}
	cp := *target
	cp.RowVersion = 1
	s.mappings = append(s.mappings, cp)
	target.RowVersion = 1
	return nil
}

// ListJobsByState implements ExtendedStore.
func (s *MemoryStore) ListJobsByState(_ context.Context, states []State, limit int) ([]SyncJob, error) {
	wanted := make(map[State]bool, len(states))
	for _, st := range states {
		wanted[st] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SyncJob, 0)
	for i := len(s.jobOrder) - 1; i >= 0; i-- {
		j := s.jobs[s.jobOrder[i]]
		if j != nil && wanted[j.State] {
			out = append(out, *copyJob(j))
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// ListStates implements ExtendedStore.
func (s *MemoryStore) ListStates(_ context.Context, limit int) ([]SyncState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SyncState, 0, len(s.states))
	for _, st := range s.states {
		if st.State == StateSynced || st.State == StateFailed || st.State == StateSkipped {
			out = append(out, *copyState(st))
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// UpdateJobRetry implements ExtendedStore.
func (s *MemoryStore) UpdateJobRetry(_ context.Context, jobID string, next State, errorCode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[jobID]
	if j == nil {
		return fmt.Errorf("%w: %s", ErrJobNotFound, jobID)
	}
	j.State = next
	j.ErrorCode = errorCode
	return nil
}

// MarkChecked implements ExtendedStore.
func (s *MemoryStore) MarkChecked(_ context.Context, sType SourceType, sourceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.states[memoryKey{sType, sourceID}]; st != nil {
		now := time.Now().UTC()
		st.LastCheckedAt = &now
	}
	return nil
}

// BeginOverwrite implements ExtendedStore.
func (s *MemoryStore) BeginOverwrite(_ context.Context, st *SyncState, beforeHash, afterHash string) error {
	if st == nil {
		return fmt.Errorf("%w: nil state", ErrInvalidParam)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.states[memoryKey{st.SourceType, st.SourceID}]
	if cur == nil || cur.RowVersion != st.RowVersion {
		return ErrConflict
	}
	cur.OverwriteBefore = beforeHash
	cur.OverwriteAfter = ""
	cur.SourceHash = afterHash
	cur.RowVersion++
	st.RowVersion++
	st.OverwriteBefore = beforeHash
	st.SourceHash = afterHash
	return nil
}

// PendingOverwrites implements ExtendedStore.
func (s *MemoryStore) PendingOverwrites(_ context.Context, limit int) ([]SyncState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SyncState, 0)
	for _, st := range s.states {
		if st.OverwriteBefore != "" {
			out = append(out, *copyState(st))
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// CommitOverwrite implements ExtendedStore.
func (s *MemoryStore) CommitOverwrite(_ context.Context, sType SourceType, sourceID, afterHash string, auditID *uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[memoryKey{sType, sourceID}]
	if st == nil {
		return fmt.Errorf("%w: %s/%s", ErrStateNotFound, sType, sourceID)
	}
	st.OverwriteBefore = ""
	st.OverwriteAfter = afterHash
	st.LastAuditID = auditID
	return nil
}

// SnapshotStates returns all current states sorted by source type and id.
func (s *MemoryStore) SnapshotStates() []SyncState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SyncState, 0, len(s.states))
	for _, st := range s.states {
		out = append(out, *copyState(st))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SourceType == out[j].SourceType {
			return out[i].SourceID < out[j].SourceID
		}
		return out[i].SourceType < out[j].SourceType
	})
	return out
}

// SnapshotJobs returns all jobs sorted by job id.
func (s *MemoryStore) SnapshotJobs() []SyncJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SyncJob, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, *copyJob(j))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].JobID < out[j].JobID })
	return out
}
