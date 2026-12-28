// Package glossary 实现制造业与企业级术语的 Query 扩展（SPEC-MD-04，
// ADR-007，T-18）。词典是配置数据——在检索前做 Query 改写与
// BM25 关键词 OR 扩展，绝不注入 prompt。
package glossary

import "strings"

// Entry 是一组同义词。Canonical 是受控文档中使用的规范词；
// Aliases 是一线员工可能输入的车间俗称 / 英文叫法 / 口语表达。
type Entry struct {
	Canonical string   `json:"canonical"`
	Aliases   []string `json:"aliases"`
}

// DefaultDictionary 是内置制造业与企业知识中台通用词表。
// 租户可通过 tenant_glossary_terms 表叠加或覆盖自定义词条。
var DefaultDictionary = []Entry{
	{Canonical: "飞边", Aliases: []string{"毛刺", "披锋", "burr", "flash"}},
	{Canonical: "点检", Aliases: []string{"巡检", "日常检查", "daily check"}},
	{Canonical: "换型", Aliases: []string{"切换", "换模", "changeover"}},
	{Canonical: "缩水", Aliases: []string{"缩痕", "sink mark"}},
	{Canonical: "不合格品", Aliases: []string{"不良品", "defect"}},
	{Canonical: "经营驾驶舱", Aliases: []string{"老板看板", "ROI看板", "经营看板", "决策看板"}},
	{Canonical: "企业知识中台", Aliases: []string{"知识中台", "知识库平台", "InfoHub", "企业大脑"}},
	{Canonical: "AI落地三级台阶", Aliases: []string{"三级台阶", "AI转型路径", "三步走"}},
	{Canonical: "语义层与本体层", Aliases: []string{"语义层", "本体层", "知识本体", "ontology"}},
	{Canonical: "OEE", Aliases: []string{"设备综合效率", "开机效率", "稼动率"}},
}

// Match 查找规范词或别名出现在查询中的词条。
// 返回 (规范词, 命中的别名, true) 或 ("", "", false)。
func Match(query string) (string, string, bool) {
	return MatchWithEntries(query, DefaultDictionary)
}

// MatchWithEntries 在指定词表中查找第一个命中的词条。
func MatchWithEntries(query string, entries []Entry) (string, string, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return "", "", false
	}
	for _, e := range entries {
		all := make([]string, 0, len(e.Aliases)+1)
		all = append(all, e.Canonical)
		all = append(all, e.Aliases...)
		for _, term := range all {
			t := strings.TrimSpace(term)
			if t != "" && strings.Contains(q, strings.ToLower(t)) {
				return e.Canonical, t, true
			}
		}
	}
	return "", "", false
}

// Expand 返回把命中的俗称替换为规范词的备选查询（Query 级 OR 扩展）。
func Expand(query string, maxVariants int) []string {
	return ExpandWithEntries(query, DefaultDictionary, maxVariants)
}

// ExpandWithEntries 基于指定词表返回把命中的俗称替换为规范词与其它别名的备选查询。
func ExpandWithEntries(query string, entries []Entry, maxVariants int) []string {
	if maxVariants <= 0 {
		maxVariants = 4
	}
	canonical, matched, ok := MatchWithEntries(query, entries)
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
	for _, e := range entries {
		if e.Canonical != canonical {
			continue
		}
		for _, alias := range e.Aliases {
			if len(out) >= maxVariants {
				break
			}
			if strings.EqualFold(alias, matched) || strings.TrimSpace(alias) == "" {
				continue
			}
			v := replaceFold(q, matched, strings.TrimSpace(alias))
			if v != q {
				out = append(out, v)
			}
		}
	}
	return out
}

// ExtractSynonymTokens 提取查询中命中词表后的同义词补充词项（去重且不包含原查询中已存在的词），
// 供全渠道 BM25（ParadeDB `|||`）拼接扩展使用。
func ExtractSynonymTokens(query string, entries []Entry, maxTokens int) []string {
	if maxTokens <= 0 {
		maxTokens = 8
	}
	qLower := strings.ToLower(strings.TrimSpace(query))
	if qLower == "" {
		return nil
	}
	seen := make(map[string]struct{}, maxTokens)
	out := make([]string, 0, maxTokens)
	addToken := func(tok string) {
		t := strings.TrimSpace(tok)
		if t == "" || len(out) >= maxTokens {
			return
		}
		low := strings.ToLower(t)
		if strings.Contains(qLower, low) {
			return
		}
		if _, exists := seen[low]; exists {
			return
		}
		seen[low] = struct{}{}
		out = append(out, t)
	}
	for _, e := range entries {
		matched := false
		if strings.TrimSpace(e.Canonical) != "" && strings.Contains(qLower, strings.ToLower(strings.TrimSpace(e.Canonical))) {
			matched = true
		} else {
			for _, alias := range e.Aliases {
				a := strings.TrimSpace(alias)
				if a != "" && strings.Contains(qLower, strings.ToLower(a)) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		addToken(e.Canonical)
		for _, alias := range e.Aliases {
			addToken(alias)
			if len(out) >= maxTokens {
				return out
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
