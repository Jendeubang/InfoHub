package imreply

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// DefaultChunkBytes 低于企微约 4096 字节的 markdown 上限，为
// "（1/3）" 后缀与 markdown 开销留出余量。
const DefaultChunkBytes = 3600

// SplitReply 把文本按 UTF-8 安全边界切分，优先在换行处断开。
// 每片标注 "(i/n)"，便于接收方拼回完整答案。
// 未超限时返回单元素切片（原文）。
func SplitReply(text string, limit int) []string {
	if limit <= 0 {
		limit = DefaultChunkBytes
	}
	if len(text) <= limit {
		return []string{text}
	}

	var raw []string
	remaining := text
	for len(remaining) > limit {
		cut := limit
		// 回退到合法的 UTF-8 边界。
		for cut > 0 && !utf8.RuneStart(remaining[cut]) {
			cut--
		}
		if cut == 0 {
			cut = limit // extremely long rune; hard cut
		}
		// 优先选择不太靠前的换行点。
		if nl := strings.LastIndexByte(remaining[:cut], '\n'); nl >= cut/2 {
			cut = nl + 1
		}
		raw = append(raw, remaining[:cut])
		remaining = remaining[cut:]
	}
	if remaining != "" {
		raw = append(raw, remaining)
	}

	total := len(raw)
	out := make([]string, 0, total)
	for i, part := range raw {
		label := fmt.Sprintf("（%d/%d）", i+1, total)
		out = append(out, label+part)
	}
	return out
}
