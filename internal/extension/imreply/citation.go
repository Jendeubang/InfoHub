// Package imreply renders WeKnora citation tags into IM-readable text and
// splits over-long replies (SPEC-CH-02/MD-05, T-03).
//
// Additive-only (ADR-006): extension package wired via an optional setter;
// upstream cleanIMContent behavior is unchanged when no renderer is set.
package imreply

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	kbTagRe  = regexp.MustCompile(`<kb\s+([^>]*?)\s*/?>`)
	webTagRe = regexp.MustCompile(`<web\s+([^>]*?)\s*/?>`)
	attrRe   = regexp.MustCompile(`([a-zA-Z_]+)="([^"]*)"`)
)

// Renderer converts model-protocol citation tags into inline readable sources.
type Renderer struct{}

func NewRenderer() *Renderer { return &Renderer{} }

// RenderCitations replaces <kb doc="..."/> with "【来源：...】" and
// <web url="..." title="..."/> with a compact source mark. Idempotent:
// plain text without tags is returned unchanged.
func (r *Renderer) RenderCitations(s string) string {
	if s == "" || (!strings.Contains(s, "<kb") && !strings.Contains(s, "<web")) {
		return s
	}
	s = kbTagRe.ReplaceAllStringFunc(s, func(tag string) string {
		attrs := parseAttrs(kbTagRe.FindStringSubmatch(tag)[1])
		doc := attrs["doc"]
		if doc == "" {
			return ""
		}
		return "【来源：" + formatDocLabel(doc) + "】"
	})
	s = webTagRe.ReplaceAllStringFunc(s, func(tag string) string {
		attrs := parseAttrs(webTagRe.FindStringSubmatch(tag)[1])
		title := attrs["title"]
		if title == "" {
			title = attrs["url"]
		}
		if title == "" {
			return ""
		}
		return "【来源：" + title + "】"
	})
	return s
}

func parseAttrs(raw string) map[string]string {
	out := make(map[string]string)
	for _, m := range attrRe.FindAllStringSubmatch(raw, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// formatDocLabel extracts doc_no / version / effective date from a filename
// like "WI-QA-012_A1_20260101_外观不良判定标准.md" -> "WI-QA-012 A/1".
// Falls back to the raw name when the convention doesn't match.
func formatDocLabel(doc string) string {
	name := doc
	if i := strings.LastIndexAny(name, `/\\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(name, ".md")

	// Convention: <doc_no>_<A#>_<YYYYMMDD>_<title>
	parts := strings.SplitN(name, "_", 4)
	if len(parts) >= 2 {
		docNo := parts[0]
		ver := parts[1]
		if strings.HasPrefix(strings.ToUpper(ver), "A") && len(ver) <= 3 {
			// A1 -> A/1
			label := docNo + " " + ver[:1] + "/" + ver[1:]
			if len(parts) >= 3 && len(parts[2]) == 8 && allDigits(parts[2]) {
				d := parts[2]
				label += "，" + d[:4] + "-" + d[4:6] + "-" + d[6:]
			}
			return fmt.Sprintf("%s", label)
		}
	}
	return name
}

func allDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(s) > 0
}
