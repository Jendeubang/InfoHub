package imreply

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRenderCitationsKB(t *testing.T) {
	in := `飞边>0.05mm判不良<kb doc="WI-QA-012_A1_20260101_外观不良判定标准.md" chunk_id="abc" kb_id="kb1" />。`
	out := NewRenderer().RenderCitations(in)
	if strings.Contains(out, "<kb") {
		t.Errorf("kb tag not rendered: %s", out)
	}
	if !strings.Contains(out, "WI-QA-012 A/1") {
		t.Errorf("missing formatted label: %s", out)
	}
	if !strings.Contains(out, "2026-01-01") {
		t.Errorf("missing effective date: %s", out)
	}
}

func TestRenderCitationsWebAndIdempotent(t *testing.T) {
	r := NewRenderer()
	in := `见文档<web url="https://example.com" title="示例" />。`
	out := r.RenderCitations(in)
	if !strings.Contains(out, "【来源：示例】") || strings.Contains(out, "<web") {
		t.Errorf("web tag render failed: %s", out)
	}
	// Idempotent: rendering an already-rendered string changes nothing.
	if again := r.RenderCitations(out); again != out {
		t.Errorf("not idempotent: %q -> %q", out, again)
	}
	// Plain text untouched.
	plain := "普通答案，没有引用标签"
	if r.RenderCitations(plain) != plain {
		t.Error("plain text was modified")
	}
}

func TestSplitReplyShort(t *testing.T) {
	parts := SplitReply("短答案", DefaultChunkBytes)
	if len(parts) != 1 || parts[0] != "短答案" {
		t.Errorf("short reply should be one part: %v", parts)
	}
}

func TestSplitReplyLong(t *testing.T) {
	text := strings.Repeat("飞边判定标准说明。", 600) // well over limit
	parts := SplitReply(text, 100)
	if len(parts) < 2 {
		t.Fatalf("expected multiple parts, got %d", len(parts))
	}
	if !strings.Contains(parts[0], "（1/") || !strings.HasSuffix(parts[len(parts)-1], "/"+itoa(len(parts))+"）") {
		t.Errorf("missing part labels: first=%q last=%q", parts[0][:20], parts[len(parts)-1][len(parts[len(parts)-1])-20:])
	}
	// Every part must be valid UTF-8 and within a sane byte bound.
	for i, p := range parts {
		if !utf8.ValidString(p) {
			t.Errorf("part %d invalid utf8", i)
		}
		if len(p) > 100+30 { // limit + label overhead
			t.Errorf("part %d too long: %d bytes", i, len(p))
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestTruncateForStream(t *testing.T) {
	short := "短答案"
	if got := TruncateForStream(short, 100); got != short {
		t.Errorf("short text changed: %q", got)
	}

	long := strings.Repeat("中", 2000) // 6000 bytes, over limit
	got := TruncateForStream(long, 100)
	if len(got) > 100 {
		t.Errorf("not truncated: %d bytes", len(got))
	}
	if !utf8.ValidString(got) {
		t.Error("invalid UTF-8 after truncation")
	}
	if !strings.Contains(got, "Web") {
		t.Errorf("missing Web hint: %q", got[len(got)-30:])
	}
}
