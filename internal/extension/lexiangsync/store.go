package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"sort"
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

// ----------------------------- SQL implementation ----------------------------

type mappingRow struct {
	ID            uint64    `gorm:"column:id;primaryKey;autoIncrement"`
	MappingID     string    `gorm:"column:mapping_id"`
	SourceType    string    `gorm:"column:source_type"`
	SpaceID       string    `gorm:"column:space_id"`
	ParentEntryID string    `gorm:"column:parent_entry_id"`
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
		Decision:  Decision(r.Decision),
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
	target := &SyncTarget{MappingID: row.MappingID, SpaceID: row.SpaceID, ParentEntryID: row.ParentEntryID}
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

// --------------------------- in-memory implementation ------------------------

type memoryKey struct {
	sType    SourceType
	sourceID string
}

// MemoryStore implements Store without a database. It is the default choice
// for unit tests and for a runner started without persistence.
type MemoryStore struct {
	mu        sync.Mutex
	states    map[memoryKey]*SyncState
	jobs      map[string]*SyncJob
	jobOrder  []string
	nextJobID uint64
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
