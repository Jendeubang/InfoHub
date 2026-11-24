package imreply

import "unicode/utf8"

// TruncateForStream 把流式帧截断到字节上限，保持 UTF-8 合法，
// 并追加简短提示告知用户去 Web 端查看完整内容。
// 用于企微 replace 协议的流式帧：无法分片连发
// （一个 streamID 对应一个气泡，后一帧替换前一帧）。
func TruncateForStream(s string, limit int) string {
	if limit <= 0 {
		limit = DefaultChunkBytes
	}
	if len(s) <= limit {
		return s
	}

	// 为提示文案预留空间。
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
