package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

const (
	// defaultWorkerTick is the short-poll interval for pending jobs. Enqueue
	// only writes durable rows; the single ticker-driven worker claims them.
	defaultWorkerTick    = 500 * time.Millisecond
	maxStoredErrorLength = 256
	maxRetryAttempts     = 3
)

// ServiceImpl is the manual-trigger + in-process worker implementation.
// Exactly one worker goroutine is started per service instance; Enqueue never
// spawns a goroutine or starts processing inline.
type ServiceImpl struct {
	store      Store
	db         *gorm.DB
	source     SourceReader
	normalizer Normalizer
	gate       ComplianceGate
	writer     LexiangWriter
	audit      AuditSink

	composer    ContentComposer
	classifier  ClassificationGate
	sensitivity SensitivityChecker
	mapping     MappingResolver
	wal         WALCoordinator
	walDisabled bool
	retry       RetryScheduler
	integrity   IntegrityResolver
	mode        RuntimeMode
	fingerprint string

	// M5 attachment upload ports. Nil means the legacy metadata-only path:
	// no upload, no remote file rows (fake mode and narrow test doubles).
	attachments      AttachmentUploader
	attachmentReader AttachmentReader
	attachmentStore  AttachmentStore

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	tick   time.Duration
}

// ServiceOption customizes the M1-M4 ports without changing the original
// constructor signature used by existing callers and tests.
type ServiceOption func(*ServiceImpl)

func WithComposer(c ContentComposer) ServiceOption {
	return func(s *ServiceImpl) {
		if c != nil {
			s.composer = c
		}
	}
}
func WithClassifier(c ClassificationGate) ServiceOption {
	return func(s *ServiceImpl) {
		if c != nil {
			s.classifier = c
		}
	}
}
func WithSensitivityChecker(c SensitivityChecker) ServiceOption {
	return func(s *ServiceImpl) {
		if c != nil {
			s.sensitivity = c
		}
	}
}
func WithMappingResolver(m MappingResolver) ServiceOption {
	return func(s *ServiceImpl) {
		if m != nil {
			s.mapping = m
		}
	}
}
func WithWAL(w WALCoordinator) ServiceOption {
	return func(s *ServiceImpl) {
		if w != nil {
			s.wal = w
		}
	}
}

// WithWALDisabled keeps the legacy skip-on-overwrite behaviour in fake mode.
// It is a no-op in real mode because feature flags fail fast at startup.
func WithWALDisabled() ServiceOption {
	return func(s *ServiceImpl) { s.wal, s.walDisabled = nil, true }
}
func WithRetryScheduler(r RetryScheduler) ServiceOption {
	return func(s *ServiceImpl) {
		if r != nil {
			s.retry = r
		}
	}
}
func WithIntegrityResolver(r IntegrityResolver) ServiceOption {
	return func(s *ServiceImpl) {
		if r != nil {
			s.integrity = r
		}
	}
}
func WithRuntimeMode(mode RuntimeMode) ServiceOption {
	return func(s *ServiceImpl) { s.mode = mode }
}
func WithCredentialFingerprint(fp string) ServiceOption {
	return func(s *ServiceImpl) { s.fingerprint = fp }
}

// WithAttachments wires the M5 attachment upload port and byte reader. Both
// must be non-nil for byte upload to run; a nil pair keeps the legacy path.
func WithAttachments(uploader AttachmentUploader, reader AttachmentReader) ServiceOption {
	return func(s *ServiceImpl) {
		if uploader != nil && reader != nil {
			s.attachments, s.attachmentReader = uploader, reader
		}
	}
}

// WithAttachmentStore injects the sync_attachment repository. When omitted,
// ensurePorts derives it from the Store when that implements AttachmentStore.
func WithAttachmentStore(store AttachmentStore) ServiceOption {
	return func(s *ServiceImpl) {
		if store != nil {
			s.attachmentStore = store
		}
	}
}

// NewService wires the ports and starts the single worker.
func NewService(store Store, source SourceReader, normalizer Normalizer,
	gate ComplianceGate, writer LexiangWriter, audit AuditSink, opts ...ServiceOption) *ServiceImpl {
	ctx, cancel := context.WithCancel(context.Background())
	s := &ServiceImpl{
		store: store, source: source, normalizer: normalizer,
		gate: gate, writer: writer, audit: audit,
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		tick: defaultWorkerTick,
		mode: RuntimeMode{SourceMode: ModeFake, WriterMode: ModeFake, Effective: ModeFake},
	}
	for _, opt := range opts {
		opt(s)
	}
	s.ensurePorts()
	go s.run()
	return s
}

