package lexiangsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// allowedAttachmentExt is the authoritative attachment whitelist. Uploading
// bytes is a later workstream, but metadata is validated here so a rejected
// file is classified as FormatReject (state=skipped, result="") and never
// reaches the writer or a deny decision.
var allowedAttachmentExt = map[string]bool{
	".txt": true, ".md": true, ".pdf": true, ".docx": true,
	".xlsx": true, ".png": true, ".jpg": true, ".jpeg": true,
}

// DefaultAttachmentGate enforces the whitelist and size ceiling.
type DefaultAttachmentGate struct{}

// NewAttachmentGate creates the default metadata gate.
func NewAttachmentGate() *DefaultAttachmentGate { return &DefaultAttachmentGate{} }

var _ AttachmentGate = (*DefaultAttachmentGate)(nil)

// Validate returns (accepted, rejected, nil). Invalid metadata is data, not
// an infrastructure error: it is reported through the rejected slice.
func (g *DefaultAttachmentGate) Validate(_ context.Context, refs []AttachmentRef) ([]AttachmentRef, []AttachmentRef, error) {
	accepted := make([]AttachmentRef, 0, len(refs))
	rejected := make([]AttachmentRef, 0)
	for _, ref := range refs {
		ext := strings.ToLower(filepath.Ext(ref.Name))
		switch {
		case strings.TrimSpace(ref.Name) == "":
			rejected = append(rejected, ref)
		case !allowedAttachmentExt[ext]:
			rejected = append(rejected, ref)
		case ref.SizeBytes < 0 || ref.SizeBytes > MaxAttachmentBytes:
			rejected = append(rejected, ref)
		default:
			ref.Ext = ext
			accepted = append(accepted, ref)
		}
	}
	return accepted, rejected, nil
}

// ContentComposerImpl is deterministic: the same SourceRecord always yields
// the same Markdown and the same v2 hash. No model call happens here.
type ContentComposerImpl struct {
	normalizer *NormalizerImpl
	attachment AttachmentGate
}

// NewContentComposer wires the composer with the default attachment gate.
func NewContentComposer() *ContentComposerImpl {
	return &ContentComposerImpl{normalizer: NewNormalizer(), attachment: NewAttachmentGate()}
}

// NewContentComposerWithGate is the injection seam used by tests.
func NewContentComposerWithGate(gate AttachmentGate) *ContentComposerImpl {
	c := NewContentComposer()
	if gate != nil {
		c.attachment = gate
	}
	return c
}

var _ ContentComposer = (*ContentComposerImpl)(nil)

// ParseFAQs accepts either FAQItem values or JSON blobs with question/answer
// keys (the shape used by chunk_type=faq). Unparseable entries are dropped
// deterministically rather than leaking raw JSON into the composed page.
func ParseFAQs(raw []string) []FAQItem {
	out := make([]FAQItem, 0, len(raw))
	for _, item := range raw {
		text := strings.TrimSpace(item)
		if text == "" {
			continue
		}
		var faq FAQItem
		if err := json.Unmarshal([]byte(text), &faq); err == nil {
			if strings.TrimSpace(faq.Question) != "" {
				out = append(out, FAQItem{
					Question: strings.TrimSpace(faq.Question),
					Answer:   strings.TrimSpace(faq.Answer),
				})
			}
			continue
		}
		// Plain-text FAQ chunks keep the "Q: ... / A: ..." shape.
		lines := strings.Split(text, "\n")
		var q, a string
		for _, line := range lines {
			line = strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(strings.ToUpper(line), "Q:"):
				q = strings.TrimSpace(line[2:])
			case strings.HasPrefix(strings.ToUpper(line), "A:"):
				a = strings.TrimSpace(line[2:])
			}
		}
		if q != "" {
			out = append(out, FAQItem{Question: q, Answer: a})
		}
	}
	return out
}

func sectionHash(markdown string) string {
	sum := sha256.Sum256([]byte(NormalizeMarkdown(markdown)))
	return hex.EncodeToString(sum[:])
}

func section(typeName ContentType, text string, present bool) ContentSection {
	normalized := NormalizeMarkdown(text)
	return ContentSection{
		Type: typeName, Markdown: normalized, Hash: sectionHash(normalized), Present: present,
	}
}

