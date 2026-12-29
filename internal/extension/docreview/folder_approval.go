package docreview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/chataudit"
	"github.com/Tencent/WeKnora/internal/extension/lexiangsync/hookbus"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	ApprovalActionUpload = "upload"
	ApprovalActionDelete = "delete"

	ApprovalStatusPending  = "pending"
	ApprovalStatusApproved = "approved"
	ApprovalStatusRejected = "rejected"
)

// KnowledgeDeleterFn 由 container 注入，用于在审核通过删除或驳回上传时触发异步彻底删除。
type KnowledgeDeleterFn func(ctx context.Context, tenantID uint64, kbID string, ids []string) error

var (
	folderGovTableMu       sync.Mutex
	folderGovTableOnce     sync.Map
	globalFolderApprovalDB atomic.Pointer[gorm.DB]
)

// SetGlobalFolderApprovalDB 注册进程级数据库连接，供 KnowledgeHandler 等上游边界调用文件夹审核拦截。
func SetGlobalFolderApprovalDB(db *gorm.DB) {
	globalFolderApprovalDB.Store(db)
}

// GetGlobalFolderApprovalDB 返回已注册的数据库连接。
func GetGlobalFolderApprovalDB() *gorm.DB {
	return globalFolderApprovalDB.Load()
}

// SetKnowledgeDeleter 注入审核后执行文档删除的回调。
func (h *Handler) SetKnowledgeDeleter(fn KnowledgeDeleterFn) {
	if h != nil {
		h.deleteKnowledgeFn = fn
	}
}

// FolderManagerRule 定义单个知识库文件夹的管理员、授权可编辑成员及上传/删除审核开关。
// FolderPath == "" 表示整个知识库根目录（其下所有未单独配置规则的子文件夹自动继承）。
// 同部门三档权限：
//  1. 文件夹管理员（ManagerIDs）：免审直接上传/删除 + 负责在「文档治理」审核本目录申请
//  2. 授权可编辑成员（EditorIDs）：即使空间角色仅为访客，也可在本目录上传/删除，但需经文件夹管理员审核通过才生效
//  3. 未列入以上两名单的同部门普通成员：纯只读，只能查看与 AI 提问
type FolderManagerRule struct {
	KBID                string    `json:"kb_id"`
	KBName              string    `json:"kb_name,omitempty"`
	FolderPath          string    `json:"folder_path"`
	TenantID            uint64    `json:"tenant_id"`
	ManagerIDs          []string  `json:"manager_ids"`
	ManagerNames        []string  `json:"manager_names"`
	EditorIDs           []string  `json:"editor_ids"`
	EditorNames         []string  `json:"editor_names"`
	RequireUploadReview bool      `json:"require_upload_review"`
	RequireDeleteReview bool      `json:"require_delete_review"`
	UpdatedBy           string    `json:"updated_by,omitempty"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// DocChangeApproval 表示一条受控文件夹下的文档上传录入或删除审核单。
type DocChangeApproval struct {
	ID            string     `json:"id"`
	TenantID      uint64     `json:"tenant_id"`
	KBID          string     `json:"kb_id"`
	KBName        string     `json:"kb_name"`
	FolderPath    string     `json:"folder_path"`
	KnowledgeID   string     `json:"knowledge_id"`
	DocTitle      string     `json:"doc_title"`
	ActionType    string     `json:"action_type"` // "upload" | "delete"
	Status        string     `json:"status"`      // "pending" | "approved" | "rejected"
	RequestedBy   string     `json:"requested_by"`
	RequesterName string     `json:"requester_name"`
	Reason        string     `json:"reason"`
	ReviewerIDs   []string   `json:"reviewer_ids"`
	ReviewerNames []string   `json:"reviewer_names"`
	ReviewedBy    string     `json:"reviewed_by,omitempty"`
	ReviewerName  string     `json:"reviewer_name,omitempty"`
	ReviewComment string     `json:"review_comment,omitempty"`
	CanReview     bool       `json:"can_review"`
	IsAdminProxy  bool       `json:"is_admin_proxy,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	ReviewedAt    *time.Time `json:"reviewed_at,omitempty"`
}

type folderManagerDBRow struct {
	KBID                string    `gorm:"column:kb_id"`
	FolderPath          string    `gorm:"column:folder_path"`
	TenantID            uint64    `gorm:"column:tenant_id"`
	ManagerIDsJSON      string    `gorm:"column:manager_ids_json"`
	ManagerNamesJSON    string    `gorm:"column:manager_names_json"`
	EditorIDsJSON       string    `gorm:"column:editor_ids_json"`
	EditorNamesJSON     string    `gorm:"column:editor_names_json"`
	RequireUploadReview bool      `gorm:"column:require_upload_review"`
	RequireDeleteReview bool      `gorm:"column:require_delete_review"`
	UpdatedBy           string    `gorm:"column:updated_by"`
	UpdatedAt           time.Time `gorm:"column:updated_at"`
}

type docChangeApprovalDBRow struct {
	ID                string     `gorm:"column:id"`
	TenantID          uint64     `gorm:"column:tenant_id"`
	KBID              string     `gorm:"column:kb_id"`
	KBName            string     `gorm:"column:kb_name"`
	FolderPath        string     `gorm:"column:folder_path"`
	KnowledgeID       string     `gorm:"column:knowledge_id"`
	DocTitle          string     `gorm:"column:doc_title"`
	ActionType        string     `gorm:"column:action_type"`
	Status            string     `gorm:"column:status"`
	RequestedBy       string     `gorm:"column:requested_by"`
	RequesterName     string     `gorm:"column:requester_name"`
	Reason            string     `gorm:"column:reason"`
	ReviewerIDsJSON   string     `gorm:"column:reviewer_ids_json"`
	ReviewerNamesJSON string     `gorm:"column:reviewer_names_json"`
	ReviewedBy        string     `gorm:"column:reviewed_by"`
	ReviewerName      string     `gorm:"column:reviewer_name"`
	ReviewComment     string     `gorm:"column:review_comment"`
	CreatedAt         time.Time  `gorm:"column:created_at"`
	ReviewedAt        *time.Time `gorm:"column:reviewed_at"`
}

