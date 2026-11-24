// Package fallback implements low-confidence answer guarding (SPEC-MD-06,
// ERR-07/08/09, T-22). Additive-only: optional hook at the IM final-answer
// boundary; no changes to the LLM prompt or retrieval pipeline.
package fallback

import (
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	// NoEvidenceReply is used when the model produced text but cited nothing.
	// It never invents content and offers a concrete next step (SPEC-MD-06.2).
	NoEvidenceReply = "知识库中没有找到可引用的相关内容，因此我不能给出确定答案。" +
		"请换个问法，或联系质量部确认是否有对应文件。"

	// TimeoutReply accompanies ERR-08: model timed out, show raw retrieval only.
	TimeoutReply = "AI 生成超时，以下为检索到的原文片段（未经 AI 汇总）："
)

// Guard decides whether an answer needs fallback replacement.
type Guard struct {
	// MinAnswerRunes: shorter answers with zero citations are suspicious.
	MinAnswerRunes int
}

func NewGuard() *Guard { return &Guard{MinAnswerRunes: 8} }

// NeedsFallback reports whether an answer should be replaced.
// Rules (all must hold to trigger):
//   - answer has substantive text (not empty/fallback already)
//   - answer carries no citation markers (<kb .../> or IM source link)
//   - not already a fallback string
func (g *Guard) NeedsFallback(answer string, citationCount int, isAlreadyFallback bool) bool {
	if isAlreadyFallback || citationCount > 0 {
		return false
	}
	s := strings.TrimSpace(answer)
	if s == "" {
		return false
	}
	return len([]rune(s)) >= g.MinAnswerRunes
}

// Replace returns the guarded answer.
func (g *Guard) Replace(answer string, citationCount int, isAlreadyFallback bool) (string, bool) {
	if !g.NeedsFallback(answer, citationCount, isAlreadyFallback) {
		return answer, false
	}
	return NoEvidenceReply, true
}

// DegradeWithRefs builds an ERR-08/09 degradation reply from retrieved
// snippets when the model timed out or is unavailable. Never invents content:
// only uses the raw Content of the provided references.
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
		if len(snippet) > 300 {
			snippet = snippet[:300] + "…"
		}
		out += "\n\n" + snippet
	}
	return out, true
}

// Degrade converts a QA failure + retrieved references into an ERR-08/09
// degradation reply. Called from the IM final-answer boundary where the
// assistant message already holds its retrieval results.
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
