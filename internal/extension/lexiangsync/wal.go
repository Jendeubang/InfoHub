package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"gorm.io/gorm"
)

const (
	AuditActionOverwritePending   = "lexiangsync.overwrite_pending"
	AuditActionOverwriteCommitted = "lexiangsync.overwrite_committed"
	AuditActionOverwriteAborted   = "lexiangsync.overwrite_aborted"
	defaultReplayBatch            = 100
)

type pendingOverwrite struct {
	AuditID    string
	SourceType SourceType
	SourceID   string
}

// WALTxStore is the transactional T1 seam: the pending audit row and the
// sync_state row lock must be written in the same database transaction.
type WALTxStore interface {
	BeginOverwriteTx(ctx context.Context, st *SyncState, beforeHash, afterHash string,
		writeAudit func(tx *gorm.DB) error) error
}

// TxAuditSink can write an audit row inside a caller-owned transaction.
type TxAuditSink interface {
	RecordTx(ctx context.Context, tx *gorm.DB, rec *AuditRecord) error
}

// WALCoordinatorImpl owns the T1/T2/T3 overwrite protocol.
// T1: pending audit + row lock in one transaction.
// T2: remote block_update_page (only after both compliance gates).
// T3: committed audit + sync_state backfill.
// A T1 failure returns 50002 and makes zero Lexiang calls.
type WALCoordinatorImpl struct {
	store        ExtendedStore
	writer       LexiangWriter
	audit        AuditSink
	gate         ComplianceGate
	fingerprint  string
	mu           sync.Mutex
	pending      map[string]pendingOverwrite // pageKey -> audit identity
}

// NewWALCoordinator wires the coordinator.
func NewWALCoordinator(store ExtendedStore, writer LexiangWriter, audit AuditSink, gate ComplianceGate, fingerprint string) *WALCoordinatorImpl {
	return &WALCoordinatorImpl{
		store: store, writer: writer, audit: audit, gate: gate,
		fingerprint: fingerprint, pending: make(map[string]pendingOverwrite),
	}
}

var _ WALCoordinator = (*WALCoordinatorImpl)(nil)

func (w *WALCoordinatorImpl) key(p *SyncPayload) string {
	if p == nil {
		return ""
	}
	if p.PageKey != "" {
		return p.PageKey
	}
	return PageKey(p.Target.TenantID, p.Target.KBID, p.SourceType, p.SourceID)
}

// BeginOverwrite is T1. It returns a stable audit id used by T2/T3 and by
// ReplayPendingAudits after a crash.
func (w *WALCoordinatorImpl) BeginOverwrite(ctx context.Context, p *SyncPayload, beforeHash string) (string, error) {
	if p == nil || strings.TrimSpace(p.TargetEntryID) == "" {
		return "", fmt.Errorf("%w: overwrite requires target entry", ErrInvalidParam)
	}
	st, err := w.store.GetState(ctx, p.SourceType, p.SourceID)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrWALFailed, err)
	}
	afterHash := SemanticHash(p)
	if p.PayloadVersion == PayloadVersionV2 {
		afterHash = SemanticHashV2(p)
	}
	auditID := "wal-" + w.key(p)
	rec := &AuditRecord{
		SourceType: p.SourceType, SourceID: p.SourceID, TargetType: AuditTargetType,
		TargetID: p.TargetEntryID, Action: AuditActionOverwritePending,
		Decision: DecisionAllow, Result: ResultNone, State: StateSyncing,
		Trigger: TriggerEvent, Status: "pending", Watermark: beforeHash,
		CredentialFingerprint: w.fingerprint, TenantID: p.Target.TenantID,
		Details: map[string]any{
			"status": "pending", "watermark": beforeHash, "after_hash": afterHash,
			"target_entry_id": p.TargetEntryID, "page_key": w.key(p),
			"payload_version": p.PayloadVersion,
		},
		CreatedAt: time.Now().UTC(),
	}
	if txStore, ok := w.store.(WALTxStore); ok {
		if sink, ok := w.audit.(TxAuditSink); ok {
			err = txStore.BeginOverwriteTx(ctx, st, beforeHash, afterHash, func(tx *gorm.DB) error {
				return sink.RecordTx(ctx, tx, rec)
			})
		} else {
			err = txStore.BeginOverwriteTx(ctx, st, beforeHash, afterHash, nil)
			if err == nil {
				err = w.audit.Record(ctx, rec)
			}
		}
	} else {
		err = w.store.BeginOverwrite(ctx, st, beforeHash, afterHash)
		if err == nil {
			err = w.audit.Record(ctx, rec)
		}
	}
	if err != nil {
		// No T2 has happened: emit an aborted audit and return 50002.
		_ = w.audit.Record(ctx, &AuditRecord{
			SourceType: p.SourceType, SourceID: p.SourceID, TargetType: AuditTargetType,
			Action: AuditActionOverwriteAborted, Decision: DecisionAllow, State: StateFailed,
			Status: "aborted", Watermark: beforeHash, CredentialFingerprint: w.fingerprint,
			Reason: "wal_t1_failed", Details: map[string]any{"status": "aborted"},
			CreatedAt: time.Now().UTC(),
		})
		return "", fmt.Errorf("%w: T1 failed: %v", ErrWALFailed, err)
	}
	if rec.AuditID != nil {
		auditID = fmt.Sprintf("%d", *rec.AuditID)
	}
	w.mu.Lock()
	w.pending[w.key(p)] = pendingOverwrite{
		AuditID: auditID, SourceType: p.SourceType, SourceID: p.SourceID,
	}
	w.mu.Unlock()
	return auditID, nil
}