func ensureFolderGovTables(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if _, ok := folderGovTableOnce.Load(db); ok {
		return nil
	}
	folderGovTableMu.Lock()
	defer folderGovTableMu.Unlock()
	if _, ok := folderGovTableOnce.Load(db); ok {
		return nil
	}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS kb_folder_managers (
			kb_id TEXT NOT NULL,
			folder_path TEXT NOT NULL DEFAULT '',
			tenant_id BIGINT NOT NULL DEFAULT 0,
			manager_ids_json TEXT NOT NULL DEFAULT '[]',
			manager_names_json TEXT NOT NULL DEFAULT '[]',
			editor_ids_json TEXT NOT NULL DEFAULT '[]',
			editor_names_json TEXT NOT NULL DEFAULT '[]',
			require_upload_review BOOLEAN NOT NULL DEFAULT TRUE,
			require_delete_review BOOLEAN NOT NULL DEFAULT TRUE,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (kb_id, folder_path)
		)`,
		`CREATE TABLE IF NOT EXISTS doc_change_approvals (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL DEFAULT 0,
			kb_id TEXT NOT NULL,
			kb_name TEXT NOT NULL DEFAULT '',
			folder_path TEXT NOT NULL DEFAULT '',
			knowledge_id TEXT NOT NULL,
			doc_title TEXT NOT NULL DEFAULT '',
			action_type TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			requested_by TEXT NOT NULL DEFAULT '',
			requester_name TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			reviewer_ids_json TEXT NOT NULL DEFAULT '[]',
			reviewer_names_json TEXT NOT NULL DEFAULT '[]',
			reviewed_by TEXT NOT NULL DEFAULT '',
			reviewer_name TEXT NOT NULL DEFAULT '',
			review_comment TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			reviewed_at TIMESTAMP NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_doc_change_approvals_tenant_status ON doc_change_approvals(tenant_id, status, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_doc_change_approvals_knowledge ON doc_change_approvals(knowledge_id, action_type, status)`,
	}
	for _, ddl := range ddls {
		if err := db.Exec(ddl).Error; err != nil {
			return fmt.Errorf("ensure folder governance tables: %w", err)
		}
	}
	// 兼容存量已建表：自动补齐授权可编辑成员字段（Postgres / SQLite 通用）
	if !db.Migrator().HasColumn("kb_folder_managers", "editor_ids_json") {
		_ = db.Exec(`ALTER TABLE kb_folder_managers ADD COLUMN editor_ids_json TEXT NOT NULL DEFAULT '[]'`).Error
	}
	if !db.Migrator().HasColumn("kb_folder_managers", "editor_names_json") {
		_ = db.Exec(`ALTER TABLE kb_folder_managers ADD COLUMN editor_names_json TEXT NOT NULL DEFAULT '[]'`).Error
	}
	folderGovTableOnce.Store(db, true)
	return nil
}

func decodeStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func encodeStringSlice(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func toFolderManagerRule(row folderManagerDBRow, kbName string) FolderManagerRule {
	return FolderManagerRule{
		KBID:                row.KBID,
		KBName:              kbName,
		FolderPath:          row.FolderPath,
		TenantID:            row.TenantID,
		ManagerIDs:          decodeStringSlice(row.ManagerIDsJSON),
		ManagerNames:        decodeStringSlice(row.ManagerNamesJSON),
		EditorIDs:           decodeStringSlice(row.EditorIDsJSON),
		EditorNames:         decodeStringSlice(row.EditorNamesJSON),
		RequireUploadReview: row.RequireUploadReview,
		RequireDeleteReview: row.RequireDeleteReview,
		UpdatedBy:           row.UpdatedBy,
		UpdatedAt:           row.UpdatedAt,
	}
}

// folderCandidatePaths 生成从最具体路径到根目录 "" 的候选链，用于祖先目录规则继承。
func folderCandidatePaths(raw string) []string {
	norm := types.NormalizeKnowledgeFolderPath(raw)
	if norm == "" {
		return []string{""}
	}
	parts := strings.Split(norm, "/")
	candidates := make([]string, 0, len(parts)+1)
	for i := len(parts); i >= 1; i-- {
		candidates = append(candidates, strings.Join(parts[:i], "/"))
	}
	candidates = append(candidates, "")
	return candidates
}

// MatchFolderManagerRule 查找适用于 (kbID, folderPath) 的最具体文件夹负责人规则（支持向父目录与根目录继承）。
func MatchFolderManagerRule(ctx context.Context, db *gorm.DB, kbID, folderPath string) (*FolderManagerRule, error) {
	if db == nil || strings.TrimSpace(kbID) == "" {
		return nil, nil
	}
	if err := ensureFolderGovTables(db); err != nil {
		return nil, err
	}
	candidates := folderCandidatePaths(folderPath)
	var rows []folderManagerDBRow
	if err := db.WithContext(ctx).Table("kb_folder_managers").
		Where("kb_id = ? AND folder_path IN ?", kbID, candidates).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	byPath := make(map[string]folderManagerDBRow, len(rows))
	for _, r := range rows {
		byPath[r.FolderPath] = r
	}
	for _, p := range candidates {
		if r, ok := byPath[p]; ok {
			rule := toFolderManagerRule(r, "")
			if len(rule.ManagerIDs) > 0 || len(rule.EditorIDs) > 0 {
				return &rule, nil
			}
		}
	}
	return nil, nil
}

// isWorkspaceOwnerOrSysAdmin 判断当前操作人是否为系统管理员或当前空间的所有者/管理员。
func isWorkspaceOwnerOrSysAdmin(ctx context.Context) bool {
	if types.IsSystemAdminFromContext(ctx) {
		return true
	}
	role := types.TenantRoleFromContext(ctx)
	if role == "" {
		role = types.CallerFromContext(ctx).Role
	}
	return role == types.TenantRoleOwner || role == types.TenantRoleAdmin
}

// IsActorPendingUploader 判断当前操作人是否为某篇待审上传文档的提交人（用于在审核前放行本人的进度轮询与预览，避免被前端误判为已删除）。
func IsActorPendingUploader(ctx context.Context, knowledgeID string) bool {
	db := GetGlobalFolderApprovalDB()
	if db == nil || strings.TrimSpace(knowledgeID) == "" {
		return false
	}
	actorID := currentActorID(ctx)
	if actorID == "" {
		return false
	}
	if err := ensureFolderGovTables(db); err != nil {
		return false
	}
	var requestedBy string
	if err := db.WithContext(ctx).Table("doc_change_approvals").
		Select("requested_by").
		Where("knowledge_id = ? AND action_type = ? AND status = ?", knowledgeID, ApprovalActionUpload, ApprovalStatusPending).
		Order("created_at DESC").Limit(1).Scan(&requestedBy).Error; err != nil || strings.TrimSpace(requestedBy) == "" {
		return false
	}
	identities, _ := resolveActorIdentities(ctx, db, actorID)
	return identities[strings.TrimSpace(requestedBy)]
}

// currentActorID 从上下文提取操作人 ID。
func currentActorID(ctx context.Context) string {
	if uid, ok := types.UserIDFromContext(ctx); ok && strings.TrimSpace(uid) != "" {
		return strings.TrimSpace(uid)
	}
	if bound, ok := types.BoundLocalUserIDFromContext(ctx); ok && strings.TrimSpace(bound) != "" {
		return strings.TrimSpace(bound)
	}
	return ""
}

// resolveActorIdentities 将操作人的本地 user_id / 企微 userid / wecom_user.id 统一解析为身份集合，并带出展示名。
func resolveActorIdentities(ctx context.Context, db *gorm.DB, actorID string) (map[string]bool, string) {
	ids := make(map[string]bool)
	displayName := ""
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			ids[s] = true
		}
	}
	add(actorID)
	if bound, ok := types.BoundLocalUserIDFromContext(ctx); ok {
		add(bound)
	}
	if user, ok := ctx.Value(types.UserContextKey).(*types.User); ok && user != nil {
		add(user.ID)
		if strings.TrimSpace(user.Username) != "" {
			displayName = strings.TrimSpace(user.Username)
		} else if strings.TrimSpace(user.Email) != "" {
			displayName = strings.TrimSpace(user.Email)
		}
	}
	if db == nil || len(ids) == 0 {
		if displayName == "" {
			displayName = actorID
		}
		return ids, displayName
	}

	probe := make([]string, 0, len(ids))
	for k := range ids {
		probe = append(probe, k)
	}

	if db.Migrator().HasTable("wecom_user") {
		var wrows []struct {
			ID          string `gorm:"column:id"`
			UserID      string `gorm:"column:userid"`
			LocalUserID string `gorm:"column:local_user_id"`
			Name        string `gorm:"column:name"`
		}
		_ = db.WithContext(ctx).Table("wecom_user").
			Select("id, userid, local_user_id, name").
			Where("(userid IN ? OR id IN ? OR local_user_id IN ?) AND deleted_at IS NULL", probe, probe, probe).
			Scan(&wrows).Error
		for _, w := range wrows {
			add(w.ID)
			add(w.UserID)
			add(w.LocalUserID)
			if strings.TrimSpace(w.Name) != "" {
				displayName = strings.TrimSpace(w.Name)
			}
		}
	}

	if displayName == "" && db.Migrator().HasTable("users") {
		var urow struct {
			Username string `gorm:"column:username"`
			Email    string `gorm:"column:email"`
		}
		_ = db.WithContext(ctx).Table("users").
			Select("username, email").
			Where("id IN ?", probe).
			Limit(1).
			Scan(&urow).Error
		if strings.TrimSpace(urow.Username) != "" {
			displayName = strings.TrimSpace(urow.Username)
		} else if strings.TrimSpace(urow.Email) != "" {
			displayName = strings.TrimSpace(urow.Email)
		}
	}

	if displayName == "" {
		displayName = actorID
	}
	return ids, displayName
}

// isIdentityInList 判断身份集合是否命中目标负责人 ID 列表。
func isIdentityInList(identities map[string]bool, managerIDs []string) bool {
	if len(identities) == 0 || len(managerIDs) == 0 {
		return false
	}
	for _, mid := range managerIDs {
		if identities[strings.TrimSpace(mid)] {
			return true
		}
	}
	return false
}

// CanActorManageFolder 判断当前用户是否为指定文件夹的负责人（用于放行「文档治理」中的待审文档预览）。
func CanActorManageFolder(ctx context.Context, kbID, folderPath string) bool {
	return ResolveActorFolderRole(ctx, GetGlobalFolderApprovalDB(), kbID, folderPath) == "manager"
}

// ResolveActorFolderRole 解析当前操作人在 (kbID, folderPath) 的文件夹级授权身份：
// "manager"（文件夹管理员，免审直接编辑/删除 + 审核权）| "editor"（授权可编辑成员，可上传/删除但需管理员审核）| ""（无文件夹特授）。
func ResolveActorFolderRole(ctx context.Context, db *gorm.DB, kbID, folderPath string) string {
	if db == nil || strings.TrimSpace(kbID) == "" {
		return ""
	}
	actorID := currentActorID(ctx)
	if actorID == "" {
		return ""
	}
	rule, err := MatchFolderManagerRule(ctx, db, kbID, folderPath)
	if err != nil || rule == nil {
		return ""
	}
	identities, _ := resolveActorIdentities(ctx, db, actorID)
	if isIdentityInList(identities, rule.ManagerIDs) {
		return "manager"
	}
	if isIdentityInList(identities, rule.EditorIDs) {
		return "editor"
	}
	return ""
}

// CanActorUploadToFolder 判断普通成员是否被显式授予指定文件夹（或其祖先目录）的上传权限。
func CanActorUploadToFolder(ctx context.Context, kbID, folderPath string) bool {
	role := ResolveActorFolderRole(ctx, GetGlobalFolderApprovalDB(), kbID, folderPath)
	return role == "manager" || role == "editor"
}

// CanActorDeleteInFolder 判断普通成员是否被显式授予指定文件夹（或其祖先目录）的删除权限。
func CanActorDeleteInFolder(ctx context.Context, kbID, folderPath string) bool {
	role := ResolveActorFolderRole(ctx, GetGlobalFolderApprovalDB(), kbID, folderPath)
	return role == "manager" || role == "editor"
}

// CheckFolderSubtreeDeletePermission 在批量删除整个文件夹前执行严格权限核对：
//   - 系统/租户管理员或知识库所有者（isKBAdminOrOwner=true）直接放行；
//   - 否则必须在目标目录（或其祖先目录）具有「文件夹管理员（manager）」授权（授权可编辑成员 editor 与普通只读成员均拦截）；
//   - 同时检查目标目录下是否存在单独指定了负责人的受控子目录，非管理员/非该子目录负责人严禁越权删除。
func CheckFolderSubtreeDeletePermission(ctx context.Context, kbID, folderPath string, isKBAdminOrOwner bool) error {
	norm := types.NormalizeKnowledgeFolderPath(folderPath)
	if norm == "" {
		return fmt.Errorf("根目录不支持直接删除")
	}
	if isKBAdminOrOwner {
		return nil
	}
	db := GetGlobalFolderApprovalDB()
	if db == nil {
		return fmt.Errorf("无权删除该文件夹（需系统管理员、知识库所有者或该文件夹管理员权限）")
	}
	role := ResolveActorFolderRole(ctx, db, kbID, norm)
	if role == "editor" {
		return fmt.Errorf("仅系统管理员、知识库所有者或文件夹管理员可直接删除整个文件夹；授权可编辑成员请逐篇提交删除审核")
	}
	if role != "manager" {
		return fmt.Errorf("无权删除该文件夹（需系统管理员、知识库所有者或该文件夹管理员权限）")
	}

	// 检查子目录中是否存在单独受控且当前用户不是负责人的规则，防止父目录管理员越权误删子受控目录
	actorID := currentActorID(ctx)
	identities, _ := resolveActorIdentities(ctx, db, actorID)
	if err := ensureFolderGovTables(db); err == nil {
		var childRows []folderManagerDBRow
		escapedPrefix := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(norm) + "/%"
		_ = db.WithContext(ctx).Table("kb_folder_managers").
			Where("kb_id = ? AND folder_path LIKE ? ESCAPE '\\'", kbID, escapedPrefix).
			Scan(&childRows).Error
		for _, cr := range childRows {
			mgrIDs := decodeStringSlice(cr.ManagerIDsJSON)
			if len(mgrIDs) == 0 {
				continue
			}
			if !isIdentityInList(identities, mgrIDs) {
				names := resolveManagerNames(ctx, db, mgrIDs)
				who := strings.Join(names, "、")
				if who == "" {
					who = "指定负责人"
				}
				return fmt.Errorf("子目录「%s」为受控目录，仅系统管理员或该目录负责人（%s）可删除", cr.FolderPath, who)
			}
		}
	}
	return nil
}

// CleanupDeletedFolderArtifacts 清理被删除文件夹关联的负责人规则与群聊附件去重记录，避免残留幽灵规则或阻塞后续重存。
func CleanupDeletedFolderArtifacts(ctx context.Context, kbID, folderPath string, knowledgeIDs []string) {
	db := GetGlobalFolderApprovalDB()
	if db == nil {
		return
	}
	norm := types.NormalizeKnowledgeFolderPath(folderPath)
	if norm != "" && db.Migrator().HasTable("kb_folder_managers") {
		escapedPrefix := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(norm) + "/%"
		_ = db.WithContext(ctx).Table("kb_folder_managers").
			Where("kb_id = ? AND (folder_path = ? OR folder_path LIKE ? ESCAPE '\\')", kbID, norm, escapedPrefix).
			Delete(nil).Error
	}
	if len(knowledgeIDs) > 0 && db.Migrator().HasTable("chat_capture_saved_attachments") {
		_ = db.WithContext(ctx).Table("chat_capture_saved_attachments").
			Where("knowledge_id IN ?", knowledgeIDs).
			Delete(nil).Error
	}
}

// HasAnyFolderWriteGrantInKB 判断当前用户在 kbID 内是否对任意文件夹拥有管理员或可编辑授权（用于路由中间件放行，handler 内再做精确路径校验）。
func HasAnyFolderWriteGrantInKB(ctx context.Context, kbID string) bool {
	db := GetGlobalFolderApprovalDB()
	if db == nil || strings.TrimSpace(kbID) == "" {
		return false
	}
	actorID := currentActorID(ctx)
	if actorID == "" {
		return false
	}
	if err := ensureFolderGovTables(db); err != nil {
		return false
	}
	var rows []folderManagerDBRow
	if err := db.WithContext(ctx).Table("kb_folder_managers").
		Where("kb_id = ?", kbID).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return false
	}
	identities, _ := resolveActorIdentities(ctx, db, actorID)
	for _, r := range rows {
		if isIdentityInList(identities, decodeStringSlice(r.ManagerIDsJSON)) ||
			isIdentityInList(identities, decodeStringSlice(r.EditorIDsJSON)) {
			return true
		}
	}
	return false
}

// CanActorDeleteKnowledgeByID 按文档 ID 查询所属知识库与目录，判断当前用户是否被授予该文件夹的删除权。
func CanActorDeleteKnowledgeByID(ctx context.Context, knowledgeID string) bool {
	db := GetGlobalFolderApprovalDB()
	if db == nil || strings.TrimSpace(knowledgeID) == "" || !db.Migrator().HasTable("knowledges") {
		return false
	}
	var row struct {
		KnowledgeBaseID string `gorm:"column:knowledge_base_id"`
		FolderPath      string `gorm:"column:folder_path"`
	}
	if err := db.WithContext(ctx).Table("knowledges").
		Select("knowledge_base_id, folder_path").
		Where("id = ? AND deleted_at IS NULL", knowledgeID).
		Limit(1).Scan(&row).Error; err != nil || row.KnowledgeBaseID == "" {
		return false
	}
	return CanActorDeleteInFolder(ctx, row.KnowledgeBaseID, row.FolderPath)
}

// IsActorAnyFolderWriter 判断当前用户是否在任意知识库文件夹中被授予管理员或可编辑权（用于批量删除路由放行，handler 内逐篇校验）。
func IsActorAnyFolderWriter(ctx context.Context) bool {
	return actorHasAnyFolderRole(ctx, GetGlobalFolderApprovalDB(), true)
}

// IsActorAnyFolderManager 判断当前用户是否为任意知识库文件夹的管理员（用于向访客自动开放「文档治理 → 文件夹审核」入口）。
func IsActorAnyFolderManager(ctx context.Context) bool {
	return actorHasAnyFolderRole(ctx, GetGlobalFolderApprovalDB(), false)
}

func actorHasAnyFolderRole(ctx context.Context, db *gorm.DB, includeEditors bool) bool {
	if db == nil {
		return false
	}
	actorID := currentActorID(ctx)
	if actorID == "" {
		return false
	}
	if err := ensureFolderGovTables(db); err != nil {
		return false
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	q := db.WithContext(ctx).Table("kb_folder_managers")
	if tenantID > 0 {
		q = q.Where("tenant_id = ? OR tenant_id = 0", tenantID)
	}
	var rows []folderManagerDBRow
	if err := q.Scan(&rows).Error; err != nil || len(rows) == 0 {
		return false
	}
	identities, _ := resolveActorIdentities(ctx, db, actorID)
	for _, r := range rows {
		if isIdentityInList(identities, decodeStringSlice(r.ManagerIDsJSON)) {
			return true
		}
		if includeEditors && isIdentityInList(identities, decodeStringSlice(r.EditorIDsJSON)) {
			return true
		}
	}
	return false
}

func resolveKBName(ctx context.Context, db *gorm.DB, kbID string) string {
	if db == nil || kbID == "" || !db.Migrator().HasTable("knowledge_bases") {
		return ""
	}
	var name string
	_ = db.WithContext(ctx).Table("knowledge_bases").
		Where("id = ?", kbID).Limit(1).Pluck("name", &name).Error
	return name
}

func resolveManagerNames(ctx context.Context, db *gorm.DB, managerIDs []string) []string {
	if len(managerIDs) == 0 {
		return []string{}
	}
	nameMap := make(map[string]string, len(managerIDs))
	if db != nil && db.Migrator().HasTable("wecom_user") {
		var rows []struct {
			UserID      string `gorm:"column:userid"`
			LocalUserID string `gorm:"column:local_user_id"`
			Name        string `gorm:"column:name"`
		}
		_ = db.WithContext(ctx).Table("wecom_user").
			Select("userid, local_user_id, name").
			Where("(userid IN ? OR local_user_id IN ?) AND deleted_at IS NULL", managerIDs, managerIDs).
			Scan(&rows).Error
		for _, r := range rows {
			if r.Name != "" {
				if r.UserID != "" {
					nameMap[r.UserID] = r.Name
				}
				if r.LocalUserID != "" {
					nameMap[r.LocalUserID] = r.Name
				}
			}
		}
	}
	if db != nil && db.Migrator().HasTable("users") {
		var urows []struct {
			ID       string `gorm:"column:id"`
			Username string `gorm:"column:username"`
			Email    string `gorm:"column:email"`
		}
		_ = db.WithContext(ctx).Table("users").
			Select("id, username, email").
			Where("id IN ?", managerIDs).
			Scan(&urows).Error
		for _, u := range urows {
			if nameMap[u.ID] == "" {
				if u.Username != "" {
					nameMap[u.ID] = u.Username
				} else if u.Email != "" {
					nameMap[u.ID] = u.Email
				}
			}
		}
	}
	out := make([]string, 0, len(managerIDs))
	for _, id := range managerIDs {
		if n := strings.TrimSpace(nameMap[id]); n != "" {
			out = append(out, n)
		} else {
			out = append(out, id)
		}
	}
	return out
}

// EnforceFolderUploadApproval 在文档上传/手工创建完成后检查所属文件夹是否配置了上传审核负责人。
// 若配置了负责人且当前上传人不是负责人，则自动将文档置为 doc_lifecycle.status='in_review'
// （立刻退出 AI 检索与乐享同步），并在 doc_change_approvals 中生成待审工单。
// 返回 (approval, pending, err)。
func EnforceFolderUploadApproval(
	ctx context.Context,
	db *gorm.DB,
	knowledge *types.Knowledge,
) (*DocChangeApproval, bool, error) {
	if db == nil || knowledge == nil || knowledge.ID == "" || knowledge.KnowledgeBaseID == "" {
		return nil, false, nil
	}
	rule, err := MatchFolderManagerRule(ctx, db, knowledge.KnowledgeBaseID, knowledge.FolderPath)
	if err != nil {
		return nil, false, err
	}
	if rule == nil || !rule.RequireUploadReview || (len(rule.ManagerIDs) == 0 && len(rule.EditorIDs) == 0) {
		return nil, false, nil
	}

	if isWorkspaceOwnerOrSysAdmin(ctx) {
		// 空间所有者 / 管理员直接生效，无需受控文件夹自审
		return nil, false, nil
	}
	actorID := currentActorID(ctx)
	if actorID == "" && (knowledge.Channel == "chat-capture" || knowledge.Channel == "wecom-sync") {
		// 后台自动群聊归档/企微同步（无人工上传身份）由对应策略控制，不重复落入人工文件夹审核队列
		return nil, false, nil
	}
	identities, requesterName := resolveActorIdentities(ctx, db, actorID)
	if isIdentityInList(identities, rule.ManagerIDs) {
		// 本人就是该文件夹负责人，直接生效，无需自审
		return nil, false, nil
	}

	if err := ensureFolderGovTables(db); err != nil {
		return nil, false, err
	}

	now := time.Now().UTC()
	// 1. 强制把文档生命周期设为 in_review，确保在审核通过前绝对不参与 AI 检索、WorkBuddy MCP 和乐享同步。
	if err := ensureDocInReviewLifecycle(ctx, db, knowledge, now); err != nil {
		return nil, false, fmt.Errorf("set doc in_review lifecycle: %w", err)
	}

	// 2. 幂等检查是否已有待审的上传工单
	var existing docChangeApprovalDBRow
	_ = db.WithContext(ctx).Table("doc_change_approvals").
		Where("knowledge_id = ? AND action_type = ? AND status = ?", knowledge.ID, ApprovalActionUpload, ApprovalStatusPending).
		Limit(1).Scan(&existing).Error
	if existing.ID != "" {
		res := approvalFromDBRow(existing, false, false)
		return &res, true, nil
	}

	docTitle := strings.TrimSpace(knowledge.Title)
	if docTitle == "" {
		docTitle = strings.TrimSpace(knowledge.FileName)
	}
	if docTitle == "" {
		docTitle = knowledge.ID
	}
	kbName := resolveKBName(ctx, db, knowledge.KnowledgeBaseID)
	normFolder := types.NormalizeKnowledgeFolderPath(knowledge.FolderPath)
	approvalID := uuid.New().String()
	tenantID := knowledge.TenantID
	if tenantID == 0 {
		tenantID, _ = types.TenantIDFromContext(ctx)
	}

	row := map[string]any{
		"id":                  approvalID,
		"tenant_id":           tenantID,
		"kb_id":               knowledge.KnowledgeBaseID,
		"kb_name":             kbName,
		"folder_path":         normFolder,
		"knowledge_id":        knowledge.ID,
		"doc_title":           docTitle,
		"action_type":         ApprovalActionUpload,
		"status":              ApprovalStatusPending,
		"requested_by":        actorID,
		"requester_name":      requesterName,
		"reason":              "上传文档至受控文件夹，需负责人审核录入",
		"reviewer_ids_json":   encodeStringSlice(rule.ManagerIDs),
		"reviewer_names_json": encodeStringSlice(rule.ManagerNames),
		"created_at":          now,
	}
	if err := db.WithContext(ctx).Table("doc_change_approvals").Create(&row).Error; err != nil {
		return nil, false, fmt.Errorf("create upload approval ticket: %w", err)
	}

	chataudit.EmitEvent(ctx, types.AuditAction("doc.folder_approval.upload.requested"), "knowledge", knowledge.ID, map[string]any{
		"approval_id": approvalID,
		"kb_id":       knowledge.KnowledgeBaseID,
		"folder_path": normFolder,
		"reviewers":   rule.ManagerNames,
	})

	return &DocChangeApproval{
		ID:            approvalID,
		TenantID:      tenantID,
		KBID:          knowledge.KnowledgeBaseID,
		KBName:        kbName,
		FolderPath:    normFolder,
		KnowledgeID:   knowledge.ID,
		DocTitle:      docTitle,
		ActionType:    ApprovalActionUpload,
		Status:        ApprovalStatusPending,
		RequestedBy:   actorID,
		RequesterName: requesterName,
		Reason:        "上传文档至受控文件夹，需负责人审核录入",
		ReviewerIDs:   rule.ManagerIDs,
		ReviewerNames: rule.ManagerNames,
		CreatedAt:     now,
	}, true, nil
}

func ensureDocInReviewLifecycle(ctx context.Context, db *gorm.DB, knowledge *types.Knowledge, now time.Time) error {
	if !db.Migrator().HasTable("doc_lifecycle") {
		return nil
	}
	var count int64
	_ = db.WithContext(ctx).Table("doc_lifecycle").Where("knowledge_id = ?", knowledge.ID).Count(&count).Error
	if count > 0 {
		return db.WithContext(ctx).Table("doc_lifecycle").
			Where("knowledge_id = ?", knowledge.ID).
			Updates(map[string]any{
				"status":     StatusInReview,
				"updated_at": now,
			}).Error
	}
	shortID := knowledge.ID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	docNo := "FLD-" + strings.ToUpper(shortID)
	version := "A/0"
	if parsedNo, parsedVer, _ := ParseFilename(knowledge.FileName); parsedNo != "" {
		docNo = parsedNo
		if parsedVer != "" {
			version = parsedVer
		}
	}
	return db.WithContext(ctx).Table("doc_lifecycle").Create(&map[string]any{
		"id":                uuid.New().String(),
		"knowledge_id":      knowledge.ID,
		"knowledge_base_id": knowledge.KnowledgeBaseID,
		"tenant_id":         knowledge.TenantID,
		"doc_no":            docNo,
		"doc_version":       version,
		"status":            StatusInReview,
		"created_at":        now,
		"updated_at":        now,
	}).Error
}

// FindPendingUploadApproval 查询某篇刚上传的文档是否已进入文件夹审核待审队列（供上传 handler 附加提示字段）。
func FindPendingUploadApproval(ctx context.Context, knowledgeID string) *DocChangeApproval {
	db := GetGlobalFolderApprovalDB()
	if db == nil || strings.TrimSpace(knowledgeID) == "" {
		return nil
	}
	if err := ensureFolderGovTables(db); err != nil {
		return nil
	}
	var row docChangeApprovalDBRow
	if err := db.WithContext(ctx).Table("doc_change_approvals").
		Where("knowledge_id = ? AND action_type = ? AND status = ?", knowledgeID, ApprovalActionUpload, ApprovalStatusPending).
		Order("created_at DESC").Limit(1).Scan(&row).Error; err != nil || row.ID == "" {
		return nil
	}
	out := approvalFromDBRow(row, false, false)
	return &out
}

// InterceptFolderDelete 在删除文档前检查文件夹负责人规则。
// 若命中规则且当前删除操作人不是该文件夹负责人，则拦截删除并生成待审工单，返回 (approval, intercepted=true, nil)。
func InterceptFolderDelete(
	ctx context.Context,
	tenantID uint64,
	knowledge *types.Knowledge,
) (*DocChangeApproval, bool, error) {
	return InterceptFolderDeleteWithDB(ctx, GetGlobalFolderApprovalDB(), tenantID, knowledge)
}

// InterceptFolderDeleteWithDB 允许显式传入 *gorm.DB（便于单元测试与解耦调用）。
func InterceptFolderDeleteWithDB(
	ctx context.Context,
	db *gorm.DB,
	tenantID uint64,
	knowledge *types.Knowledge,
) (*DocChangeApproval, bool, error) {
	if db == nil || knowledge == nil || knowledge.ID == "" || knowledge.KnowledgeBaseID == "" {
		return nil, false, nil
	}
	rule, err := MatchFolderManagerRule(ctx, db, knowledge.KnowledgeBaseID, knowledge.FolderPath)
	if err != nil {
		return nil, false, err
	}
	if rule == nil || !rule.RequireDeleteReview || (len(rule.ManagerIDs) == 0 && len(rule.EditorIDs) == 0) {
		return nil, false, nil
	}

	if isWorkspaceOwnerOrSysAdmin(ctx) {
		// 空间所有者 / 管理员直接删，无需受控文件夹自审
		return nil, false, nil
	}
	actorID := currentActorID(ctx)
	identities, requesterName := resolveActorIdentities(ctx, db, actorID)
	if isIdentityInList(identities, rule.ManagerIDs) {
		// 文件夹负责人本人直接删，无需再审
		return nil, false, nil
	}

	if err := ensureFolderGovTables(db); err != nil {
		return nil, false, err
	}

	// 避免对同一篇文档重复提交多张待审删除工单
	var existing docChangeApprovalDBRow
	_ = db.WithContext(ctx).Table("doc_change_approvals").
		Where("knowledge_id = ? AND action_type = ? AND status = ?", knowledge.ID, ApprovalActionDelete, ApprovalStatusPending).
		Limit(1).Scan(&existing).Error
	if existing.ID != "" {
		res := approvalFromDBRow(existing, false, false)
		return &res, true, nil
	}

	docTitle := strings.TrimSpace(knowledge.Title)
	if docTitle == "" {
		docTitle = strings.TrimSpace(knowledge.FileName)
	}
	if docTitle == "" {
		docTitle = knowledge.ID
	}
	kbName := resolveKBName(ctx, db, knowledge.KnowledgeBaseID)
	normFolder := types.NormalizeKnowledgeFolderPath(knowledge.FolderPath)
	approvalID := uuid.New().String()
	now := time.Now().UTC()
	if tenantID == 0 {
		tenantID = knowledge.TenantID
	}

	row := map[string]any{
		"id":                  approvalID,
		"tenant_id":           tenantID,
		"kb_id":               knowledge.KnowledgeBaseID,
		"kb_name":             kbName,
		"folder_path":         normFolder,
		"knowledge_id":        knowledge.ID,
		"doc_title":           docTitle,
		"action_type":         ApprovalActionDelete,
		"status":              ApprovalStatusPending,
		"requested_by":        actorID,
		"requester_name":      requesterName,
		"reason":              "申请删除受控文件夹文档，需负责人审核确认",
		"reviewer_ids_json":   encodeStringSlice(rule.ManagerIDs),
		"reviewer_names_json": encodeStringSlice(rule.ManagerNames),
		"created_at":          now,
	}
	if err := db.WithContext(ctx).Table("doc_change_approvals").Create(&row).Error; err != nil {
		return nil, false, fmt.Errorf("create delete approval ticket: %w", err)
	}

	chataudit.EmitEvent(ctx, types.AuditAction("doc.folder_approval.delete.requested"), "knowledge", knowledge.ID, map[string]any{
		"approval_id": approvalID,
		"kb_id":       knowledge.KnowledgeBaseID,
		"folder_path": normFolder,
		"reviewers":   rule.ManagerNames,
	})

	return &DocChangeApproval{
		ID:            approvalID,
		TenantID:      tenantID,
		KBID:          knowledge.KnowledgeBaseID,
		KBName:        kbName,
		FolderPath:    normFolder,
		KnowledgeID:   knowledge.ID,
		DocTitle:      docTitle,
		ActionType:    ApprovalActionDelete,
		Status:        ApprovalStatusPending,
		RequestedBy:   actorID,
		RequesterName: requesterName,
		Reason:        "申请删除受控文件夹文档，需负责人审核确认",
		ReviewerIDs:   rule.ManagerIDs,
		ReviewerNames: rule.ManagerNames,
		CreatedAt:     now,
	}, true, nil
}

func approvalFromDBRow(r docChangeApprovalDBRow, canReview, isAdminProxy bool) DocChangeApproval {
	return DocChangeApproval{
		ID:            r.ID,
		TenantID:      r.TenantID,
		KBID:          r.KBID,
		KBName:        r.KBName,
		FolderPath:    r.FolderPath,
		KnowledgeID:   r.KnowledgeID,
		DocTitle:      r.DocTitle,
		ActionType:    r.ActionType,
		Status:        r.Status,
		RequestedBy:   r.RequestedBy,
		RequesterName: r.RequesterName,
		Reason:        r.Reason,
		ReviewerIDs:   decodeStringSlice(r.ReviewerIDsJSON),
		ReviewerNames: decodeStringSlice(r.ReviewerNamesJSON),
		ReviewedBy:    r.ReviewedBy,
		ReviewerName:  r.ReviewerName,
		ReviewComment: r.ReviewComment,
		CanReview:     canReview,
		IsAdminProxy:  isAdminProxy,
		CreatedAt:     r.CreatedAt,
		ReviewedAt:    r.ReviewedAt,
	}
}

// ---------------- HTTP Handlers ----------------

// verifyKBOwnedByTenant 确认目标知识库属于当前租户，杜绝跨租户规则覆写/删除。
func verifyKBOwnedByTenant(ctx context.Context, db *gorm.DB, tenantID uint64, kbID string) bool {
	if db == nil || strings.TrimSpace(kbID) == "" || tenantID == 0 {
		return false
	}
	if !db.Migrator().HasTable("knowledge_bases") {
		return false
	}
	q := db.WithContext(ctx).Table("knowledge_bases").
		Where("id = ? AND tenant_id = ?", kbID, tenantID)
	if db.Migrator().HasColumn("knowledge_bases", "deleted_at") {
		q = q.Where("deleted_at IS NULL")
	}
	var cnt int64
	if err := q.Count(&cnt).Error; err != nil {
		return false
	}
	return cnt > 0
}

// ListFolderManagers 处理 GET /api/v1/ext/doc/folder-managers?kb_id=...
func (h *Handler) ListFolderManagers(c *gin.Context) {
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	ctx := c.Request.Context()
	if err := ensureFolderGovTables(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	kbID := strings.TrimSpace(c.Query("kb_id"))

	q := h.repo.db.WithContext(ctx).Table("kb_folder_managers")
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if kbID != "" {
		q = q.Where("kb_id = ?", kbID)
	}
	var rows []folderManagerDBRow
	if err := q.Order("kb_id ASC, folder_path ASC").Scan(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	kbNames := make(map[string]string)
	if len(rows) > 0 && h.repo.db.Migrator().HasTable("knowledge_bases") {
		var kbRows []struct {
			ID   string `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		kbQ := h.repo.db.WithContext(ctx).Table("knowledge_bases").Select("id, name")
		if tenantID > 0 {
			kbQ = kbQ.Where("tenant_id = ?", tenantID)
		}
		_ = kbQ.Scan(&kbRows).Error
		for _, k := range kbRows {
			kbNames[k.ID] = k.Name
		}
	}

	actorID := currentActorID(ctx)
	identities, _ := resolveActorIdentities(ctx, h.repo.db, actorID)
	myRoles := make(map[string]string)

	out := make([]FolderManagerRule, 0, len(rows))
	for _, r := range rows {
		rule := toFolderManagerRule(r, kbNames[r.KBID])
		out = append(out, rule)
		if kbID != "" {
			if isIdentityInList(identities, rule.ManagerIDs) {
				myRoles[rule.FolderPath] = "manager"
			} else if isIdentityInList(identities, rule.EditorIDs) {
				myRoles[rule.FolderPath] = "editor"
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"data":     out,
		"my_roles": myRoles,
	})
}

type upsertFolderManagerBody struct {
	KBID                string   `json:"kb_id" binding:"required"`
	FolderPath          string   `json:"folder_path"`
	ManagerIDs          []string `json:"manager_ids"`
	EditorIDs           []string `json:"editor_ids"`
	RequireUploadReview *bool    `json:"require_upload_review"`
	RequireDeleteReview *bool    `json:"require_delete_review"`
}

func dedupeTrimIDs(raw []string) []string {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// UpsertFolderManager 处理 PUT /api/v1/ext/doc/folder-managers
func (h *Handler) UpsertFolderManager(c *gin.Context) {
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	var body upsertFolderManagerBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "kb_id is required"})
		return
	}
	ctx := c.Request.Context()
	if err := ensureFolderGovTables(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	kbID := strings.TrimSpace(body.KBID)
	folderPath := types.NormalizeKnowledgeFolderPath(body.FolderPath)
	tenantID, _ := types.TenantIDFromContext(ctx)
	if tenantID == 0 || !verifyKBOwnedByTenant(ctx, h.repo.db, tenantID, kbID) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "知识库不存在或无权操作"})
		return
	}
	actorID := currentActorID(ctx)

	managerIDs := dedupeTrimIDs(body.ManagerIDs)
	// 从 editorIDs 中剔除已是管理员的人员，避免重叠
	mgrSet := make(map[string]bool, len(managerIDs))
	for _, id := range managerIDs {
		mgrSet[id] = true
	}
	rawEditors := dedupeTrimIDs(body.EditorIDs)
	editorIDs := make([]string, 0, len(rawEditors))
	for _, id := range rawEditors {
		if !mgrSet[id] {
			editorIDs = append(editorIDs, id)
		}
	}

	// 若管理员与可编辑成员均清空，等同取消该目录规则
	if len(managerIDs) == 0 && len(editorIDs) == 0 {
		if err := h.repo.db.WithContext(ctx).Table("kb_folder_managers").
			Where("tenant_id = ? AND kb_id = ? AND folder_path = ?", tenantID, kbID, folderPath).
			Delete(nil).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
			return
		}
		chataudit.EmitEvent(ctx, types.AuditAction("doc.folder_manager.clear"), "knowledge_base", kbID, map[string]any{
			"folder_path": folderPath,
		})
		c.JSON(http.StatusOK, gin.H{"success": true, "data": nil, "message": "已取消该文件夹负责人与编辑权限规则"})
		return
	}

	requireUpload := true
	if body.RequireUploadReview != nil {
		requireUpload = *body.RequireUploadReview
	}
	requireDelete := true
	if body.RequireDeleteReview != nil {
		requireDelete = *body.RequireDeleteReview
	}
	managerNames := resolveManagerNames(ctx, h.repo.db, managerIDs)
	editorNames := resolveManagerNames(ctx, h.repo.db, editorIDs)
	now := time.Now().UTC()

	var cnt int64
	if err := h.repo.db.WithContext(ctx).Table("kb_folder_managers").
		Where("tenant_id = ? AND kb_id = ? AND folder_path = ?", tenantID, kbID, folderPath).Count(&cnt).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	var err error
	if cnt > 0 {
		err = h.repo.db.WithContext(ctx).Table("kb_folder_managers").
			Where("tenant_id = ? AND kb_id = ? AND folder_path = ?", tenantID, kbID, folderPath).
			Updates(map[string]any{
				"tenant_id":             tenantID,
				"manager_ids_json":      encodeStringSlice(managerIDs),
				"manager_names_json":    encodeStringSlice(managerNames),
				"editor_ids_json":       encodeStringSlice(editorIDs),
				"editor_names_json":     encodeStringSlice(editorNames),
				"require_upload_review": requireUpload,
				"require_delete_review": requireDelete,
				"updated_by":            actorID,
				"updated_at":            now,
			}).Error
	} else {
		err = h.repo.db.WithContext(ctx).Table("kb_folder_managers").Create(&map[string]any{
			"kb_id":                 kbID,
			"folder_path":           folderPath,
			"tenant_id":             tenantID,
			"manager_ids_json":      encodeStringSlice(managerIDs),
			"manager_names_json":    encodeStringSlice(managerNames),
			"editor_ids_json":       encodeStringSlice(editorIDs),
			"editor_names_json":     encodeStringSlice(editorNames),
			"require_upload_review": requireUpload,
			"require_delete_review": requireDelete,
			"updated_by":            actorID,
			"updated_at":            now,
		}).Error
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	chataudit.EmitEvent(ctx, types.AuditAction("doc.folder_manager.upsert"), "knowledge_base", kbID, map[string]any{
		"folder_path":           folderPath,
		"managers":              managerNames,
		"editors":               editorNames,
		"require_upload_review": requireUpload,
		"require_delete_review": requireDelete,
	})

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": FolderManagerRule{
			KBID:                kbID,
			KBName:              resolveKBName(ctx, h.repo.db, kbID),
			FolderPath:          folderPath,
			TenantID:            tenantID,
			ManagerIDs:          managerIDs,
			ManagerNames:        managerNames,
			EditorIDs:           editorIDs,
			EditorNames:         editorNames,
			RequireUploadReview: requireUpload,
			RequireDeleteReview: requireDelete,
			UpdatedBy:           actorID,
			UpdatedAt:           now,
		},
	})
}

