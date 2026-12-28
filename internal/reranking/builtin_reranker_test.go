package reranking

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestRerankBySignals_FAQPromotedToTop(t *testing.T) {
	candidates := []*types.SearchResult{
		{
			ID:             "c1",
			KnowledgeTitle: "2026综合管理制度汇编",
			Content:        "差旅报销标准与住宿限额详见附件。",
			Score:          0.74,
		},
		{
			ID:             "c2",
			KnowledgeTitle: "FAQ-差旅住宿报销标准",
			ChunkType:      string(types.ChunkTypeFAQ),
			Content:        "一线城市出差住宿报销上限 600 元/晚。",
			Score:          0.71,
		},
	}

	got := RerankBySignals("差旅住宿报销标准", candidates, 2)
	if len(got) != 2 || got[0].ID != "c2" {
		t.Fatalf("expected FAQ c2 promoted to #1, got order: %s (%.4f), %s (%.4f)",
			got[0].ID, got[0].Score, got[1].ID, got[1].Score)
	}
	// Caller slice must not be mutated.
	if candidates[1].Score != 0.71 {
		t.Fatalf("input candidate mutated: %.4f", candidates[1].Score)
	}
}

func TestRerankBySignals_ExactCodeAndTitleBeatGeneric(t *testing.T) {
	candidates := []*types.SearchResult{
		{
			ID:             "generic",
			KnowledgeTitle: "质量手册总则",
			Content:        "公司质量检验流程按规范执行。",
			Score:          0.72,
		},
		{
			ID:             "exact",
			KnowledgeTitle: "WI-QA-012 来料检验规范",
			Content:        "编号 WI-QA-012：抽样标准 AQL 1.0。",
			Score:          0.69,
		},
	}

	got := RerankBySignals("WI-QA-012 检验规范", candidates, 2)
	if got[0].ID != "exact" {
		t.Fatalf("expected exact code match promoted to #1, got %s (%.4f) vs %s (%.4f)",
			got[0].ID, got[0].Score, got[1].ID, got[1].Score)
	}
}

func TestRerankBySignals_CleanDocBeatsNoisyOCRImage(t *testing.T) {
	candidates := []*types.SearchResult{
		{
			ID:                "ocr",
			KnowledgeTitle:    "群聊图片-20261223",
			KnowledgeFilename: "shot.png",
			Content:           "差旅报销 ### @@@ %%% ~~~",
			Score:             0.70,
		},
		{
			ID:                "md",
			KnowledgeTitle:    "差旅报销制度.md",
			KnowledgeFilename: "差旅报销制度.md",
			Content:           "2026年差旅报销制度正式生效，明确一线与二线城市住宿标准与餐饮补贴。",
			Score:             0.69,
		},
	}

	got := RerankBySignals("差旅报销", candidates, 2)
	if got[0].ID != "md" {
		t.Fatalf("expected clean markdown doc above noisy OCR image, got %s (%.4f) vs %s (%.4f)",
			got[0].ID, got[0].Score, got[1].ID, got[1].Score)
	}
}

func TestRerankBySignals_LowScoreRefusalGate(t *testing.T) {
	candidates := []*types.SearchResult{
		{
			ID:             "noise-very-low",
			KnowledgeTitle: "WI-QA-012 来料检验规范",
			Content:        "WI-QA-012 检验规范",
			Score:          0.30,
		},
		{
			ID:             "noise-mid",
			KnowledgeTitle: "WI-QA-012 来料检验规范",
			Content:        "WI-QA-012 检验规范",
			Score:          0.42,
		},
	}

	got := RerankBySignals("WI-QA-012 检验规范", candidates, 2)
	for _, r := range got {
		if r.ID == "noise-very-low" && r.Score != 0.30 {
			t.Fatalf("expected base < 0.35 to get ZERO boost, got %.4f", r.Score)
		}
		if r.ID == "noise-mid" && r.Score >= 0.58 {
			t.Fatalf("expected base 0.42 to stay below refusal threshold 0.58, got %.4f", r.Score)
		}
	}
}

func TestBuiltinRerankEnabled_EnvToggle(t *testing.T) {
	t.Setenv("INFOHUB_BUILTIN_RERANK_ENABLED", "")
	if !BuiltinRerankEnabled() {
		t.Fatal("expected enabled by default")
	}
	for _, off := range []string{"false", "0", "off", "NO"} {
		t.Setenv("INFOHUB_BUILTIN_RERANK_ENABLED", off)
		if BuiltinRerankEnabled() {
			t.Fatalf("expected disabled when env=%q", off)
		}
	}
}
