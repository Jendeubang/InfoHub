// Package fallback 实现低置信度答案守卫（SPEC-MD-06，
// ERR-07/08/09，T-22）。纯增量：在 IM 最终答案边界挂可选 hook，
// 不改动 LLM prompt 或检索链路。
package fallback

import (
	"os"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	// NoEvidenceReply 用于模型生成了文本却没有任何引用的情况。
	// 它绝不编造内容，并给出明确的下一步（可通过 WEKNORA_FALLBACK_CONTACT 自定义联系对象）。
	NoEvidenceReply = "知识库中没有找到可引用的相关内容，因此我不能给出确定答案。" +
		"请换个问法，或联系知识库管理员确认是否有对应文件。"

	// TimeoutReply 对应 ERR-08：模型超时，仅展示检索原文。
	TimeoutReply = "AI 生成超时，以下为检索到的原文片段（未经 AI 汇总）："
	// FileSearchReply 对应 ERR-09 完整模式：模型不可用时整体切换到文件搜索结果。
	FileSearchReply = "AI 生成失败，已切换为文件搜索模式。以下为检索到的原文片段（未经 AI 汇总，请自行核对来源）："
)

// Guard 判断答案是否需要兜底替换。
type Guard struct {
	// MinAnswerRunes：过短且零引用的答案也可疑。
	MinAnswerRunes int
}

func NewGuard() *Guard { return &Guard{MinAnswerRunes: 8} }

// NeedsFallback 判断答案是否应被替换。
// 触发条件（须同时满足）：
// - 答案有实质文本（非空、非已是兜底）
// - 答案没有任何引用标记（<kb .../> 或 IM 来源链接）
// - 本轮没有图片证据：图片问答的证据是图片本身（VLM 已生成描述），
//   天然不会有 <kb/> 引用，不能当作“无证据幻觉”误伤。
// - 尚未是兜底文本
func (g *Guard) NeedsFallback(answer string, citationCount int, isAlreadyFallback, hasImageEvidence bool) bool {
	if isAlreadyFallback || citationCount > 0 || hasImageEvidence {
		return false
	}
	s := strings.TrimSpace(answer)
	if s == "" {
		return false
	}
	return len([]rune(s)) >= g.MinAnswerRunes
}

// Replace 返回守卫处理后的答案。
// hasImageEvidence 由调用方传入：本轮请求是否带图片（且已成功生成图片描述）。
func (g *Guard) Replace(answer string, citationCount int, isAlreadyFallback, hasImageEvidence bool) (string, bool) {
	if !g.NeedsFallback(answer, citationCount, isAlreadyFallback, hasImageEvidence) {
		return answer, false
	}
	return resolveNoEvidenceReply(), true
}

func resolveNoEvidenceReply() string {
	contact := strings.TrimSpace(os.Getenv("WEKNORA_FALLBACK_CONTACT"))
	if contact == "" {
		return NoEvidenceReply
	}
	return "知识库中没有找到可引用的相关内容，因此我不能给出确定答案。请换个问法，或联系" + contact + "确认是否有对应文件。"
}

// DegradeWithRefs 在模型超时/不可用时，用检索片段构造
// ERR-08/09 降级回复。绝不编造内容：
// 只使用传入引用的原始 Content。
func DegradeWithRefs(err error, refs []string, maxRefs int) (string, bool) {
	if err == nil || len(refs) == 0 {
		return "", false
	}
	if maxRefs <= 0 {
		maxRefs = 3
	}
	out := TimeoutReply
	n := maxRefs
	if len(refs) < n {
		n = len(refs)
	}
	for i := 0; i < n; i++ {
		snippet := refs[i]
		runes := []rune(snippet)
		if len(runes) > 300 {
			snippet = string(runes[:300]) + "…"
		}
		out += "\n\n" + snippet
	}
	return out, true
}

// Degrade 把 QA 失败 + 已检索引用转成 ERR-08/09 降级回复。
// 在 IM 最终答案边界调用，此时助手消息已持有检索结果。
// 
func Degrade(err error, refs types.References) (string, bool) {
	if err == nil || len(refs) == 0 {
		return "", false
	}
	snippets := make([]string, 0, len(refs))
	for _, r := range refs {
		if r == nil {
			continue
		}
		text := r.Content
		if text == "" {
			text = r.MatchedContent
		}
		if text == "" {
			text = r.KnowledgeTitle
		}
		if text != "" {
			snippets = append(snippets, text)
		}
	}
	return DegradeWithRefs(err, snippets, 3)
}

// DegradeFileSearch 是 ERR-09 的完整文件搜索降级模式。
// 与 Degrade 的区别：展示更多命中片段，并保留文件标题/编号前缀，
// 让用户知道每条原文来自哪个文件；内容仍只取自检索结果，绝不编造。
func DegradeFileSearch(err error, refs types.References, maxRefs int) (string, bool) {
	if err == nil || len(refs) == 0 {
		return "", false
	}
	if maxRefs <= 0 {
		maxRefs = 5
	}
	out := FileSearchReply
	n := 0
	for _, r := range refs {
		if r == nil || n >= maxRefs {
			continue
		}
		text := r.Content
		if text == "" {
			text = r.MatchedContent
		}
		if text == "" {
			continue
		}
		if len([]rune(text)) > 300 {
			text = string([]rune(text)[:300]) + "…"
		}
		title := r.KnowledgeTitle
		if title != "" {
			out += "\n\n【" + title + "】"
		} else if r.KnowledgeID != "" {
			out += "\n\n【" + r.KnowledgeID + "】"
		}
		out += "\n" + text
		n++
	}
	if n == 0 {
		return "", false
	}
	return out, true
}