// DeleteFolderManager 处理 DELETE /api/v1/ext/doc/folder-managers?kb_id=...&folder_path=...
func (h *Handler) DeleteFolderManager(c *gin.Context) {
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	kbID := strings.TrimSpace(c.Query("kb_id"))
	if kbID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "kb_id required"})
		return
	}
	folderPath := types.NormalizeKnowledgeFolderPath(c.Query("folder_path"))
	ctx := c.Request.Context()
	if err := ensureFolderGovTables(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	if tenantID == 0 || !verifyKBOwnedByTenant(ctx, h.repo.db, tenantID, kbID) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "error": "知识库不存在或无权操作"})
		return
	}
	if err := h.repo.db.WithContext(ctx).Table("kb_folder_managers").
		Where("tenant_id = ? AND kb_id = ? AND folder_path = ?", tenantID, kbID, folderPath).
		Delete(nil).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	chataudit.EmitEvent(ctx, types.AuditAction("doc.folder_manager.delete"), "knowledge_base", kbID, map[string]any{
		"folder_path": folderPath,
	})
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ListApprovals 处理 GET /api/v1/ext/doc/approvals?status=pending&action_type=&kb_id=
func (h *Handler) ListApprovals(c *gin.Context) {
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	ctx := c.Request.Context()
	if err := ensureFolderGovTables(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	status := strings.TrimSpace(c.Query("status"))
	actionType := strings.TrimSpace(c.Query("action_type"))
	kbID := strings.TrimSpace(c.Query("kb_id"))

	q := h.repo.db.WithContext(ctx).Table("doc_change_approvals")
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if status != "" && status != "all" {
		q = q.Where("status = ?", status)
	}
	if actionType != "" && actionType != "all" {
		q = q.Where("action_type = ?", actionType)
	}
	if kbID != "" {
		q = q.Where("kb_id = ?", kbID)
	}
	var rows []docChangeApprovalDBRow
	if err := q.Order("created_at DESC").Limit(200).Scan(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	var pendingCount int64
	pcq := h.repo.db.WithContext(ctx).Table("doc_change_approvals").Where("status = ?", ApprovalStatusPending)
	if tenantID > 0 {
		pcq = pcq.Where("tenant_id = ?", tenantID)
	}
	_ = pcq.Count(&pendingCount).Error

	actorID := currentActorID(ctx)
	identities, _ := resolveActorIdentities(ctx, h.repo.db, actorID)
	isAdmin := isWorkspaceOwnerOrSysAdmin(ctx)
	canSeeAllTenantApprovals := isAdmin

	items := make([]DocChangeApproval, 0, len(rows))
	var visiblePending int64
	for _, r := range rows {
		reviewerIDs := decodeStringSlice(r.ReviewerIDsJSON)
		isDesignated := isIdentityInList(identities, reviewerIDs)
		isRequester := identities[strings.TrimSpace(r.RequestedBy)]
		if !canSeeAllTenantApprovals && !isDesignated && !isRequester {
			continue
		}
		canReview := r.Status == ApprovalStatusPending && (isDesignated || isAdmin)
		isAdminProxy := canReview && !isDesignated && isAdmin
		if r.Status == ApprovalStatusPending {
			visiblePending++
		}
		items = append(items, approvalFromDBRow(r, canReview, isAdminProxy))
	}
	if !canSeeAllTenantApprovals {
		pendingCount = visiblePending
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items":         items,
			"pending_count": pendingCount,
		},
	})
}

