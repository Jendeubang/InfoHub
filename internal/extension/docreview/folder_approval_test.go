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

func TestFolderThreeTierPermissionsSameDepartment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupFolderApprovalTestDB(t)
	SetGlobalFolderApprovalDB(db)
	defer SetGlobalFolderApprovalDB(nil)

	repo := NewRepository(db)
	h := NewHandler(repo)

	r := gin.New()
	r.PUT("/folder-managers", func(c *gin.Context) {
		c.Request = c.Request.WithContext(testCtxWithUser("user-admin", true))
		h.UpsertFolderManager(c)
	})

	// 配置目录 "品质标准": 文件夹管理员=张三(zhangsan)，授权可编辑普通成员=李四(lisi)，同部门其他人=王五(wangwu，纯只读)
	body, _ := json.Marshal(map[string]any{
		"kb_id":                 "kb-1",
		"folder_path":           "品质标准",
		"manager_ids":           []string{"zhangsan"},
		"editor_ids":            []string{"lisi"},
		"require_upload_review": true,
		"require_delete_review": true,
	})
	req := httptest.NewRequest(http.MethodPut, "/folder-managers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("upsert 3-tier folder rule failed: %d %s", w.Code, w.Body.String())
	}

	mgrCtx := testCtxWithUser("user-mgr", false)
	editorCtx := testCtxWithUser("user-emp", false)
	viewerCtx := testCtxWithUser("user-other", false)

	// 1. 管理员张三：manager 角色、可上传/删、IsActorAnyFolderManager=true
	if role := ResolveActorFolderRole(mgrCtx, db, "kb-1", "品质标准/来料"); role != "manager" {
		t.Fatalf("expected manager role for zhangsan, got %q", role)
	}
	if !IsActorAnyFolderManager(mgrCtx) {
		t.Fatalf("expected zhangsan IsActorAnyFolderManager=true")
	}
	// 2. 授权可编辑成员李四：editor 角色、在“品质标准/来料”可上传/删，但在未授权目录“财务”不可上传/删，且不是文件夹管理员
	if role := ResolveActorFolderRole(editorCtx, db, "kb-1", "品质标准/来料"); role != "editor" {
		t.Fatalf("expected editor role for lisi, got %q", role)
	}
	if !CanActorUploadToFolder(editorCtx, "kb-1", "品质标准/来料") || CanActorUploadToFolder(editorCtx, "kb-1", "财务") {
		t.Fatalf("expected lisi can upload ONLY to 品质标准/来料, not 财务")
	}
	if IsActorAnyFolderManager(editorCtx) {
		t.Fatalf("expected lisi IsActorAnyFolderManager=false")
	}
	// 3. 同部门普通只读成员王五：无任何目录写权限
	if CanActorUploadToFolder(viewerCtx, "kb-1", "品质标准/来料") || CanActorDeleteInFolder(viewerCtx, "kb-1", "品质标准/来料") {
		t.Fatalf("expected readonly viewer wangwu denied upload/delete")
	}

	// 4. 空间所有者（即便不是 SystemAdmin 且不在文件夹负责人名单中）上传与删除均默认免审
	ownerCtx := context.WithValue(testCtxWithUser("user-owner-only", false), types.TenantRoleContextKey, types.TenantRoleOwner)
	ownerDoc := &types.Knowledge{
		ID:              "doc-owner-1",
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		Title:           "老板直传.pdf",
		FolderPath:      "品质标准/来料",
	}
	if _, pending, err := EnforceFolderUploadApproval(ownerCtx, db, ownerDoc); err != nil || pending {
		t.Fatalf("expected workspace owner upload to bypass folder approval, got pending=%v err=%v", pending, err)
	}
	if _, intercepted, err := InterceptFolderDeleteWithDB(ownerCtx, db, 1, ownerDoc); err != nil || intercepted {
		t.Fatalf("expected workspace owner delete to bypass folder approval, got intercepted=%v err=%v", intercepted, err)
	}

	// 5. 授权编辑李四上传进入待审后，IsActorPendingUploader 仅对提交人李四返回 true（防止前端进度轮询误报“已删除”）
	edDoc := &types.Knowledge{
		ID:              "doc-ed-pending",
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		Title:           "编辑提交待审.pdf",
		FolderPath:      "品质标准/来料",
	}
	if _, pending, err := EnforceFolderUploadApproval(editorCtx, db, edDoc); err != nil || !pending {
		t.Fatalf("expected editor upload to enter pending approval, got pending=%v err=%v", pending, err)
	}
	if !IsActorPendingUploader(editorCtx, "doc-ed-pending") {
		t.Fatalf("expected IsActorPendingUploader=true for uploader lisi")
	}
	if IsActorPendingUploader(viewerCtx, "doc-ed-pending") {
		t.Fatalf("expected IsActorPendingUploader=false for unrelated viewer wangwu")
	}

	// 6. 整文件夹删除权限核对：
	//    - 根目录禁止删除；管理员/所有者直通；文件夹管理员可删自己管辖目录；
	//    - 授权可编辑成员(editor)与普通只读成员(viewer)均严禁整目录删除；
	//    - 若子目录单独指定了其他负责人，父目录管理员不可越权删除。
	if err := CheckFolderSubtreeDeletePermission(mgrCtx, "kb-1", "", true); err == nil {
		t.Fatalf("expected root folder delete rejected")
	}
	if err := CheckFolderSubtreeDeletePermission(viewerCtx, "kb-1", "品质标准", true); err != nil {
		t.Fatalf("expected KB admin/owner allowed to delete folder, got %v", err)
	}
	if err := CheckFolderSubtreeDeletePermission(mgrCtx, "kb-1", "品质标准", false); err != nil {
		t.Fatalf("expected folder manager allowed to delete managed folder, got %v", err)
	}
	if err := CheckFolderSubtreeDeletePermission(editorCtx, "kb-1", "品质标准", false); err == nil {
		t.Fatalf("expected folder editor denied whole-folder delete")
	}
	if err := CheckFolderSubtreeDeletePermission(viewerCtx, "kb-1", "品质标准", false); err == nil {
		t.Fatalf("expected readonly viewer denied whole-folder delete")
	}
	subBody, _ := json.Marshal(map[string]any{
		"kb_id":       "kb-1",
		"folder_path": "品质标准/机密子项",
		"manager_ids": []string{"wangwu"},
	})
	subReq := httptest.NewRequest(http.MethodPut, "/folder-managers", bytes.NewReader(subBody))
	subReq.Header.Set("Content-Type", "application/json")
	subW := httptest.NewRecorder()
	r.ServeHTTP(subW, subReq)
	if subW.Code != http.StatusOK {
		t.Fatalf("upsert child rule failed: %d", subW.Code)
	}
	if err := CheckFolderSubtreeDeletePermission(mgrCtx, "kb-1", "品质标准", false); err == nil {
		t.Fatalf("expected parent manager blocked when child folder has exclusive manager")
	}

	// 7. 后台自动群聊归档（无登录用户身份且 Channel=chat-capture）不误入人工审核队列
	autoDoc := &types.Knowledge{
		ID:              "doc-auto-chat-1",
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		Title:           "【群聊日报】测试群-2026-12-24.md",
		FolderPath:      "品质标准",
		Channel:         "chat-capture",
	}
	if _, pending, err := EnforceFolderUploadApproval(context.Background(), db, autoDoc); err != nil || pending {
		t.Fatalf("expected headless chat-capture auto archive to bypass folder approval, got pending=%v err=%v", pending, err)
	}

	// 8. 批量通过接口：管理员批量通过 2 条待审记录，无权人员调用被 403 拦截
	r.POST("/approvals/batch-decide", func(c *gin.Context) {
		actor := c.GetHeader("X-Test-User")
		c.Request = c.Request.WithContext(testCtxWithUser(actor, actor == "user-admin"))
		h.BatchDecideApprovals(c)
	})
	docB1 := &types.Knowledge{ID: "doc-b1", TenantID: 1, KnowledgeBaseID: "kb-1", Title: "b1.pdf", FolderPath: "品质标准"}
	docB2 := &types.Knowledge{ID: "doc-b2", TenantID: 1, KnowledgeBaseID: "kb-1", Title: "b2.pdf", FolderPath: "品质标准"}
	apB1, _, err := EnforceFolderUploadApproval(editorCtx, db, docB1)
	if err != nil || apB1 == nil {
		t.Fatalf("create b1 approval failed: %v", err)
	}
	apB2, _, err := EnforceFolderUploadApproval(editorCtx, db, docB2)
	if err != nil || apB2 == nil {
		t.Fatalf("create b2 approval failed: %v", err)
	}
	batchPayload, _ := json.Marshal(map[string]any{"ids": []string{apB1.ID, apB2.ID}, "decision": "approve", "comment": "批量核验通过"})
	// 非负责人王五被拒
	unauthReq := httptest.NewRequest(http.MethodPost, "/approvals/batch-decide", bytes.NewReader(batchPayload))
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthReq.Header.Set("X-Test-User", "user-other")
	unauthW := httptest.NewRecorder()
	r.ServeHTTP(unauthW, unauthReq)
	if unauthW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized batch approve, got %d %s", unauthW.Code, unauthW.Body.String())
	}
	// 文件夹管理员张三批量通过 2 项
	okReq := httptest.NewRequest(http.MethodPost, "/approvals/batch-decide", bytes.NewReader(batchPayload))
	okReq.Header.Set("Content-Type", "application/json")
	okReq.Header.Set("X-Test-User", "user-mgr")
	okW := httptest.NewRecorder()
	r.ServeHTTP(okW, okReq)
	if okW.Code != http.StatusOK || !bytes.Contains(okW.Body.Bytes(), []byte(`"succeeded":2`)) {
		t.Fatalf("expected batch approve 2 succeeded, got %d %s", okW.Code, okW.Body.String())
	}
}

