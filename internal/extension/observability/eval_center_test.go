package observability

import (
	"context"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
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
