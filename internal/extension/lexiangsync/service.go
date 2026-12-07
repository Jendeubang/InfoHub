package lexiangsync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

const (
	// defaultWorkerTick is the short-poll interval for pending jobs. Enqueue
	// only writes durable rows; the single ticker-driven worker claims them.
	defaultWorkerTick    = 500 * time.Millisecond
	maxStoredErrorLength = 256
)

// ServiceImpl is the manual-trigger + in-process worker implementation.
// Exactly one worker goroutine is started per service instance; Enqueue never
// spawns a goroutine or starts processing inline.
type ServiceImpl struct {
	store      Store
	source     SourceReader
	normalizer Normalizer
	gate       ComplianceGate
	writer     LexiangWriter
	audit      AuditSink

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	tick   time.Duration
}

// NewService wires the ports and starts the single worker.
func NewService(store Store, source SourceReader, normalizer Normalizer,
	gate ComplianceGate, writer LexiangWriter, audit AuditSink) *ServiceImpl {
	ctx, cancel := context.WithCancel(context.Background())
	s := &ServiceImpl{
		store: store, source: source, normalizer: normalizer,
		gate: gate, writer: writer, audit: audit,
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		tick: defaultWorkerTick,
	}
	go s.run()
	return s
}

var _ Service = (*ServiceImpl)(nil)

// Stop cancels the worker context and waits for the goroutine to exit.
func (s *ServiceImpl) Stop() {
	s.cancel()
	<-s.done
}

func (s *ServiceImpl) run() {
	defer close(s.done)
	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			job, err := s.store.GetPendingJob(s.ctx)
			if err != nil {
				if s.ctx.Err() == nil {
					logger.Warnf(s.ctx, "[lexiangsync] pending poll failed: %v", err)
				}
				continue
			}
			if job == nil {
				continue
			}
			// ProcessOne's CASClaim is the gate: only RowsAffected == 1
			// proceeds past this point, so duplicate polls are harmless.
			if err := s.ProcessOne(s.ctx, job); err != nil && s.ctx.Err() == nil {
				logger.Warnf(s.ctx, "[lexiangsync] worker error: %v", err)
			}
		case <-s.ctx.Done():
			return
		}
	}
}

func newJobID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("job-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("job-%d-%s", time.Now().UnixNano(), hex.EncodeToString(buf))
}

func requestID(ctx context.Context) string {
	if id, ok := types.RequestIDFromContext(ctx); ok {
		return id
	}
	return ""
}

// Enqueue validates the request, writes pending state + job flow, and returns
// immediately. Processing happens in the single background worker.
func (s *ServiceImpl) Enqueue(ctx context.Context, req TriggerRequest) (*TriggerResult, error) {
	if err := ValidateSourceType(req.SourceType); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.SourceID) == "" {
		return nil, fmt.Errorf("%w: source_id is required", ErrInvalidParam)
	}
	if _, err := ParseVersion(req.SourceVersion); err != nil {
		return nil, err
	}
	target, err := s.store.GetMapping(ctx, req.SourceType)
	if err != nil {
		return nil, err
	}
	if err := ValidateTarget(*target); err != nil {
		return nil, err
	}
	// Refuse a second trigger while a job is actively syncing (40901). A
	// terminal same-version trigger is still accepted and absorbed as skipped.
	if existing, err := s.store.GetState(ctx, req.SourceType, req.SourceID); err == nil &&
		existing.State == StateSyncing {
		return nil, fmt.Errorf("%w: %s/%s", ErrInFlight, req.SourceType, req.SourceID)
	}
	rid := requestID(ctx)
	job := &SyncJob{
		JobID: newJobID(), SourceType: req.SourceType, SourceID: req.SourceID,
		SourceVersion: strings.TrimSpace(req.SourceVersion), MappingID: target.MappingID,
		Action: "create", Trigger: TriggerReplay, State: StatePending,
		Attempt: 1, RequestID: rid, CreatedAt: time.Now().UTC(),
	}
	if _, err := s.store.UpsertPending(ctx, req.SourceType, req.SourceID, job.SourceVersion,
		*target, TriggerReplay, rid); err != nil {
		return nil, err
	}
	if err := s.store.InsertJob(ctx, job); err != nil {
		return nil, err
	}
	// The ticker-driven worker picks this row up; no in-request work.
	return &TriggerResult{
		Accepted: true, JobID: job.JobID, State: StatePending, RequestID: rid,
	}, nil
}

