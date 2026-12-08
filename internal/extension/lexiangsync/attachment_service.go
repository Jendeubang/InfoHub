package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// syncAttachments uploads every accepted attachment of rec and persists one
// sync_attachment row per source attachment. It is fail-closed:
//   - FormatReject (metadata gate, byte size, or read-time size) -> row
//     skipped, result ”, no deny, no upload;
//   - upstream/tool failure (50301) -> row failed and a wrapped technical
//     error, so the whole job becomes failed/dead and never synced(partial);
//   - success -> row synced with file_hash and target_file_id.
//
// It returns the attachment section ContentResult; a nil result means the
// legacy metadata-only path (no uploader configured) and no change.
func (s *ServiceImpl) syncAttachments(ctx context.Context, rec *SourceRecord,
	payload *SyncPayload, job *SyncJob, entryID string) (*ContentResult, error) {
	if s.attachments == nil || s.attachmentReader == nil || rec == nil {
		return nil, nil
	}
	if len(rec.AttachmentRefs) == 0 {
		return nil, nil
	}
	accepted, rejected, err := NewAttachmentGate().Validate(ctx, rec.AttachmentRefs)
	if err != nil {
		return nil, fmt.Errorf("%w: attachment gate failed", ErrUpstreamUnavailable)
	}

	tenantID := rec.TenantID
	if tenantID == 0 && rec.Metadata != nil {
		tenantID = payload.TenantID
	}
	sourceID := rec.SourceID
	sType := rec.SourceType
	pageKey := payload.PageKey

	anyFailed := false
	anySkipped := false
	anySynced := false

	// Rejected by metadata gate: skipped, never denied, no upload call.
	for _, ref := range rejected {
		anySkipped = true
		s.persistAttachment(ctx, tenantID, rec, payload, ref, &AttachmentRecord{
			TenantID: tenantID, KBID: rec.KBID, SourceType: sType, SourceID: sourceID,
			AttachmentID: attachmentID(ref), Position: attachmentPosition(rec, ref),
			MappingID: payload.Target.MappingID, PageKey: pageKey,
			FileName: ref.Name, FileType: strings.ToLower(filepath.Ext(ref.Name)),
			FileSize: ref.SizeBytes, State: StateSkipped, Result: ResultNone,
			LastError: ReasonFormatReject,
		}, job)
	}

	// Tool discovery once per batch. Failure is 50301 for the whole batch.
	if len(accepted) > 0 {
		if err := s.attachments.EnsureTools(ctx); err != nil {
			anyFailed = true
			for _, ref := range accepted {
				s.persistAttachment(ctx, tenantID, rec, payload, ref, &AttachmentRecord{
					TenantID: tenantID, KBID: rec.KBID, SourceType: sType, SourceID: sourceID,
					AttachmentID: attachmentID(ref), Position: attachmentPosition(rec, ref),
					MappingID: payload.Target.MappingID, PageKey: pageKey,
					FileName: ref.Name, FileType: strings.ToLower(filepath.Ext(ref.Name)),
					FileSize: ref.SizeBytes, State: StateFailed, Result: ResultFailed,
					LastError: sanitizeError(err),
				}, job)
			}
			return attachmentSectionResult(anyFailed, anySkipped, anySynced, "", ""),
				fmt.Errorf("%w: attachment tools discovery failed", ErrUpstreamUnavailable)
		}
	}

	for _, ref := range accepted {
		data, readErr := s.attachmentReader.ReadBytes(ctx, tenantID, ref.SourceRef)
		if readErr != nil {
			if errors.Is(readErr, ErrFormatReject) {
				anySkipped = true
				s.persistAttachment(ctx, tenantID, rec, payload, ref, &AttachmentRecord{
					TenantID: tenantID, KBID: rec.KBID, SourceType: sType, SourceID: sourceID,
					AttachmentID: attachmentID(ref), Position: attachmentPosition(rec, ref),
					MappingID: payload.Target.MappingID, PageKey: pageKey,
					FileName: ref.Name, FileType: strings.ToLower(filepath.Ext(ref.Name)),
					FileSize: ref.SizeBytes, State: StateSkipped, Result: ResultNone,
					LastError: ReasonFormatReject,
				}, job)
				continue
			}
			anyFailed = true
			s.persistAttachment(ctx, tenantID, rec, payload, ref, &AttachmentRecord{
				TenantID: tenantID, KBID: rec.KBID, SourceType: sType, SourceID: sourceID,
				AttachmentID: attachmentID(ref), Position: attachmentPosition(rec, ref),
				MappingID: payload.Target.MappingID, PageKey: pageKey,
				FileName: ref.Name, FileType: strings.ToLower(filepath.Ext(ref.Name)),
				FileSize: ref.SizeBytes, State: StateFailed, Result: ResultFailed,
				LastError: sanitizeError(readErr),
			}, job)
			return attachmentSectionResult(anyFailed, anySkipped, anySynced, "", ""),
				fmt.Errorf("%w: attachment bytes read failed", ErrUpstreamUnavailable)
		}

		fileHash := attachmentFileHash(data)
		ext := strings.ToLower(filepath.Ext(ref.Name))
		actualSize := int64(len(data))
		if !allowedAttachmentExt[ext] || actualSize < 0 || actualSize > MaxAttachmentBytes {
			anySkipped = true
			s.persistAttachment(ctx, tenantID, rec, payload, ref, &AttachmentRecord{
				TenantID: tenantID, KBID: rec.KBID, SourceType: sType, SourceID: sourceID,
				AttachmentID: attachmentID(ref), Position: attachmentPosition(rec, ref),
				MappingID: payload.Target.MappingID, PageKey: pageKey,
				FileName: ref.Name, FileType: ext, FileSize: actualSize, FileHash: fileHash,
				State: StateSkipped, Result: ResultNone, LastError: ReasonFormatReject,
			}, job)
			continue
		}

		key := attachmentID(ref)
		var existing *AttachmentRecord
		if s.attachmentStore != nil {
			existing, err = s.attachmentStore.GetAttachment(ctx, tenantID, sType, sourceID, key)
			if err != nil {
				anyFailed = true
				s.persistAttachment(ctx, tenantID, rec, payload, ref, &AttachmentRecord{
					TenantID: tenantID, KBID: rec.KBID, SourceType: sType, SourceID: sourceID,
					AttachmentID: key, Position: attachmentPosition(rec, ref),
					MappingID: payload.Target.MappingID, PageKey: pageKey,
					FileName: ref.Name, FileType: ext, FileSize: actualSize, FileHash: fileHash,
					State: StateFailed, Result: ResultFailed, LastError: sanitizeError(err),
				}, job)
				return attachmentSectionResult(anyFailed, anySkipped, anySynced, "", ""),
					fmt.Errorf("%w: attachment store read failed", ErrUpstreamUnavailable)
			}
		}

		// Dedup: same source attachment + same source bytes + confirmed file id
		// reuses the remote file without another apply/PUT/commit round trip.
		if existing != nil && existing.State == StateSynced &&
			existing.FileHash == fileHash && existing.TargetFileID != "" {
			anySynced = true
			continue
		}

		req := &AttachmentUploadReq{
			Name: ref.Name, Ext: ext, MIMEType: mimeTypeForExt(ext),
			SizeBytes: actualSize, Bytes: data, ParentEntryID: entryID,
		}
		if existing != nil && existing.TargetFileID != "" {
			// Update mode: file_id is required and parent_entry_id must be the
			// file entry's own entry_id, not the parent page.
			req.TargetFileID = existing.TargetFileID
			req.UpdateEntryID = existing.TargetEntryID
		}
		uploaded, uploadErr := s.attachments.Upload(ctx, req)
		if uploadErr != nil || uploaded == nil || uploaded.TargetFileID == "" {
			anyFailed = true
			message := "attachment upload failed"
			if uploadErr != nil {
				message = sanitizeError(uploadErr)
			}
			s.persistAttachment(ctx, tenantID, rec, payload, ref, &AttachmentRecord{
				TenantID: tenantID, KBID: rec.KBID, SourceType: sType, SourceID: sourceID,
				AttachmentID: key, Position: attachmentPosition(rec, ref),
				MappingID: payload.Target.MappingID, PageKey: pageKey,
				FileName: ref.Name, FileType: ext, FileSize: actualSize, FileHash: fileHash,
				State: StateFailed, Result: ResultFailed, LastError: message,
			}, job)
			return attachmentSectionResult(anyFailed, anySkipped, anySynced, "", ""),
				fmt.Errorf("%w: %s", ErrUpstreamUnavailable, message)
		}
		anySynced = true
		s.persistAttachment(ctx, tenantID, rec, payload, ref, &AttachmentRecord{
			TenantID: tenantID, KBID: rec.KBID, SourceType: sType, SourceID: sourceID,
			AttachmentID: key, Position: attachmentPosition(rec, ref),
			MappingID: payload.Target.MappingID, PageKey: pageKey,
			TargetEntryID: uploaded.EntryID, TargetFileID: uploaded.TargetFileID,
			FileName: ref.Name, FileType: ext, FileSize: actualSize,
			FileHash: fileHash, TargetHash: uploaded.FileHash,
			State: StateSynced, Result: ResultSuccess, Decision: DecisionAllow,
			SourceVersion: payload.SourceVerString(), LastSyncAt: timeNowPtr(),
		}, job)
	}

	return attachmentSectionResult(anyFailed, anySkipped, anySynced, "", ""), nil
}

