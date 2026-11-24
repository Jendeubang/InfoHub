// Package glossary 实现制造业术语的 Query 扩展（SPEC-MD-04，
// ADR-007，T-18）。词典是配置数据——在检索前做 Query 改写与
// OR 扩展，绝不注入 prompt。
package glossary

import "strings"

// Entry 是一组同义词。Canonical 是受控文档中使用的规范词；
// Aliases 是一线员工可能输入的车间俗称 / 英文叫法。
type Entry struct {
	Canonical string   `json:"canonical"`
	Aliases   []string `json:"aliases"`
}

// DefaultDictionary 是首版制造业词表。后续可通过 YAML 扩展
// （T-18 后续）；目前作为数据内嵌以保持纯增量。
var DefaultDictionary = []Entry{
	{Canonical: "飞边", Aliases: []string{"毛刺", "披锋", "burr", "flash"}},
	{Canonical: "点检", Aliases: []string{"巡检", "日常检查", "daily check"}},
	{Canonical: "换型", Aliases: []string{"切换", "换模", "changeover"}},
	{Canonical: "缩水", Aliases: []string{"缩痕", "sink mark"}},
	{Canonical: "不合格品", Aliases: []string{"不良品", "defect"}},
}

// Match 查找规范词或别名出现在查询中的词条。
// 返回 (规范词, 命中的别名, true) 或 ("", "", false)。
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

// Expand 返回把命中的俗称替换为规范词的备选查询
// （Query 级 OR 扩展）。如 "披锋高度" →
// ["飞边高度", "毛刺高度"]——检索引擎据此召回任意写法的文档，
// 而 LLM 看不到词典。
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
	// 变体 1：把命中的俗称替换为规范词。
	replaced := replaceFold(q, matched, canonical)
	if replaced != q {
		out = append(out, replaced)
	}
	// 变体 2..N：其他别名，扩大字面召回。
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

// replaceFold 忽略大小写替换 old 的第一次出现。
func replaceFold(s, old, new string) string {
	i := strings.Index(strings.ToLower(s), strings.ToLower(old))
	if i < 0 {
		return s
	}
	return s[:i] + new + s[i+len(old):]
}
