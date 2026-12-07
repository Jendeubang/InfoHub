package lexiangsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func v2FixtureRecord() *SourceRecord {
	return &SourceRecord{
		SourceType: SourceKBDocument, SourceID: "kb-v2-doc", Version: 7,
		Title: "V2 Document", TenantID: 42, KBID: "kb-alpha",
		Body: "Body text", Summary: "Summary text",
		FAQs: []FAQItem{{Question: "How?", Answer: "Like this."}},
		AttachmentRefs: []AttachmentRef{
			{Name: "notes.md", SizeBytes: 128},
			{Name: "malware.exe", SizeBytes: 128},
		},
		Classification: ClassificationPublic,
		Metadata: map[string]any{
			"custom_metadata": map[string]any{"classification": ClassificationPublic},
		},
	}
}

func TestComposeSectionOrderAndDeterminism(t *testing.T) {
	target, err := FixedTarget(SourceKBDocument)
	if err != nil {
		t.Fatal(err)
	}
	composer := NewContentComposer()
	first, err := composer.Compose(context.Background(), v2FixtureRecord(), target)
	if err != nil {
		t.Fatal(err)
	}
	second, err := composer.Compose(context.Background(), v2FixtureRecord(), target)
	if err != nil {
		t.Fatal(err)
	}
	if first.PayloadVersion != PayloadVersionV2 || first.Hash != second.Hash {
		t.Fatalf("v2 hash must be deterministic: %q vs %q", first.Hash, second.Hash)
	}
	md := first.Payload.Markdown
	order := []string{"# V2 Document", "## 摘要", "## 正文", "## FAQ", "## 附件"}
	last := -1
	for _, heading := range order {
		at := strings.Index(md, heading)
		if at <= last {
			t.Fatalf("heading %q missing or out of order in %q", heading, md)
		}
		last = at
	}
	if !strings.Contains(md, "Q: How?") || !strings.Contains(md, "A: Like this.") {
		t.Fatalf("FAQ question/answer missing: %q", md)
	}
	if !strings.Contains(md, "notes.md") || strings.Contains(md, "malware.exe") {
		t.Fatalf("attachment whitelist not applied: %q", md)
	}
	sections := first.Payload.Sections
	if len(sections) != 4 || sections[0].Type != ContentTypeBody ||
		sections[1].Type != ContentTypeSummary || sections[2].Type != ContentTypeFAQ ||
		sections[3].Type != ContentTypeAttachment {
		t.Fatalf("section order mismatch: %+v", sections)
	}
	if len(first.Payload.ContentResults) != 1 ||
		first.Payload.ContentResults[0].State != StateSkipped ||
		first.Payload.ContentResults[0].Reason != ReasonFormatReject {
		t.Fatalf("FormatReject must be skipped with reason: %+v", first.Payload.ContentResults)
	}
}

func TestSemanticHashV2ExcludesIDsAndVersion(t *testing.T) {
	target, err := FixedTarget(SourceKBDocument)
	if err != nil {
		t.Fatal(err)
	}
	a := v2FixtureRecord()
	b := v2FixtureRecord()
	b.SourceID = "other-id"
	b.Version = 999
	b.UpdatedAt = a.UpdatedAt.Add(1000000)
	composer := NewContentComposer()
	ca, err := composer.Compose(context.Background(), a, target)
	if err != nil {
		t.Fatal(err)
	}
	cb, err := composer.Compose(context.Background(), b, target)
	if err != nil {
		t.Fatal(err)
	}
	if ca.Hash != cb.Hash {
		t.Fatal("semantic v2 hash must ignore source id/version/timestamp")
	}
	if ca.Hash == SemanticHash(ca.Payload) {
		t.Fatal("v2 hash must differ from legacy v1 hash")
	}
	sum := sha256.Sum256([]byte(PayloadVersionV2 + "\n" +
		"title=" + ca.Payload.Title + "\n" +
		"body=" + ca.Payload.Sections[0].Hash + "\n" +
		"summary=" + ca.Payload.Sections[1].Hash + "\n" +
		"faq=" + ca.Payload.Sections[2].Hash + "\n" +
		"attachment=" + ca.Payload.Sections[3].Hash + "\n" +
		"policy=" + FixedConflictPolicy + "\n"))
	if ca.Hash != hex.EncodeToString(sum[:]) {
		t.Fatal("v2 hash does not match the documented canonical form")
	}
}

func TestPageKeyIsSHA256NotMD5(t *testing.T) {
	got := PageKey(42, "kb-alpha", SourceKBDocument, "kb-v2-doc")
	sum := sha256.Sum256([]byte("42|kb-alpha|kb_document|kb-v2-doc"))
	if got != hex.EncodeToString(sum[:]) {
		t.Fatalf("page_key = %s want %x", got, sum)
	}
	if len(got) != 64 || strings.ContainsAny(got, "-") {
		t.Fatalf("page_key must be raw hex SHA-256: %s", got)
	}
}

func TestParseFAQsFromChunkJSON(t *testing.T) {
	items := ParseFAQs([]string{
		`{"question":"Q1","answer":"A1"}`,
		`{"question":"Q2"}`,
		`Q: Q3
A: A3`,
		`not a faq`,
	})
	if len(items) != 3 || items[0].Question != "Q1" || items[0].Answer != "A1" ||
		items[1].Question != "Q2" || items[2].Question != "Q3" || items[2].Answer != "A3" {
		t.Fatalf("FAQ normalization mismatch: %+v", items)
	}
}

func TestAttachmentGateSizeAndExt(t *testing.T) {
	accepted, rejected, err := NewAttachmentGate().Validate(context.Background(), []AttachmentRef{
		{Name: "a.PDF", SizeBytes: MaxAttachmentBytes},
		{Name: "too-big.png", SizeBytes: MaxAttachmentBytes + 1},
		{Name: "no-ext", SizeBytes: 1},
		{Name: "ok.jpeg", SizeBytes: -1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(accepted) != 1 || accepted[0].Ext != ".pdf" {
		t.Fatalf("whitelist/size acceptance mismatch: %+v", accepted)
	}
	if len(rejected) != 3 {
		t.Fatalf("expected three FormatReject refs: %+v", rejected)
	}
}
