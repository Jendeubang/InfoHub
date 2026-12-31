// Package pageacl 提供按角色配置前端可见页面与路由访问权限的扩展能力。
// 管理员可在「文档治理 → 页面权限配置」中按角色（普通成员/协作者/空间管理员）
// 精细勾选允许访问的功能页面，实现不同权限员工看到不同的工作台视图。
package pageacl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/chataudit"
	"github.com/Tencent/WeKnora/internal/extension/docreview"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// PageDefinition 描述一个可被权限矩阵控制的中台页面。
type PageDefinition struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Desc  string `json:"desc"`
	Group string `json:"group"` // workspace | governance | system
}

// RoleDefinition 描述可在矩阵中配置的角色列。
type RoleDefinition struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Desc  string `json:"desc"`
}

// AllPages 为系统全部可配置菜单页面目录（与前端 menuStore.menuArr 的 path 一一对应）。
var AllPages = []PageDefinition{
	{Key: "creatChat", Label: "新建对话", Desc: "AI 知识问答、多轮会话与文档生成", Group: "workspace"},
	{Key: "knowledge-bases", Label: "知识库", Desc: "浏览与检索授权知识库、按目录管理文档", Group: "workspace"},
	{Key: "image-search", Label: "图片检索", Desc: "搜图里的文字（零费用本地 OCR）与以图搜相似图", Group: "workspace"},
	{Key: "artifacts", Label: "产物", Desc: "沉淀并预览/下载机器人生成的文档、Word、Excel、PDF 产物", Group: "workspace"},
	{Key: "agents", Label: "智能体", Desc: "查看和编排自定义 AI 智能体", Group: "workspace"},
	{Key: "automations", Label: "自动化", Desc: "定时任务与自动化知识处理流程", Group: "workspace"},
	{Key: "toolbox", Label: "工具箱", Desc: "沙盒、技能与扩展工具集", Group: "workspace"},
	{Key: "organizations", Label: "共享空间", Desc: "跨组织/团队共享知识库与成员管理", Group: "governance"},
	{Key: "doc-governance", Label: "文档治理", Desc: "文档台账、文件夹审核、部门授权、权限透视镜与页面权限", Group: "governance"},
	{Key: "wecom-workspace", Label: "企微工作台", Desc: "企微成员同步、员工 MCP 凭证与渠道配置", Group: "governance"},
	{Key: "observability", Label: "数据洞察", Desc: "老板 ROI 看板、准确率评测中心与部门预算", Group: "governance"},
	{Key: "audit-console", Label: "审计台账", Desc: "问答与越权操作合规审计日志", Group: "system"},
	{Key: "hybrid-routing", Label: "混合路由与零出网自检", Desc: "敏感库本地模型锁与全链路零出网合规体检", Group: "system"},
	{Key: "lexiang-sync", Label: "乐享同步", Desc: "腾讯乐享知识库同步策略与日志", Group: "system"},
	{Key: "chat-capture", Label: "群聊沉淀", Desc: "企微群聊日/周/月报自动归档与候选审核", Group: "system"},
	{Key: "settings", Label: "设置", Desc: "个人资料、模型、IM 渠道及系统设置", Group: "system"},
}

// ConfigurableRoles 为可在权限矩阵中自定义的角色列表（文案与成员管理完全对齐）。
var ConfigurableRoles = []RoleDefinition{
	{Key: "viewer", Label: "访客 (Viewer)", Desc: "企业普通成员，默认只看问答、知识库与产物"},
	{Key: "contributor", Label: "编辑 (Contributor)", Desc: "部门协作者，可上传维护文档与参与治理"},
	{Key: "admin", Label: "管理员 (Admin)", Desc: "空间管理员，负责部门授权、数据洞察与页面权限配置"},
}

// DefaultRolePages 定义各角色开箱即用的默认可见页面（未手动配置时生效）。
var DefaultRolePages = map[string][]string{
	"viewer": {
		"creatChat",
		"knowledge-bases",
		"image-search",
		"artifacts",
		"settings",
	},
	"contributor": {
		"creatChat",
		"knowledge-bases",
		"image-search",
		"artifacts",
		"agents",
		"doc-governance",
		"settings",
	},
	"admin": {
		"creatChat",
		"knowledge-bases",
		"image-search",
		"artifacts",
		"agents",
		"automations",
		"toolbox",
		"organizations",
		"doc-governance",
		"wecom-workspace",
		"observability",
		"settings",
	},
	"owner": {
		"creatChat",
		"knowledge-bases",
		"image-search",
		"artifacts",
		"agents",
		"automations",
		"toolbox",
		"organizations",
		"doc-governance",
		"wecom-workspace",
		"observability",
		"audit-console",
		"hybrid-routing",
		"settings",
	},
}