// ensurePorts fills in default ports. Tests that construct ServiceImpl
// literally still get the same behaviour as a constructor-built service.
func (s *ServiceImpl) ensurePorts() {
	// Only a wholly unset mode gets the fake default. A caller may deliberately
	// set just Effective=real (tests, embedded runners) and that must survive.
	if s.mode == (RuntimeMode{}) {
		s.mode = RuntimeMode{SourceMode: ModeFake, WriterMode: ModeFake, Effective: ModeFake}
	}
	if s.composer == nil {
		s.composer = NewContentComposer()
	}
	if s.classifier == nil {
		s.classifier = NewClassificationGate()
	}
	if s.integrity == nil {
		s.integrity = NewIntegrityResolver()
	}
	if s.retry == nil {
		s.retry = NewDefaultRetryScheduler()
	}
	if s.mapping == nil {
		if extended, ok := s.store.(ExtendedStore); ok {
			s.mapping = NewMappingResolver(extended, s.mode.Effective == ModeReal, s.mode)
		} else {
			s.mapping = fixedMappingResolver{}
		}
	}
	if s.wal == nil && !s.walDisabled {
		if extended, ok := s.store.(ExtendedStore); ok && s.audit != nil {
			s.wal = NewWALCoordinator(extended, s.writer, s.audit, s.gate, s.fingerprint)
		}
	}
	if s.attachmentStore == nil {
		if store, ok := s.store.(AttachmentStore); ok {
			s.attachmentStore = store
		}
	}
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

var (
	jobIDMu      sync.Mutex
	jobIDLastNS  int64
	jobIDCounter uint64
)

// newJobID is strictly increasing in lexicographic order. Job rows are
// listed sorted by job_id, so two jobs created in the same nanosecond must
// still appear in creation order; a random suffix would reorder them.
func newJobID() string {
	jobIDMu.Lock()
	defer jobIDMu.Unlock()
	now := time.Now().UnixNano()
	if now <= jobIDLastNS {
		now = jobIDLastNS + 1
	}
	jobIDLastNS = now
	jobIDCounter++
	return fmt.Sprintf("job-%019d-%016x", now, jobIDCounter)
}

func requestID(ctx context.Context) string {
	if id, ok := types.RequestIDFromContext(ctx); ok {
		return id
	}
	return ""
}

// Enqueue validates the request, writes pending state + job flow, and returns
// immediately. Processing happens in the single background worker.
//
// A trigger addresses either one document (source_id) or a whole knowledge
// base (kb_id). The operator UI currently sends the KB id in source_id, so a
// source_id that matches a configured mapping.KBID is expanded as a KB too;
// any other source_id keeps its original single-document meaning.
func (s *ServiceImpl) Enqueue(ctx context.Context, req TriggerRequest) (*TriggerResult, error) {
	if err := ValidateSourceType(req.SourceType); err != nil {
		return nil, err
	}
	if _, err := ParseVersion(req.SourceVersion); err != nil {
		return nil, err
	}
	sourceID := strings.TrimSpace(req.SourceID)
	kbID := strings.TrimSpace(req.KBID)
	if sourceID == "" && kbID == "" {
		return nil, fmt.Errorf("%w: kb_id or source_id is required", ErrInvalidParam)
	}

	// Backward compatibility with the mapping page "trigger now" button:
	// source_id carries the KB id. Only a KB id claimed by an enabled mapping
	// is reinterpreted; an unknown source_id stays a document id.
	if kbID == "" && sourceID != "" && req.SourceType == SourceKBDocument {
		mapped, err := s.findKBMapping(ctx, sourceID, req.SourceType)
		if err != nil {
			return nil, err
		}
		if mapped != nil {
			kbID = mapped.KBID
		}
	}

	if kbID != "" {
		if req.SourceType != SourceKBDocument {
			return nil, fmt.Errorf("%w: kb_id requires source_type %s", ErrInvalidParam, SourceKBDocument)
		}
		return s.enqueueKnowledgeBase(ctx, kbID, req.SourceVersion)
	}
	return s.enqueueOne(ctx, req.SourceType, sourceID, req.SourceVersion)
}

// enqueueOne preserves the original single-document trigger path and also
// resolves KB-scoped mappings when the source can identify the document's KB.
func (s *ServiceImpl) enqueueOne(ctx context.Context, sType SourceType, sourceID, rawVersion string) (*TriggerResult, error) {
	var (
		target *SyncTarget
		kbID   string
	)
	if sType == SourceKBDocument {
		if lookup, ok := s.source.(KnowledgeKBLookup); ok {
			tenantID := uint64(0)
			if provider, ok := s.source.(SourceTenantProvider); ok {
				tenantID = provider.SourceTenantID()
			}
			if foundKB, _, lErr := lookup.LookupKnowledgeKB(ctx, tenantID, sourceID); lErr == nil && foundKB != "" {
				kbID = foundKB
				mapped, mErr := s.findKBMapping(ctx, foundKB, sType)
				if mErr != nil {
					return nil, mErr
				}
				if mapped != nil {
					target = mapped
				}
			}
		}
	}
	if target == nil {
		// 若已解析出文档所属 kbID 且处于按密级自动分流模式（或已配置 KB 映射体系），
		// 未命中对应 KB 映射时直接返回 ErrMappingNotFound，绝不落回全局首行映射。
		if kbID != "" && (s.sensitivity != nil || AutoBySensitivityFromEnv()) {
			return nil, fmt.Errorf("%w: kb=%s has no enabled mapping", ErrMappingNotFound, kbID)
		}
		fallback, gErr := s.store.GetMapping(ctx, sType)
		if gErr != nil {
			return nil, gErr
		}
		target = fallback
		if err := ValidateTarget(*target); err != nil {
			return nil, err
		}
	} else {
		if err := validateRuntimeTarget(*target); err != nil {
			return nil, err
		}
	}
	// Refuse a second trigger while a job is actively syncing (40901). A
	// terminal same-version trigger is still accepted and absorbed as skipped.
	if existing, err := s.store.GetState(ctx, sType, sourceID); err == nil &&
		existing.State == StateSyncing {
		return nil, fmt.Errorf("%w: %s/%s", ErrInFlight, sType, sourceID)
	}
	rid := requestID(ctx)
	job := &SyncJob{
		JobID: newJobID(), SourceType: sType, SourceID: sourceID,
		SourceVersion: strings.TrimSpace(rawVersion), MappingID: target.MappingID, KBID: kbID,
		Action: "create", Trigger: TriggerReplay, State: StatePending,
		Attempt: 1, RequestID: rid, CreatedAt: time.Now().UTC(),
	}
	if _, err := s.store.UpsertPending(ctx, sType, sourceID, job.SourceVersion,
		*target, TriggerReplay, rid); err != nil {
		return nil, err
	}
	if err := s.store.InsertJob(ctx, job); err != nil {
		return nil, err
	}
	// The ticker-driven worker picks this row up; no in-request work.
	return &TriggerResult{
		Accepted: true, JobID: job.JobID, JobIDs: []string{job.JobID},
		AcceptedCount: 1, State: StatePending, RequestID: rid,
	}, nil
}

// findKBMapping locates the enabled mapping that claims a KB. It returns
// (nil, nil) when no mapping claims it so a legacy source_id can remain a
// document id. Two claims for the same KB are a conflict and fail closed.
func (s *ServiceImpl) findKBMapping(ctx context.Context, kbID string, sType SourceType) (*SyncTarget, error) {
	extended, ok := s.store.(ExtendedStore)
	if !ok || strings.TrimSpace(kbID) == "" {
		return nil, nil
	}
	mappings, err := extended.ListMappings(ctx)
	if err != nil {
		return nil, err
	}
	var found *SyncTarget
	for i := range mappings {
		m := &mappings[i]
		if strings.TrimSpace(m.KBID) != kbID {
			continue
		}
		if m.SourceType != "" && m.SourceType != sType {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("%w: kb=%s has multiple enabled mappings", ErrMappingConflict, kbID)
		}
		cp := *m
		found = &cp
	}
	return found, nil
}

// enqueueKnowledgeBase expands one KB into one pending job per visible
// document. Content compliance (mapping confirmation, PUBLIC classification,
// controlled markers) is still decided later by ProcessOne, so this path only
// creates durable work and never touches the writer.
func (s *ServiceImpl) enqueueKnowledgeBase(ctx context.Context, kbID, rawVersion string) (*TriggerResult, error) {
	lister, ok := s.source.(KnowledgeLister)
	if !ok {
		return nil, fmt.Errorf("%w: kb trigger requires a source with ListKnowledgeIDs", ErrInvalidParam)
	}
	target, err := s.findKBMapping(ctx, kbID, SourceKBDocument)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, fmt.Errorf("%w: kb=%s", ErrMappingNotFound, kbID)
	}
	tenantID := target.TenantID
	if tenantID == 0 {
		if provider, ok := s.source.(SourceTenantProvider); ok {
			tenantID = provider.SourceTenantID()
		}
	}
	if tenantID == 0 {
		return nil, fmt.Errorf("%w: cannot resolve tenant for kb=%s", ErrInvalidParam, kbID)
	}
	ids, err := lister.ListKnowledgeIDs(ctx, tenantID, kbID)
	if err != nil {
		return nil, err
	}
	version := strings.TrimSpace(rawVersion)
	rid := requestID(ctx)
	out := &TriggerResult{Accepted: true, State: StatePending, RequestID: rid, JobIDs: []string{}}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if existing, err := s.store.GetState(ctx, SourceKBDocument, id); err == nil &&
			existing.State == StateSyncing {
			continue
		}
		job := &SyncJob{
			JobID: newJobID(), SourceType: SourceKBDocument, SourceID: id,
			SourceVersion: version, MappingID: target.MappingID, KBID: kbID,
			Action: "create", Trigger: TriggerReplay, State: StatePending,
			Attempt: 1, RequestID: rid, CreatedAt: time.Now().UTC(),
		}
		if _, err := s.store.UpsertPending(ctx, SourceKBDocument, id, version,
			*target, TriggerReplay, rid); err != nil {
			return nil, err
		}
		if err := s.store.InsertJob(ctx, job); err != nil {
			return nil, err
		}
		out.JobIDs = append(out.JobIDs, job.JobID)
		out.AcceptedCount++
		if out.JobID == "" {
			out.JobID = job.JobID
		}
	}
	return out, nil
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
		RuntimeMode: s.mode, ContentResults: st.ContentResults, Partial: st.Partial,
		PageKey: st.PageKey, KBID: st.KBID, ErrorCode: st.ErrorCode,
	}, nil
}

