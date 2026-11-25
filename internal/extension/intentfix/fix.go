// Package intentfix 校正大语言模型在会话中把“独立的新问题”误判为
// follow_up / image_only 的情况（ADR-006：只加不改，注册式接入）。
//
// 背景：模型看到会话历史时，倾向把任何一个后续提问都判成 follow_up，
// 而 follow_up 默认跳过知识库检索。结果：用户先发图问过一次，之后不带图
// 问「阻燃ABS的密度范围是多少」也被判成 follow_up，直接跳过检索，
// 最后被兜底守卫替换成“知识库没有找到可引用的内容”。
//
// 判定原则：只有当问题本身是**自包含的**才校正为 kb_search。
// 自包含 = 带具体名词/术语/编号/数值，且不含明显的指代词
// （它、这个、上面、第二点……）。真正的追问保持 follow_up 不动。
package intentfix

import (
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
)

// Corrector 在 query_understand 解析模型输出后调用，可改写意图。
type Corrector interface {
	Correct(current types.QueryIntent, userQuery, rewriteQuery string, hasImages bool) types.QueryIntent
}

type defaultCorrector struct{}

// DefaultCorrector 是生产实现。
var DefaultCorrector Corrector = defaultCorrector{}

var current Corrector

// SetCorrector 注册校正器；nil 表示禁用（上游默认行为）。
func SetCorrector(c Corrector) { current = c }

// GetCorrector 返回已注册的校正器，或 nil。
func GetCorrector() Corrector { return current }

// 指代/承接词：出现这些说明确实在追问上文，不应校正。
var anaphoraRe = regexp.MustCompile(`(它|他|她|这个|那个|这些|那些|上面|上述|刚才|前面|第二[个点条]|第一[个点条]|再(详细|展开|说|讲)|继续|还有呢|为什么|那么呢|那[？?]?$)`)

// 自包含内容特征：术语、编号、数值单位、引号内的专有名词等。
var concreteRe = regexp.MustCompile(`([A-Za-z]{2,}\d*|[0-9]+(\.[0-9]+)?\s*(mm|cm|kg|%|℃|小时|分钟|天|个)|[A-Z]{2,}-?[0-9]+|标准|规程|规定|范围|多少|是什么|如何|怎么)`)

func (defaultCorrector) Correct(
	intent types.QueryIntent, userQuery, rewriteQuery string, hasImages bool,
) types.QueryIntent {
	// 只校正会跳过检索的意图；kb_search 等正常检索意图不动。
	if intent != types.IntentFollowUp && intent != types.IntentImageOnly {
		return intent
	}
	// 本轮带了图片：image_only 是合理的，别动。
	if hasImages {
		return intent
	}

	text := strings.TrimSpace(rewriteQuery)
	if text == "" {
		text = strings.TrimSpace(userQuery)
	}
	if text == "" {
		return intent
	}
	// 明显的上下文追问 → 保持原判。
	if anaphoraRe.MatchString(text) {
		return intent
	}
	// 没有具体实体 → 信息不足，不动。
	if !concreteRe.MatchString(text) {
		return intent
	}

	// 自包含问题误判为 follow_up → 校正为知识库检索。
	// follow_up 的回答依赖历史里的图片描述，而图片文字已由 OCR 写入
	// 可检索 chunk，走 kb_search 才能稳定拿到证据和引用。
	return types.IntentKBSearch
}