// Status returns the current terminal/intermediate projection.
func (s *ServiceImpl) Status(ctx context.Context, q StatusQuery) (*StatusResult, error) {
	if err := ValidateSourceType(q.SourceType); err != nil {
		return nil, err
	}
	if strings.TrimSpace(q.SourceID) == "" {
		return nil, fmt.Errorf("%w: source_id is required", ErrInvalidParam)
	}
	st, err := s.store.GetState(ctx, q.SourceType, q.SourceID)
	if err != nil {
		return nil, err
	}
	return &StatusResult{
		SourceType: st.SourceType, SourceID: st.SourceID, State: st.State,
		SourceVersion: st.SourceVersion, SourceHash: st.SourceHash,
		TargetHash: st.TargetHash, TargetEntryID: st.TargetEntryID,
		Result: st.Result, Decision: st.Decision,
		LastAuditID: st.LastAuditID, LastSyncAt: st.LastSyncAt,
		LastError: st.LastError, Trigger: st.Trigger, RequestID: requestID(ctx),
	}, nil
}

// Second line of defence for persisted errors. Even if a future adapter
// wraps a raw transport error, no absolute URL or company_from query may
// reach sync_job/sync_state.last_error (or the Status API that reads it).
var (
	storedURLPattern         = regexp.MustCompile(`https?://\S+`)
	storedCompanyFromPattern = regexp.MustCompile(`(?i)company_from=\S+`)
)

func sanitizeError(err error) string {
	if err == nil {
		return ""
	}
	text := strings.ReplaceAll(err.Error(), "\n", " ")
	text = strings.ReplaceAll(text, "\r", " ")
	text = storedURLPattern.ReplaceAllString(text, "[url-redacted]")
	text = storedCompanyFromPattern.ReplaceAllString(text, "[redacted]")
	if len(text) > maxStoredErrorLength {
		text = text[:maxStoredErrorLength]
	}
	return text
}

// finish writes a terminal state to both job and state rows. It never writes
// body text or credentials into last_error.
func (s *ServiceImpl) finish(ctx context.Context, job *SyncJob, st *SyncState,
	next State, cause error, errorCode string, started time.Time, note ...string) error {
	message := sanitizeError(cause)
	if message == "" && len(note) > 0 {
		message = sanitizeError(errors.New(note[0]))
	}
	job.State = next
	job.Result = ResultForState(next)
	job.LastError = message
	job.ErrorCode = errorCode
	job.CostMS = time.Since(started).Milliseconds()
	st.State = next
	st.Result = ResultForState(next)
	st.LastError = job.LastError
	if !CanTransition(StateSyncing, next) && next != StateSyncing {
		logger.Warnf(ctx, "[lexiangsync] non-standard transition syncing->%s", next)
	}
	return s.store.MarkDone(ctx, job, st)
}

func (s *ServiceImpl) record(ctx context.Context, rec *AuditRecord) {
	if err := s.audit.Record(ctx, rec); err != nil {
		// Audit failure must not turn into a silent success: log it loudly,
		// but never leak content. The WAL seam will own the durable retry.
		logger.Errorf(ctx, "[lexiangsync] audit write failed: %v", err)
	}
}

func newAuditRecord(action string, job *SyncJob, decision Decision, result Result,
	state State, reason string) *AuditRecord {
	rec := &AuditRecord{
		SourceType: job.SourceType, SourceID: job.SourceID,
		TargetType: AuditTargetType, TargetID: job.TargetEntryID,
		Action: action, Decision: decision, Result: result,
		State: state, Trigger: job.Trigger, RequestID: job.RequestID,
		Reason: reason, CreatedAt: time.Now().UTC(),
		Details: map[string]any{
			"job_id":          job.JobID,
			"source_version":  job.SourceVersion,
			"mapping_id":      job.MappingID,
			"target_entry_id": job.TargetEntryID,
			"source_hash":     job.SourceHash,
			"target_hash":     job.TargetHash,
			"cost_ms":         job.CostMS,
		},
	}
	if decision == DecisionDeny {
		// The three-piece evidence (state + deny audit + alert id) must be
		// written together; a real alert channel is a later workstream.
		rec.AlertID = "alert-" + job.JobID
	}
	return rec
}

