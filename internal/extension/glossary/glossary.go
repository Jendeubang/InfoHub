// Package glossary implements manufacturing-term query expansion (SPEC-MD-04,
// ADR-007, T-18). The dictionary is configuration data — applied as query
// rewriting + OR expansion BEFORE retrieval, never injected into the prompt.
package glossary

import "strings"

// Entry is one synonym group. Canonical is the term used in controlled docs;
// Aliases are shop-floor slang / English variants employees may type.
type Entry struct {
	Canonical string   `json:"canonical"`
	Aliases   []string `json:"aliases"`
}

// DefaultDictionary is the first manufacturing glossary. Extensible via YAML
// in a later iteration (T-18 follow-up); kept as data here to stay additive.
var DefaultDictionary = []Entry{
	{Canonical: "飞边", Aliases: []string{"毛刺", "披锋", "burr", "flash"}},
	{Canonical: "点检", Aliases: []string{"巡检", "日常检查", "daily check"}},
	{Canonical: "换型", Aliases: []string{"切换", "换模", "changeover"}},
	{Canonical: "缩水", Aliases: []string{"缩痕", "sink mark"}},
	{Canonical: "不合格品", Aliases: []string{"不良品", "defect"}},
}

// Match finds the entry whose canonical or alias appears in the query.
// Returns (canonical, matchedAlias, true) or ( "", "", false).
func Match(query string) (string, string, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	for _, e := range DefaultDictionary {
		all := append([]string{e.Canonical}, e.Aliases...)
		for _, term := range all {
			if term != "" && strings.Contains(q, strings.ToLower(term)) {
				return e.Canonical, term, true
			}
		}
	}
	return "", "", false
}

// Expand returns alternative query strings with matched slang replaced by the
// canonical term (OR-expansion at query level). E.g. "披锋高度" ->
// ["飞边高度", "毛刺高度"] — the retrieval engine then recalls documents
// written with any variant, without the LLM seeing the dictionary.
func Expand(query string, maxVariants int) []string {
	if maxVariants <= 0 {
		maxVariants = 4
	}
	canonical, matched, ok := Match(query)
	if !ok || strings.EqualFold(canonical, matched) {
		return nil // already using canonical term
	}
	q := strings.TrimSpace(query)
	out := make([]string, 0, maxVariants)
	// Variant 1: replace the matched slang with canonical.
	replaced := replaceFold(q, matched, canonical)
	if replaced != q {
		out = append(out, replaced)
	}
	// Variants 2..N: other aliases, for broader lexical recall.
	for _, e := range DefaultDictionary {
		if e.Canonical != canonical {
			continue
		}
		for _, alias := range e.Aliases {
			if len(out) >= maxVariants {
				break
			}
			if strings.EqualFold(alias, matched) {
				continue
			}
			v := replaceFold(q, matched, alias)
			if v != q {
				out = append(out, v)
			}
		}
	}
	return out
}

// replaceFold replaces the first case-insensitive occurrence of old with new.
func replaceFold(s, old, new string) string {
	i := strings.Index(strings.ToLower(s), strings.ToLower(old))
	if i < 0 {
		return s
	}
	return s[:i] + new + s[i+len(old):]
}
