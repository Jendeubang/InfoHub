package imreply

import "unicode/utf8"

// TruncateForStream caps a streaming frame to the byte limit, keeping valid
// UTF-8 and appending a short hint so the user knows to open Web for the rest.
// Used by WeCom's replace-protocol stream frames where chunked multi-message
// delivery is impossible (one streamID = one bubble, later frame replaces text).
func TruncateForStream(s string, limit int) string {
	if limit <= 0 {
		limit = DefaultChunkBytes
	}
	if len(s) <= limit {
		return s
	}

	// Reserve room for the hint.
	hint := "……（内容过长，请在 Web 端查看完整答案）"
	budget := limit - len(hint)
	if budget <= 0 {
		budget = limit / 2
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut <= 0 {
		cut = budget
	}
	return s[:cut] + hint
}
