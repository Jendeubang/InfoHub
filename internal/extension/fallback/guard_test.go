package fallback

import (
	"context"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestNeedsFallback(t *testing.T) {
	g := NewGuard()
	cases := []struct {
		answer      string
		citations   int
		alreadyFb   bool
		hasImage    bool
		want        bool
	}{
		{"根据行业通用标准，飞边应小于0.1mm", 0, false, false, true}, // no evidence -> guard
		{"A级面>0.05mm判不良", 1, false, false, false},            // cited -> keep
		{"", 0, false, false, false},                              // empty handled elsewhere
		{"已有兜底文本", 0, true, false, false},                    // don't double-fallback
		{"短", 0, false, false, false},                            // below min runes
		{"阻燃ABS密度1.01~1.2", 0, false, true, false},            // image evidence -> keep
	}
	for _, c := range cases {
		got := g.NeedsFallback(c.answer, c.citations, c.alreadyFb, c.hasImage)
		if got != c.want {
			t.Errorf("NeedsFallback(%q, %d, %v, %v) = %v want %v", c.answer, c.citations, c.alreadyFb, c.hasImage, got, c.want)
		}
	}
}

func TestReplace(t *testing.T) {
	g := NewGuard()
	got, changed := g.Replace("行业通用标准说应该0.1mm", 0, false, false)
	if !changed || got != NoEvidenceReply {
		t.Errorf("should replace: %q changed=%v", got, changed)
	}
	keep := "有引用的答案"
	got, changed = g.Replace(keep, 2, false, false)
	if changed || got != keep {
		t.Errorf("cited answer should be kept: %q changed=%v", got, changed)
	}
	// 图片证据场景：无知识库引用也必须保留答案
	imageAns := "根据表格，阻燃ABS密度为1.01~1.2"
	got, changed = g.Replace(imageAns, 0, false, true)
	if changed || got != imageAns {
		t.Errorf("image-backed answer should be kept: %q changed=%v", got, changed)
	}
}

func TestDegradeFileSearch(t *testing.T) {
	refs := types.References{
		&types.SearchResult{KnowledgeTitle: "WI-QA-012 A/1", Content: "A级面飞边高度>0.05mm判不良"},
		&types.SearchResult{KnowledgeTitle: "WI-PE-021 A/2", Content: "ABS料筒温度180℃"},
	}
	got, ok := DegradeFileSearch(context.DeadlineExceeded, refs, 5)
	if !ok || !strings.Contains(got, FileSearchReply) || !strings.Contains(got, "WI-QA-012") || !strings.Contains(got, "0.05mm") {
		t.Errorf("file-search degrade wrong: %q ok=%v", got, ok)
	}
	if _, ok := DegradeFileSearch(nil, refs, 5); ok {
		t.Error("nil error should not degrade")
	}
}

func TestDegradeWithRefs(t *testing.T) {
	got, ok := DegradeWithRefs(context.DeadlineExceeded, []string{"A级面>0.05mm判不良", "B级面>0.10mm"}, 2)
	if !ok || !strings.Contains(got, "超时") || !strings.Contains(got, "A级面") {
		t.Errorf("degrade reply wrong: %q ok=%v", got, ok)
	}
	if _, ok := DegradeWithRefs(nil, []string{"x"}, 2); ok {
		t.Error("nil error should not degrade")
	}
	if _, ok := DegradeWithRefs(context.DeadlineExceeded, nil, 2); ok {
		t.Error("no refs should not degrade")
	}
	// 验证中文截断不会破坏 UTF-8 编码。
	longZH := strings.Repeat("工艺", 200)
	gotZH, ok := DegradeWithRefs(context.DeadlineExceeded, []string{longZH}, 1)
	if !ok || !strings.HasSuffix(gotZH, "…") {
		t.Fatalf("utf8 truncate failed: %q", gotZH)
	}
	// 验证 WEKNORA_FALLBACK_CONTACT 环境变量覆盖生效。
	t.Setenv("WEKNORA_FALLBACK_CONTACT", "IT支持中心")
	g := NewGuard()
	gotCustom, changed := g.Replace("未经证实的外部经验参数说明", 0, false, false)
	if !changed || !strings.Contains(gotCustom, "IT支持中心") {
		t.Fatalf("custom contact not applied: %q changed=%v", gotCustom, changed)
	}
}