func TestFolderApprovalBlocksSelfApprovalAndCrossTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupFolderApprovalTestDB(t)
	SetGlobalFolderApprovalDB(db)
	defer SetGlobalFolderApprovalDB(nil)

	repo := NewRepository(db)
	h := NewHandler(repo)

	r := gin.New()
	r.POST("/approvals/:id/decide", func(c *gin.Context) {
		uid := c.GetHeader("X-Test-User")
		tid := uint64(1)
		if c.GetHeader("X-Test-Tenant") == "2" {
			tid = 2
		}
		ctx := context.WithValue(context.Background(), types.TenantIDContextKey, tid)
		ctx = context.WithValue(ctx, types.UserIDContextKey, uid)
		c.Request = c.Request.WithContext(ctx)
		h.DecideApproval(c)
	})

	// 1. 生成一条由 user-emp 提交的待审批工单
	if err := ensureFolderGovTables(db); err != nil {
		t.Fatalf("ensure tables: %v", err)
	}
	db.Exec(`INSERT INTO kb_folder_managers (kb_id, folder_path, tenant_id, manager_ids_json, manager_names_json, editor_ids_json, editor_names_json, require_upload_review, require_delete_review, updated_by, updated_at) VALUES ('kb-1', '制度', 1, '["zhangsan"]', '["张三"]', '[]', '[]', 1, 1, 'admin', CURRENT_TIMESTAMP)`)
	doc := &types.Knowledge{ID: "doc-self-1", TenantID: 1, KnowledgeBaseID: "kb-1", Title: "self.pdf", FolderPath: "制度"}
	db.Exec(`INSERT INTO knowledges (id, tenant_id, knowledge_base_id, title, file_name, folder_path) VALUES ('doc-self-1', 1, 'kb-1', 'self.pdf', 'self.pdf', '制度')`)
	ap, pending, err := EnforceFolderUploadApproval(testCtxWithUser("user-emp", false), db, doc)
	if err != nil || !pending || ap == nil {
		t.Fatalf("expected pending approval, got ap=%v pending=%v err=%v", ap, pending, err)
	}

	// 2. 跨租户（tenant=2）试图审批 tenant=1 的工单必须返回 403/404
	decideBody, _ := json.Marshal(map[string]any{"decision": "approve"})
	crossReq := httptest.NewRequest(http.MethodPost, "/approvals/"+ap.ID+"/decide", bytes.NewReader(decideBody))
	crossReq.Header.Set("Content-Type", "application/json")
	crossReq.Header.Set("X-Test-User", "user-mgr")
	crossReq.Header.Set("X-Test-Tenant", "2")
	crossW := httptest.NewRecorder()
	r.ServeHTTP(crossW, crossReq)
	if crossW.Code != http.StatusForbidden && crossW.Code != http.StatusNotFound {
		t.Fatalf("expected cross-tenant decide rejected (403/404), got %d %s", crossW.Code, crossW.Body.String())
	}

	// 3. 发起人自己（即便被设成负责人）也严禁自审通过
	if err := db.Exec(`INSERT INTO doc_change_approvals (id, tenant_id, kb_id, kb_name, folder_path, knowledge_id, doc_title, action_type, status, requested_by, requester_name, reason, reviewer_ids_json, reviewer_names_json, created_at) VALUES ('ap-self-mgr', 1, 'kb-1', '研发制度库', '制度', 'doc-self-1', 'self.pdf', 'upload', 'pending', 'user-mgr', '张三', 'test', '["zhangsan"]', '["张三"]', CURRENT_TIMESTAMP)`).Error; err != nil {
		t.Fatalf("create self approval: %v", err)
	}
	selfReq := httptest.NewRequest(http.MethodPost, "/approvals/ap-self-mgr/decide", bytes.NewReader(decideBody))
	selfReq.Header.Set("Content-Type", "application/json")
	selfReq.Header.Set("X-Test-User", "user-mgr")
	selfW := httptest.NewRecorder()
	r.ServeHTTP(selfW, selfReq)
	if selfW.Code != http.StatusForbidden {
		t.Fatalf("expected self-approval blocked with 403, got %d %s", selfW.Code, selfW.Body.String())
	}
}
