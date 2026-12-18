package lexiangsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// --- Request/result shapes for the three M5 operator write APIs. ---

type MappingUpsertRequest struct {
	MappingID     string        `json:"mapping_id" binding:"required"`
	SourceType    SourceType    `json:"source_type" binding:"required"`
	TenantID      uint64        `json:"tenant_id"`
	KBID          string        `json:"kb_id" binding:"required"`
	KBName        string        `json:"kb_name,omitempty"`
	SpaceID       string        `json:"space_id" binding:"required"`
	ParentEntryID string        `json:"parent_entry_id" binding:"required"`
	ContentTypes  []ContentType `json:"content_types"`
	SyncConfirmed bool          `json:"sync_confirmed"`
	// Acknowledged is the compliance confirmation bit. A mapping without an
	// explicit acknowledgement is never writable in real mode.
	Acknowledged bool   `json:"acknowledged"`
	Reviewer     string `json:"reviewer,omitempty"`
	Basis        string `json:"basis,omitempty"`
	RowVersion   int64  `json:"row_version"`

	// Frontend-compatible confirmation fields. acknowledged may arrive as
	// compliance_second_confirm; reviewer/basis/confirmed_at have longer names
	// in the mapping form. All are optional wire aliases for the same contract.
	ComplianceSecondConfirm bool   `json:"compliance_second_confirm"`
	ComplianceConfirmedBy   string `json:"compliance_confirmed_by"`
	ComplianceConfirmedAt   string `json:"compliance_confirmed_at"`
	ComplianceBasis         string `json:"compliance_basis"`
	ComplianceConclusion    string `json:"compliance_conclusion"`
	CL02Signed              bool   `json:"cl02_signed"`
}

type MappingUpsertResult struct {
	Mapping    SyncTarget `json:"mapping"`
	RowVersion int64      `json:"row_version"`
	State      string     `json:"state"`
	RequestID  string     `json:"request_id"`
}

type ReplayDeadRequest struct {
	SourceType   SourceType `json:"source_type"`
	SourceID     string     `json:"source_id"`
	JobID        string     `json:"job_id"`
	OperatorNote string     `json:"operator_note,omitempty"`
	Reason       string     `json:"reason,omitempty"`
}

type ReplayDeadResult struct {
	Accepted  bool   `json:"accepted"`
	Replayed  int    `json:"replayed"`
	State     string `json:"state"`
	RequestID string `json:"request_id"`
}

