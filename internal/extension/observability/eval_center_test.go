package observability

import (
	"context"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

func setupEvalTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	stmts := []string{
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id INTEGER, knowledge_base_id TEXT, title TEXT, file_name TEXT, updated_at DATETIME, deleted_at DATETIME);`,
		`CREATE TABLE chunks (id TEXT PRIMARY KEY, knowledge_id TEXT, chunk_index INTEGER, content TEXT, deleted_at DATETIME);`,
		`CREATE TABLE doc_lifecycle (knowledge_id TEXT PRIMARY KEY, knowledge_base_id TEXT, status TEXT, effective_from DATETIME, effective_to DATETIME);`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
	now := time.Now().UTC()
	past := now.Add(-72 * time.Hour)
	db.Exec(`INSERT INTO knowledges VALUES ('doc-1',10000,'kb-1','2026差旅报销制度','travel.md',?,NULL),('doc-exp',10000,'kb-1','2022旧差旅标准','old.md',?,NULL)`, now, now)
	db.Exec(`INSERT INTO chunks VALUES ('c1','doc-1',0,'2026差旅报销标准：一线城市住宿上限 600 元，餐饮补贴 120 元/天',NULL),('c2','doc-exp',0,'2022旧差旅标准：住宿上限 300 元已废止',NULL)`)
	db.Exec(`INSERT INTO doc_lifecycle VALUES ('doc-exp','kb-1','expired',NULL,?)`, past)
	return db
}

func TestEvalCenter_RunAndRegressionDiff(t *testing.T) {
	db := setupEvalTestDB(t)
	ctx := context.Background()
	if err := ensureEvalTables(db); err != nil {
		t.Fatalf("ensureEvalTables: %v", err)
	}

	suite, err := saveEvalSuiteDB(ctx, db, 10000, "admin", saveEvalSuiteBody{
		Name: "制度验收集",
		Cases: []EvalCase{
			{
				ID:               "Q01",
				Question:         "2026差旅报销住宿上限和餐饮补贴是多少？",
				ExpectedDoc:      "2026差旅报销制度",
				ExpectedKeywords: []string{"600", "120"},
			},
			{
				ID:            "Q02",
				Question:      "火星基地太空飞船停泊费怎么报销？",
				ExpectRefusal: true,
			},
		},
	})
	if err != nil {
		t.Fatalf("save suite: %v", err)
	}

	run1, err := executeEvalSuiteDB(ctx, db, 10000, suite.ID, "基线v1", "admin")
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	if run1.PassedCases != 2 || run1.RecallRate != 1 || run1.RefusalAccuracy != 1 {
		t.Fatalf("unexpected run1 metrics: %+v results=%+v", run1, run1.Results)
	}
	if run1.Results[0].BlockedExpired == 0 {
		t.Fatalf("expected expired doc to be blocked during eval, got %+v", run1.Results[0])
	}

	// 再跑一次验证回归对比 Δ 结构体生成
	run2, err := executeEvalSuiteDB(ctx, db, 10000, suite.ID, "复测v2", "admin")
	if err != nil {
		t.Fatalf("run2: %v", err)
	}
	if run2.Delta == nil || run2.Delta.BaselineRunID != run1.ID || run2.Delta.RegressionDetected {
		t.Fatalf("expected non-regressed delta against run1, got %+v", run2.Delta)
	}
}

type fakeEvalHybridSearcher struct {
	calls int
}

func (f *fakeEvalHybridSearcher) HybridSearch(_ context.Context, _ string, params types.SearchParams) ([]*types.SearchResult, error) {
	f.calls++
	q := params.QueryText
	if strings.Contains(q, "住酒店") {
		// 口语化/同义词提问，与文档标题“2026差旅报销制度”无直接字面重叠，依赖向量语义召回
		return []*types.SearchResult{
			{
				KnowledgeID:    "doc-exp",
				KnowledgeTitle: "2022旧差旅标准",
				Content:        "2022旧差旅标准：住宿上限 300 元已废止",
				Score:          0.89,
			},
			{
				KnowledgeID:    "doc-1",
				KnowledgeTitle: "2026差旅报销制度",
				Content:        "2026差旅报销标准：一线城市住宿上限 600 元，餐饮补贴 120 元/天",
				Score:          0.83,
				VectorScore:    0.83,
			},
		}, nil
	}
	// 无关拒答题：模拟 bge-small-zh-v1.5 返回 0.48 低分余弦噪声
	return []*types.SearchResult{
		{
			KnowledgeID:    "doc-1",
			KnowledgeTitle: "2026差旅报销制度",
			Content:        "2026差旅报销标准：一线城市住宿上限 600 元",
			Score:          0.48,
			VectorScore:    0.48,
		},
	}, nil
}

func TestEvalCenter_HybridSemanticMode(t *testing.T) {
	db := setupEvalTestDB(t)
	if err := db.Exec(`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, tenant_id INTEGER, embedding_model_id TEXT, deleted_at DATETIME);`).Error; err != nil {
		t.Fatalf("create kb table: %v", err)
	}
	db.Exec(`INSERT INTO knowledge_bases VALUES ('kb-1', 10000, 'emb-bge-small', NULL)`)

	ctx := context.Background()
	if err := ensureEvalTables(db); err != nil {
		t.Fatalf("ensureEvalTables: %v", err)
	}
	suite, err := saveEvalSuiteDB(ctx, db, 10000, "admin", saveEvalSuiteBody{
		Name: "同义词语义验收集",
		Cases: []EvalCase{
			{
				ID:               "Q01",
				Question:         "出差去北上广深住酒店一晚最多能花多少钱？",
				ExpectedDoc:      "2026差旅报销制度",
				ExpectedKeywords: []string{"600", "120"},
			},
			{
				ID:            "Q02",
				Question:      "火星基地班车几点发车？",
				ExpectRefusal: true,
			},
		},
	})
	if err != nil {
		t.Fatalf("save suite: %v", err)
	}

	searcher := &fakeEvalHybridSearcher{}
	run, err := executeEvalSuiteDBWithSearcher(ctx, db, 10000, suite.ID, "混合向量-v1", EvalModeHybrid, "admin", searcher)
	if err != nil {
		t.Fatalf("hybrid eval run failed: %v", err)
	}
	if searcher.calls != 2 {
		t.Fatalf("expected 2 HybridSearch calls, got %d", searcher.calls)
	}
	if run.Mode != EvalModeHybrid || run.PassedCases != 2 || run.RecallRate != 1 || run.RefusalAccuracy != 1 {
		t.Fatalf("unexpected hybrid eval run: %+v results=%+v", run, run.Results)
	}
	if run.Results[0].BlockedExpired != 1 || run.Results[0].TopScore != 0.83 {
		t.Fatalf("expected expired doc blocked & topScore=0.83, got %+v", run.Results[0])
	}
	if run.Results[1].TopScore != 0.48 || !run.Results[1].RefusalCorrect {
		t.Fatalf("expected low-score noise (0.48 < 0.58) judged as valid refusal, got %+v", run.Results[1])
	}

	// 验证落库后再查能读回 mode 字段
	runs, err := listEvalRunsDB(ctx, db, 10000, suite.ID, 5, true)
	if err != nil || len(runs) != 1 || runs[0].Mode != EvalModeHybrid {
		t.Fatalf("expected persisted hybrid mode, got runs=%+v err=%v", runs, err)
	}
}

func TestEvalCenter_AppendCaseIdempotent(t *testing.T) {
	db := setupEvalTestDB(t)
	ctx := context.Background()
	if err := ensureEvalTables(db); err != nil {
		t.Fatalf("ensureEvalTables: %v", err)
	}
	suite, err := saveEvalSuiteDB(ctx, db, 10000, "admin", saveEvalSuiteBody{
		Name:  "盲区回归题库",
		Cases: []EvalCase{{ID: "Q01", Question: "报销上限多少？", ExpectedKeywords: []string{"600"}}},
	})
	if err != nil {
		t.Fatalf("save suite: %v", err)
	}

	// 第一次追加应成功并自动分配 Q02
	s1, appended, err := appendEvalCaseDB(ctx, db, 10000, suite.ID, "admin", EvalCase{
		Question:         "一线城市餐饮补贴多少？",
		ExpectedKeywords: []string{"120"},
	})
	if err != nil || !appended || len(s1.Cases) != 2 || s1.Cases[1].ID != "Q02" {
		t.Fatalf("expected appended Q02, got suite=%+v appended=%v err=%v", s1, appended, err)
	}

	// 相同问题重复追加应幂等跳过
	s2, appended2, err := appendEvalCaseDB(ctx, db, 10000, suite.ID, "admin", EvalCase{
		Question: "  一线城市餐饮补贴多少？ ",
	})
	if err != nil || appended2 || len(s2.Cases) != 2 {
		t.Fatalf("expected idempotent dedupe, got suite=%+v appended=%v err=%v", s2, appended2, err)
	}
}

type multiChunkSameDocSearcher struct{}

func (multiChunkSameDocSearcher) HybridSearch(_ context.Context, _ string, _ types.SearchParams) ([]*types.SearchResult, error) {
	return []*types.SearchResult{
		{ID: "ch-1", KnowledgeID: "doc-spec", KnowledgeTitle: "08-设计说明书.md", Content: "## 2. 语义层表设计", Score: 0.91},
		{ID: "ch-2", KnowledgeID: "doc-spec", KnowledgeTitle: "08-设计说明书.md", Content: "依据文件：01-建模规范.md，涵盖本体层", Score: 0.88},
		{ID: "ch-3", KnowledgeID: "doc-spec", KnowledgeTitle: "08-设计说明书.md", Content: "第三段补充说明", Score: 0.85},
		{ID: "ch-4", KnowledgeID: "doc-spec", KnowledgeTitle: "08-设计说明书.md", Content: "第四段应被单文档上限 3 截断", Score: 0.84},
		{ID: "ch-5", KnowledgeID: "doc-other", KnowledgeTitle: "其他文档.md", Content: "其他内容", Score: 0.70},
	}, nil
}

func TestSearchHybridForEval_RetainsComplementaryChunksWithDocCap(t *testing.T) {
	got, blocked, err := searchHybridForEval(
		context.Background(),
		multiChunkSameDocSearcher{},
		[][]string{{"kb-1"}},
		map[string]bool{},
		"设计说明书依据哪些文件",
		5,
	)
	if err != nil || blocked != 0 {
		t.Fatalf("unexpected err=%v blocked=%d", err, blocked)
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 chunks (3 from doc-spec + 1 from doc-other), got %d: %+v", len(got), got)
	}
	specCnt := 0
	hasBasis := false
	for _, item := range got {
		if item.knowledgeID == "doc-spec" {
			specCnt++
		}
		if strings.Contains(item.content, "01-建模规范.md") {
			hasBasis = true
		}
	}
	if specCnt != 3 || !hasBasis {
		t.Fatalf("expected 3 doc-spec chunks including basis chunk, got specCnt=%d hasBasis=%v", specCnt, hasBasis)
	}
}
