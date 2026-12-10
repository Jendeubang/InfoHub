package intentfix

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestFastClassifyNonKB(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		wantIntent types.QueryIntent
		wantMatch  bool
	}{
		{name: "simple addition chinese", query: "1+1等于几？", wantIntent: types.IntentChitchat, wantMatch: true},
		{name: "simple addition no punct", query: "1+1等于几", wantIntent: types.IntentChitchat, wantMatch: true},
		{name: "pure expression", query: "1+1=?", wantIntent: types.IntentChitchat, wantMatch: true},
		{name: "chinese operator", query: "请问 25 乘以 4 等于多少？", wantIntent: types.IntentChitchat, wantMatch: true},
		{name: "parens arithmetic", query: "帮我算一下 (10 + 20) * 3", wantIntent: types.IntentChitchat, wantMatch: true},
		{name: "greeting zh", query: "你好！", wantIntent: types.IntentGreeting, wantMatch: true},
		{name: "greeting en", query: "Hello", wantIntent: types.IntentGreeting, wantMatch: true},
		{name: "thanks", query: "谢谢你", wantIntent: types.IntentGreeting, wantMatch: true},
		{name: "bot identity", query: "你是谁？", wantIntent: types.IntentChitchat, wantMatch: true},
		{name: "bot capability", query: "你能做什么", wantIntent: types.IntentChitchat, wantMatch: true},

		// 涉及知识库或业务的提问绝不能命中非知识库快路
		{name: "kb domain sop", query: "阻燃ABS的烘料温度是多少", wantIntent: "", wantMatch: false},
		{name: "kb domain with numbers", query: "1+1号产线的注塑工艺参数是多少", wantIntent: "", wantMatch: false},
		{name: "doc code", query: "CEO-009 制度怎么规定", wantIntent: "", wantMatch: false},
		{name: "group chat summary", query: "近一周群聊发生了什么", wantIntent: "", wantMatch: false},
		{name: "single word business", query: "出入口。", wantIntent: "", wantMatch: false},
		{name: "general knowledge left to LLM", query: "中国的首都是哪里", wantIntent: "", wantMatch: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotIntent, gotMatch := FastClassifyNonKB(tc.query)
			if gotMatch != tc.wantMatch || gotIntent != tc.wantIntent {
				t.Fatalf("FastClassifyNonKB(%q) = (%q, %v), want (%q, %v)",
					tc.query, gotIntent, gotMatch, tc.wantIntent, tc.wantMatch)
			}
		})
	}
}