// Overwrite is T2. It is the only place that calls block_update_page for an
// overwrite; the readback gate must have passed before this method is called.
func (w *WALCoordinatorImpl) Overwrite(ctx context.Context, p *SyncPayload, req *UpdatePageReq, auditID string) (*WriteResult, error) {
	if req == nil || strings.TrimSpace(req.EntryID) == "" {
		return nil, fmt.Errorf("%w: T2 requires entry id", ErrInvalidParam)
	}
	write, err := w.writer.UpdatePage(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("%w: T2 failed: %v", ErrUpstreamUnavailable, err)
	}
	return write, nil
}

// CommitOverwrite is T3. The committed audit is written first so a crash
// between T2 and T3 leaves a durable pending marker that replay can finish.
func (w *WALCoordinatorImpl) CommitOverwrite(ctx context.Context, auditID, afterHash string) error {
	w.mu.Lock()
	var pageKey string
	var identity pendingOverwrite
	for key, item := range w.pending {
		if item.AuditID == auditID {
			pageKey, identity = key, item
			break
		}
	}
	w.mu.Unlock()
	sType, sourceID := identity.SourceType, identity.SourceID
	// Audit first: if this write fails the pending marker remains for replay.
	err := w.audit.Record(ctx, &AuditRecord{
		SourceType: sType, SourceID: sourceID, TargetType: AuditTargetType,
		Action: AuditActionOverwriteCommitted, Decision: DecisionAllow,
		Result: ResultSuccess, State: StateSynced, Status: "committed",
		CredentialFingerprint: w.fingerprint,
		Details: map[string]any{
			"status": "committed", "audit_id": auditID, "after_hash": afterHash,
		},
		CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("%w: T3 audit failed: %v", ErrWALFailed, err)
	}
	if sType != "" && sourceID != "" {
		if err := w.store.CommitOverwrite(ctx, sType, sourceID, afterHash, nil); err != nil {
			return fmt.Errorf("%w: T3 backfill failed: %v", ErrWALFailed, err)
		}
	}
	w.mu.Lock()
	delete(w.pending, pageKey)
	w.mu.Unlock()
	return nil
}

// ReplayPendingAudits finishes T2/T3 for rows that crashed between the two.
func (w *WALCoordinatorImpl) ReplayPendingAudits(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = defaultReplayBatch
	}
	pending, err := w.store.PendingOverwrites(ctx, limit)
	if err != nil {
		return 0, err
	}
	done := 0
	for i := range pending {
		st := pending[i]
		if st.TargetEntryID == "" {
			_ = w.audit.Record(ctx, &AuditRecord{
				SourceType: st.SourceType, SourceID: st.SourceID, TargetType: AuditTargetType,
				Action: AuditActionOverwriteAborted, Decision: DecisionAllow, State: StateFailed,
				Status: "aborted", Watermark: st.OverwriteBefore, Reason: "missing_target_entry",
				Details: map[string]any{"status": "aborted"}, CreatedAt: time.Now().UTC(),
			})
			if err := w.store.CommitOverwrite(ctx, st.SourceType, st.SourceID, "", nil); err == nil {
				done++
			}
			continue
		}
		readback, hash, readErr := w.writer.ReadPageMarkdown(ctx, st.TargetEntryID)
		if readErr != nil {
			logger.Warnf(ctx, "[lexiangsync] replay readback failed: %v", readErr)
			continue
		}
		if decision, _, gErr := w.gate.CheckReadback(ctx, readback, nil); gErr != nil || decision != DecisionAllow {
			// Fail closed: never replay an unreadable/controlled page.
			continue
		}
		if hash != st.SourceHash {
			// Crash before T2: the desired body was never persisted durably
			// and must not be reconstructed from a stale readback. Abort the
			// WAL entry so a fresh source-version trigger can retry it.
			_ = w.audit.Record(ctx, &AuditRecord{
				SourceType: st.SourceType, SourceID: st.SourceID, TargetType: AuditTargetType,
				Action: AuditActionOverwriteAborted, Decision: DecisionAllow, State: StateFailed,
				Status: "aborted", Watermark: st.OverwriteBefore, Reason: "t2_not_committed",
				Details: map[string]any{"status": "aborted"}, CreatedAt: time.Now().UTC(),
			})
			if err := w.store.CommitOverwrite(ctx, st.SourceType, st.SourceID, "", st.LastAuditID); err == nil {
				done++
			}
			continue
		}
		// T3 writes the committed audit before it clears the pending marker.
		// If the audit write fails the marker stays and a later replay retries.
		if err := w.audit.Record(ctx, &AuditRecord{
			SourceType: st.SourceType, SourceID: st.SourceID, TargetType: AuditTargetType,
			TargetID: st.TargetEntryID, Action: AuditActionOverwriteCommitted,
			Decision: DecisionAllow, Result: ResultSuccess, State: StateSynced,
			Status: "committed", CredentialFingerprint: w.fingerprint,
			TenantID: 0,
			Details: map[string]any{
				"status": "committed", "after_hash": hash,
				"watermark": st.OverwriteBefore,
			},
			CreatedAt: time.Now().UTC(),
		}); err != nil {
			logger.Warnf(ctx, "[lexiangsync] replay committed audit failed: %v", err)
			continue
		}
		if err := w.store.CommitOverwrite(ctx, st.SourceType, st.SourceID, hash, st.LastAuditID); err != nil {
			logger.Warnf(ctx, "[lexiangsync] replay T3 failed: %v", err)
			continue
		}
		done++
	}
	return done, nil
}

