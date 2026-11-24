package glossary

import "testing"

func TestMatch(t *testing.T) {
	cases := []struct {
		query, canonical, alias string
		ok                      bool
	}{
		{"披锋高度超过多少判不良", "飞边", "披锋", true},
		{"巡检发现异常怎么办", "点检", "巡检", true},
		{"换型标准时间", "换型", "换型", true}, // canonical itself
		{"飞边判定标准", "飞边", "飞边", true},
		{"今天天气怎么样", "", "", false},
	}
	for _, c := range cases {
		can, alias, ok := Match(c.query)
		if ok != c.ok || can != c.canonical || alias != c.alias {
			t.Errorf("%q: got (%q,%q,%v) want (%q,%q,%v)", c.query, can, alias, ok, c.canonical, c.alias, c.ok)
		}
	}
}

func TestExpand(t *testing.T) {
	got := Expand("披锋高度超过多少判不良", 3)
	if len(got) == 0 {
		t.Fatal("expected expansions for slang query")
	}
	// Must contain the canonical-term replacement.
	found := false
	for _, v := range got {
		if v == "飞边高度超过多少判不良" {
			found = true
		}
	}
	if !found {
		t.Errorf("canonical variant missing: %v", got)
	}

	// Already canonical -> no variants (avoid duplicate retrieval work).
	if v := Expand("飞边判定标准是什么", 3); len(v) != 0 {
		t.Errorf("canonical query should not expand: %v", v)
	}
}

func TestExpandChangeover(t *testing.T) {
	got := Expand("切换时间多久", 3)
	if len(got) == 0 || got[0] != "换型时间多久" {
		t.Errorf("changeover expansion wrong: %v", got)
	}
}
