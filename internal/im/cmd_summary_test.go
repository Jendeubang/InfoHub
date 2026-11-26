package im

import "testing"

func TestCommandRegistryParseNatural(t *testing.T) {
	registry := NewCommandRegistry()
	registry.Register(newSummaryCommand())

	cmd, args, ok := registry.ParseNatural("总结群聊 最近3天")
	if !ok {
		t.Fatal("natural command not matched")
	}
	if _, isSummary := cmd.(*SummaryCommand); !isSummary {
		t.Fatalf("command type = %T, want *SummaryCommand", cmd)
	}
	if len(args) != 1 || args[0] != "最近3天" {
		t.Fatalf("args = %v, want [最近3天]", args)
	}

	if _, _, ok := registry.ParseNatural("/summary 最近3天"); ok {
		t.Fatal("natural parser must not consume slash commands")
	}
}

func TestParseSummaryHours(t *testing.T) {
	tests := map[string]int{
		"总结群聊":         24,
		"总结群聊 今天":      24,
		"总结群聊 最近3天":    72,
		"总结群聊 最近 12 天": 168,
		"总结群聊 本周":      168,
	}
	for query, want := range tests {
		if got := parseSummaryHours(query); got != want {
			t.Errorf("parseSummaryHours(%q) = %d, want %d", query, got, want)
		}
	}
}
