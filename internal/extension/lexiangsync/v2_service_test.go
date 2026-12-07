package lexiangsync

import (
	"context"
	"testing"
)

// staticSource serves one v2 record for pipeline tests.
type staticSource struct {
	record *SourceRecord
}

func (s *staticSource) Read(_ context.Context, sType SourceType, sourceID string, _ int64) (*SourceRecord, error) {
	if s.record == nil {
		return nil, ErrSourceNotFound
	}
	cp := *s.record
	cp.SourceType, cp.SourceID = sType, sourceID
	return &cp, nil
}

func (s *staticSource) LatestVersion(_ context.Context, _ SourceType, _ string) (int64, error) {
	if s.record == nil {
		return 0, ErrSourceNotFound
	}
	return s.record.Version, nil
}

func v2Target(sType SourceType) SyncTarget {
	target, _ := FixedTarget(sType)
	return target
}

func newV2Service(t *testing.T, rec *SourceRecord, writer LexiangWriter, mode RuntimeMode,
	store *MemoryStore) (*ServiceImpl, *MemoryAuditSink) {
	t.Helper()
	audit := NewMemoryAuditSink()
	svc := NewService(store, &staticSource{record: rec}, NewNormalizer(),
		NewStaticGate(), writer, audit, WithRuntimeMode(mode))
	svc.Stop()
	return svc, audit
}

func enqueueV2(t *testing.T, svc *ServiceImpl, store *MemoryStore, sType SourceType, id string) (*SyncJob, *SyncState) {
	t.Helper()
	ctx := context.Background()
	result, err := svc.Enqueue(ctx, TriggerRequest{SourceType: sType, SourceID: id})
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range store.SnapshotJobs() {
		if job.JobID == result.JobID {
			cp := job
			if err := svc.ProcessOne(ctx, &cp); err != nil {
				t.Fatalf("ProcessOne: %v", err)
			}
			st, err := store.GetState(ctx, sType, id)
			if err != nil {
				t.Fatal(err)
			}
			return &cp, st
		}
	}
	t.Fatalf("job %s not found", result.JobID)
	return nil, nil
}

func TestV2CreateBuildsFourSectionsAndPartialResult(t *testing.T) {
	store := NewMemoryStore()
	target := v2Target(SourceKBDocument)
	store.SetMappings([]SyncTarget{target})
	rec := v2FixtureRecord()
	writer := NewFakeWriter()
	svc, audit := newV2Service(t, rec, writer, RuntimeMode{
		SourceMode: ModeReal, WriterMode: ModeReal, Effective: ModeReal,
	}, store)

	job, st := enqueueV2(t, svc, store, SourceKBDocument, rec.SourceID)
	if st.State != StateSynced || !st.Partial {
		t.Fatalf("v2 create with FormatReject must be synced(partial): %+v", st)
	}
	if len(st.ContentResults) != 4 {
		t.Fatalf("expected four content results: %+v", st.ContentResults)
	}
	byType := make(map[ContentType]ContentResult)
	for _, r := range st.ContentResults {
		byType[r.Type] = r
	}
	if byType[ContentTypeBody].State != StateSynced ||
		byType[ContentTypeSummary].State != StateSynced ||
		byType[ContentTypeFAQ].State != StateSynced {
		t.Fatalf("body/summary/faq must be synced: %+v", byType)
	}
	if byType[ContentTypeAttachment].State != StateSkipped ||
		byType[ContentTypeAttachment].Reason != ReasonFormatReject {
		t.Fatalf("FormatReject attachment must be skipped: %+v", byType[ContentTypeAttachment])
	}
	if len(audit.Records()) == 0 {
		t.Fatal("missing create audit")
	}
	calls := writer.Calls()
	if len(calls.Creates) != 1 || calls.Creates[0].Target.MappingID != KBDocumentMappingID {
		t.Fatalf("wrong writer calls: %+v", calls)
	}
	if job.PageKey != PageKey(rec.TenantID, rec.KBID, SourceKBDocument, rec.SourceID) {
		t.Fatalf("page key not propagated: %+v", job)
	}
}