type DecideBlockedRequest struct {
	JobID    string   `json:"job_id" binding:"required"`
	Decision Decision `json:"decision" binding:"required"`
	Reviewer string   `json:"reviewer,omitempty"`
	Operator string   `json:"operator,omitempty"`
	Basis    string   `json:"basis,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

type DecideBlockedResult struct {
	JobID     string   `json:"job_id"`
	Decision  Decision `json:"decision,omitempty"`
	State     string   `json:"state"`
	AlertID   string   `json:"alert_id,omitempty"`
	RequestID string   `json:"request_id"`
}

// mappingWriter is the narrow store seam for mapping upserts. Keeping it
// separate from ExtendedStore avoids breaking narrow test doubles.
type mappingWriter interface {
	UpsertMapping(ctx context.Context, target *SyncTarget, expectedRowVersion int64) error
}

// UpsertMapping validates and persists one KB mapping. In real mode all four
// content types are mandatory and sync_confirmed + acknowledged are required;
// controlled names and missing confirmation are compliance denies (40301).
func (s *ServiceImpl) UpsertMapping(ctx context.Context, req *MappingUpsertRequest) (*MappingUpsertResult, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil mapping request", ErrInvalidParam)
	}
	if err := ValidateSourceType(req.SourceType); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.KBID) == "" ||
		strings.TrimSpace(req.SpaceID) == "" || strings.TrimSpace(req.ParentEntryID) == "" {
		return nil, fmt.Errorf("%w: kb_id/space_id/parent_entry_id required", ErrInvalidParam)
	}
	mappingID := strings.TrimSpace(req.MappingID)
	if mappingID == "" {
		canonical := fmt.Sprintf("%d|%s|%s", req.TenantID, req.KBID, req.SourceType)
		sum := sha256.Sum256([]byte(canonical))
		mappingID = "kb-" + hex.EncodeToString(sum[:8])
	}
	basis := strings.TrimSpace(req.Basis)
	if basis == "" {
		basis = strings.TrimSpace(req.ComplianceBasis)
	}
	reviewer := strings.TrimSpace(req.Reviewer)
	if reviewer == "" {
		reviewer = strings.TrimSpace(req.ComplianceConfirmedBy)
	}
	ack := req.Acknowledged || req.ComplianceSecondConfirm
	conclusion := strings.ToLower(strings.TrimSpace(req.ComplianceConclusion))
	target := SyncTarget{
		MappingID: mappingID, SourceType: req.SourceType, TenantID: req.TenantID,
		KBID: req.KBID, KBName: req.KBName, SpaceID: req.SpaceID, ParentEntryID: req.ParentEntryID,
		ContentTypes:  append([]ContentType(nil), req.ContentTypes...),
		SyncConfirmed: req.SyncConfirmed, Enabled: true,
		SyncConfirmedAck: ack, SyncConfirmedBy: reviewer,
		SyncConfirmedAt:  strings.TrimSpace(req.ComplianceConfirmedAt),
		SyncConfirmBasis: basis, ComplianceConclusion: conclusion,
		CL02Signed: req.CL02Signed,
		// ClassificationPath is a field-path override, not free-text basis.
		// Leave empty so the default custom_metadata.classification is used.
		ClassificationPath: "",
	}
	if s.sensitivity != nil && req.SourceType == SourceKBDocument {
		_, allowed, reason, sErr := s.sensitivity.CheckKB(ctx, req.KBID)
		if sErr != nil || !allowed {
			if reason == "" {
				reason = "knowledge base sensitivity forbids Lexiang sync"
			}
			return nil, fmt.Errorf("%w: %s", ErrComplianceDenied, reason)
		}
	}
	if s.mode.Effective == ModeReal {
		if !AllContentTypesSelected(target.ContentTypes) {
			return nil, fmt.Errorf("%w: real mode requires all four content_types", ErrInvalidParam)
		}
		controlledConclusion := conclusion == "controlled" || conclusion == "restricted" || conclusion == "受控"
		if !target.SyncConfirmed || !ack || controlledConclusion ||
			containsControlledMarker(req.KBName) || containsControlledMarker(basis) {
			return nil, ErrComplianceDenied
		}
	}
	if err := validateConfiguredTarget(target); err != nil {
		return nil, err
	}
	writer, ok := s.store.(mappingWriter)
	if !ok {
		return nil, fmt.Errorf("%w: store does not support mapping upsert", ErrInvalidParam)
	}
	if err := writer.UpsertMapping(ctx, &target, req.RowVersion); err != nil {
		return nil, err
	}
	return &MappingUpsertResult{Mapping: target, RowVersion: target.RowVersion,
		State: string(StateSynced), RequestID: requestID(ctx)}, nil
}

// ReplayDeadLetters moves only state='dead' jobs back to pending.
func (s *ServiceImpl) ReplayDeadLetters(ctx context.Context, req *ReplayDeadRequest) (*ReplayDeadResult, error) {
	if req == nil {
		return nil, fmt.Errorf("%w: nil replay request", ErrInvalidParam)
	}
	if strings.TrimSpace(req.JobID) == "" && strings.TrimSpace(req.SourceID) == "" {
		return nil, fmt.Errorf("%w: job_id or source_id required", ErrInvalidParam)
	}
	if req.SourceType != "" {
		if err := ValidateSourceType(req.SourceType); err != nil {
			return nil, err
		}
	}
	extended, ok := s.store.(ExtendedStore)
	if !ok {
		return nil, fmt.Errorf("%w: replay requires ExtendedStore", ErrInvalidParam)
	}
	jobs, err := extended.ListJobsByState(ctx, []State{StateDead}, defaultReplayBatch)
	if err != nil {
		return nil, err
	}
	replayed := 0
	for i := range jobs {
		job := &jobs[i]
		if req.JobID != "" && job.JobID != req.JobID {
			continue
		}
		if req.SourceID != "" && job.SourceID != req.SourceID {
			continue
		}
		if req.SourceType != "" && job.SourceType != req.SourceType {
			continue
		}
		if err := extended.UpdateJobRetry(ctx, job.JobID, StatePending, ""); err != nil {
			return nil, err
		}
		replayed++
	}
	if replayed == 0 {
		return nil, fmt.Errorf("%w: no dead job matched", ErrJobNotFound)
	}
	return &ReplayDeadResult{Accepted: true, Replayed: replayed,
		State: string(StatePending), RequestID: requestID(ctx)}, nil
}

// DecideBlocked applies a compliance review decision to a blocked/denied job.
// deny writes the three-piece deny evidence (state=denied + deny audit with
// decision=deny + alert id); allow returns the job to pending.
func (s *ServiceImpl) DecideBlocked(ctx context.Context, req *DecideBlockedRequest) (*DecideBlockedResult, error) {
	if req == nil || strings.TrimSpace(req.JobID) == "" {
		return nil, fmt.Errorf("%w: job_id required", ErrInvalidParam)
	}
	if req.Decision != DecisionAllow && req.Decision != DecisionDeny {
		return nil, fmt.Errorf("%w: decision must be allow or deny", ErrInvalidParam)
	}
	extended, ok := s.store.(ExtendedStore)
	if !ok {
		return nil, fmt.Errorf("%w: review requires ExtendedStore", ErrInvalidParam)
	}
	jobs, err := extended.ListJobsByState(ctx, []State{StateBlocked, StateDenied}, defaultReplayBatch)
	if err != nil {
		return nil, err
	}
	var found *SyncJob
	for i := range jobs {
		if jobs[i].JobID == req.JobID {
			cp := jobs[i]
			found = &cp
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("%w: job %s", ErrJobNotFound, req.JobID)
	}
	out := &DecideBlockedResult{JobID: req.JobID, Decision: req.Decision, RequestID: requestID(ctx)}
	if req.Decision == DecisionAllow {
		if err := extended.UpdateJobRetry(ctx, req.JobID, StatePending, ""); err != nil {
			return nil, err
		}
		out.State = string(StatePending)
		return out, nil
	}
	found.Decision = DecisionDeny
	found.State = StateDenied
	found.Result = ResultDenied
	audit := s.newAuditRecord(AuditActionSyncDenied, found, DecisionDeny,
		ResultDenied, StateDenied, "blocked review denied: "+strings.TrimSpace(req.Basis))
	s.record(ctx, audit)
	if err := extended.UpdateJobRetry(ctx, req.JobID, StateDenied, "COMPLIANCE_REVIEW_DENY"); err != nil {
		return nil, err
	}
	out.State = string(StateDenied)
	out.AlertID = audit.AlertID
	if out.AlertID == "" {
		return nil, fmt.Errorf("%w: deny evidence missing alert id", ErrWALFailed)
	}
	return out, nil
}
