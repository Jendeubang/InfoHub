package wecom

import (
	"context"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupPreviewTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	stmts := []string{
		`CREATE TABLE wecom_department (dept_id INTEGER PRIMARY KEY, name TEXT, parent_id INTEGER, sort INTEGER DEFAULT 0);`,
		`CREATE TABLE wecom_user (id TEXT PRIMARY KEY, userid TEXT, name TEXT, status TEXT, local_user_id TEXT, deleted_at DATETIME);`,
		`CREATE TABLE user_dept_map (user_id TEXT, dept_id INTEGER);`,
		`CREATE TABLE users (id TEXT PRIMARY KEY, tenant_id INTEGER, username TEXT, email TEXT, is_active BOOLEAN, status TEXT, deleted_at DATETIME);`,
		`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, tenant_id INTEGER, name TEXT, deleted_at DATETIME);`,
		`CREATE TABLE kb_sensitivity (kb_id TEXT PRIMARY KEY, level TEXT);`,
		`CREATE TABLE kb_visibility (kb_id TEXT PRIMARY KEY, level TEXT);`,
		`CREATE TABLE kb_dept_grant (kb_id TEXT, dept_id INTEGER, include_children BOOLEAN);`,
		`CREATE TABLE kb_whitelist_entry (kb_id TEXT, subject_type TEXT, subject_id TEXT);`,
		`CREATE TABLE mcp_endpoints (id TEXT PRIMARY KEY, tenant_id INTEGER, name TEXT, description TEXT, enabled BOOLEAN, token_hash TEXT, token_hint TEXT, knowledge_base_ids TEXT, tools TEXT, default_agent_id TEXT, bound_user_id TEXT, rate_limit_per_minute INTEGER, last_used_at DATETIME, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME);`,
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id INTEGER, knowledge_base_id TEXT, title TEXT, file_name TEXT, deleted_at DATETIME);`,
		`CREATE TABLE chunks (id TEXT PRIMARY KEY, knowledge_id TEXT, content TEXT, deleted_at DATETIME);`,
		`CREATE TABLE doc_lifecycle (knowledge_id TEXT PRIMARY KEY, knowledge_base_id TEXT, status TEXT, effective_from DATETIME, effective_to DATETIME);`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			t.Fatalf("exec schema: %v", err)
		}
	}

	// 部门树：1(总公司) -> 2(技术开发部), 3(财务部)
	db.Exec(`INSERT INTO wecom_department VALUES (1,'总公司',0,1),(2,'技术开发部',1,2),(3,'财务部',1,3)`)
	// 员工：tech1(在职、技术开发部、未登录过本地账号)、fin1(在职、财务部、已绑本地账号与 MCP)、resigned1(离职、财务部)
	db.Exec(`INSERT INTO wecom_user VALUES ('u-tech','tech1','张研发','active',NULL,NULL),('u-fin','fin1','李财务','active','local-fin',NULL),('u-off','resigned1','王离职','disabled','local-off',NULL)`)
	db.Exec(`INSERT INTO user_dept_map VALUES ('u-tech',2),('u-fin',3),('u-off',3)`)
	db.Exec(`INSERT INTO users VALUES ('local-fin',10000,'李财务','fin@corp.com',1,'active',NULL),('local-off',10000,'王离职','off@corp.com',0,'disabled',NULL)`)
	// 知识库：公开制度库、财务敏感库(dept=3)、高管白名单库(whitelist=fin1)
	db.Exec(`INSERT INTO knowledge_bases VALUES ('kb-pub',10000,'公司制度',NULL),('kb-fin',10000,'财务报价库',NULL),('kb-wl',10000,'高管白名单库',NULL)`)
	db.Exec(`INSERT INTO kb_sensitivity VALUES ('kb-pub','INTERNAL'),('kb-fin','SENSITIVE'),('kb-wl','RESTRICTED')`)
	db.Exec(`INSERT INTO kb_visibility VALUES ('kb-pub','public'),('kb-fin','dept'),('kb-wl','whitelist')`)
	db.Exec(`INSERT INTO kb_dept_grant VALUES ('kb-fin',3,1)`)
	db.Exec(`INSERT INTO kb_whitelist_entry VALUES ('kb-wl','user','fin1')`)
	// MCP 端点
	db.Exec(`INSERT INTO mcp_endpoints (id,tenant_id,name,description,enabled,token_hash,token_hint,knowledge_base_ids,tools,default_agent_id,bound_user_id,rate_limit_per_minute) VALUES ('ep-fin',10000,'李财务MCP','',1,'h1','mcp_ab12','[]','["grep_chunks"]','','local-fin',60)`)
	// 文档与切片（含一份已过期公开制度）
	past := time.Now().Add(-48 * time.Hour).Format(time.RFC3339)
	db.Exec(`INSERT INTO knowledges VALUES ('doc-pub',10000,'kb-pub','差旅报价规范','travel.md',NULL),('doc-exp',10000,'kb-pub','2023旧报价规范','old.md',NULL),('doc-fin',10000,'kb-fin','2026核心客户报价单','price.md',NULL)`)
	db.Exec(`INSERT INTO chunks VALUES ('c1','doc-pub','公开差旅报价报销标准 500 元',NULL),('c2','doc-exp','2023 旧版报价标准已作废',NULL),('c3','doc-fin','2026 核心客户底价报价 88 万',NULL)`)
	db.Exec(`INSERT INTO doc_lifecycle VALUES ('doc-exp','kb-pub','expired',NULL,?)`, past)

	return db
}

func TestPermissionPreview_ThreeScenarios(t *testing.T) {
	db := setupPreviewTestDB(t)
	h := NewDepartmentsHandler(db)
	ctx := context.Background()

	// 1. 研发员工（未登录本地账号）在 dm_web 视角搜“报价”：能看 kb-pub，拦掉 kb-fin(权限) 与 doc-exp(过期)
	techResp, err := h.evaluatePermissionPreview(ctx, 10000, "tech1", "", "dm_web", "报价", 10)
	if err != nil {
		t.Fatalf("tech preview failed: %v", err)
	}
	if techResp.Summary.AllowedKBs != 1 || techResp.Summary.DeniedKBs != 2 {
		t.Fatalf("unexpected tech KB summary: %+v", techResp.Summary)
	}
	if len(techResp.AllowedHits) != 1 || techResp.AllowedHits[0].KnowledgeID != "doc-pub" {
		t.Fatalf("expected only doc-pub in allowed hits, got %+v", techResp.AllowedHits)
	}
	if len(techResp.BlockedHits) != 2 {
		t.Fatalf("expected 2 blocked hits (kb-fin permission + doc-exp lifecycle), got %+v", techResp.BlockedHits)
	}

	// 2. 财务员工在 workbuddy_mcp 视角：已开通 MCP，3 个库全部放行
	finMCP, err := h.evaluatePermissionPreview(ctx, 10000, "fin1", "", "workbuddy_mcp", "报价", 10)
	if err != nil {
		t.Fatalf("fin mcp preview failed: %v", err)
	}
	if finMCP.MCP.Status != "bound_active" || finMCP.Summary.AllowedKBs != 3 {
		t.Fatalf("expected fin bound_active & 3 allowed KBs, got mcp=%+v summary=%+v", finMCP.MCP, finMCP.Summary)
	}

	// 3. 同一位财务员工切到 group_bot（群聊防串密）视角：只允许 kb-pub，kb-fin 与 kb-wl 强制拦截！
	finGroup, err := h.evaluatePermissionPreview(ctx, 10000, "fin1", "", "group_bot", "报价", 10)
	if err != nil {
		t.Fatalf("fin group preview failed: %v", err)
	}
	if finGroup.Summary.AllowedKBs != 1 || finGroup.Summary.DeniedKBs != 2 {
		t.Fatalf("expected group downgrade to 1 allowed / 2 denied, got %+v", finGroup.Summary)
	}

	// 4. 离职员工在 workbuddy_mcp 视角：0 个库允许，全部拦截
	offResp, err := h.evaluatePermissionPreview(ctx, 10000, "resigned1", "", "workbuddy_mcp", "报价", 10)
	if err != nil {
		t.Fatalf("offboarded preview failed: %v", err)
	}
	if offResp.Summary.AllowedKBs != 0 || offResp.Summary.DeniedKBs != 3 {
		t.Fatalf("expected offboarded employee 0 allowed KBs, got %+v", offResp.Summary)
	}
}
