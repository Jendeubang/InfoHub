package docreview

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestAssignOwnerAndRetrievalBadge(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.Exec(`CREATE TABLE wecom_department (dept_id INTEGER PRIMARY KEY, name TEXT);`)
	db.Exec(`INSERT INTO wecom_department VALUES (3, '技术开发部')`)

	ctx := context.Background()
	if err := upsertDocOwnerDB(ctx, db, 10000, "doc-1", "YeZhenBang", "叶振邦", "admin"); err != nil {
		t.Fatalf("upsert owner: %v", err)
	}

	deptID := int64(3)
	past := time.Now().Add(-24 * time.Hour)
	rows := []LifecycleRow{
		{KnowledgeID: "doc-1", Status: StatusPublished, OwnerDeptID: &deptID},
		{KnowledgeID: "doc-2", Status: StatusPublished, EffectiveTo: &past},
		{KnowledgeID: "doc-3", Status: StatusSuperseded},
	}
	h := NewHandler(&Repository{db: db})
	h.enrichLedgerRows(ctx, rows)

	if !rows[0].Retrievable || rows[0].OwnerName != "叶振邦" || rows[0].OwnerDeptName != "技术开发部" {
		t.Fatalf("unexpected active row: %+v", rows[0])
	}
	if rows[1].Retrievable || rows[1].RetrievalStatusLabel != "已自动退出检索（已过期）" {
		t.Fatalf("expected expired row marked excluded, got %+v", rows[1])
	}
	if rows[2].Retrievable || rows[2].RetrievalStatusLabel != "已自动退出检索（已被替代）" {
		t.Fatalf("expected superseded row marked excluded, got %+v", rows[2])
	}
}

func TestLedgerAutoBackfillBatchAndFolderOwnerAssignment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	ddls := []string{
		`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, name TEXT, tenant_id BIGINT)`,
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id BIGINT, knowledge_base_id TEXT, title TEXT, file_name TEXT, file_type TEXT, folder_path TEXT, created_at TIMESTAMP, deleted_at TIMESTAMP NULL)`,
		`CREATE TABLE doc_lifecycle (id TEXT PRIMARY KEY, knowledge_id TEXT, knowledge_base_id TEXT, tenant_id BIGINT, doc_no TEXT, doc_version TEXT, status TEXT, published_at TIMESTAMP NULL, created_at TIMESTAMP, updated_at TIMESTAMP)`,
		`CREATE TABLE wecom_user (id TEXT PRIMARY KEY, userid TEXT, name TEXT, deleted_at TIMESTAMP NULL)`,
	}
	for _, ddl := range ddls {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("ddl failed: %v", err)
		}
	}
	now := time.Now().UTC()
	db.Exec(`INSERT INTO knowledge_bases VALUES ('kb-1', '小智蜂公开库', 1)`)
	db.Exec(`INSERT INTO wecom_user VALUES ('u1', 'zhangsan', '张三', NULL), ('u2', 'lisi', '李四', NULL)`)
	db.Exec(`INSERT INTO knowledges VALUES ('doc-1', 1, 'kb-1', '企业简介.pdf', '企业简介.pdf', 'pdf', '销售资料', ?, NULL)`, now)
	db.Exec(`INSERT INTO knowledges VALUES ('doc-2', 1, 'kb-1', '报价单.pdf', '报价单.pdf', 'pdf', '销售资料/2026', ?, NULL)`, now)
	db.Exec(`INSERT INTO knowledges VALUES ('doc-3', 1, 'kb-1', '研发手册.pdf', '研发手册.pdf', 'pdf', '研发', ?, NULL)`, now)

	repo := NewRepository(db)
	h := NewHandler(repo)

	r := gin.New()
	r.GET("/ledger", func(c *gin.Context) {
		c.Request = c.Request.WithContext(testCtxWithUser("admin-1", true))
		h.Ledger(c)
	})
	r.POST("/owners/batch", func(c *gin.Context) {
		c.Request = c.Request.WithContext(testCtxWithUser("admin-1", true))
		h.BatchAssignOwner(c)
	})
	r.POST("/owners/by-folder", func(c *gin.Context) {
		c.Request = c.Request.WithContext(testCtxWithUser("admin-1", true))
		h.AssignFolderOwner(c)
	})

	// 1. 历史未入台账的 3 篇普通 PDF 在查询台账时应全部自动补录展示
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ledger", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ledger failed: %d %s", w.Code, w.Body.String())
	}
	var ledgerResp struct {
		Data []LifecycleRow `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &ledgerResp)
	if len(ledgerResp.Data) != 3 {
		t.Fatalf("expected 3 auto-backfilled docs in ledger, got %d", len(ledgerResp.Data))
	}

	// 2. 按文件夹指派「销售资料」（含子目录「销售资料/2026」）给张三
	folderBody, _ := json.Marshal(map[string]any{
		"kb_id":              "kb-1",
		"folder_path":        "销售资料",
		"include_subfolders": true,
		"owner_wecom_userid": "zhangsan",
	})
	req := httptest.NewRequest(http.MethodPost, "/owners/by-folder", bytes.NewReader(folderBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("folder assign failed: %d %s", w.Code, w.Body.String())
	}
	var fResp struct {
		Data struct {
			UpdatedDocs int `json:"updated_docs"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &fResp)
	if fResp.Data.UpdatedDocs != 2 {
		t.Fatalf("expected 2 docs updated under 销售资料, got %d", fResp.Data.UpdatedDocs)
	}

	// 3. 批量指派 doc-3 给李四
	batchBody, _ := json.Marshal(map[string]any{
		"knowledge_ids":      []string{"doc-3"},
		"owner_wecom_userid": "lisi",
	})
	req = httptest.NewRequest(http.MethodPost, "/owners/batch", bytes.NewReader(batchBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("batch assign failed: %d %s", w.Code, w.Body.String())
	}

	// 4. 新上传到「销售资料/2026/Q4」的文档自动继承文件夹默认 Owner 张三
	newDoc := &types.Knowledge{ID: "doc-4", TenantID: 1, KnowledgeBaseID: "kb-1", FolderPath: "销售资料/2026/Q4"}
	if err := ApplyInheritedFolderOwner(context.Background(), db, newDoc); err != nil {
		t.Fatalf("apply inherited owner failed: %v", err)
	}
	var inheritedUID string
	db.Table("doc_owner_assignments").Where("knowledge_id = ?", "doc-4").Pluck("owner_wecom_userid", &inheritedUID)
	if inheritedUID != "zhangsan" {
		t.Fatalf("expected doc-4 to inherit owner zhangsan, got %q", inheritedUID)
	}
}