func (s *ServiceImpl) persistAttachment(ctx context.Context, tenantID uint64,
	rec *SourceRecord, payload *SyncPayload, ref AttachmentRef, rec2 *AttachmentRecord, job *SyncJob) {
	if s.attachmentStore == nil || rec2 == nil {
		return
	}
	if rec2.TenantID == 0 {
		rec2.TenantID = tenantID
	}
	if rec2.SourceType == "" {
		rec2.SourceType = rec.SourceType
	}
	if rec2.SourceID == "" {
		rec2.SourceID = rec.SourceID
	}
	if rec2.AttachmentID == "" {
		rec2.AttachmentID = attachmentID(ref)
	}
	if rec2.SourceVersion == "" {
		rec2.SourceVersion = payload.SourceVerString()
	}
	if rec2.Trigger == "" {
		rec2.Trigger = job.Trigger
	}
	_ = s.attachmentStore.UpsertAttachment(ctx, rec2)
}

func attachmentPosition(rec *SourceRecord, ref AttachmentRef) int {
	for i := range rec.AttachmentRefs {
		if rec.AttachmentRefs[i].Name == ref.Name && rec.AttachmentRefs[i].SourceRef == ref.SourceRef {
			return i
		}
	}
	return 0
}

// attachmentSectionResult maps attachment-level outcomes to the single
// attachment section result. Technical failure wins; otherwise any accepted
// upload keeps the section synced, and an all-rejected batch is skipped.
func attachmentSectionResult(failed, skipped, synced bool, entryID, hash string) *ContentResult {
	result := &ContentResult{Type: ContentTypeAttachment}
	switch {
	case failed:
		result.State, result.Result = StateFailed, ResultFailed
		result.Reason, result.ErrorCode = ReasonUpstreamFailure, "50301"
	case synced:
		result.State, result.Result = StateSynced, ResultSuccess
		result.TargetEntryID, result.TargetHash = entryID, hash
	default:
		result.State, result.Result, result.Reason = StateSkipped, ResultNone, ReasonFormatReject
		_ = skipped
	}
	return result
}

// mergeAttachmentResult replaces the attachment section in results with the
// upload-derived result. A nil upload result leaves the legacy path intact.
func mergeAttachmentResult(results []ContentResult, att *ContentResult) []ContentResult {
	if att == nil {
		return results
	}
	for i := range results {
		if results[i].Type == ContentTypeAttachment {
			results[i] = *att
			return results
		}
	}
	return append(results, *att)
}

// withAttachmentOutcome computes the section results including attachment
// upload. attErr is non-nil only for a technical (50301) failure.
func (s *ServiceImpl) withAttachmentOutcome(ctx context.Context, job *SyncJob,
	rec *SourceRecord, payload *SyncPayload, entryID string,
	started time.Time) ([]ContentResult, State, bool, error) {
	results, next, partial := s.outcome(payload, nil, "", entryID, job.TargetHash, started)
	if s.attachments == nil || s.attachmentReader == nil {
		return results, next, partial, nil
	}
	att, err := s.syncAttachments(ctx, rec, payload, job, entryID)
	results = mergeAttachmentResult(results, att)
	next, _, partial = decideOverall(results)
	return results, next, partial, err
}

func timeNowPtr() *time.Time {
	now := time.Now().UTC()
	return &now
}