type decideApprovalBody struct {
	Decision string `json:"decision" binding:"required"` // "approve" | "reject"
	Comment  string `json:"comment"`
}

type batchDecideApprovalsBody struct {
	IDs      []string `json:"ids" binding:"required"`
	Decision string   `json:"decision" binding:"required"` // "approve" | "reject"
	Comment  string   `json:"comment"`
}

// processApprovalDecision 执行单条审核单的状态流转与权限校验（供单条与批量审批共用）。
func (h *Handler) processApprovalDecision(
	ctx context.Context,
	approvalID, decision, comment, actorID string,
	identities map[string]bool,
	reviewerName string,
	isAdmin bool,
) (*DocChangeApproval, string, int, string) {
	tenantID, _ := types.TenantIDFromContext(ctx)
	var row docChangeApprovalDBRow
	rowQ := h.repo.db.WithContext(ctx).Table("doc_change_approvals").Where("id = ?", approvalID)
	if tenantID > 0 {
		rowQ = rowQ.Where("tenant_id = ?", tenantID)
	}
	if err := rowQ.Limit(1).Scan(&row).Error; err != nil {
		return nil, "", http.StatusInternalServerError, err.Error()
	}
	if row.ID == "" {
		return nil, "", http.StatusNotFound, "审核单不存在"
	}
	if row.Status != ApprovalStatusPending {
		return nil, "", http.StatusBadRequest, "该审核单已处理，无需重复操作"
	}
	// 严禁申请人自批自己的历史工单（即使后续被提权为负责人/管理员）
	if strings.TrimSpace(row.RequestedBy) != "" && identities[strings.TrimSpace(row.RequestedBy)] {
		return nil, "", http.StatusForbidden, "禁止自批：申请人本人不能审核自己提交的工单"
	}

	reviewerIDs := decodeStringSlice(row.ReviewerIDsJSON)
	reviewerNames := decodeStringSlice(row.ReviewerNamesJSON)
	if !isIdentityInList(identities, reviewerIDs) && !isAdmin {
		return nil, "", http.StatusForbidden, fmt.Sprintf("无权审核：仅限文件夹负责人（%s）或系统管理员审核", strings.Join(reviewerNames, "、"))
	}

	now := time.Now().UTC()
	newStatus := ApprovalStatusApproved
	if decision == "reject" {
		newStatus = ApprovalStatusRejected
	}

	// 原子抢占工单状态（pending -> approved/rejected），杜绝并发双击或批量重放导致重复删除。
	claimQ := h.repo.db.WithContext(ctx).Table("doc_change_approvals").
		Where("id = ? AND status = ?", approvalID, ApprovalStatusPending)
	if tenantID > 0 {
		claimQ = claimQ.Where("tenant_id = ?", tenantID)
	}
	claimRes := claimQ.Updates(map[string]any{
		"status":         newStatus,
		"reviewed_by":    actorID,
		"reviewer_name":  reviewerName,
		"review_comment": comment,
		"reviewed_at":    now,
	})
	if claimRes.Error != nil {
		return nil, "", http.StatusInternalServerError, claimRes.Error.Error()
	}
	if claimRes.RowsAffected == 0 {
		return nil, "", http.StatusBadRequest, "该审核单已处理，无需重复操作"
	}

	var execErr error
	switch row.ActionType {
	case ApprovalActionUpload:
		if decision == "approve" {
			if h.repo.db.Migrator().HasTable("doc_lifecycle") {
				execErr = h.repo.db.WithContext(ctx).Table("doc_lifecycle").
					Where("knowledge_id = ? AND tenant_id = ?", row.KnowledgeID, row.TenantID).
					Updates(map[string]any{
						"status":       StatusPublished,
						"reviewed_by":  actorID,
						"reviewed_at":  now,
						"published_at": now,
						"updated_at":   now,
					}).Error
			}
			if execErr == nil {
				hookbus.NotifyDocStatusChanged(ctx, row.TenantID, row.KnowledgeID, StatusPublished)
			}
		} else {
			execErr = h.executeApprovedDelete(ctx, row, now)
		}
	case ApprovalActionDelete:
		if decision == "approve" {
			execErr = h.executeApprovedDelete(ctx, row, now)
		}
	}

	if execErr != nil {
		// 副作用执行失败时回滚工单状态，便于管理员修正问题后重试。
		_ = h.repo.db.WithContext(ctx).Table("doc_change_approvals").
			Where("id = ?", approvalID).
			Updates(map[string]any{
				"status":         ApprovalStatusPending,
				"reviewed_by":    "",
				"reviewer_name":  "",
				"review_comment": "",
				"reviewed_at":    nil,
			}).Error
		logger.Errorf(ctx, "[FolderApproval] execute decision failed: id=%s action=%s decision=%s err=%v",
			approvalID, row.ActionType, decision, execErr)
		return nil, "", http.StatusInternalServerError, "执行审核动作失败: " + execErr.Error()
	}

	chataudit.EmitEvent(ctx, types.AuditAction(fmt.Sprintf("doc.folder_approval.%s.%s", row.ActionType, decision)),
		"knowledge", row.KnowledgeID, map[string]any{
			"approval_id":    approvalID,
			"kb_id":          row.KBID,
			"folder_path":    row.FolderPath,
			"reviewer":       reviewerName,
			"review_comment": comment,
		})

	row.Status = newStatus
	row.ReviewedBy = actorID
	row.ReviewerName = reviewerName
	row.ReviewComment = comment
	row.ReviewedAt = &now
	msg := "审核已处理"
	if row.ActionType == ApprovalActionUpload && decision == "approve" {
		msg = "已通过审核，文档已正式录入生效并参与知识检索"
	} else if row.ActionType == ApprovalActionUpload && decision == "reject" {
		msg = "已驳回上传申请，未通过文档已清理"
	} else if row.ActionType == ApprovalActionDelete && decision == "approve" {
		msg = "已通过删除审核，系统已执行文档删除"
	} else if row.ActionType == ApprovalActionDelete && decision == "reject" {
		msg = "已驳回删除申请，原文档已保留"
	}
	res := approvalFromDBRow(row, false, false)
	return &res, msg, http.StatusOK, ""
}