// RuntimeMode reports the effective fake/real triple.
func (s *ServiceImpl) RuntimeMode() RuntimeMode { return s.mode }

// Mapping returns the effective target mappings and the runtime mode.
func (s *ServiceImpl) Mapping(ctx context.Context) (*MappingResult, error) {
	s.ensurePorts()
	mappings, err := s.mapping.All(ctx)
	if err != nil {
		return nil, err
	}
	out := &MappingResult{RuntimeMode: s.mode, Mappings: mappings}
	for _, m := range mappings {
		if !AllContentTypesSelected(m.ContentTypes) && s.mode.Effective == ModeReal {
			return nil, fmt.Errorf("%w: mapping %s must select all four content_types", ErrInvalidParam, m.MappingID)
		}
	}
	return out, nil
}

// Jobs returns the newest jobs (bounded by limit) for the operator view.
func (s *ServiceImpl) Jobs(ctx context.Context, limit int) ([]SyncJob, error) {
	if extended, ok := s.store.(ExtendedStore); ok {
		return extended.ListJobsByState(ctx, allStates(), normalizeLimit(limit))
	}
	return nil, fmt.Errorf("%w: job listing requires ExtendedStore", ErrInvalidParam)
}

// DeadLetters returns terminal failed/dead jobs.
func (s *ServiceImpl) DeadLetters(ctx context.Context, limit int) ([]SyncJob, error) {
	if extended, ok := s.store.(ExtendedStore); ok {
		return extended.ListJobsByState(ctx, []State{StateFailed, StateDead}, normalizeLimit(limit))
	}
	return nil, fmt.Errorf("%w: job listing requires ExtendedStore", ErrInvalidParam)
}

