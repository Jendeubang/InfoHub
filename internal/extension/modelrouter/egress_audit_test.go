package modelrouter

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type stubAuditCatalog struct {
	interfaces.ModelService
	models []*types.Model
}

func (s *stubAuditCatalog) ListModels(_ context.Context) ([]*types.Model, error) {
	return s.models, nil
}

func setupEgressAuditDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	stmts := []string{
		`CREATE TABLE hybrid_routing_config (id INTEGER PRIMARY KEY, cloud_enabled BOOLEAN, cloud_allowed_max_level TEXT, local_chat_model_id TEXT, local_rerank_model_id TEXT, local_vlm_model_id TEXT, local_asr_model_id TEXT, cloud_whitelist_domains TEXT, updated_by TEXT, updated_at DATETIME);`,
		`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, tenant_id INTEGER, name TEXT, embedding_model_id TEXT, deleted_at DATETIME);`,
		`CREATE TABLE kb_sensitivity (kb_id TEXT PRIMARY KEY, level TEXT);`,
		`CREATE TABLE mcp_services (id TEXT PRIMARY KEY, tenant_id INTEGER, name TEXT, enabled BOOLEAN, url TEXT, deleted_at DATETIME);`,
		`CREATE TABLE sync_target_mapping (id TEXT PRIMARY KEY, tenant_id INTEGER, knowledge_base_id TEXT, display_name TEXT, enabled BOOLEAN, deleted_at DATETIME);`,
		`CREATE TABLE system_settings (key TEXT PRIMARY KEY, value TEXT);`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			t.Fatalf("schema: %v", err)
		}
	}
	db.Exec(`INSERT INTO hybrid_routing_config (id, cloud_enabled, cloud_allowed_max_level, local_chat_model_id, local_rerank_model_id) VALUES (1, 0, 'INTERNAL', 'm-chat-local', 'm-rerank-local')`)
	db.Exec(`INSERT INTO system_settings VALUES ('auth.registration_mode', '"invite_register"')`)
	return db
}

func TestEgressAudit_AllGreenPass(t *testing.T) {
	t.Setenv("HYBRID_CLOUD_EGRESS_ENABLED", "false")
	t.Setenv("FEATURE_LEXIANG_SYNC_ENABLED", "true")
	t.Setenv("GIN_MODE", "release")
	t.Setenv("IM_GROUP_STRICT_ISOLATION", "true")

	db := setupEgressAuditDB(t)
	db.Exec(`INSERT INTO knowledge_bases VALUES ('kb-fin',10000,'财务部','m-emb-local',NULL),('kb-pub',10000,'制度库','m-emb-local',NULL)`)
	db.Exec(`INSERT INTO kb_sensitivity VALUES ('kb-fin','SENSITIVE'),('kb-pub','INTERNAL')`)
	db.Exec(`INSERT INTO sync_target_mapping VALUES ('map-1',10000,'kb-pub','制度库',1,NULL)`)

	store := NewSQLStore(db)
	catalog := &stubAuditCatalog{
		models: []*types.Model{
			{ID: "m-chat-local", Name: "qwen3:4b", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceLocal},
			{ID: "m-emb-local", Name: "bge-small-zh-v1.5", Type: types.ModelTypeEmbedding, Source: types.ModelSourceLocal},
			{ID: "m-rerank-local", Name: "bge-reranker", Type: types.ModelTypeRerank, Source: types.ModelSourceLocal},
		},
	}
	h := NewHandler(store, NewRouter(store, nil), catalog)
	resp, err := h.runEgressAudit(context.Background(), db, 10000)
	if err != nil {
		t.Fatalf("runEgressAudit: %v", err)
	}
	if resp.OverallStatus != "pass" || resp.Score != 100 {
		t.Fatalf("expected all-green pass score=100, got status=%s score=%d items=%+v", resp.OverallStatus, resp.Score, resp.Items)
	}
	if len(resp.KBEmbeddingAudit) != 2 {
		t.Fatalf("expected 2 KB embedding rows, got %d", len(resp.KBEmbeddingAudit))
	}
}

func TestEgressAudit_DetectsSensitiveRemoteEmbeddingAndLexiangLeak(t *testing.T) {
	t.Setenv("HYBRID_CLOUD_EGRESS_ENABLED", "false")
	t.Setenv("FEATURE_LEXIANG_SYNC_ENABLED", "true")
	t.Setenv("GIN_MODE", "release")

	db := setupEgressAuditDB(t)
	db.Exec(`INSERT INTO knowledge_bases VALUES ('kb-secret',10000,'核心机密库','m-emb-cloud',NULL)`)
	db.Exec(`INSERT INTO kb_sensitivity VALUES ('kb-secret','RESTRICTED')`)
	db.Exec(`INSERT INTO sync_target_mapping VALUES ('map-bad',10000,'kb-secret','核心机密库',1,NULL)`)

	store := NewSQLStore(db)
	catalog := &stubAuditCatalog{
		models: []*types.Model{
			{ID: "m-chat-local", Name: "qwen3:4b", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceLocal},
			{
				ID: "m-emb-cloud", Name: "text-embedding-v4", Type: types.ModelTypeEmbedding, Source: types.ModelSourceRemote,
				Parameters: types.ModelParameters{BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"},
			},
		},
	}
	h := NewHandler(store, NewRouter(store, nil), catalog)
	resp, err := h.runEgressAudit(context.Background(), db, 10000)
	if err != nil {
		t.Fatalf("runEgressAudit: %v", err)
	}
	if resp.OverallStatus != "fail" || resp.Summary.Fail != 2 {
		t.Fatalf("expected fail with 2 failed items (embedding + lexiang), got status=%s summary=%+v", resp.OverallStatus, resp.Summary)
	}
	if resp.KBEmbeddingAudit[0].Compliant {
		t.Fatal("expected sensitive KB bound to cloud embedding to be non-compliant")
	}
}

func TestIsIntranetURL(t *testing.T) {
	for _, u := range []string{
		"http://host.docker.internal:11435/v1",
		"http://127.0.0.1:11434",
		"http://192.168.1.50:8000/v1",
		"http://10.0.0.12:8080",
		"http://weknora-asr:9000",
	} {
		if !isIntranetURL(u) {
			t.Fatalf("expected intranet URL: %s", u)
		}
	}
	for _, u := range []string{
		"https://dashscope.aliyuncs.com/compatible-mode/v1",
		"https://mcp.lexiang-app.com/mcp",
		"https://api.openai.com/v1",
	} {
		if isIntranetURL(u) {
			t.Fatalf("expected public URL: %s", u)
		}
	}
}
