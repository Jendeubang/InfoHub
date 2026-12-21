package docreview

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupFolderApprovalTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	ddls := []string{
		`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, name TEXT, tenant_id BIGINT)`,
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id BIGINT, knowledge_base_id TEXT, title TEXT, file_name TEXT, folder_path TEXT, deleted_at TIMESTAMP NULL)`,
		`CREATE TABLE doc_lifecycle (id TEXT PRIMARY KEY, knowledge_id TEXT, knowledge_base_id TEXT, tenant_id BIGINT, doc_no TEXT, doc_version TEXT, status TEXT, reviewed_by TEXT, reviewed_at TIMESTAMP NULL, published_at TIMESTAMP NULL, created_at TIMESTAMP, updated_at TIMESTAMP)`,
		`CREATE TABLE wecom_user (id TEXT PRIMARY KEY, userid TEXT, local_user_id TEXT, name TEXT, status TEXT, deleted_at TIMESTAMP NULL)`,
	}
	for _, ddl := range ddls {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("exec ddl %s: %v", ddl, err)
		}
	}
	db.Exec(`INSERT INTO knowledge_bases (id, name, tenant_id) VALUES ('kb-1', '研发制度库', 1)`)
	db.Exec(`INSERT INTO wecom_user (id, userid, local_user_id, name, status) VALUES ('wu-mgr', 'zhangsan', 'user-mgr', '张三', 'active')`)
	db.Exec(`INSERT INTO wecom_user (id, userid, local_user_id, name, status) VALUES ('wu-emp', 'lisi', 'user-emp', '李四', 'active')`)
	db.Exec(`INSERT INTO wecom_user (id, userid, local_user_id, name, status) VALUES ('wu-other', 'wangwu', 'user-other', '王五', 'active')`)
	return db
}

func testCtxWithUser(userID string, isAdmin bool) context.Context {
	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(1))
	ctx = context.WithValue(ctx, types.UserIDContextKey, userID)
	if isAdmin {
		ctx = context.WithValue(ctx, types.SystemAdminContextKey, true)
	}
	return ctx
}

func TestFolderManagerInheritanceAndUploadApprovalFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupFolderApprovalTestDB(t)
	SetGlobalFolderApprovalDB(db)
	defer SetGlobalFolderApprovalDB(nil)

	repo := NewRepository(db)
	h := NewHandler(repo)

	var deletedDocs []string
	h.SetKnowledgeDeleter(func(ctx context.Context, tenantID uint64, kbID string, ids []string) error {
		deletedDocs = append(deletedDocs, ids...)
		return nil
	})

	r := gin.New()
	r.PUT("/folder-managers", func(c *gin.Context) {
		c.Request = c.Request.WithContext(testCtxWithUser("user-admin", true))
		h.UpsertFolderManager(c)
	})
	r.POST("/approvals/:id/decide", func(c *gin.Context) {
		uid := c.GetHeader("X-Test-User")
		isAdmin := c.GetHeader("X-Test-Admin") == "true"
		c.Request = c.Request.WithContext(testCtxWithUser(uid, isAdmin))
		h.DecideApproval(c)
	})

	// 1. 设置父目录 "质量标准" 的负责人为 张三(zhangsan)
	body, _ := json.Marshal(map[string]any{
		"kb_id":                 "kb-1",
		"folder_path":           "质量标准",
		"manager_ids":           []string{"zhangsan"},
		"require_upload_review": true,
		"require_delete_review": true,
	})
	req := httptest.NewRequest(http.MethodPut, "/folder-managers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("upsert folder manager failed: code=%d body=%s", w.Code, w.Body.String())
	}

	// 2. 子目录 "质量标准/外观检测" 继承父目录负责人规则
	docUpload := &types.Knowledge{
		ID:              "doc-u1",
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		Title:           "外观飞边判定标准.pdf",
		FileName:        "外观飞边判定标准.pdf",
		FolderPath:      "质量标准/外观检测",
	}
	db.Exec(`INSERT INTO knowledges (id, tenant_id, knowledge_base_id, title, file_name, folder_path) VALUES ('doc-u1', 1, 'kb-1', '外观飞边判定标准.pdf', '外观飞边判定标准.pdf', '质量标准/外观检测')`)

	// 普通有上传权限员工李四上传 -> 应进入 in_review 并生成待审工单
	approval, pending, err := EnforceFolderUploadApproval(testCtxWithUser("user-emp", false), db, docUpload)
	if err != nil || !pending || approval == nil {
		t.Fatalf("expected upload pending approval, got approval=%v pending=%v err=%v", approval, pending, err)
	}
	var lcStatus string
	db.Table("doc_lifecycle").Where("knowledge_id = ?", "doc-u1").Pluck("status", &lcStatus)
	if lcStatus != StatusInReview {
		t.Fatalf("expected doc_lifecycle status=in_review, got %q", lcStatus)
	}

	// 3. 无关人员王五尝试审核 -> 应被 403 拒绝
	decideBody, _ := json.Marshal(map[string]any{"decision": "approve"})
	req = httptest.NewRequest(http.MethodPost, "/approvals/"+approval.ID+"/decide", bytes.NewReader(decideBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User", "user-other")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized reviewer, got %d body=%s", w.Code, w.Body.String())
	}

	// 4. 负责人张三（本地账号 user-mgr 绑定企微 zhangsan）审核通过 -> 文档变为 published
	req = httptest.NewRequest(http.MethodPost, "/approvals/"+approval.ID+"/decide", bytes.NewReader(decideBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User", "user-mgr")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for folder manager approval, got %d body=%s", w.Code, w.Body.String())
	}
	db.Table("doc_lifecycle").Where("knowledge_id = ?", "doc-u1").Pluck("status", &lcStatus)
	if lcStatus != StatusPublished {
		t.Fatalf("expected doc_lifecycle status=published after approve, got %q", lcStatus)
	}

	// 5. 负责人张三本人上传文档 -> 直接生效，无需审核
	docMgrUpload := &types.Knowledge{
		ID:              "doc-u2",
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		Title:           "负责人直传.md",
		FolderPath:      "质量标准/外观检测",
	}
	_, pendingMgr, err := EnforceFolderUploadApproval(testCtxWithUser("user-mgr", false), db, docMgrUpload)
	if err != nil || pendingMgr {
		t.Fatalf("expected manager self-upload to bypass review, got pending=%v err=%v", pendingMgr, err)
	}

	// 6. 普通员工李四删除文档 -> 应被拦截，生成 delete 待审工单
	delApproval, intercepted, err := InterceptFolderDeleteWithDB(testCtxWithUser("user-emp", false), db, 1, docUpload)
	if err != nil || !intercepted || delApproval == nil {
		t.Fatalf("expected delete intercepted, got approval=%v intercepted=%v err=%v", delApproval, intercepted, err)
	}
	if len(deletedDocs) != 0 {
		t.Fatalf("doc should NOT be deleted before approval, got %v", deletedDocs)
	}

	// 7. 负责人张三同意删除 -> 触发实际删除回调
	req = httptest.NewRequest(http.MethodPost, "/approvals/"+delApproval.ID+"/decide", bytes.NewReader(decideBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User", "user-mgr")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete approve, got %d body=%s", w.Code, w.Body.String())
	}
	if len(deletedDocs) != 1 || deletedDocs[0] != "doc-u1" {
		t.Fatalf("expected doc-u1 deleted after approval, got %v", deletedDocs)
	}

	// 8. 测试驳回上传自动清理文档
	docReject := &types.Knowledge{
		ID:              "doc-u3",
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		Title:           "不合格草稿.docx",
		FolderPath:      "质量标准",
	}
	rejApproval, pendingRej, err := EnforceFolderUploadApproval(testCtxWithUser("user-emp", false), db, docReject)
	if err != nil || !pendingRej || rejApproval == nil {
		t.Fatalf("expected doc-u3 pending upload approval")
	}
	rejBody, _ := json.Marshal(map[string]any{"decision": "reject", "comment": "内容不规范"})
	req = httptest.NewRequest(http.MethodPost, "/approvals/"+rejApproval.ID+"/decide", bytes.NewReader(rejBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User", "user-mgr")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on upload reject, got %d body=%s", w.Code, w.Body.String())
	}
	if len(deletedDocs) != 2 || deletedDocs[1] != "doc-u3" {
		t.Fatalf("expected doc-u3 deleted after upload rejection, got %v", deletedDocs)
	}
}
