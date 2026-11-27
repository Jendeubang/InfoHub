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

func TestParseSummaryArgs(t *testing.T) {
	tests := []struct {
		args      []string
		groupName string
		hours     int
	}{
		{[]string{"最近3天"}, "", 72},
		{[]string{"邦邦技术有限公司"}, "邦邦技术有限公司", 24},
		{[]string{"邦邦技术有限公司", "最近3天"}, "邦邦技术有限公司", 72},
		{[]string{"邦邦技术有限公司", "本周"}, "邦邦技术有限公司", 168},
		{[]string{"邦邦技术有限公司", "最近一周"}, "邦邦技术有限公司", 168},
		{[]string{"邦邦技术有限公司", "最近三天"}, "邦邦技术有限公司", 72},
	}
	for _, tc := range tests {
		groupName, hours := parseSummaryArgs(tc.args)
		if groupName != tc.groupName || hours != tc.hours {
			t.Errorf("parseSummaryArgs(%v) = (%q,%d), want (%q,%d)",
				tc.args, groupName, hours, tc.groupName, tc.hours)
		}
	}
}

func TestParseSummaryHours(t *testing.T) {
	tests := map[string]int{
		"总结群聊":         24,
		"总结群聊 今天":      24,
		"总结群聊 最近3天":    72,
		"总结群聊 最近 12 天": 168,
		"总结群聊 本周":      168,
		"总结群聊 最近一周":    168,
		"总结群聊 最近2周":    168,
		"总结群聊 最近三天":    72,
		"总结群聊 昨天":      24,
	}
	for query, want := range tests {
		if got := parseSummaryHours(query); got != want {
			t.Errorf("parseSummaryHours(%q) = %d, want %d", query, got, want)
		}
	}
}