// Blocked returns compliance-blocked/denied jobs.
func (s *ServiceImpl) Blocked(ctx context.Context, limit int) ([]SyncJob, error) {
	if extended, ok := s.store.(ExtendedStore); ok {
		return extended.ListJobsByState(ctx, []State{StateBlocked, StateDenied}, normalizeLimit(limit))
	}
	return nil, fmt.Errorf("%w: job listing requires ExtendedStore", ErrInvalidParam)
}

// ReplayPending finishes WAL T2/T3 windows left by a crash.
func (s *ServiceImpl) ReplayPending(ctx context.Context, limit int) (int, error) {
	if s.wal == nil {
		return 0, nil
	}
	return s.wal.ReplayPendingAudits(ctx, normalizeLimit(limit))
}

func normalizeLimit(limit int) int {
	if limit <= 0 || limit > defaultReplayBatch {
		return defaultReplayBatch
	}
	return limit
}

func allStates() []State {
	return []State{StatePending, StateSyncing, StateSynced, StateFailed,
		StateSkipped, StateBlocked, StateDenied, StateDead}
}

// Retry moves a failed/dead job back to pending. Compliance-denied jobs are
// never retryable through this path: a new mapping decision is required first.
func (s *ServiceImpl) Retry(ctx context.Context, jobID string) (*TriggerResult, error) {
	if strings.TrimSpace(jobID) == "" {
		return nil, fmt.Errorf("%w: job_id is required", ErrInvalidParam)
	}
	extended, ok := s.store.(ExtendedStore)
	if !ok {
		return nil, fmt.Errorf("%w: retry requires ExtendedStore", ErrInvalidParam)
	}
	jobs, err := extended.ListJobsByState(ctx, []State{StateFailed, StateDead}, defaultReplayBatch)
	if err != nil {
		return nil, err
	}
	var found *SyncJob
	for i := range jobs {
		if jobs[i].JobID == jobID {
			found = &jobs[i]
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("%w: job %s", ErrJobNotFound, jobID)
	}
	if err := extended.UpdateJobRetry(ctx, jobID, StatePending, ""); err != nil {
		return nil, err
	}
	st, err := s.store.GetState(ctx, found.SourceType, found.SourceID)
	if err != nil {
		return nil, err
	}
	st.State = StatePending
	st.Result = ResultNone
	if _, err := s.store.UpsertPending(ctx, found.SourceType, found.SourceID,
		found.SourceVersion, SyncTarget{
			MappingID: found.MappingID, SpaceID: st.TargetSpaceID,
			ParentEntryID: st.TargetParentID, SourceType: found.SourceType,
		}, TriggerReplay, requestID(ctx)); err != nil {
		return nil, err
	}
	return &TriggerResult{Accepted: true, JobID: jobID, JobIDs: []string{jobID},
		AcceptedCount: 1, State: StatePending, RequestID: requestID(ctx)}, nil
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
	st.ErrorCode = errorCode
	st.LastError = job.LastError
	if len(job.ContentResults) > 0 {
		st.ContentResults = job.ContentResults
	}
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

func newPlainAuditRecord(action string, job *SyncJob, decision Decision, result Result,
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
			"decision":        string(decision),
			"page_key":        job.PageKey,
		},
		Status: "committed",
	}
	if decision == DecisionDeny {
		// The three-piece evidence (state=denied + deny audit with
		// details.decision=deny + non-empty alert id) is written together.
		rec.AlertID = "alert-" + job.JobID
		rec.State = StateDenied
		if len(job.ContentResults) > 0 {
			rec.Details["content_results"] = job.ContentResults
		}
	}
	return rec
}

