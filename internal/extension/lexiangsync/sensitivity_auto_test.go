package lexiangsync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

func openSensitivityAutoSQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db := openRealSourceSQLite(t)
	// 应用真实生产乐享同步迁移 DDL，确保表名与列约束与生产完全一致。
	for _, mig := range []string{
		"000061_lexiang_sync.up.sql",
		"000062_lexiang_sync_kb.up.sql",
		"000063_lexiang_sync_attachment.up.sql",
	} {
		ddlBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "sqlite", mig))
		if err != nil {
			t.Fatalf("read migration %s: %v", mig, err)
		}
		if err := db.Exec(string(ddlBytes)).Error; err != nil {
			t.Fatalf("apply migration %s: %v", mig, err)
		}
	}
	// 清空种子映射，聚焦测试按密级自动分流绑定逻辑。
	_ = db.Exec(`DELETE FROM sync_target_mapping`).Error

	extraDDL := []string{
		`ALTER TABLE knowledges ADD COLUMN custom_metadata TEXT`,
		`ALTER TABLE knowledges ADD COLUMN file_path TEXT DEFAULT ''`,
		`ALTER TABLE knowledges ADD COLUMN file_size INTEGER DEFAULT 0`,
		`CREATE TABLE kb_sensitivity (
			kb_id TEXT PRIMARY KEY,
			level TEXT NOT NULL,
			updated_by TEXT,
			updated_at DATETIME
		)`,
		`CREATE TABLE dept_sensitivity (
			dept_id INTEGER PRIMARY KEY,
			level TEXT NOT NULL,
			updated_by TEXT,
			updated_at DATETIME
		)`,
		`CREATE TABLE kb_dept_grant (
			kb_id TEXT NOT NULL,
			dept_id INTEGER NOT NULL,
			include_children INTEGER DEFAULT 1
		)`,
		`CREATE TABLE doc_lifecycle (
			id TEXT PRIMARY KEY,
			knowledge_id TEXT NOT NULL,
			knowledge_base_id TEXT,
			tenant_id INTEGER,
			sensitivity_level TEXT,
			status TEXT
		)`,
	}
	for _, stmt := range extraDDL {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("ddl %q: %v", stmt, err)
		}
	}
	return db
}

func seedKnowledgeDoc(t *testing.T, db *gorm.DB, tenantID uint64, kbID, docID, title, body string) {
	t.Helper()
	now := time.Now().UTC()
	if err := db.Exec(`INSERT INTO knowledges
		(id, tenant_id, knowledge_base_id, title, file_name, file_type, parse_status, enable_status, updated_at, created_at)
		VALUES (?, ?, ?, ?, ?, 'md', 'completed', 'enabled', ?, ?)`,
		docID, tenantID, kbID, title, title+".md", now, now).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO chunks
		(id, tenant_id, knowledge_id, content, source_content, is_enabled, chunk_index, chunk_type)
		VALUES (?, ?, ?, ?, ?, 1, 0, 'text')`,
		"chk-"+docID, tenantID, docID, body, body).Error; err != nil {
		t.Fatal(err)
	}
}

func TestSensitivityCheckerDualTrackRules(t *testing.T) {
	db := openSensitivityAutoSQLite(t)
	ctx := context.Background()
	checker := NewSQLSensitivityChecker(db)

	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-pub', 'PUBLIC')`).Error
	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-int', 'INTERNAL')`).Error
	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-sens', 'SENSITIVE')`).Error
	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-rest', 'RESTRICTED')`).Error
	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-int-dept-elevated', 'INTERNAL')`).Error
	_ = db.Exec(`INSERT INTO dept_sensitivity (dept_id, level) VALUES (100, 'SENSITIVE')`).Error
	_ = db.Exec(`INSERT INTO kb_dept_grant (kb_id, dept_id, include_children) VALUES ('kb-int-dept-elevated', 100, 1)`).Error
	_ = db.Exec(`INSERT INTO doc_lifecycle (id, knowledge_id, knowledge_base_id, tenant_id, sensitivity_level, status)
		VALUES ('lc-1', 'doc-secret-in-int', 'kb-int', 1, 'SENSITIVE', 'published')`).Error

	// 公开与内部普通允许进乐享
	if lv, ok, _, err := checker.CheckKB(ctx, "kb-pub"); err != nil || !ok || lv != types.SensitivityPublic {
		t.Fatalf("kb-pub expected allowed PUBLIC, got lv=%s ok=%v err=%v", lv, ok, err)
	}
	if lv, ok, _, err := checker.CheckKB(ctx, "kb-int"); err != nil || !ok || lv != types.SensitivityInternal {
		t.Fatalf("kb-int expected allowed INTERNAL, got lv=%s ok=%v err=%v", lv, ok, err)
	}

	// 内部敏感、核心机密、未配置密级、以及授权部门基线抬升均必须 fail-closed 拦截
	for _, kbID := range []string{"kb-sens", "kb-rest", "kb-unconfigured", "kb-int-dept-elevated"} {
		if lv, ok, reason, err := checker.CheckKB(ctx, kbID); err != nil || ok || reason == "" {
			t.Fatalf("%s expected denied, got lv=%s ok=%v reason=%q err=%v", kbID, lv, ok, reason, err)
		}
	}

	// 内部普通库中若单篇文档被标为 SENSITIVE，文档级同样拦截
	if lv, ok, reason, err := checker.CheckDocument(ctx, "kb-int", "doc-secret-in-int"); err != nil || ok || lv != types.SensitivitySensitive || reason == "" {
		t.Fatalf("doc-secret-in-int expected denied SENSITIVE, got lv=%s ok=%v reason=%q err=%v", lv, ok, reason, err)
	}
}