// ProcessOne runs one claimed job through read -> normalize -> gate one ->
// idempotency -> readback gate -> create. It is synchronous so tests can
// assert on the resulting state without waiting for the worker.
func (s *ServiceImpl) ProcessOne(ctx context.Context, job *SyncJob) error {
	if job == nil {
		return fmt.Errorf("%w: nil job", ErrInvalidParam)
	}
	started := time.Now()
	claimed, err := s.store.CASClaim(ctx, job)
	if err != nil {
		return err
	}
	if !claimed {
		return nil // another worker already owns this job
	}
	job.RowVersion++
	job.State = StateSyncing

	st, err := s.store.GetState(ctx, job.SourceType, job.SourceID)
	if err != nil {
		return s.finish(ctx, job, &SyncState{SourceType: job.SourceType, SourceID: job.SourceID,
			RowVersion: 0, State: StatePending}, StateFailed, err, "STATE_READ", started)
	}
	// sync_state.attempt_count is cumulative; sync_job.attempt is this job's
	// sequence, and retry_count is cumulative retries (never reset here).
	st.AttemptCount++

	version := int64(0)
	if strings.TrimSpace(job.SourceVersion) == "" {
		version, err = s.source.LatestVersion(ctx, job.SourceType, job.SourceID)
	} else {
		version, err = ParseVersion(job.SourceVersion)
	}
	if err != nil {
		return s.finish(ctx, job, st, StateFailed, err, "VERSION", started)
	}
	versionStr := FormatVersion(version)

	rec, err := s.source.Read(ctx, job.SourceType, job.SourceID, version)
	if err != nil {
		code := "SOURCE_READ"
		if errors.Is(err, ErrSourceNotFound) {
			code = "SOURCE_NOT_FOUND"
		}
		return s.finish(ctx, job, st, StateFailed, err, code, started)
	}

	target, err := FixedTarget(job.SourceType)
	if err != nil {
		return s.finish(ctx, job, st, StateFailed, err, "MAPPING", started)
	}
	payload, sourceHash, err := s.normalizer.Normalize(ctx, rec, target)
	if err != nil {
		return s.finish(ctx, job, st, StateFailed, err, "NORMALIZE", started)
	}
	job.SourceVersion = versionStr
	job.SourceHash = sourceHash

	// Gate one: fail-closed. A deny here performs zero writer calls.
	decision, reason, err := s.gate.Check(ctx, payload)
	if err != nil || decision != DecisionAllow {
		if reason == "" {
			reason = "compliance gate unavailable (fail-closed)"
		}
		job.Decision, st.Decision = DecisionDeny, DecisionDeny
		s.record(ctx, newAuditRecord(AuditActionSyncDenied, job, DecisionDeny, ResultBlocked,
			StateBlocked, reason))
		return s.finish(ctx, job, st, StateBlocked, nil, "COMPLIANCE", started)
	}
	// An allow decision is written to the physical decision columns as well
	// as to audit_logs.details (current decision on state, per-job on job).
	job.Decision, st.Decision = DecisionAllow, DecisionAllow

	// Resume path: a previous CreateEntry reported PartialWriteError. The
	// remote entry is real but its semantic hash was never committed, so a
	// replay must finish that page with UpdatePage rather than create a
	// duplicate. The readback gate runs before the overwrite, same as any
	// other overwrite in this service.
	if st.TargetEntryID != "" && st.SourceHash == "" {
		job.TargetEntryID = st.TargetEntryID
		readback, _, readErr := s.writer.ReadPageMarkdown(ctx, st.TargetEntryID)
		if readErr != nil {
			return s.finish(ctx, job, st, StateFailed, readErr, "READBACK", started)
		}
		rbDecision, rbReason, rbErr := s.gate.CheckReadback(ctx, readback, nil)
		if rbErr != nil || rbDecision != DecisionAllow {
			if rbReason == "" {
				rbReason = "readback compliance failed (fail-closed)"
			}
			job.Decision, st.Decision = DecisionDeny, DecisionDeny
			s.record(ctx, newAuditRecord(AuditActionSyncDenied, job, DecisionDeny,
				ResultBlocked, StateBlocked, rbReason))
			return s.finish(ctx, job, st, StateBlocked, nil, "COMPLIANCE_READBACK", started)
		}
		write, err := s.writer.UpdatePage(ctx, &UpdatePageReq{
			EntryID: st.TargetEntryID, Markdown: payload.Markdown,
			BeforeHash: st.TargetHash, AfterHash: sourceHash,
		})
		if err != nil {
			return s.finish(ctx, job, st, StateFailed, err, "WRITE_RESUME", started)
		}
		now := time.Now().UTC()
		job.TargetEntryID = write.EntryID
		job.TargetHash = write.TargetHash
		job.Action = "resume"
		st.SourceVersion = versionStr
		st.SourceHash = sourceHash
		st.TargetHash = write.TargetHash
		st.TargetEntryID = write.EntryID
		st.TargetSpaceID = target.SpaceID
		st.TargetParentID = target.ParentEntryID
		st.MappingID = target.MappingID
		st.LastSyncAt = &now
		if err := s.finish(ctx, job, st, StateSynced, nil, "", started); err != nil {
			return err
		}
		s.record(ctx, newAuditRecord(AuditActionEntryCreated, job, DecisionAllow,
			ResultSuccess, StateSynced, "resumed partial write"))
		return nil
	}

	// Idempotency decision (mapping key + version + semantic hash).
	if st.TargetEntryID != "" && st.SourceHash != "" {
		job.TargetEntryID = st.TargetEntryID
		skipReason := ""
		switch {
		case st.SourceVersion == versionStr && st.SourceHash == sourceHash:
			skipReason = "duplicate version and hash"
		case CompareVersion(versionStr, st.SourceVersion) < 0:
			skipReason = "source_version lower than persisted version"
		case st.SourceHash == sourceHash:
			skipReason = "new version with unchanged semantic hash"
		default:
			// The content actually changed. Gate two runs before any
			// overwrite consideration (controlled interception has priority).
			readback, _, readErr := s.writer.ReadPageMarkdown(ctx, st.TargetEntryID)
			if readErr != nil {
				return s.finish(ctx, job, st, StateFailed, readErr, "READBACK", started)
			}
			rbDecision, rbReason, rbErr := s.gate.CheckReadback(ctx, readback, nil)
			if rbErr != nil || rbDecision != DecisionAllow {
				if rbReason == "" {
					rbReason = "readback compliance failed (fail-closed)"
				}
				job.Decision, st.Decision = DecisionDeny, DecisionDeny
				s.record(ctx, newAuditRecord(AuditActionSyncDenied, job, DecisionDeny,
					ResultBlocked, StateBlocked, rbReason))
				return s.finish(ctx, job, st, StateBlocked, nil, "COMPLIANCE_READBACK", started)
			}
			// WAL seam: the full overwrite path (T1 audit lock -> UpdatePage
			// -> T3 backfill) is intentionally out of this minimal slice.
			// Keep the old hashes so a later reaper can still detect drift.
			skipReason = "WAL_OVERWRITE_OUT_OF_SCOPE"
		}
		s.record(ctx, newAuditRecord(AuditActionEntrySkipped, job, DecisionAllow,
			ResultNone, StateSkipped, skipReason))
		return s.finish(ctx, job, st, StateSkipped, nil, "", started, skipReason)
	}

	// Create path: the fake writer is deterministic and side-effect free.
	write, err := s.writer.CreateEntry(ctx, &CreateEntryReq{
		Target: target, Title: payload.Title, Markdown: payload.Markdown,
		Source: *rec, Hash: sourceHash,
	})
	if err != nil {
		// Preserve the real remote entry id from a partial create. The
		// semantic hash stays empty on purpose: it is the durable marker
		// that tells the next replay to resume with UpdatePage.
		if partial, ok := AsPartialWriteError(err); ok {
			job.TargetEntryID = partial.EntryID
			job.Action = "create"
			st.TargetEntryID = partial.EntryID
			st.SourceVersion = versionStr
			st.TargetSpaceID = target.SpaceID
			st.TargetParentID = target.ParentEntryID
			st.MappingID = target.MappingID
			return s.finish(ctx, job, st, StateFailed, err, "WRITE_PARTIAL", started)
		}
		return s.finish(ctx, job, st, StateFailed, err, "WRITE", started)
	}
	now := time.Now().UTC()
	job.TargetEntryID = write.EntryID
	job.TargetHash = write.TargetHash
	job.Action = "create"
	st.SourceVersion = versionStr
	st.SourceHash = sourceHash
	st.TargetHash = write.TargetHash
	st.TargetEntryID = write.EntryID
	st.TargetSpaceID = target.SpaceID
	st.TargetParentID = target.ParentEntryID
	st.MappingID = target.MappingID
	st.LastSyncAt = &now

	if err := s.finish(ctx, job, st, StateSynced, nil, "", started); err != nil {
		return err
	}
	s.record(ctx, newAuditRecord(AuditActionEntryCreated, job, DecisionAllow,
		ResultSuccess, StateSynced, "created non-controlled fixture"))
	return nil
}