var (
	tableMu       sync.Mutex
	tableOnce     sync.Map
	validPageKeys = func() map[string]bool {
		m := make(map[string]bool, len(AllPages))
		for _, p := range AllPages {
			m[p.Key] = true
		}
		return m
	}()
)

func allPageKeys() []string {
	out := make([]string, 0, len(AllPages))
	for _, p := range AllPages {
		out = append(out, p.Key)
	}
	return out
}

func ensureTable(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if _, ok := tableOnce.Load(db); ok {
		return nil
	}
	tableMu.Lock()
	defer tableMu.Unlock()
	if _, ok := tableOnce.Load(db); ok {
		return nil
	}
	ddl := `CREATE TABLE IF NOT EXISTS role_page_policies (
		tenant_id BIGINT NOT NULL DEFAULT 0,
		role TEXT NOT NULL,
		allowed_pages_json TEXT NOT NULL DEFAULT '[]',
		updated_by TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (tenant_id, role)
	)`
	if err := db.Exec(ddl).Error; err != nil {
		return fmt.Errorf("ensure role_page_policies: %w", err)
	}
	tableOnce.Store(db, true)
	return nil
}

// Handler 提供角色页面权限查询与配置接口。
type Handler struct {
	db *gorm.DB
}

func NewHandler(db *gorm.DB) *Handler {
	return &Handler{db: db}
}

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
}

// RegisterRoutes 将页面权限接口挂载到 /api/v1/ext/page-acl。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	r.GET("/ext/page-acl/effective", g.Viewer(), h.GetEffective)
	adminGrp := r.Group("/ext/page-acl", g.Admin())
	{
		adminGrp.GET("/policies", h.GetPolicies)
		adminGrp.PUT("/policies", h.SavePolicies)
	}
}

const GlobalModulesRoleKey = "global_modules"

var LockedGlobalPages = []string{"doc-governance", "settings"}

func intersectPages(pages []string, allowedSet map[string]bool) []string {
	out := make([]string, 0, len(pages))
	for _, p := range pages {
		if allowedSet[p] {
			out = append(out, p)
		}
	}
	return out
}

func (h *Handler) loadTenantPolicies(ctx context.Context, tenantID uint64) (map[string][]string, []string, error) {
	out := make(map[string][]string, len(DefaultRolePages))
	for role, pages := range DefaultRolePages {
		cp := make([]string, len(pages))
		copy(cp, pages)
		out[role] = cp
	}
	globalModules := allPageKeys()
	if h.db == nil {
		return out, globalModules, nil
	}
	if err := ensureTable(h.db); err != nil {
		return out, globalModules, err
	}
	var rows []struct {
		Role             string `gorm:"column:role"`
		AllowedPagesJSON string `gorm:"column:allowed_pages_json"`
	}
	if err := h.db.WithContext(ctx).Table("role_page_policies").
		Where("tenant_id = ?", tenantID).
		Select("role, allowed_pages_json").
		Scan(&rows).Error; err != nil {
		return out, globalModules, err
	}
	for _, row := range rows {
		var parsed []string
		if err := json.Unmarshal([]byte(row.AllowedPagesJSON), &parsed); err == nil {
			clean := sanitizePages(parsed)
			if row.Role == GlobalModulesRoleKey {
				globalModules = ensureContains(clean, LockedGlobalPages...)
			} else {
				out[row.Role] = clean
			}
		}
	}
	return out, globalModules, nil
}

