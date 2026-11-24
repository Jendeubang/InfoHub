package imreply

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// DefaultChunkBytes is below WeCom's ~4096-byte markdown limit, leaving room
// for the "(1/3)" suffix and markdown overhead.
const DefaultChunkBytes = 3600

// SplitReply splits text into UTF-8-safe chunks, preferring newline boundaries.
// Each chunk is labeled "(i/n)" so recipients can reassemble the answer.
// Returns a single-element slice (original text) when within the limit.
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
		// Back up to a valid UTF-8 boundary.
		for cut > 0 && !utf8.RuneStart(remaining[cut]) {
			cut--
		}
		if cut == 0 {
			cut = limit // extremely long rune; hard cut
		}
		// Prefer a newline that isn't too early.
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
