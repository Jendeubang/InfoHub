package lexiangsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// NormalizerImpl produces deterministic Markdown and a semantic SHA-256.
// It is stateless and safe for concurrent use.
type NormalizerImpl struct{}

// NewNormalizer creates the default normalizer.
func NewNormalizer() *NormalizerImpl { return &NormalizerImpl{} }

// NormalizeMarkdown canonicalizes line endings, per-line trailing whitespace,
// excessive blank lines and the trailing newline. No content is rewritten.
func NormalizeMarkdown(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	blankRun := 0
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		if line == "" {
			blankRun++
			if blankRun > 1 {
				continue
			}
		} else {
			blankRun = 0
		}
		out = append(out, line)
	}
	for len(out) > 0 && out[0] == "" {
		out = out[1:]
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// safeMetaKeys is an allowlist. Everything else (trace_id, timestamps,
// company_from, source IDs, versions, random collections) is dropped before
// the hash is computed.
var safeMetaKeys = map[string]bool{
	ControlLabelKey: true,
	"category":      true,
}

func normalizeMeta(src map[string]any) map[string]any {
	out := make(map[string]any)
	for key, value := range src {
		if !safeMetaKeys[key] {
			continue
		}
		switch v := value.(type) {
		case string:
			out[key] = strings.TrimSpace(v)
		case []string:
			cp := append([]string(nil), v...)
			sort.Strings(cp)
			out[key] = cp
		default:
			// Unsupported metadata types are not part of the semantic hash.
			continue
		}
	}
	return out
}

func stableRefs(src map[string]any) []string {
	refs := make([]string, 0, 2)
	if ref, ok := src["source_ref"].(string); ok && strings.TrimSpace(ref) != "" {
		refs = append(refs, strings.TrimSpace(ref))
	}
	if raw, ok := src["references"].([]string); ok {
		for _, r := range raw {
			if strings.TrimSpace(r) != "" {
				refs = append(refs, strings.TrimSpace(r))
			}
		}
	}
	sort.Strings(refs)
	return refs
}

// Normalize implements Normalizer.
func (n *NormalizerImpl) Normalize(_ context.Context, rec *SourceRecord, target SyncTarget) (*SyncPayload, string, error) {
	if rec == nil {
		return nil, "", fmt.Errorf("%w: nil source record", ErrInvalidParam)
	}
	if err := ValidateSourceType(rec.SourceType); err != nil {
		return nil, "", err
	}
	if err := validateRuntimeTarget(target); err != nil {
		return nil, "", err
	}
	payload := &SyncPayload{
		SourceType: rec.SourceType,
		SourceID:   rec.SourceID,
		SourceVer:  rec.Version,
		Title:      strings.TrimSpace(rec.Title),
		Markdown:   NormalizeMarkdown(rec.Body),
		References: stableRefs(rec.Metadata),
		Meta:       normalizeMeta(rec.Metadata),
		Target:     target,
		Policy:     FixedConflictPolicy,
	}
	return payload, SemanticHash(payload), nil
}

// SemanticHash hashes only the semantic content of the payload. It deliberately
// reads no ID, version, timestamp, company_from or trace field, and serializes
// maps in sorted key order so Go map iteration cannot change the result.
func SemanticHash(p *SyncPayload) string {
	if p == nil {
		return ""
	}
	// Sort a copy: random incoming collection order must never change the hash.
	refs := append([]string(nil), p.References...)
	sort.Strings(refs)
	metaKeys := make([]string, 0, len(p.Meta))
	for k := range p.Meta {
		metaKeys = append(metaKeys, k)
	}
	sort.Strings(metaKeys)
	metaParts := make([]string, 0, len(metaKeys))
	for _, k := range metaKeys {
		switch v := p.Meta[k].(type) {
		case []string:
			metaParts = append(metaParts, k+"="+strings.Join(v, "\x1f"))
		default:
			metaParts = append(metaParts, fmt.Sprintf("%s=%v", k, v))
		}
	}
	canonical := strings.Join([]string{
		"source_type=" + string(p.SourceType),
		"title=" + p.Title,
		"markdown=" + p.Markdown,
		"refs=" + strings.Join(refs, "\x1f"),
		"meta=" + strings.Join(metaParts, "\x1e"),
		"policy=" + p.Policy,
		"mapping=" + p.Target.MappingID,
	}, "\n")
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}
