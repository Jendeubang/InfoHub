package fallback

import (
	"context"
	"strings"
	"testing"
)

func TestNeedsFallback(t *testing.T) {
	g := NewGuard()
	cases := []struct {
		answer     string
		citations  int
		alreadyFb  bool
		want       bool
	}{
		{"根据行业通用标准，飞边应小于0.1mm", 0, false, true}, // no evidence -> guard
		{"A级面>0.05mm判不良", 1, false, false},            // cited -> keep
		{"", 0, false, false},                              // empty handled elsewhere
		{"已有兜底文本", 0, true, false},                    // don't double-fallback
		{"短", 0, false, false},                            // below min runes
	}
	for _, c := range cases {
		got := g.NeedsFallback(c.answer, c.citations, c.alreadyFb)
		if got != c.want {
			t.Errorf("NeedsFallback(%q, %d, %v) = %v want %v", c.answer, c.citations, c.alreadyFb, got, c.want)
		}
	}
}

func TestReplace(t *testing.T) {
	g := NewGuard()
	got, changed := g.Replace("行业通用标准说应该0.1mm", 0, false)
	if !changed || got != NoEvidenceReply {
		t.Errorf("should replace: %q changed=%v", got, changed)
	}
	keep := "有引用的答案"
	got, changed = g.Replace(keep, 2, false)
	if changed || got != keep {
		t.Errorf("cited answer should be kept: %q changed=%v", got, changed)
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
}
