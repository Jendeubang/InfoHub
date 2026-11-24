package im

// AnswerGuard optionally replaces a low-confidence answer at the final
// delivery boundary. nil = no guarding (upstream behavior).
type AnswerGuard interface {
	Replace(answer string, citationCount int, isAlreadyFallback bool) (string, bool)
}

var globalAnswerGuard AnswerGuard

func SetAnswerGuard(g AnswerGuard) { globalAnswerGuard = g }

func GetAnswerGuard() AnswerGuard { return globalAnswerGuard }