func TestSensitivityAutoSyncEndToEndDualTrack(t *testing.T) {
	t.Setenv(EnvAutoBySensitivity, "true")
	db := openSensitivityAutoSQLite(t)
	ctx := context.Background()

	// 配置两个普通库（允许同步乐享）和一个涉密库（锁定本地 PG）
	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-public', 'PUBLIC')`).Error
	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-internal', 'INTERNAL')`).Error
	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-secret', 'RESTRICTED')`).Error

	seedKnowledgeDoc(t, db, 1, "kb-public", "doc-pub-1", "产品使用手册", "欢迎使用企业知识中台与 WorkBuddy 联合方案。")
	seedKnowledgeDoc(t, db, 1, "kb-internal", "doc-int-1", "研发例会纪要", "本周完成双轨同步能力联调。")
	seedKnowledgeDoc(t, db, 1, "kb-internal", "doc-int-override-secret", "客户报价明细", "本文件被文档级标记为敏感报价。")
	_ = db.Exec(`INSERT INTO doc_lifecycle (id, knowledge_id, knowledge_base_id, tenant_id, sensitivity_level, status)
		VALUES ('lc-override', 'doc-int-override-secret', 'kb-internal', 1, 'SENSITIVE', 'published')`).Error
	seedKnowledgeDoc(t, db, 1, "kb-secret", "doc-sec-1", "核心工艺配方", "绝密工艺配方参数。")

	store := NewSQLStore(db)
	reader := NewRealSourceReader(db, RealSourceConfig{AutoBySensitivity: true})
	checker := NewSQLSensitivityChecker(db)
	writer := NewFakeWriter()
	audit := NewMemoryAuditSink()

	svc := NewService(
		store, reader, NewNormalizer(), NewStaticGate(), writer, audit,
		WithRuntimeMode(RuntimeMode{SourceMode: ModeReal, WriterMode: ModeReal, Effective: ModeReal}),
		WithSensitivityChecker(checker),
	)
	defer svc.Stop()

	allTypes := []ContentType{ContentTypeBody, ContentTypeSummary, ContentTypeFAQ, ContentTypeAttachment}

	// 1. 尝试把核心机密库绑定乐享 -> 必须在保存映射时直接返回 ErrComplianceDenied
	_, err := svc.UpsertMapping(ctx, &MappingUpsertRequest{
		MappingID: "map-secret", SourceType: SourceKBDocument, TenantID: 1,
		KBID: "kb-secret", KBName: "工艺配方库", SpaceID: "sp-1", ParentEntryID: "root-1",
		ContentTypes: allTypes, SyncConfirmed: true, Acknowledged: true,
		Reviewer: "admin", Basis: "test", ComplianceConclusion: "public",
	})
	if !errors.Is(err, ErrComplianceDenied) {
		t.Fatalf("expected ErrComplianceDenied when mapping RESTRICTED kb, got %v", err)
	}

	// 2. 绑定 PUBLIC 和 INTERNAL 知识库 -> 必须成功
	for _, item := range []struct{ mapID, kbID, name string }{
		{"map-pub", "kb-public", "产品资料库"},
		{"map-int", "kb-internal", "内部会议纪要库"},
	} {
		if _, err := svc.UpsertMapping(ctx, &MappingUpsertRequest{
			MappingID: item.mapID, SourceType: SourceKBDocument, TenantID: 1,
			KBID: item.kbID, KBName: item.name, SpaceID: "sp-1", ParentEntryID: "root-1",
			ContentTypes: allTypes, SyncConfirmed: true, Acknowledged: true,
			Reviewer: "admin", Basis: "公开/内部普通允许同步乐享", ComplianceConclusion: "public",
		}); err != nil {
			t.Fatalf("UpsertMapping(%s) failed: %v", item.kbID, err)
		}
	}

	// 3. 通过 CompletionHook 模拟新文档解析完成：
	//    - 未映射的涉密库 doc-sec-1 -> 静默跳过不报错、不入队
	//    - 已映射的公开文档 doc-pub-1 与内部普通文档 doc-int-1 -> 自动入队并同步到乐享
	//    - 已映射内部普通库中单篇标记为 SENSITIVE 的 doc-int-override-secret -> 被硬拦截成 StateDenied 且零写入
	hook := NewCompletionHook(svc)
	if err := hook.OnCompleted(ctx, 1, "doc-sec-1"); err != nil {
		t.Fatalf("unmapped secret doc hook should silently skip, got %v", err)
	}
	for _, id := range []string{"doc-pub-1", "doc-int-1", "doc-int-override-secret"} {
		if err := hook.OnCompleted(ctx, 1, id); err != nil {
			t.Fatalf("hook.OnCompleted(%s) failed: %v", id, err)
		}
	}

	// 驱动处理全部待同步任务
	for i := 0; i < 5; i++ {
		job, err := store.GetPendingJob(ctx)
		if err != nil {
			t.Fatalf("GetPendingJob: %v", err)
		}
		if job == nil {
			break
		}
		if err := svc.ProcessOne(ctx, job); err != nil {
			t.Fatalf("ProcessOne(%s): %v", job.SourceID, err)
		}
	}

	// 断言 1：doc-pub-1 和 doc-int-1 成功同步到乐享
	for _, id := range []string{"doc-pub-1", "doc-int-1"} {
		st, err := store.GetState(ctx, SourceKBDocument, id)
		if err != nil || st.State != StateSynced || st.TargetEntryID == "" {
			t.Fatalf("%s expected StateSynced with target entry, got st=%+v err=%v", id, st, err)
		}
	}
	// 断言 2：单篇涉密文档被硬拦截为 StateDenied，绝不调用 writer
	stDenied, err := store.GetState(ctx, SourceKBDocument, "doc-int-override-secret")
	if err != nil || stDenied.State != StateDenied || stDenied.TargetEntryID != "" {
		t.Fatalf("doc-int-override-secret expected StateDenied with empty target entry, got st=%+v err=%v", stDenied, err)
	}
	// 断言 3：writer 实际仅收到 2 次创建调用（doc-pub-1 与 doc-int-1），涉密文档零出域
	if got := len(writer.Calls().Creates); got != 2 {
		t.Fatalf("expected exactly 2 Lexiang CreateEntry calls (pub + int), got %d", got)
	}

	// 断言 4（PostgreSQL 默认 '{}' jsonb 回归）：custom_metadata='{}' 在自动密级模式下应正常放行，
	// 而显式 custom_metadata='{"classification":"RESTRICTED"}' 仍必须 fail-closed 拦截。
	seedKnowledgeDoc(t, db, 1, "kb-internal", "doc-pg-empty-meta", "标准操作指引", "普通作业流程说明。")
	_ = db.Exec(`UPDATE knowledges SET custom_metadata = '{}' WHERE id = 'doc-pg-empty-meta'`).Error
	seedKnowledgeDoc(t, db, 1, "kb-internal", "doc-explicit-restricted", "显式受控文档", "显式标注非公开文档。")
	_ = db.Exec(`UPDATE knowledges SET custom_metadata = '{"classification":"RESTRICTED"}' WHERE id = 'doc-explicit-restricted'`).Error
	for _, id := range []string{"doc-pg-empty-meta", "doc-explicit-restricted"} {
		if err := hook.OnCompleted(ctx, 1, id); err != nil {
			t.Fatalf("hook.OnCompleted(%s) failed: %v", id, err)
		}
	}
	for i := 0; i < 4; i++ {
		job, err := store.GetPendingJob(ctx)
		if err != nil || job == nil {
			break
		}
		_ = svc.ProcessOne(ctx, job)
	}
	if st, err := store.GetState(ctx, SourceKBDocument, "doc-pg-empty-meta"); err != nil || st.State != StateSynced {
		t.Fatalf("doc-pg-empty-meta expected StateSynced, got st=%+v err=%v", st, err)
	}
	if st, err := store.GetState(ctx, SourceKBDocument, "doc-explicit-restricted"); err != nil || st.State != StateDenied {
		t.Fatalf("doc-explicit-restricted expected StateDenied, got st=%+v err=%v", st, err)
	}
}