// DefaultIntegrityResolver decides T2 success from the readback hash.
type DefaultIntegrityResolver struct{}

// NewIntegrityResolver creates the default resolver.
func NewIntegrityResolver() *DefaultIntegrityResolver { return &DefaultIntegrityResolver{} }

var _ IntegrityResolver = (*DefaultIntegrityResolver)(nil)

// Resolve implements IntegrityResolver.
func (r *DefaultIntegrityResolver) Resolve(ctx context.Context, _, _, beforeHash, afterHash string) (bool, error) {
	_ = ctx
	_ = beforeHash
	return afterHash != "", nil
}

// classifyUpstream maps an adapter error onto the frozen 50301 code. Only
// classifiable metadata is inspected; remote bodies never reach this layer.
func classifyUpstream(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrUpstreamUnavailable) {
		return codeString(CodeUpstream)
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "circuit"), strings.Contains(text, "rate_limit"), strings.Contains(text, "http_status=429"):
		return codeString(CodeRateLimit)
	case strings.Contains(text, "http_status="), strings.Contains(text, "transport"),
		strings.Contains(text, "timeout"), strings.Contains(text, "tool="):
		return codeString(CodeUpstream)
	default:
		return codeString(CodeInternal)
	}
}

func codeString(code int) string {
	switch code {
	case CodeUpstream:
		return "50301"
	case CodeRateLimit:
		return "42901"
	case CodeWAL:
		return "50002"
	case CodeInternal:
		return "50001"
	default:
		return "50001"
	}
}
