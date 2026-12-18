package lexiangsync

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/WeKnora/internal/extension/lexiangsync/hookbus"
)

func TestProvisionKBFolderRenameAndRevokeLifecycle(t *testing.T) {
	t.Setenv(EnvAutoBySensitivity, "true")
	t.Setenv(EnvDefaultSpaceID, "space-default-1")
	t.Setenv(EnvDefaultRootEntryID, "root-entry-1")

	db := openSensitivityAutoSQLite(t)
	if err := db.Exec(`CREATE TABLE knowledge_bases (
		id TEXT PRIMARY KEY,
		tenant_id INTEGER NOT NULL,
		name TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		deleted_at DATETIME
	)`).Error; err != nil {
		t.Fatal(err)
	}
	_ = db.Exec(`INSERT INTO knowledge_bases (id, tenant_id, name) VALUES ('kb-pub', 1, '产品手册库')`).Error
	_ = db.Exec(`INSERT INTO knowledge_bases (id, tenant_id, name) VALUES ('kb-sec', 1, '财务报价库')`).Error
	_ = db.Exec(`INSERT INTO knowledge_bases (id, tenant_id, name) VALUES ('kb-unset', 1, '未设密级库')`).Error

	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-pub', 'PUBLIC')`).Error
	_ = db.Exec(`INSERT INTO kb_sensitivity (kb_id, level) VALUES ('kb-sec', 'RESTRICTED')`).Error

	seedKnowledgeDoc(t, db, 1, "kb-pub", "doc-p1", "安装指南", "企业知识中台安装步骤。")
	seedKnowledgeDoc(t, db, 1, "kb-pub", "doc-p2", "操作规范", "日常维护操作手册。")

	store := NewSQLStore(db)
	reader := NewRealSourceReader(db, RealSourceConfig{AutoBySensitivity: true})
	checker := NewSQLSensitivityChecker(db)
	writer := NewFakeWriter()
	audit := NewMemoryAuditSink()

	svc := NewService(
		store, reader, NewNormalizer(), NewStaticGate(), writer, audit,
		WithDB(db),
		WithRuntimeMode(RuntimeMode{SourceMode: ModeReal, WriterMode: ModeReal, Effective: ModeReal}),
		WithSensitivityChecker(checker),
	)
	defer svc.Stop()

	ctx := context.Background()
	hookbus.Clear()
	hookbus.RegisterLifecycle(NewLifecycleBridge(svc))
	t.Cleanup(hookbus.Clear)

	// 1. 知识库密级概览列表：仅 kb-pub 允许同步，kb-sec 与 kb-unset 均为禁止
	overview, err := svc.ListKnowledgeBaseOverview(ctx, 1)
	if err != nil {
		t.Fatalf("ListKnowledgeBaseOverview: %v", err)
	}
	if overview.DefaultSpaceID != "space-default-1" || overview.DefaultRootEntryID != "root-entry-1" {
		t.Fatalf("unexpected defaults: %+v", overview)
	}
	allowedMap := map[string]bool{}
	for _, item := range overview.KnowledgeBases {
		allowedMap[item.KBID] = item.SyncAllowed
	}
	if !allowedMap["kb-pub"] || allowedMap["kb-sec"] || allowedMap["kb-unset"] {
		t.Fatalf("unexpected sync_allowed map: %+v", allowedMap)
	}

	// 2. 尝试给核心机密库建乐享文件夹 -> 必须 40301 拦截，零文件夹创建
	if _, err := svc.ProvisionKBFolder(ctx, &ProvisionFolderRequest{TenantID: 1, KBID: "kb-sec"}); !errors.Is(err, ErrComplianceDenied) {
		t.Fatalf("expected ErrComplianceDenied for kb-sec, got %v", err)
	}
	if len(writer.Calls().Folders) != 0 {
		t.Fatalf("no folder should be created for secret kb")
	}

	// 3. 给公开库一键建同名文件夹并触发全量同步
	prov, err := svc.ProvisionKBFolder(ctx, &ProvisionFolderRequest{
		TenantID: 1, KBID: "kb-pub", TriggerSync: true,
	})
	if err != nil {
		t.Fatalf("ProvisionKBFolder(kb-pub): %v", err)
	}
	if prov.FolderEntryID == "" || prov.AlreadyMapped {
		t.Fatalf("unexpected provision result: %+v", prov)
	}
	if calls := writer.Calls().Folders; len(calls) != 1 || calls[0].Name != "产品手册库" || calls[0].ParentEntryID != "root-entry-1" {
		t.Fatalf("unexpected CreateFolder call: %+v", calls)
	}

	// 驱动处理入队的 2 篇文档
	for i := 0; i < 4; i++ {
		job, err := store.GetPendingJob(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if job == nil {
			break
		}
		if err := svc.ProcessOne(ctx, job); err != nil {
			t.Fatalf("ProcessOne(%s): %v", job.SourceID, err)
		}
	}
	if got := len(writer.Calls().Creates); got != 2 {
		t.Fatalf("expected 2 docs synced into new folder, got %d", got)
	}

	// 4. 知识库改名 -> 自动触发乐享同名文件夹改名
	hookbus.NotifyKBRenamed(ctx, 1, "kb-pub", "2026新版产品手册库")
	if renames := writer.Calls().Renames; len(renames) != 1 || renames[0].EntryID != prov.FolderEntryID || renames[0].NewName != "2026新版产品手册库" {
		t.Fatalf("expected remote folder rename, got %+v", renames)
	}

	// 5. 单篇文档删除 -> 自动撤回乐享副本，状态置为 StateDenied/REVOKED
	hookbus.NotifyDocDeleted(ctx, 1, "doc-p1")
	if revokes := writer.Calls().Revokes; len(revokes) != 1 {
		t.Fatalf("expected 1 revoke after doc delete, got %+v", revokes)
	}
	st1, err := store.GetState(ctx, SourceKBDocument, "doc-p1")
	if err != nil || st1.State != StateDenied || st1.TargetEntryID != "" || st1.LastError == "" {
		t.Fatalf("doc-p1 expected revoked denied state, got %+v err=%v", st1, err)
	}

	// 6. 整库升级为核心机密 -> 自动禁用映射并撤回剩余已同步文档 doc-p2
	hookbus.NotifyKBLevelChanged(ctx, 1, "kb-pub", "RESTRICTED")
	if revokes := writer.Calls().Revokes; len(revokes) != 2 {
		t.Fatalf("expected 2 total revokes after KB upgraded to RESTRICTED, got %+v", revokes)
	}
	st2, err := store.GetState(ctx, SourceKBDocument, "doc-p2")
	if err != nil || st2.State != StateDenied || st2.TargetEntryID != "" {
		t.Fatalf("doc-p2 expected revoked denied state, got %+v err=%v", st2, err)
	}
	// 映射应已被禁用
	if m, _ := svc.findKBMapping(ctx, "kb-pub", SourceKBDocument); m != nil {
		t.Fatalf("kb-pub mapping must be disabled after upgrade to RESTRICTED, still found %+v", m)
	}
}