// newAuditRecord is a method on ServiceImpl so every audit row can carry the
// credential fingerprint without a global.
func (s *ServiceImpl) newAuditRecord(action string, job *SyncJob, decision Decision, result Result,
	state State, reason string) *AuditRecord {
	rec := newPlainAuditRecord(action, job, decision, result, state, reason)
	rec.Status = "committed"
	rec.CredentialFingerprint = s.fingerprint
	if decision == DecisionDeny {
		rec.State = StateDenied
		rec.Details["decision"] = string(DecisionDeny)
		if len(job.ContentResults) > 0 {
			rec.Details["content_results"] = job.ContentResults
		}
	}
	return rec
}

// finishDeny writes the deny terminal state and its three-piece evidence.
func (s *ServiceImpl) finishDeny(ctx context.Context, job *SyncJob, st *SyncState,
	reason, code string, started time.Time) error {
	job.Decision, st.Decision = DecisionDeny, DecisionDeny
	s.record(ctx, s.newAuditRecord(AuditActionSyncDenied, job, DecisionDeny,
		ResultDenied, StateDenied, reason))
	return s.finish(ctx, job, st, StateDenied, nil, code, started, reason)
}

// hasDenyEvidence verifies the three pieces required by the compliance spec.
func hasDenyEvidence(st *SyncState, rec *AuditRecord) bool {
	return st != nil && st.State == StateDenied && rec != nil &&
		rec.Action == AuditActionSyncDenied && rec.Decision == DecisionDeny &&
		rec.AlertID != "" && rec.Details["decision"] == string(DecisionDeny) &&
		rec.Watermark == ""
}

// buildContentResults turns section presence/write outcomes into the final
// per-type result list. Absence is state=skipped with result="" (never
// "skipped"); a denied or failed section keeps its own error code.
func buildContentResults(sections []ContentSection, writeErr error, code string,
	entryID, targetHash string) []ContentResult {
	out := make([]ContentResult, 0, len(sections))
	for _, section := range sections {
		result := ContentResult{Type: section.Type, State: StateSynced, Result: ResultSuccess,
			TargetEntryID: entryID, TargetHash: targetHash}
		switch {
		case !section.Present:
			result.State, result.Result, result.Reason = StateSkipped, ResultNone, ReasonNoSourceArtifact
		case writeErr != nil:
			result.State, result.Result, result.Reason = StateFailed, ResultFailed, ReasonUpstreamFailure
			result.ErrorCode = code
		}
		out = append(out, result)
	}
	return out
}

