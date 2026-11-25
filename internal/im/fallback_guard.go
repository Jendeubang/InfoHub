package im

// AnswerGuard 在最终投递边界可选地替换低置信度答案。
// nil = 不做守卫（保持上游行为）。
type AnswerGuard interface {
	Replace(answer string, citationCount int, isAlreadyFallback bool, hasImageEvidence bool) (string, bool)
}

var globalAnswerGuard AnswerGuard

func SetAnswerGuard(g AnswerGuard) { globalAnswerGuard = g }

func GetAnswerGuard() AnswerGuard { return globalAnswerGuard }