// Compose implements ContentComposer. Legacy v1 records keep the original
// single-body normalization so existing rows are never auto-overwritten by
// the v2 four-section semantics.
func (c *ContentComposerImpl) Compose(ctx context.Context, rec *SourceRecord, target SyncTarget) (*ComposeResult, error) {
	if rec == nil {
		return nil, fmt.Errorf("%w: nil source record", ErrInvalidParam)
	}
	if !rec.IsV2() {
		payload, hash, err := c.normalizer.Normalize(ctx, rec, target)
		if err != nil {
			return nil, err
		}
		payload.PayloadVersion = PayloadVersion
		return &ComposeResult{Payload: payload, Hash: hash, PayloadVersion: PayloadVersion}, nil
	}
	if err := ValidateSourceType(rec.SourceType); err != nil {
		return nil, err
	}
	if err := validateRuntimeTarget(target); err != nil {
		return nil, err
	}

	accepted, rejected, err := c.attachment.Validate(ctx, rec.AttachmentRefs)
	if err != nil {
		return nil, err
	}
	faqs := rec.FAQs
	if len(faqs) == 0 {
		faqs = ParseFAQs(stringsFromAny(rec.Metadata["faq_chunks"]))
	}
	faqLines := make([]string, 0, len(faqs))
	for _, item := range faqs {
		q := strings.TrimSpace(item.Question)
		a := strings.TrimSpace(item.Answer)
		if q == "" {
			continue
		}
		faqLines = append(faqLines, "- Q: "+q+"\n  A: "+a)
	}
	attachmentLines := make([]string, 0, len(accepted))
	for _, ref := range accepted {
		attachmentLines = append(attachmentLines, fmt.Sprintf("- %s (%s, %d bytes)",
			strings.TrimSpace(ref.Name), ref.Ext, ref.SizeBytes))
	}
	sort.Strings(attachmentLines)

	body := section(ContentTypeBody, rec.Body, strings.TrimSpace(rec.Body) != "")
	summary := section(ContentTypeSummary, rec.Summary, strings.TrimSpace(rec.Summary) != "")
	faq := section(ContentTypeFAQ, strings.Join(faqLines, "\n"), len(faqLines) > 0)
	attachment := section(ContentTypeAttachment, strings.Join(attachmentLines, "\n"), len(attachmentLines) > 0)

	// The canonical slice order stays body/summary/faq/attachment so the v2
	// hash and downstream section indexing remain stable. Rendering order is
	// applied separately in composeMarkdown.
	sections := []ContentSection{body, summary, faq, attachment}
	title := strings.TrimSpace(rec.Title)
	markdown := composeMarkdown(title, sections)
	tenantID := rec.TenantID
	if tenantID == 0 {
		tenantID = target.TenantID
	}
	kbID := rec.KBID
	if kbID == "" {
		kbID = target.KBID
	}
	payload := &SyncPayload{
		SourceType:     rec.SourceType,
		SourceID:       rec.SourceID,
		SourceVer:      rec.Version,
		Title:          title,
		Markdown:       markdown,
		References:     stableRefs(rec.Metadata),
		Meta:           normalizeMeta(rec.Metadata),
		Target:         target,
		Policy:         FixedConflictPolicy,
		PayloadVersion: PayloadVersionV2,
		TenantID:       tenantID,
		KBID:           kbID,
		PageKey:        PageKey(tenantID, kbID, rec.SourceType, rec.SourceID),
		Sections:       sections,
		Classification: rec.Classification,
	}
	// ComplianceGate.Check reads ControlLabelKey from payload.Meta. A v2
	// record carries its classification in custom_metadata (or the declared
	// field), so project the resolved classification into the label the gate
	// expects; otherwise a legitimate PUBLIC fixture is denied as unlabeled.
	declared := rec.Classification
	if declared == "" {
		if raw, ok := lookupPathValue(rec.Metadata, "custom_metadata"); ok {
			if value, found := lookupPathValue(raw, "classification"); found {
				if text, isText := value.(string); isText {
					declared = text
				}
			}
		}
	}
	payload.Meta[ControlLabelKey] = strings.ToLower(strings.TrimSpace(declared))
	for range rejected {
		payload.ContentResults = append(payload.ContentResults, ContentResult{
			Type: ContentTypeAttachment, State: StateSkipped, Result: ResultNone,
			Reason: ReasonFormatReject,
		})
	}
	hash := SemanticHashV2(payload)
	return &ComposeResult{Payload: payload, Hash: hash, PayloadVersion: PayloadVersionV2}, nil
}

// composeMarkdown renders the fixed heading order. It is the only place that
// decides the section order, so hash and rendered page cannot drift apart.
func composeMarkdown(title string, sections []ContentSection) string {
	var b strings.Builder
	b.WriteString("# " + title + "\n")
	headings := map[ContentType]string{
		ContentTypeSummary:    "## 摘要",
		ContentTypeBody:       "## 正文",
		ContentTypeFAQ:        "## FAQ",
		ContentTypeAttachment: "## 附件",
	}
	// Locked order: #标题 → ##摘要 → ##正文 → ##FAQ → ##附件.
	renderOrder := []ContentType{
		ContentTypeSummary, ContentTypeBody, ContentTypeFAQ, ContentTypeAttachment,
	}
	byType := make(map[ContentType]ContentSection, len(sections))
	for _, s := range sections {
		byType[s.Type] = s
	}
	for _, contentType := range renderOrder {
		s, ok := byType[contentType]
		if !ok {
			continue
		}
		heading, ok := headings[s.Type]
		if !ok {
			continue
		}
		b.WriteString("\n" + heading + "\n")
		if s.Markdown == "" {
			b.WriteString("（无内容）\n")
		} else {
			b.WriteString(NormalizeMarkdown(s.Markdown))
		}
	}
	return NormalizeMarkdown(b.String())
}

// SemanticHashV2 hashes the version marker, title and each section in the
// fixed order. IDs, versions, timestamps, credentials and company_from are
// deliberately excluded.
func SemanticHashV2(p *SyncPayload) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(PayloadVersionV2 + "\n")
	b.WriteString("title=" + p.Title + "\n")
	for _, s := range p.Sections {
		b.WriteString(string(s.Type) + "=" + s.Hash + "\n")
	}
	b.WriteString("policy=" + p.Policy + "\n")
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func stringsFromAny(value any) []string {
	switch v := value.(type) {
	case []string:
		return v
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	default:
		return nil
	}
}