// decideOverall applies the body-hard-core rules. Technical failure always
// wins over partial success; 50301 is never reported as synced(partial).
func decideOverall(results []ContentResult) (State, Result, bool) {
	var body ContentResult
	bodyFound := false
	anyDenied, anyFailed := false, false
	for _, r := range results {
		switch r.Type {
		case ContentTypeBody:
			body, bodyFound = r, true
		}
		if r.State == StateDenied {
			anyDenied = true
		}
		if r.State == StateFailed || r.State == StateDead {
			anyFailed = true
		}
	}
	switch {
	case anyFailed:
		return StateFailed, ResultFailed, false
	case anyDenied:
		return StateDenied, ResultDenied, false
	case !bodyFound || body.State != StateSynced:
		return StateFailed, ResultFailed, false
	default:
		for _, r := range results {
			if r.Type != ContentTypeBody && (r.State == StateSkipped || r.State == StateDenied) {
				return StateSynced, ResultSuccess, true
			}
		}
		return StateSynced, ResultSuccess, false
	}
}

// ProcessOne runs one claimed job through read -> normalize -> gate one ->
// idempotency -> readback gate -> create. It is synchronous so tests can
// assert on the resulting state without waiting for the worker.
func (s *ServiceImpl) ProcessOne(ctx context.Context, job *SyncJob) error {
	if job == nil {
		return fmt.Errorf("%w: nil job", ErrInvalidParam)
	}
	s.ensurePorts()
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

	target, err := s.mapping.Resolve(ctx, rec.TenantID, rec.KBID, job.SourceType, job.SourceID)
	if err != nil {
		switch {
		case errors.Is(err, ErrMappingUnconfirmed), errors.Is(err, ErrMappingConflict),
			errors.Is(err, ErrMappingNotFound), errors.Is(err, ErrForbidden):
			return s.finishDeny(ctx, job, st, sanitizeError(err), "MAPPING_DENY", started)
		case errors.Is(err, ErrInvalidParam):
			return s.finish(ctx, job, st, StateFailed, err, "MAPPING_40001", started)
		default:
			return s.finish(ctx, job, st, StateFailed, err, "MAPPING", started)
		}
	}
	composed, err := s.composer.Compose(ctx, rec, *target)
	if err != nil {
		return s.finish(ctx, job, st, StateFailed, err, "NORMALIZE", started)
	}
	payload, sourceHash := composed.Payload, composed.Hash
	payload.TargetEntryID = st.TargetEntryID
	job.SourceVersion = versionStr
	job.SourceHash = sourceHash
	job.KBID, st.KBID = target.KBID, target.KBID
	job.PageKey, st.PageKey = payload.PageKey, payload.PageKey
	job.ContentResults = payload.ContentResults
	st.ContentResults = payload.ContentResults

	if s.sensitivity != nil && target.KBID != "" {
		_, allowed, reason, sErr := s.sensitivity.CheckDocument(ctx, target.KBID, job.SourceID)
		if sErr != nil || !allowed {
			if reason == "" {
				reason = "sensitivity gate denied (fail-closed)"
			}
			return s.finishDeny(ctx, job, st, reason, "COMPLIANCE_SENSITIVITY", started)
		}
	}

	// Classification is deterministic and fail-closed: missing, malformed or
	// non-PUBLIC values map to RESTRICTED and deny before any writer call.
	classification, err := s.classifier.Resolve(ctx, target.ClassificationPath,
		rec.Metadata, rec.Classification)
	if err != nil || classification != ClassificationPublic {
		return s.finishDeny(ctx, job, st, "classification is not PUBLIC (fail-closed)",
			"COMPLIANCE_CLASSIFICATION", started)
	}
	payload.Classification = classification

	// Gate one: fail-closed. A deny here performs zero writer calls.
	decision, reason, err := s.gate.Check(ctx, payload)
	if err != nil || decision != DecisionAllow {
		if reason == "" {
			reason = "compliance gate unavailable (fail-closed)"
		}
		return s.finishDeny(ctx, job, st, reason, "COMPLIANCE", started)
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
			return s.finishDeny(ctx, job, st, rbReason, "COMPLIANCE_READBACK", started)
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
		results, next, partial, attErr := s.withAttachmentOutcome(ctx, job, rec, payload, write.EntryID, started)
		job.ContentResults, st.ContentResults = results, results
		if attErr != nil {
			return s.finishOutcome(ctx, job, st, StateFailed, false, attErr, classifyUpstream(attErr), started)
		}
		if err := s.finishOutcome(ctx, job, st, next, partial, nil, "", started); err != nil {
			return err
		}
		s.record(ctx, s.newAuditRecord(AuditActionEntryCreated, job, DecisionAllow,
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
			// The content actually changed. T1 runs first: a T1 failure must
			// produce 50002 with zero Lexiang calls. Gate two runs after T1
			// and before T2; a deny aborts the WAL entry.
			if s.wal != nil {
				return s.overwriteWithWAL(ctx, job, st, rec, payload, sourceHash, started)
			}
			readback, _, readErr := s.writer.ReadPageMarkdown(ctx, st.TargetEntryID)
			if readErr != nil {
				return s.finish(ctx, job, st, StateFailed, readErr, "READBACK", started)
			}
			rbDecision, rbReason, rbErr := s.gate.CheckReadback(ctx, readback, nil)
			if rbErr != nil || rbDecision != DecisionAllow {
				if rbReason == "" {
					rbReason = "readback compliance failed (fail-closed)"
				}
				return s.finishDeny(ctx, job, st, rbReason, "COMPLIANCE_READBACK", started)
			}
			// A store without the WAL seam keeps the legacy skip marker.
			skipReason = "WAL_OVERWRITE_OUT_OF_SCOPE"
		}
		s.record(ctx, s.newAuditRecord(AuditActionEntrySkipped, job, DecisionAllow,
			ResultNone, StateSkipped, skipReason))
		return s.finish(ctx, job, st, StateSkipped, nil, "", started, skipReason)
	}

	// Create path: the fake writer is deterministic and side-effect free.
	write, err := s.writer.CreateEntry(ctx, &CreateEntryReq{
		Target: *target, Title: payload.Title, Markdown: payload.Markdown,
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

	results, next, partial, attErr := s.withAttachmentOutcome(ctx, job, rec, payload, write.EntryID, started)
	job.ContentResults, st.ContentResults = results, results
	if attErr != nil {
		// Attachment failure must never be disguised as a successful create.
		return s.finishOutcome(ctx, job, st, StateFailed, false, attErr, classifyUpstream(attErr), started)
	}
	if err := s.finishOutcome(ctx, job, st, next, partial, nil, "", started); err != nil {
		return err
	}
	s.record(ctx, s.newAuditRecord(AuditActionEntryCreated, job, DecisionAllow,
		ResultSuccess, StateSynced, "created non-controlled fixture"))
	return nil
}

// outcome applies the body-hard-core rules and returns the terminal state.
func (s *ServiceImpl) outcome(payload *SyncPayload, writeErr error, code, entryID, targetHash string,
	_ time.Time) ([]ContentResult, State, bool) {
	if len(payload.Sections) == 0 {
		if writeErr != nil {
			return nil, StateFailed, false
		}
		return nil, StateSynced, false
	}
	results := buildContentResults(payload.Sections, writeErr, code, entryID, targetHash)
	// A FormatReject in the attachment refs marks the whole attachment
	// section skipped (result="", reason=format_reject). It is neither a
	// compliance deny nor a technical failure; with a healthy body the job
	// stays synced(partial=true).
	for i := range results {
		if results[i].Type != ContentTypeAttachment {
			continue
		}
		rejected := false
		for _, reject := range payload.ContentResults {
			if reject.Type == ContentTypeAttachment && reject.Reason == ReasonFormatReject {
				rejected = true
				break
			}
		}
		if rejected {
			results[i].State = StateSkipped
			results[i].Result = ResultNone
			results[i].Reason = ReasonFormatReject
			results[i].ErrorCode = ""
			results[i].TargetEntryID = ""
			results[i].TargetHash = ""
		}
	}
	next, _, partial := decideOverall(results)
	return results, next, partial
}

func (s *ServiceImpl) finishOutcome(ctx context.Context, job *SyncJob, st *SyncState,
	next State, partial bool, cause error, code string, started time.Time) error {
	job.Partial, st.Partial = partial, partial
	job.ErrorCode, st.ErrorCode = code, code
	return s.finish(ctx, job, st, next, cause, code, started)
}

// overwriteWithWAL runs T1 (audit + row lock), gate two, T2 (UpdatePage) and
// T3 (committed audit + backfill) in that order.
func (s *ServiceImpl) overwriteWithWAL(ctx context.Context, job *SyncJob, st *SyncState,
	rec *SourceRecord, payload *SyncPayload, newHash string, started time.Time) error {
	before := st.SourceHash
	payload.TargetEntryID = st.TargetEntryID
	auditID, err := s.wal.BeginOverwrite(ctx, payload, before)
	if err != nil {
		return s.finishOutcome(ctx, job, st, StateFailed, false, err, "50002", started)
	}
	// T1 locks a freshly read copy of the state row; adopt its new row version
	// so the terminal CAS cannot fail on a version we did not observe.
	if fresh, readErr := s.store.GetState(ctx, st.SourceType, st.SourceID); readErr == nil {
		st.RowVersion = fresh.RowVersion
	}
	readback, _, readErr := s.writer.ReadPageMarkdown(ctx, st.TargetEntryID)
	if readErr != nil {
		s.abortOverwrite(ctx, st, before)
		return s.finishOutcome(ctx, job, st, StateFailed, false, readErr, classifyUpstream(readErr), started)
	}
	decision, reason, gateErr := s.gate.CheckReadback(ctx, readback, nil)
	if gateErr != nil || decision != DecisionAllow {
		if reason == "" {
			reason = "readback compliance failed (fail-closed)"
		}
		s.abortOverwrite(ctx, st, before)
		return s.finishDeny(ctx, job, st, reason, "COMPLIANCE_READBACK", started)
	}
	write, err := s.wal.Overwrite(ctx, payload, &UpdatePageReq{
		EntryID: st.TargetEntryID, Markdown: payload.Markdown,
		BeforeHash: before, AfterHash: newHash,
	}, auditID)
	if err != nil {
		s.abortOverwrite(ctx, st, before)
		code := classifyUpstream(err)
		return s.finishOutcome(ctx, job, st, StateFailed, false, err, code, started)
	}
	finalHash := write.TargetHash
	if finalHash == "" {
		finalHash = newHash
	}
	if err := s.wal.CommitOverwrite(ctx, auditID, finalHash); err != nil {
		// Leave the pending marker in place: ReplayPendingAudits will finish T3.
		return s.finishOutcome(ctx, job, st, StateFailed, false, err, "50002", started)
	}
	now := time.Now().UTC()
	job.TargetEntryID, job.TargetHash, job.Action = write.EntryID, finalHash, "update"
	st.SourceVersion = FormatVersion(payload.SourceVer)
	st.SourceHash, st.TargetHash = newHash, finalHash
	st.TargetEntryID, st.TargetSpaceID, st.TargetParentID = write.EntryID, payload.Target.SpaceID, payload.Target.ParentEntryID
	st.MappingID, st.LastSyncAt = payload.Target.MappingID, &now
	results, next, partial, attErr := s.withAttachmentOutcome(ctx, job, rec, payload, write.EntryID, started)
	job.ContentResults, st.ContentResults = results, results
	if attErr != nil {
		// The page overwrite landed, but an attachment technical failure must
		// still fail the whole job (never synced(partial)). sync_attachment rows
		// retain per-file state for a later retry.
		return s.finishOutcome(ctx, job, st, StateFailed, false, attErr, classifyUpstream(attErr), started)
	}
	if next == StateSynced {
		s.record(ctx, s.newAuditRecord(AuditActionEntryCreated, job, DecisionAllow,
			ResultSuccess, StateSynced, "overwrote with WAL"))
	}
	return s.finishOutcome(ctx, job, st, next, partial, nil, "", started)
}

// abortOverwrite clears a T1 marker without ever calling T2.
func (s *ServiceImpl) abortOverwrite(ctx context.Context, st *SyncState, before string) {
	if extended, ok := s.store.(ExtendedStore); ok {
		_ = extended.CommitOverwrite(ctx, st.SourceType, st.SourceID, "", nil)
	}
	st.SourceHash = before
	st.OverwriteBefore = ""
}

// fixedMappingResolver is the compatibility resolver used by narrow stores
// that do not expose the KB-dimension mapping table.
type fixedMappingResolver struct{}

func (fixedMappingResolver) Resolve(_ context.Context, _ uint64, _ string, sType SourceType, _ string) (*SyncTarget, error) {
	target, err := FixedTarget(sType)
	if err != nil {
		return nil, err
	}
	return &target, nil
}
func (fixedMappingResolver) All(_ context.Context) ([]SyncTarget, error) {
	out := make([]SyncTarget, 0, 2)
	for _, sType := range []SourceType{SourceKBDocument, SourceArtifact} {
		target, err := FixedTarget(sType)
		if err == nil {
			out = append(out, target)
		}
	}
	return out, nil
}

// DefaultRetryScheduler bounds retries and never retries a compliance deny.
type DefaultRetryScheduler struct{}

func NewDefaultRetryScheduler() *DefaultRetryScheduler { return &DefaultRetryScheduler{} }

var _ RetryScheduler = (*DefaultRetryScheduler)(nil)

func (s *DefaultRetryScheduler) Next(_ context.Context, job *SyncJob, attempt int, cause error) (time.Time, bool) {
	if job != nil && job.RetryCount >= maxRetryAttempts {
		return time.Time{}, true
	}
	if attempt >= maxRetryAttempts {
		return time.Time{}, true
	}
	return time.Now().Add(time.Duration(attempt+1) * time.Second), false
}

func (s *DefaultRetryScheduler) IsRetryable(err error) bool {
	if err == nil || errors.Is(err, ErrComplianceDenied) || errors.Is(err, ErrForbidden) ||
		errors.Is(err, ErrFormatReject) || errors.Is(err, ErrMappingUnconfirmed) {
		return false
	}
	return classifyUpstream(err) != codeString(CodeInternal)
}
