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

func TestRerankBySignals_AnchorsRRFInflatedLowVectorRefusal(t *testing.T) {
	candidates := []*types.SearchResult{
		{
			ID:             "boundary-rrf-inflated",
			KnowledgeTitle: "2026年员工差旅与行政规定",
			Content:        "公司员工日常行政管理与考勤标准说明。",
			Score:          0.967,
			VectorScore:    0.49,
		},
		{
			ID:             "true-semantic-hit",
			KnowledgeTitle: "2026年考勤与班车管理通知",
			Content:        "总部园区通勤路线与早晚高峰发车安排。",
			Score:          0.95,
			VectorScore:    0.72,
		},
	}

	got := RerankBySignals("我们公司2099年火星基地分厂的员工班车时刻表和登月补贴标准是什么？", candidates, 2)
	if len(got) != 2 {
		t.Fatalf("expected 2 results, got %d", len(got))
	}
	if got[0].ID != "true-semantic-hit" || got[0].Score < 0.90 {
		t.Fatalf("expected genuine semantic hit ranked #1 with high score, got %s (%.4f)", got[0].ID, got[0].Score)
	}
	if got[1].ID != "boundary-rrf-inflated" || got[1].Score >= 0.58 || got[1].Metadata["rrf_anchored"] != "true" {
		t.Fatalf("expected RRF-inflated low-vector hit anchored < 0.58, got %s score=%.4f meta=%v",
			got[1].ID, got[1].Score, got[1].Metadata)
	}
}

func TestRerankBySignals_AnchorsGenericKeywordOnlyHit(t *testing.T) {
	candidates := []*types.SearchResult{
		{
			ID:             "generic-kw",
			KnowledgeTitle: "通用会议纪要模板",
			Content:        "请各位员工按照标准格式填写纪要。",
			Score:          0.88,
			VectorScore:    0,
			MatchType:      types.MatchTypeKeywords,
		},
		{
			ID:             "exact-code-kw",
			KnowledgeTitle: "WI-QA-012 检验规范",
			Content:        "文档编号 WI-QA-012 描述进料抽样要求。",
			Score:          0.82,
			VectorScore:    0,
			MatchType:      types.MatchTypeKeywords,
		},
	}

	got := RerankBySignals("WI-QA-012 2099年火星基地分厂员工登月补贴标准是什么？", candidates, 2)
	var generic, exact *types.SearchResult
	for _, r := range got {
		if r.ID == "generic-kw" {
			generic = r
		} else if r.ID == "exact-code-kw" {
			exact = r
		}
	}
	if generic == nil || generic.Score > 0.45 || generic.Score >= 0.58 || generic.Metadata["rrf_anchored"] != "true" {
		t.Fatalf("expected generic keyword-only hit capped <= 0.45, got %+v", generic)
	}
	if exact == nil || exact.Score < 0.82 || exact.Metadata["rrf_anchored"] == "true" {
		t.Fatalf("expected exact code keyword hit preserved without anchoring, got %+v", exact)
	}
}

func TestRerankBySignals_SingleLowVectorHitStillAnchoredAndSkipsNil(t *testing.T) {
	got := RerankBySignals("我们公司2099年火星基地员工登月补贴标准是什么？", []*types.SearchResult{
		nil,
		{
			ID:             "single-hit",
			KnowledgeTitle: "员工考勤规定",
			Content:        "总部员工日常上下班打卡制度说明。",
			Score:          0.98,
			VectorScore:    0.44,
			MatchType:      types.MatchTypeEmbedding,
		},
	}, 5)
	if len(got) != 1 {
		t.Fatalf("expected 1 non-nil result, got %d", len(got))
	}
	if got[0].Score >= 0.58 || got[0].Metadata["rrf_anchored"] != "true" {
		t.Fatalf("expected single low-vector hit anchored < 0.58, got score=%.4f meta=%v", got[0].Score, got[0].Metadata)
	}
}

func TestRerankBySignals_TieBreaksClampedHighScoreByContentLexical(t *testing.T) {
	candidates := []*types.SearchResult{
		{
			ID:             "generic-chunk",
			KnowledgeTitle: "小智蜂企业简介.pdf",
			Content:        "很多供应商只卖云资源或工具，卖完就结束，我们四条线接在一起。",
			Score:          0.99,
			VectorScore:    0.90,
		},
		{
			ID:             "evidence-chunk",
			KnowledgeTitle: "小智蜂企业简介.pdf",
			Content:        "腾讯云 WorkBuddy AI 落地 30+ 已服务企业，100+ 制造业场景跑通。",
			Score:          0.99,
			VectorScore:    0.90,
		},
	}

	got := RerankBySignals("小智蜂企业简介里提到的腾讯云 WorkBuddy 已服务多少家企业和制造业场景？", candidates, 2)
	if len(got) != 2 || got[0].ID != "evidence-chunk" {
		t.Fatalf("expected evidence chunk ranked #1 on clamped 1.0 tie, got %s (%.4f) vs %s (%.4f)",
			got[0].ID, got[0].Score, got[1].ID, got[1].Score)
	}
}

func TestRerankBySignals_ContentLexicalPicksSpecBasisChunk(t *testing.T) {
	candidates := []*types.SearchResult{
		{
			ID:             "table-chunk",
			KnowledgeTitle: "08-设计说明书.md",
			Content:        "## 2. 语义层表设计（11 张）",
			Score:          0.95,
			VectorScore:    0.88,
		},
		{
			ID:             "basis-chunk",
			KnowledgeTitle: "08-设计说明书.md",
			Content:        "# 经营驾驶舱智能问数 · 语义层与本体层设计说明书 v2.2 依据文件：01-建模规范.md、02-语义层建表.sql",
			Score:          0.92,
			VectorScore:    0.86,
		},
	}

	got := RerankBySignals("经营驾驶舱智能问数语义层与本体层设计说明书依据了哪些基础文件？", candidates, 2)
	if len(got) != 2 || got[0].ID != "basis-chunk" {
		t.Fatalf("expected basis-chunk ranked #1, got %s (%.4f) vs %s (%.4f)",
			got[0].ID, got[0].Score, got[1].ID, got[1].Score)
	}
}
