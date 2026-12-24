package observability

import (
	"context"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestROIOverviewAndDeptBudgets(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	stmts := []string{
		`CREATE TABLE observability_traces (id TEXT PRIMARY KEY, tenant_id INTEGER, user_id TEXT, session_id TEXT DEFAULT '', started_at DATETIME, ended_at DATETIME, duration_ms INTEGER DEFAULT 0, events TEXT DEFAULT '[]', models TEXT DEFAULT '[]', kb_ids TEXT DEFAULT '[]', prompt_tokens INTEGER, completion_tokens INTEGER, cost_cny REAL, error_count INTEGER DEFAULT 0, status TEXT, created_at DATETIME, updated_at DATETIME);`,
		`CREATE TABLE qa_feedback_records (id TEXT PRIMARY KEY, tenant_id INTEGER, query_text TEXT, user_name TEXT, rating TEXT, status TEXT, created_at DATETIME);`,
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id INTEGER, title TEXT, file_name TEXT, deleted_at DATETIME);`,
		`CREATE TABLE doc_lifecycle (knowledge_id TEXT PRIMARY KEY, tenant_id INTEGER, doc_no TEXT, status TEXT, effective_from DATETIME, effective_to DATETIME);`,
		`CREATE TABLE wecom_department (dept_id INTEGER PRIMARY KEY, name TEXT);`,
		`CREATE TABLE wecom_user (id TEXT PRIMARY KEY, userid TEXT, name TEXT, status TEXT, local_user_id TEXT, deleted_at DATETIME);`,
		`CREATE TABLE user_dept_map (user_id TEXT, dept_id INTEGER);`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
	now := time.Now().UTC()
	past := now.Add(-48 * time.Hour)
	soon := now.Add(10 * 24 * time.Hour)

	db.Exec(`INSERT INTO wecom_department VALUES (2, '技术开发部'), (3, '商务部')`)
	db.Exec(`INSERT INTO wecom_user VALUES ('u1','dev1','张开发','active','local-1',NULL),('u2','biz1','李商务','active','local-2',NULL)`)
	db.Exec(`INSERT INTO user_dept_map VALUES ('u1',2),('u2',3)`)
	db.Exec(`INSERT INTO observability_traces (id, tenant_id, user_id, prompt_tokens, completion_tokens, cost_cny, status, started_at) VALUES ('t1',10000,'local-1',8000,1500,0.02,'completed',?),('t2',10000,'local-2',2000,500,0.01,'completed',?)`, now, now)
	db.Exec(`INSERT INTO qa_feedback_records VALUES ('f1',10000,'如何申请出差','张开发','down','open',?)`, now)
	db.Exec(`INSERT INTO knowledges VALUES ('k1',10000,'差旅制度','t.md',NULL),('k2',10000,'旧报价','old.md',NULL)`)
	db.Exec(`INSERT INTO doc_lifecycle VALUES ('k1',10000,'DOC-1','published',NULL,?),('k2',10000,'DOC-2','expired',NULL,?)`, soon, past)

	ctx := context.Background()
	if err := upsertDeptBudgetDB(ctx, db, 10000, 2, 10000, 0, "admin"); err != nil {
		t.Fatalf("upsert budget: %v", err)
	}

	resp, err := buildROIOverviewDB(ctx, db, 10000, 30)
	if err != nil {
		t.Fatalf("buildROIOverviewDB: %v", err)
	}
	if resp.KPI.TotalQuestions != 2 || resp.KPI.BlockedExpiredDocs != 1 || resp.KPI.Expiring30dDocs != 1 {
		t.Fatalf("unexpected KPI: %+v", resp.KPI)
	}
	var devStat *DeptBudgetStat
	for i := range resp.DeptStats {
		if resp.DeptStats[i].DeptID == 2 {
			devStat = &resp.DeptStats[i]
		}
	}
	if devStat == nil || devStat.BudgetStatus != "warn" || devStat.UsagePercent != 95 {
		t.Fatalf("expected dev dept budget warn at 95%%, got %+v", devStat)
	}

	// 验证点赞不会误入待处理盲区，且 resolved_faq 正确计入盲区闭环率，同时验证 RecordCompletedTrace 落库。
	db.Exec(`INSERT INTO qa_feedback_records VALUES ('f2',10000,'好评问题','张开发','up','ignored',?),('f3',10000,'已沉淀FAQ问题','李商务','down','resolved_faq',?)`, now, now)
	store := NewStoreWithDB(db)
	store.RecordCompletedTrace(&Trace{
		ID:          "mcp-test-001",
		TenantID:    10000,
		UserID:      "local-1",
		SessionID:   "mcp:ep-1",
		StartedAt:   now,
		EndedAt:     now.Add(120 * time.Millisecond),
		Models:      []string{"workbuddy-mcp:search_knowledge"},
		PromptTok:   120,
		CompleteTok: 380,
		Status:      "completed",
	})

	resp2, err := buildROIOverviewDB(ctx, db, 10000, 30)
	if err != nil {
		t.Fatalf("buildROIOverviewDB after mcp trace: %v", err)
	}
	if resp2.KPI.TotalQuestions != 3 {
		t.Fatalf("expected 3 total questions after MCP trace, got %+v", resp2.KPI)
	}
	if resp2.KPI.FeedbackTotal != 2 || resp2.KPI.FeedbackResolved != 1 || resp2.KPI.GapClosureRate != 0.5 {
		t.Fatalf("expected 2 negative gaps with 1 resolved_faq (50%%), got %+v", resp2.KPI)
	}
	if len(resp2.RecentGaps) != 1 || resp2.RecentGaps[0].ID != "f1" {
		t.Fatalf("expected only open negative gap f1 in recentGaps, got %+v", resp2.RecentGaps)
	}
}