func sanitizePages(raw []string) []string {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, k := range raw {
		k = strings.TrimSpace(k)
		if validPageKeys[k] && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func ensureContains(pages []string, required ...string) []string {
	seen := make(map[string]bool, len(pages))
	out := make([]string, 0, len(pages)+len(required))
	for _, p := range pages {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, req := range required {
		if validPageKeys[req] && !seen[req] {
			seen[req] = true
			out = append(out, req)
		}
	}
	return out
}

// ResolveAllowedPages 解析当前调用者在指定租户下的生效页面列表与角色。
func (h *Handler) ResolveAllowedPages(ctx context.Context) (role string, isSystemAdmin, isSystemAuditor bool, allowed []string, err error) {
	tenantID, _ := types.TenantIDFromContext(ctx)
	role = strings.ToLower(strings.TrimSpace(string(types.TenantRoleFromContext(ctx))))
	if role == "" || role == string(types.TenantRoleViewer) {
		if caller := types.CallerFromContext(ctx); caller.Role.IsValid() {
			role = strings.ToLower(strings.TrimSpace(string(caller.Role)))
		}
	}
	if role == "" {
		role = string(types.TenantRoleViewer)
	}
	isSystemAdmin = types.IsSystemAdminFromContext(ctx)
	isSystemAuditor = types.IsSystemAuditorFromContext(ctx)

	policies, globalModules, err := h.loadTenantPolicies(ctx, tenantID)
	if err != nil {
		return role, isSystemAdmin, isSystemAuditor, nil, err
	}
	globalSet := make(map[string]bool, len(globalModules))
	for _, p := range globalModules {
		globalSet[p] = true
	}

	if isSystemAdmin {
		// 系统管理员/所有者同样受「全公司统一模块开关」控制，精简侧边栏；始终保底保留文档治理与设置防误锁
		allowed = ensureContains(intersectPages(allPageKeys(), globalSet), LockedGlobalPages...)
		return role, isSystemAdmin, isSystemAuditor, allowed, nil
	}

	if p, ok := policies[role]; ok {
		allowed = p
	} else {
		allowed = policies["viewer"]
	}
	if isSystemAuditor {
		allowed = ensureContains(allowed, "audit-console", "hybrid-routing")
	}
	// 空间管理员保底保留文档治理（页面权限配置所在）与设置
	if role == "admin" || role == "owner" {
		allowed = ensureContains(allowed, "doc-governance", "settings")
	}
	// 若普通访客被指定为任意文件夹管理员，自动开放「文档治理」入口以审核其负责目录的文档
	if docreview.IsActorAnyFolderManager(ctx) {
		allowed = ensureContains(allowed, "doc-governance")
	}
	// 统一与全公司模块开关取交集：全局关闭的模块对全员隐藏
	allowed = intersectPages(allowed, globalSet)
	if role == "admin" || role == "owner" {
		allowed = ensureContains(allowed, LockedGlobalPages...)
	}
	return role, isSystemAdmin, isSystemAuditor, allowed, nil
}

// RequirePageAccess 返回后端页级真鉴权 Gin 中间件：
// 非系统管理员调用受控扩展接口时，后端实时校验角色页面权限矩阵与全公司模块开关，
// 防止仅隐藏前端菜单导致绕过 UI 直接调 API 越权。
func (h *Handler) RequirePageAccess(pageKey string) gin.HandlerFunc {
	return h.RequireAnyPageAccess(pageKey)
}

// RequireAnyPageAccess 返回多页任一命中即放行的后端页级真鉴权 Gin 中间件。
func (h *Handler) RequireAnyPageAccess(pageKeys ...string) gin.HandlerFunc {
	cleaned := make([]string, 0, len(pageKeys))
	for _, k := range pageKeys {
		k = strings.TrimSpace(k)
		if k != "" {
			cleaned = append(cleaned, k)
		}
	}
	return func(c *gin.Context) {
		if h == nil || len(cleaned) == 0 {
			c.Next()
			return
		}
		ctx := c.Request.Context()
		if types.IsSystemAdminFromContext(ctx) {
			c.Next()
			return
		}
		_, _, _, allowed, err := h.ResolveAllowedPages(ctx)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"success": false,
				"error":   "failed to evaluate page access policy",
			})
			return
		}
		for _, p := range allowed {
			for _, reqKey := range cleaned {
				if p == reqKey {
					c.Next()
					return
				}
			}
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"code":    "PAGE_ACCESS_DENIED",
			"error":   "您当前角色未开放此功能模块权限",
			"page":    strings.Join(cleaned, ","),
		})
	}
}

// RequirePageAccess 便捷封装：当未注入 pageacl.Handler 时自动退化为透传。
func RequirePageAccess(h *Handler, pageKey string) gin.HandlerFunc {
	if h == nil {
		return func(c *gin.Context) { c.Next() }
	}
	return h.RequirePageAccess(pageKey)
}

// RequireAnyPageAccess 便捷封装：当未注入 pageacl.Handler 时自动退化为透传。
func RequireAnyPageAccess(h *Handler, pageKeys ...string) gin.HandlerFunc {
	if h == nil {
		return func(c *gin.Context) { c.Next() }
	}
	return h.RequireAnyPageAccess(pageKeys...)
}

