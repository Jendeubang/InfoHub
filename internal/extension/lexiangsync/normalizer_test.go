package lexiangsync

import (
	"context"
	"testing"
	"time"
)

func testRecord(version int64, body string, trace string) *SourceRecord {
	return &SourceRecord{
		SourceType: SourceKBDocument,
		SourceID:   "doc-public-001",
		Version:    version,
		Title:      "[QA-TEST] Public Document",
		Body:       body,
		UpdatedAt:  timeForTest(version),
		Metadata: map[string]any{
			ControlLabelKey: ComplianceLabelPublic,
			"trace_id":      trace,
			"company_from":  "731b1e4c9a9c11f1b7b2ea649dd4e079",
			"source_ref":    "fixture://kb_document/doc-public-001",
		},
	}
}

func timeForTest(day int64) time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(day))
}

func TestNormalizerHashExcludesVersionAndVolatileFields(t *testing.T) {
	n := NewNormalizer()
	target, _ := FixedTarget(SourceKBDocument)
	body := "[QA-TEST] Same body\r\nSecond line.   \n\n\nThird line."

	a, hashA, err := n.Normalize(context.Background(), testRecord(1, body, "trace-a"), target)
	if err != nil {
		t.Fatal(err)
	}
	b, hashB, err := n.Normalize(context.Background(), testRecord(99, body, "trace-b"), target)
	if err != nil {
		t.Fatal(err)
	}
	if hashA != hashB {
		t.Fatalf("hash changed across version/trace/timestamp: %s != %s", hashA, hashB)
	}
	if a.Markdown != "[QA-TEST] Same body\nSecond line.\n\nThird line.\n" {
		t.Fatalf("unexpected normalized markdown: %q", a.Markdown)
	}
	if _, ok := a.Meta["trace_id"]; ok {
		t.Fatal("trace_id must be excluded from the payload metadata")
	}
	if _, ok := a.Meta["company_from"]; ok {
		t.Fatal("company_from must be excluded from the payload metadata")
	}
	if a.SourceVer == b.SourceVer {
		t.Fatal("payload should still carry its own version for ordering checks")
	}
}

func TestNormalizerHashIncludesSemanticContent(t *testing.T) {
	n := NewNormalizer()
	target, _ := FixedTarget(SourceKBDocument)
	_, baseline, _ := n.Normalize(context.Background(), testRecord(1, "same body", "t"), target)

	changedBody := testRecord(1, "different body", "t")
	_, bodyHash, _ := n.Normalize(context.Background(), changedBody, target)
	if bodyHash == baseline {
		t.Fatal("body change must change the hash")
	}

	changedTitle := testRecord(1, "same body", "t")
	changedTitle.Title = "A different title"
	_, titleHash, _ := n.Normalize(context.Background(), changedTitle, target)
	if titleHash == baseline {
		t.Fatal("title change must change the hash")
	}

	changedRef := testRecord(1, "same body", "t")
	changedRef.Metadata["source_ref"] = "fixture://kb_document/another-ref"
	_, refHash, _ := n.Normalize(context.Background(), changedRef, target)
	if refHash == baseline {
		t.Fatal("stable reference change must change the hash")
	}
}

func TestNormalizerDeterministicMapOrder(t *testing.T) {
	target, _ := FixedTarget(SourceKBDocument)
	rec := testRecord(1, "body", "t")
	rec.Metadata["category"] = "public"
	h1 := SemanticHash(&SyncPayload{
		SourceType: rec.SourceType, Title: rec.Title, Markdown: NormalizeMarkdown(rec.Body),
		References: []string{"b", "a"}, Meta: map[string]any{"category": "public", ControlLabelKey: ComplianceLabelPublic},
		Target: target, Policy: FixedConflictPolicy,
	})
	h2 := SemanticHash(&SyncPayload{
		SourceType: rec.SourceType, Title: rec.Title, Markdown: NormalizeMarkdown(rec.Body),
		References: []string{"a", "b"}, Meta: map[string]any{ControlLabelKey: ComplianceLabelPublic, "category": "public"},
		Target: target, Policy: FixedConflictPolicy,
	})
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("semantic hash must be stable and sha256-length: %q vs %q", h1, h2)
	}
}

func TestNormalizerRejectsOutOfWhitelistTarget(t *testing.T) {
	n := NewNormalizer()
	_, _, err := n.Normalize(context.Background(), testRecord(1, "body", "t"), SyncTarget{
		MappingID: KBDocumentMappingID, SpaceID: FixedSpaceID, ParentEntryID: ArtifactParentID,
	})
	if err == nil {
		t.Fatal("mismatched target must be rejected")
	}
}
