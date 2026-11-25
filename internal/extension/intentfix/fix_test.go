package intentfix

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestCorrect(t *testing.T) {
	g := DefaultCorrector
	cases := []struct {
		name      string
		intent    types.QueryIntent
		query     string
		rewrite   string
		hasImages bool
		want      types.QueryIntent
	}{
		{
			name: "独立问题被误判 follow_up -> kb_search",
			intent: types.IntentFollowUp, query: "阻燃ABS的密度范围是多少",
			rewrite: "阻燃ABS的密度范围是多少", want: types.IntentKBSearch,
		},
		{
			name: "追问保持 follow_up",
			intent: types.IntentFollowUp, query: "它为什么不合格",
			rewrite: "它为什么不合格", want: types.IntentFollowUp,
		},
		{
			name: "展开第二点保持 follow_up",
			intent: types.IntentFollowUp, query: "上面第二点再展开讲讲",
			rewrite: "上面第二点再展开讲讲", want: types.IntentFollowUp,
		},
		{
			name: "本轮带图保持 image_only",
			intent: types.IntentImageOnly, query: "这张图里是什么",
			rewrite: "这张图里是什么", hasImages: true, want: types.IntentImageOnly,
		},
		{
			name: "无图但独立问题 image_only -> kb_search",
			intent: types.IntentImageOnly, query: "WI-QA-012的飞边标准是多少",
			rewrite: "WI-QA-012的飞边标准是多少", want: types.IntentKBSearch,
		},
		{
			name: "正常 kb_search 不变",
			intent: types.IntentKBSearch, query: "飞边标准",
			rewrite: "飞边标准", want: types.IntentKBSearch,
		},
		{
			name: "问候不变",
			intent: types.IntentGreeting, query: "你好",
			rewrite: "你好", want: types.IntentGreeting,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := g.Correct(c.intent, c.query, c.rewrite, c.hasImages)
			if got != c.want {
				t.Errorf("Correct(%s, %q) = %s want %s", c.intent, c.query, got, c.want)
			}
		})
	}
}