func TestV2PureAttachmentNoBodyIsFailed(t *testing.T) {
	store := NewMemoryStore()
	store.SetMappings([]SyncTarget{v2Target(SourceKBDocument)})
	rec := v2FixtureRecord()
	rec.Body = ""
	rec.Summary = ""
	rec.FAQs = nil
	rec.AttachmentRefs = []AttachmentRef{{Name: "only.pdf", SizeBytes: 10}}
	writer := NewFakeWriter()
	svc, _ := newV2Service(t, rec, writer, RuntimeMode{Effective: ModeReal}, store)

	_, st := enqueueV2(t, svc, store, SourceKBDocument, rec.SourceID)
	if st.State != StateFailed || st.Partial {
		t.Fatalf("pure attachment with no body must fail, never partial: %+v", st)
	}
	for _, r := range st.ContentResults {
		if r.Type == ContentTypeBody && (r.State != StateSkipped || r.Reason != ReasonNoSourceArtifact) {
			t.Fatalf("missing body must be skipped: %+v", r)
		}
		if r.Type == ContentTypeAttachment && r.State != StateSynced {
			t.Fatalf("attachment item may still be synced: %+v", r)
		}
	}
	if calls := writer.Calls(); len(calls.Creates) != 1 {
		t.Fatalf("non-body sections still create the page: %+v", calls)
	}
}

func TestDecideOverallRules(t *testing.T) {
	cases := []struct {
		name       string
		results    []ContentResult
		wantState  State
		wantPartial bool
	}{
		{"body skipped", []ContentResult{
			{Type: ContentTypeBody, State: StateSkipped},
			{Type: ContentTypeAttachment, State: StateSynced},
		}, StateFailed, false},
		{"body denied", []ContentResult{
			{Type: ContentTypeBody, State: StateDenied},
		}, StateDenied, false},
		{"body synced partial", []ContentResult{
			{Type: ContentTypeBody, State: StateSynced},
			{Type: ContentTypeSummary, State: StateSkipped},
		}, StateSynced, true},
		{"50301 never partial", []ContentResult{
			{Type: ContentTypeBody, State: StateSynced},
			{Type: ContentTypeFAQ, State: StateFailed, ErrorCode: "50301"},
		}, StateFailed, false},
		{"full success", []ContentResult{
			{Type: ContentTypeBody, State: StateSynced},
			{Type: ContentTypeSummary, State: StateSynced},
		}, StateSynced, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, _, partial := decideOverall(tc.results)
			if state != tc.wantState || partial != tc.wantPartial {
				t.Fatalf("decideOverall = %s/%v want %s/%v", state, partial, tc.wantState, tc.wantPartial)
			}
		})
	}
}

func TestMappingUnconfirmedAndConflictDeny(t *testing.T) {
	ctx := context.Background()
	target := v2Target(SourceKBDocument)
	unconfirmed := target
	unconfirmed.SyncConfirmed = false
	conflict := target
	conflict.MappingID = "kb_document_second"

	for _, tc := range []struct {
		name     string
		mappings []SyncTarget
	}{
		{"unconfirmed", []SyncTarget{unconfirmed}},
		{"conflict", []SyncTarget{target, conflict}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			store.SetMappings(tc.mappings)
			rec := v2FixtureRecord()
			writer := NewFakeWriter()
			svc, audit := newV2Service(t, rec, writer,
				RuntimeMode{Effective: ModeReal}, store)
			_, st := enqueueV2(t, svc, store, SourceKBDocument, rec.SourceID)
			if st.State != StateDenied || st.Result != ResultDenied {
				t.Fatalf("mapping problem must deny: %+v", st)
			}
			var deny *AuditRecord
			for i := range audit.Records() {
				if audit.Records()[i].Action == AuditActionSyncDenied {
					cp := audit.Records()[i]
					deny = &cp
				}
			}
			if !hasDenyEvidence(st, deny) {
				t.Fatalf("mapping deny evidence missing: %+v", deny)
			}
			if calls := writer.Calls(); len(calls.Creates) != 0 || len(calls.Updates) != 0 || len(calls.Reads) != 0 {
				t.Fatalf("mapping deny must perform zero writer calls: %+v", calls)
			}
			mapping, err := svc.Mapping(ctx)
			if err != nil || mapping.RuntimeMode.Effective != ModeReal {
				t.Fatalf("mapping endpoint must expose runtime mode: %+v err=%v", mapping, err)
			}
		})
	}
}

func TestAllContentTypesRequiredInRealMode(t *testing.T) {
	if !AllContentTypesSelected([]ContentType{ContentTypeBody, ContentTypeSummary,
		ContentTypeFAQ, ContentTypeAttachment}) {
		t.Fatal("the full set must be accepted")
	}
	for _, subset := range [][]ContentType{
		{ContentTypeBody, ContentTypeSummary, ContentTypeFAQ},
		{ContentTypeBody, ContentTypeSummary, ContentTypeFAQ, ContentTypeBody},
		{ContentTypeBody, ContentTypeSummary, ContentTypeFAQ, "unknown"},
	} {
		if AllContentTypesSelected(subset) {
			t.Fatalf("subset/invalid set must be rejected: %v", subset)
		}
	}
}