// GetEffective 处理 GET /api/v1/ext/page-acl/effective
func (h *Handler) GetEffective(c *gin.Context) {
	ctx := c.Request.Context()
	role, isSystemAdmin, isSystemAuditor, allowed, err := h.ResolveAllowedPages(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	defaultHome := "/platform/knowledge-bases"
	allowedSet := make(map[string]bool, len(allowed))
	for _, p := range allowed {
		allowedSet[p] = true
	}
	if !allowedSet["knowledge-bases"] {
		if allowedSet["creatChat"] {
			defaultHome = "/platform/creatChat"
		} else if allowedSet["artifacts"] {
			defaultHome = "/platform/artifacts"
		} else if len(allowed) > 0 {
			defaultHome = "/platform/" + allowed[0]
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"role":              role,
			"is_system_admin":   isSystemAdmin,
			"is_system_auditor": isSystemAuditor,
			"allowed_pages":     allowed,
			"default_home":      defaultHome,
		},
	})
}

// GetPolicies 处理 GET /api/v1/ext/page-acl/policies
func (h *Handler) GetPolicies(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, _ := types.TenantIDFromContext(ctx)
	policies, globalModules, err := h.loadTenantPolicies(ctx, tenantID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"pages":               AllPages,
			"roles":               ConfigurableRoles,
			"policies":            policies,
			"defaults":            DefaultRolePages,
			"global_modules":      globalModules,
			"locked_global_pages": LockedGlobalPages,
		},
	})
}

type savePoliciesBody struct {
	Policies      map[string][]string `json:"policies"`
	GlobalModules []string            `json:"global_modules"`
}

func upsertPolicyRow(tx *gorm.DB, tenantID uint64, role string, pages []string, actor string, now time.Time) error {
	rawJSON, _ := json.Marshal(pages)
	var cnt int64
	_ = tx.Table("role_page_policies").Where("tenant_id = ? AND role = ?", tenantID, role).Count(&cnt).Error
	if cnt > 0 {
		return tx.Table("role_page_policies").
			Where("tenant_id = ? AND role = ?", tenantID, role).
			Updates(map[string]any{
				"allowed_pages_json": string(rawJSON),
				"updated_by":         actor,
				"updated_at":         now,
			}).Error
	}
	return tx.Table("role_page_policies").Create(&map[string]any{
		"tenant_id":          tenantID,
		"role":               role,
		"allowed_pages_json": string(rawJSON),
		"updated_by":         actor,
		"updated_at":         now,
	}).Error
}

// SavePolicies 处理 PUT /api/v1/ext/page-acl/policies
func (h *Handler) SavePolicies(c *gin.Context) {
	if h.db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "db unavailable"})
		return
	}
	var body savePoliciesBody
	if err := c.ShouldBindJSON(&body); err != nil || (body.Policies == nil && body.GlobalModules == nil) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "policies or global_modules is required"})
		return
	}
	ctx := c.Request.Context()
	if err := ensureTable(h.db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	actor, _ := types.UserIDFromContext(ctx)
	now := time.Now().UTC()

	allowedRoles := map[string]bool{"viewer": true, "contributor": true, "admin": true, "owner": true}
	saved := make(map[string][]string)
	var savedGlobal []string

	err := h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if body.GlobalModules != nil {
			cleanGlobal := ensureContains(sanitizePages(body.GlobalModules), LockedGlobalPages...)
			if e := upsertPolicyRow(tx, tenantID, GlobalModulesRoleKey, cleanGlobal, actor, now); e != nil {
				return e
			}
			savedGlobal = cleanGlobal
		}
		for role, rawPages := range body.Policies {
			role = strings.ToLower(strings.TrimSpace(role))
			if !allowedRoles[role] {
				continue
			}
			clean := sanitizePages(rawPages)
			// 保护：至少保留 1 个核心页面；admin/owner 保底保留 doc-governance 与 settings
			if len(clean) == 0 {
				clean = []string{"creatChat"}
			}
			if role == "admin" || role == "owner" {
				clean = ensureContains(clean, "doc-governance", "settings")
			}
			if e := upsertPolicyRow(tx, tenantID, role, clean, actor, now); e != nil {
				return e
			}
			saved[role] = clean
		}
		return nil
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}

	chataudit.EmitEvent(ctx, types.AuditAction("system.page_acl.update"), "tenant", fmt.Sprintf("%d", tenantID), map[string]any{
		"policies":       saved,
		"global_modules": savedGlobal,
	})

	policies, globalModules, _ := h.loadTenantPolicies(ctx, tenantID)
	c.JSON(http.StatusOK, gin.H{
		"success":        true,
		"message":        "页面与模块显示配置已保存生效",
		"data":           policies,
		"global_modules": globalModules,
	})
}
