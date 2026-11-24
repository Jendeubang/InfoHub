// Package imreply 把 WeKnora 引用标签渲染为 IM 可读文本，
// 并处理超长回复（SPEC-CH-02/MD-05，T-03）。
//
// 纯增量（ADR-006）：扩展包经可选 setter 接入；
// 未设置渲染器时上游 cleanIMContent 行为不变。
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

// Renderer 把模型协议的引用标签转为行内可读来源。
type Renderer struct{}

func NewRenderer() *Renderer { return &Renderer{} }

// RenderCitations 把 <kb doc="..."/> 替换为 "【来源：...】"，
// 把 <web url="..." title="..."/> 替换为精简来源标记。幂等：
// 没有标签的纯文本原样返回。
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

// formatDocLabel 从文件名提取 doc_no / 版本 / 生效日期，
// 如 "WI-QA-012_A1_20260101_外观不良判定标准.md" → "WI-QA-012 A/1"。
// 不符合命名约定时回退为原始文件名。
func formatDocLabel(doc string) string {
	name := doc
	if i := strings.LastIndexAny(name, `/\\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(name, ".md")

	// 命名约定：<doc_no>_<A#>_<YYYYMMDD>_<title>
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