// DecideApproval 处理 POST /api/v1/ext/doc/approvals/:id/decide
func (h *Handler) DecideApproval(c *gin.Context) {
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	approvalID := strings.TrimSpace(c.Param("id"))
	var body decideApprovalBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "decision is required"})
		return
	}
	decision := strings.ToLower(strings.TrimSpace(body.Decision))
	if decision != "approve" && decision != "reject" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "decision must be approve or reject"})
		return
	}

	ctx := c.Request.Context()
	if err := ensureFolderGovTables(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	actorID := currentActorID(ctx)
	if actorID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "请先登录"})
		return
	}
	identities, reviewerName := resolveActorIdentities(ctx, h.repo.db, actorID)
	isAdmin := isWorkspaceOwnerOrSysAdmin(ctx)

	res, msg, status, errMsg := h.processApprovalDecision(
		ctx, approvalID, decision, strings.TrimSpace(body.Comment), actorID, identities, reviewerName, isAdmin,
	)
	if status != http.StatusOK {
		c.JSON(status, gin.H{"success": false, "error": errMsg})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": msg,
		"data":    *res,
	})
}

// BatchDecideApprovals 处理 POST /api/v1/ext/doc/approvals/batch-decide（批量通过/驳回，逐条校验审批人权限）
func (h *Handler) BatchDecideApprovals(c *gin.Context) {
	if h.repo == nil || h.repo.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	var body batchDecideApprovalsBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "ids and decision are required"})
		return
	}
	decision := strings.ToLower(strings.TrimSpace(body.Decision))
	if decision != "approve" && decision != "reject" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "decision must be approve or reject"})
		return
	}
	seen := make(map[string]bool, len(body.IDs))
	ids := make([]string, 0, len(body.IDs))
	for _, raw := range body.IDs {
		id := strings.TrimSpace(raw)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "请选择至少一条待审核申请"})
		return
	}
	if len(ids) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "单次批量审核最多支持 100 项"})
		return
	}

	ctx := c.Request.Context()
	if err := ensureFolderGovTables(h.repo.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	actorID := currentActorID(ctx)
	if actorID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "请先登录"})
		return
	}
	identities, reviewerName := resolveActorIdentities(ctx, h.repo.db, actorID)
	isAdmin := isWorkspaceOwnerOrSysAdmin(ctx)
	comment := strings.TrimSpace(body.Comment)

	succeeded := 0
	failures := make([]map[string]string, 0)
	for _, id := range ids {
		_, _, status, errMsg := h.processApprovalDecision(ctx, id, decision, comment, actorID, identities, reviewerName, isAdmin)
		if status == http.StatusOK {
			succeeded++
		} else {
			failures = append(failures, map[string]string{"id": id, "error": errMsg})
		}
	}

	if succeeded == 0 && len(failures) > 0 {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"error":   failures[0]["error"],
			"data": gin.H{
				"succeeded": 0,
				"failed":    len(failures),
				"failures":  failures,
			},
		})
		return
	}

	verb := "通过"
	if decision == "reject" {
		verb = "驳回"
	}
	msg := fmt.Sprintf("已批量%s %d 项审核申请", verb, succeeded)
	if len(failures) > 0 {
		msg = fmt.Sprintf("已批量%s %d 项，另有 %d 项跳过或无权处理", verb, succeeded, len(failures))
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": msg,
		"data": gin.H{
			"succeeded": succeeded,
			"failed":    len(failures),
			"failures":  failures,
		},
	})
}

func (h *Handler) executeApprovedDelete(ctx context.Context, row docChangeApprovalDBRow, now time.Time) error {
	// 1. 立刻标记 doc_lifecycle 为 archived，确保毫秒级退出检索
	if h.repo.db.Migrator().HasTable("doc_lifecycle") {
		_ = h.repo.db.WithContext(ctx).Table("doc_lifecycle").
			Where("knowledge_id = ?", row.KnowledgeID).
			Updates(map[string]any{
				"status":     StatusArchived,
				"updated_at": now,
			}).Error
	}
	// 2. 调用注入的异步彻底删除管道（清理分块、向量、图谱、文件及 knowledges 记录）
	if h.deleteKnowledgeFn != nil {
		return h.deleteKnowledgeFn(ctx, row.TenantID, row.KBID, []string{row.KnowledgeID})
	}
	// 3. 兜底（无 Asynq 时，例如单元测试）：直接软删 knowledges 行
	if h.repo.db.Migrator().HasTable("knowledges") {
		return h.repo.db.WithContext(ctx).Table("knowledges").
			Where("id = ?", row.KnowledgeID).
			Update("deleted_at", now).Error
	}
	return nil
}
