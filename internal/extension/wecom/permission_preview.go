package wecom

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/extension/docreview"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
)

// PreviewSubjectItem 权限透视镜可选模拟主体（企微员工或本地账号）。
type PreviewSubjectItem struct {
	Source          string   `json:"source"` // "wecom" | "local"
	WecomUserID     string   `json:"wecom_userid,omitempty"`
	LocalUserID     string   `json:"local_user_id,omitempty"`
	Name            string   `json:"name"`
	Email           string   `json:"email,omitempty"`
	Status          string   `json:"status"` // "active" | "disabled"
	Departments     []string `json:"departments"`
	MCPProvisioned  bool     `json:"mcp_provisioned"`
	MCPEnabled      bool     `json:"mcp_enabled"`
	MCPEndpointName string   `json:"mcp_endpoint_name,omitempty"`
	MCPTokenHint    string   `json:"mcp_token_hint,omitempty"`
}

// PermissionPreviewRequest 权限透视镜请求。
type PermissionPreviewRequest struct {
	WecomUserID string `json:"wecom_userid"`
	LocalUserID string `json:"local_user_id"`
	// Scenario: "dm_web"（Web/企微私聊） | "workbuddy_mcp"（WorkBuddy 员工 MCP） | "group_bot"（企微群聊 @机器人防串密）
	Scenario string `json:"scenario"`
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
}

// PermissionPreviewMCPInfo 员工 WorkBuddy MCP 绑定状态摘要。
type PermissionPreviewMCPInfo struct {
	Status           string     `json:"status"` // "bound_active" | "bound_disabled" | "not_provisioned"
	EndpointID       string     `json:"endpoint_id,omitempty"`
	EndpointName     string     `json:"endpoint_name,omitempty"`
	TokenHint        string     `json:"token_hint,omitempty"`
	Tools            []string   `json:"tools,omitempty"`
	KnowledgeBaseIDs []string   `json:"knowledge_base_ids,omitempty"`
	LastUsedAt       *time.Time `json:"last_used_at,omitempty"`
	Note             string     `json:"note"`
}

// PermissionPreviewKBDecision 单个知识库的放行/拦截判定明细。
type PermissionPreviewKBDecision struct {
	KBID              string `json:"kb_id"`
	KBName            string `json:"kb_name"`
	Visibility        string `json:"visibility"`        // public | dept | whitelist
	SensitivityLevel  string `json:"sensitivity_level"` // PUBLIC | INTERNAL | SENSITIVE | RESTRICTED
	Allowed           bool   `json:"allowed"`
	Warning           bool   `json:"warning"`
	DecisionCode      string `json:"decision_code"`
	Reason            string `json:"reason"`
	TotalDocs         int    `json:"total_docs"`
	PublishedDocs     int    `json:"published_docs"`
	BlockedLifecycle  int    `json:"blocked_lifecycle_docs"`
	AuthorizedTargets string `json:"authorized_targets,omitempty"`
}

// PermissionPreviewHit 模拟关键词检索命中条目（区分可命中与被拦截）。
type PermissionPreviewHit struct {
	KBID             string `json:"kb_id"`
	KBName           string `json:"kb_name"`
	SensitivityLevel string `json:"sensitivity_level"`
	KnowledgeID      string `json:"knowledge_id"`
	Title            string `json:"title"`
	Snippet          string `json:"snippet,omitempty"`
	LifecycleStatus  string `json:"lifecycle_status"`
	BlockType        string `json:"block_type,omitempty"`   // "permission" | "lifecycle"
	BlockReason      string `json:"block_reason,omitempty"`
}

// PermissionPreviewSummary 顶部汇总指标。
type PermissionPreviewSummary struct {
	TotalKBs       int `json:"total_kbs"`
	AllowedKBs     int `json:"allowed_kbs"`
	DeniedKBs      int `json:"denied_kbs"`
	AllowedHitDocs int `json:"allowed_hit_docs"`
	BlockedHitDocs int `json:"blocked_hit_docs"`
}

// PermissionPreviewResponse 权限透视镜完整返回。
type PermissionPreviewResponse struct {
	Subject     PreviewSubjectItem            `json:"subject"`
	Scenario    string                        `json:"scenario"`
	Query       string                        `json:"query"`
	MCP         PermissionPreviewMCPInfo      `json:"mcp"`
	Summary     PermissionPreviewSummary      `json:"summary"`
	KBDecisions []PermissionPreviewKBDecision `json:"kb_decisions"`
	AllowedHits []PermissionPreviewHit        `json:"allowed_hits"`
	BlockedHits []PermissionPreviewHit        `json:"blocked_hits"`
}

// PreviewSubjects 返回权限透视镜可选人员列表（含在职与离职企微员工，以及本租户未绑定企微的本地账号）。
// GET /api/v1/ext/wecom/permission-preview/subjects
func (h *DepartmentsHandler) PreviewSubjects(c *gin.Context) {
	ctx := c.Request.Context()
	tid, ok := types.TenantIDFromContext(ctx)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}

	deptNames := h.loadDeptNameMap(ctx)
	mcpByKey := h.loadMCPEndpointIndex(ctx, tid)

	var wecomUsers []struct {
		ID          string  `gorm:"column:id"`
		UserID      string  `gorm:"column:userid"`
		Name        string  `gorm:"column:name"`
		Status      string  `gorm:"column:status"`
		LocalUserID *string `gorm:"column:local_user_id"`
	}
	if h.db.Migrator().HasTable("wecom_user") {
		_ = h.db.WithContext(ctx).Table("wecom_user").
			Where("deleted_at IS NULL").
			Order("status ASC, name ASC, userid ASC").
			Select("id, userid, name, status, local_user_id").
			Scan(&wecomUsers).Error
	}

	// 加载 wecom_user -> dept_ids 映射
	userDepts := make(map[string][]string)
	if h.db.Migrator().HasTable("user_dept_map") {
		var maps []struct {
			UserID string `gorm:"column:user_id"`
			DeptID int64  `gorm:"column:dept_id"`
		}
		_ = h.db.WithContext(ctx).Table("user_dept_map").Select("user_id, dept_id").Scan(&maps).Error
		for _, m := range maps {
			label := deptNames[m.DeptID]
			if label == "" {
				label = fmt.Sprintf("部门#%d", m.DeptID)
			}
			userDepts[m.UserID] = appendUniqueStr(userDepts[m.UserID], label)
		}
	}

	// 加载本租户本地用户信息（用于补齐邮箱、停用状态，并列出未绑定企微的本地账号）
	type localUserRow struct {
		ID       string `gorm:"column:id"`
		Username string `gorm:"column:username"`
		Email    string `gorm:"column:email"`
		IsActive bool   `gorm:"column:is_active"`
		Status   string `gorm:"column:status"`
	}
	localByID := make(map[string]localUserRow)
	var localRows []localUserRow
	if h.db.Migrator().HasTable("users") {
		_ = h.db.WithContext(ctx).Table("users").
			Where("tenant_id = ? AND deleted_at IS NULL", tid).
			Order("username ASC").
			Select("id, username, email, is_active, status").
			Scan(&localRows).Error
		for _, u := range localRows {
			localByID[u.ID] = u
		}
	}

	boundLocalSeen := make(map[string]bool)
	items := make([]PreviewSubjectItem, 0, len(wecomUsers)+len(localRows))
	for _, wu := range wecomUsers {
		localID := ""
		if wu.LocalUserID != nil {
			localID = strings.TrimSpace(*wu.LocalUserID)
		}
		status := strings.TrimSpace(wu.Status)
		if status == "" {
			status = "active"
		}
		email := ""
		if localID != "" {
			boundLocalSeen[localID] = true
			if lu, ok := localByID[localID]; ok {
				email = lu.Email
				if !lu.IsActive || lu.Status == "disabled" {
					status = "disabled"
				}
			}
		}
		item := PreviewSubjectItem{
			Source:      "wecom",
			WecomUserID: wu.UserID,
			LocalUserID: localID,
			Name:        wu.Name,
			Email:       email,
			Status:      status,
			Departments: userDepts[wu.ID],
		}
		if item.Name == "" {
			item.Name = wu.UserID
		}
		if item.Departments == nil {
			item.Departments = []string{}
		}
		if ep := findBoundEndpoint(mcpByKey, localID, wu.UserID, email); ep != nil {
			item.MCPProvisioned = true
			item.MCPEnabled = ep.Enabled
			item.MCPEndpointName = ep.Name
			item.MCPTokenHint = ep.TokenHint
		}
		items = append(items, item)
	}

	for _, lu := range localRows {
		if boundLocalSeen[lu.ID] {
			continue
		}
		status := "active"
		if !lu.IsActive || lu.Status == "disabled" {
			status = "disabled"
		}
		item := PreviewSubjectItem{
			Source:      "local",
			LocalUserID: lu.ID,
			Name:        lu.Username,
			Email:       lu.Email,
			Status:      status,
			Departments: []string{},
		}
		if ep := findBoundEndpoint(mcpByKey, lu.ID, "", lu.Email); ep != nil {
			item.MCPProvisioned = true
			item.MCPEnabled = ep.Enabled
			item.MCPEndpointName = ep.Name
			item.MCPTokenHint = ep.TokenHint
		}
		items = append(items, item)
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

// PermissionPreview 以只读沙盘方式模拟指定员工在指定场景下的知识库访问矩阵与关键词检索结果。
// POST /api/v1/ext/wecom/permission-preview
func (h *DepartmentsHandler) PermissionPreview(c *gin.Context) {
	ctx := c.Request.Context()
	tid, ok := types.TenantIDFromContext(ctx)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}

	var req PermissionPreviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid request body"})
		return
	}
	req.WecomUserID = strings.TrimSpace(req.WecomUserID)
	req.LocalUserID = strings.TrimSpace(req.LocalUserID)
	req.Query = strings.TrimSpace(req.Query)
	if req.WecomUserID == "" && req.LocalUserID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "wecom_userid or local_user_id is required"})
		return
	}
	scenario := normalizePreviewScenario(req.Scenario)
	limit := req.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 20 {
		limit = 20
	}

	resp, err := h.evaluatePermissionPreview(ctx, tid, req.WecomUserID, req.LocalUserID, scenario, req.Query, limit)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}

func normalizePreviewScenario(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "workbuddy_mcp", "mcp":
		return "workbuddy_mcp"
	case "group_bot", "group":
		return "group_bot"
	default:
		return "dm_web"
	}
}

func (h *DepartmentsHandler) evaluatePermissionPreview(
	ctx context.Context,
	tenantID uint64,
	wecomUserID, localUserID, scenario, query string,
	limit int,
) (*PermissionPreviewResponse, error) {
	deptNames := h.loadDeptNameMap(ctx)
	allNodes := h.loadDeptNodes(ctx)
	mcpByKey := h.loadMCPEndpointIndex(ctx, tenantID)

	subject, deptIDs, active, err := h.resolvePreviewSubject(ctx, tenantID, wecomUserID, localUserID, deptNames)
	if err != nil {
		return nil, err
	}

	// 解析 WorkBuddy MCP 绑定详情
	mcpInfo := PermissionPreviewMCPInfo{
		Status: "not_provisioned",
		Note:   "该员工尚未领取专属 WorkBuddy MCP 端点（领取后将自动绑定个人企微部门权限）",
	}
	var mcpAllowedKBs map[string]bool
	if ep := findBoundEndpoint(mcpByKey, subject.LocalUserID, subject.WecomUserID, subject.Email); ep != nil {
		subject.MCPProvisioned = true
		subject.MCPEnabled = ep.Enabled
		subject.MCPEndpointName = ep.Name
		subject.MCPTokenHint = ep.TokenHint
		mcpInfo.EndpointID = ep.ID
		mcpInfo.EndpointName = ep.Name
		mcpInfo.TokenHint = ep.TokenHint
		mcpInfo.Tools = []string(ep.Tools)
		mcpInfo.KnowledgeBaseIDs = []string(ep.KnowledgeBaseIDs)
		mcpInfo.LastUsedAt = ep.LastUsedAt
		if !active {
			mcpInfo.Status = "bound_disabled"
			mcpInfo.Note = "员工已离职/停用：即使已配置 MCP Token，网关鉴权也会强制返回 403 拒绝访问"
		} else if !ep.Enabled {
			mcpInfo.Status = "bound_disabled"
			mcpInfo.Note = "该员工的 MCP 端点已被管理员停用，WorkBuddy 无法调用"
		} else {
			mcpInfo.Status = "bound_active"
			mcpInfo.Note = "已启用专属只读 MCP：WorkBuddy 检索将严格按该员工企微部门与白名单权限过滤"
		}
		if len(ep.KnowledgeBaseIDs) > 0 {
			mcpAllowedKBs = make(map[string]bool, len(ep.KnowledgeBaseIDs))
			for _, id := range ep.KnowledgeBaseIDs {
				mcpAllowedKBs[id] = true
			}
		}
	} else if !active {
		mcpInfo.Note = "员工已离职/停用：无法领取或调用任何 MCP 端点"
	}

	// 加载本租户全部知识库
	var kbs []struct {
		ID   string `gorm:"column:id"`
		Name string `gorm:"column:name"`
	}
	if err := h.db.WithContext(ctx).Table("knowledge_bases").
		Where("tenant_id = ? AND deleted_at IS NULL", tenantID).
		Order("name ASC").
		Select("id, name").
		Scan(&kbs).Error; err != nil {
		return nil, fmt.Errorf("load knowledge bases: %w", err)
	}

	// 批量加载可见性、密级（kb_sensitivity 扩展表）、部门授权、白名单、文档生命周期统计
	visMap := h.loadKBVisibilityMap(ctx)
	sensMap := h.loadKBSensitivityMap(ctx)
	deptGrantsMap := h.loadKBDeptGrantsMap(ctx)
	whitelistMap := h.loadKBWhitelistMap(ctx)
	docStatsMap, lifecycleBlockedDocs := h.loadKBDocStats(ctx, tenantID)

	decisions := make([]PermissionPreviewKBDecision, 0, len(kbs))
	decisionByKB := make(map[string]PermissionPreviewKBDecision, len(kbs))
	summary := PermissionPreviewSummary{TotalKBs: len(kbs)}

	for _, kb := range kbs {
		vis := visMap[kb.ID]
		if vis == "" {
			vis = string(types.DefaultVisibility)
		}
		sensLv, ok := types.ParseSensitivityLevel(sensMap[kb.ID])
		if !ok {
			sensLv = types.SensitivityInternal
		}
		sens := string(sensLv)
		grants := deptGrantsMap[kb.ID]
		wlEntries := whitelistMap[kb.ID]
		stats := docStatsMap[kb.ID]

		d := PermissionPreviewKBDecision{
			KBID:              kb.ID,
			KBName:            kb.Name,
			Visibility:        vis,
			SensitivityLevel:  sens,
			TotalDocs:         stats.total,
			PublishedDocs:     stats.published,
			BlockedLifecycle:  stats.blocked,
			AuthorizedTargets: formatAuthorizedTargets(vis, grants, wlEntries, deptNames),
		}

		// 判定逻辑与生产 retrieval.ScopeGuard 保持 100% 一致
		switch {
		case scenario == "group_bot":
			if vis != "public" {
				d.Allowed = false
				d.DecisionCode = "group_downgrade_visibility"
				d.Reason = fmt.Sprintf("群聊防串密拦截：仅全员公开库允许群内回答（当前为%s），请私聊机器人查询", visibilityLabelCN(vis))
			} else if sens == string(types.SensitivitySensitive) || sens == string(types.SensitivityRestricted) {
				d.Allowed = false
				d.DecisionCode = "group_downgrade_sensitivity"
				d.Reason = fmt.Sprintf("群聊防串密拦截：该库密级为 %s，禁止在群聊中直接回答，请私聊机器人查询", sens)
			} else {
				d.Allowed = true
				d.DecisionCode = "group_public_ok"
				d.Reason = "群聊放行：全员公开且非涉密知识库"
			}
		case !active:
			d.Allowed = false
			d.DecisionCode = "user_disabled"
			if scenario == "workbuddy_mcp" {
				d.Reason = "员工已离职/账号已停用：WorkBuddy MCP 鉴权强制返回 403 拒绝访问"
			} else {
				d.Reason = "员工已离职/账号已停用：系统已强制拒绝所有受控知识库检索"
			}
		case scenario == "workbuddy_mcp" && mcpInfo.Status == "bound_disabled":
			d.Allowed = false
			d.DecisionCode = "mcp_endpoint_disabled"
			d.Reason = "该员工的专属 WorkBuddy MCP 端点已停用，禁止通过 MCP 检索"
		case scenario == "workbuddy_mcp" && len(mcpAllowedKBs) > 0 && !mcpAllowedKBs[kb.ID]:
			d.Allowed = false
			d.DecisionCode = "mcp_scope_denied"
			d.Reason = "该知识库不在员工专属 MCP 端点的知识库白名单范围内"
		case vis == "public":
			d.Allowed = true
			d.DecisionCode = "public"
			d.Reason = "全员公开知识库"
		case vis == "whitelist":
			if matchWhitelist(subject.LocalUserID, subject.WecomUserID, deptIDs, allNodes, wlEntries) {
				d.Allowed = true
				d.DecisionCode = "whitelist_hit"
				d.Reason = "命中白名单授权（个人或所属部门在白名单内）"
			} else {
				d.Allowed = false
				d.DecisionCode = "whitelist_denied"
				d.Reason = "未命中白名单授权（fail-closed 严格拦截）"
			}
		default: // dept
			if len(grants) == 0 {
				d.Allowed = true
				d.Warning = true
				d.DecisionCode = "dept_unconfigured_warn"
				d.Reason = "部门模式尚未勾选任何授权部门（当前渐进放行并记审计告警，建议尽快配置部门授权）"
			} else if len(deptIDs) > 0 && retrieval.DeptAuthorized(deptIDs, allNodes, grants) {
				d.Allowed = true
				d.DecisionCode = "dept_hit"
				d.Reason = "命中部门授权（匹配所属部门及子部门继承链）"
			} else {
				d.Allowed = false
				d.DecisionCode = "dept_denied"
				d.Reason = "所属部门未获该知识库授权（已按部门可见性拦截）"
			}
		}

		if d.Allowed {
			summary.AllowedKBs++
		} else {
			summary.DeniedKBs++
		}
		decisions = append(decisions, d)
		decisionByKB[kb.ID] = d
	}

	allowedHits := make([]PermissionPreviewHit, 0)
	blockedHits := make([]PermissionPreviewHit, 0)
	if query != "" {
		allowedHits, blockedHits = h.simulateKeywordSearch(ctx, tenantID, query, limit, decisionByKB, lifecycleBlockedDocs)
		summary.AllowedHitDocs = len(allowedHits)
		summary.BlockedHitDocs = len(blockedHits)
	}

	return &PermissionPreviewResponse{
		Subject:     subject,
		Scenario:    scenario,
		Query:       query,
		MCP:         mcpInfo,
		Summary:     summary,
		KBDecisions: decisions,
		AllowedHits: allowedHits,
		BlockedHits: blockedHits,
	}, nil
}

func (h *DepartmentsHandler) resolvePreviewSubject(
	ctx context.Context, tenantID uint64, wecomUserID, localUserID string, deptNames map[int64]string,
) (PreviewSubjectItem, []int64, bool, error) {
	var wu struct {
		ID          string  `gorm:"column:id"`
		UserID      string  `gorm:"column:userid"`
		Name        string  `gorm:"column:name"`
		Status      string  `gorm:"column:status"`
		LocalUserID *string `gorm:"column:local_user_id"`
	}
	foundWecom := false
	if h.db.Migrator().HasTable("wecom_user") {
		q := h.db.WithContext(ctx).Table("wecom_user").Where("deleted_at IS NULL")
		if wecomUserID != "" {
			q = q.Where("userid = ?", wecomUserID)
		} else if localUserID != "" {
			q = q.Where("local_user_id = ?", localUserID)
		}
		if err := q.Select("id, userid, name, status, local_user_id").Limit(1).Scan(&wu).Error; err == nil && wu.ID != "" {
			foundWecom = true
		}
	}

	resolvedLocalID := localUserID
	if foundWecom && wu.LocalUserID != nil && strings.TrimSpace(*wu.LocalUserID) != "" {
		resolvedLocalID = strings.TrimSpace(*wu.LocalUserID)
	}

	var lu struct {
		ID       string `gorm:"column:id"`
		Username string `gorm:"column:username"`
		Email    string `gorm:"column:email"`
		IsActive bool   `gorm:"column:is_active"`
		Status   string `gorm:"column:status"`
	}
	foundLocal := false
	if resolvedLocalID != "" && h.db.Migrator().HasTable("users") {
		if err := h.db.WithContext(ctx).Table("users").
			Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", resolvedLocalID, tenantID).
			Select("id, username, email, is_active, status").
			Limit(1).Scan(&lu).Error; err == nil && lu.ID != "" {
			foundLocal = true
		}
	}

	if !foundWecom && !foundLocal {
		return PreviewSubjectItem{}, nil, false, fmt.Errorf("未找到指定的企微员工或本地用户")
	}

	var deptIDs []int64
	deptLabels := make([]string, 0)
	if foundWecom && h.db.Migrator().HasTable("user_dept_map") {
		_ = h.db.WithContext(ctx).Table("user_dept_map").
			Where("user_id = ?", wu.ID).
			Pluck("dept_id", &deptIDs).Error
		for _, did := range deptIDs {
			label := deptNames[did]
			if label == "" {
				label = fmt.Sprintf("部门#%d", did)
			}
			deptLabels = appendUniqueStr(deptLabels, label)
		}
	}

	active := true
	if foundWecom && strings.TrimSpace(wu.Status) != "" && wu.Status != "active" {
		active = false
	}
	if foundLocal && (!lu.IsActive || lu.Status == "disabled") {
		active = false
	}

	item := PreviewSubjectItem{
		Source:      "local",
		LocalUserID: resolvedLocalID,
		Departments: deptLabels,
		Status:      "active",
	}
	if !active {
		item.Status = "disabled"
	}
	if foundWecom {
		item.Source = "wecom"
		item.WecomUserID = wu.UserID
		item.Name = wu.Name
		if item.Name == "" {
			item.Name = wu.UserID
		}
	}
	if foundLocal {
		item.Email = lu.Email
		if item.Name == "" {
			item.Name = lu.Username
		}
	}
	return item, deptIDs, active, nil
}

func (h *DepartmentsHandler) simulateKeywordSearch(
	ctx context.Context,
	tenantID uint64,
	query string,
	limit int,
	decisionByKB map[string]PermissionPreviewKBDecision,
	lifecycleBlocked map[string]string,
) ([]PermissionPreviewHit, []PermissionPreviewHit) {
	allowedHits := make([]PermissionPreviewHit, 0)
	blockedHits := make([]PermissionPreviewHit, 0)
	if !h.db.Migrator().HasTable("knowledges") {
		return allowedHits, blockedHits
	}

	lowerQ := strings.ToLower(query)
	likePat := "%" + lowerQ + "%"

	type candidateRow struct {
		KnowledgeID     string `gorm:"column:knowledge_id"`
		KnowledgeBaseID string `gorm:"column:knowledge_base_id"`
		Title           string `gorm:"column:title"`
		FileName        string `gorm:"column:file_name"`
		Content         string `gorm:"column:content"`
	}

	var rows []candidateRow
	seenDoc := make(map[string]bool)

	// 1) 优先从 chunks 检索真实内容命中（兼容 PostgreSQL 与 SQLite：使用 LOWER(...) LIKE）
	if h.db.Migrator().HasTable("chunks") {
		var chunkRows []candidateRow
		_ = h.db.WithContext(ctx).Table("chunks c").
			Joins("JOIN knowledges k ON k.id = c.knowledge_id").
			Where("k.tenant_id = ? AND k.deleted_at IS NULL AND c.deleted_at IS NULL AND (LOWER(c.content) LIKE ? OR LOWER(k.title) LIKE ? OR LOWER(k.file_name) LIKE ?)",
				tenantID, likePat, likePat, likePat).
			Select("c.knowledge_id AS knowledge_id, k.knowledge_base_id AS knowledge_base_id, k.title AS title, k.file_name AS file_name, c.content AS content").
			Limit(80).
			Scan(&chunkRows).Error
		for _, r := range chunkRows {
			if seenDoc[r.KnowledgeID] {
				continue
			}
			seenDoc[r.KnowledgeID] = true
			rows = append(rows, r)
		}
	}

	// 2) 补充仅标题/文件名命中的文档（例如刚上传或无切片的文档）
	var docRows []candidateRow
	_ = h.db.WithContext(ctx).Table("knowledges").
		Where("tenant_id = ? AND deleted_at IS NULL AND (LOWER(title) LIKE ? OR LOWER(file_name) LIKE ?)",
			tenantID, likePat, likePat).
		Select("id AS knowledge_id, knowledge_base_id, title, file_name, '' AS content").
		Limit(40).
		Scan(&docRows).Error
	for _, r := range docRows {
		if seenDoc[r.KnowledgeID] {
			continue
		}
		seenDoc[r.KnowledgeID] = true
		rows = append(rows, r)
	}

	for _, r := range rows {
		dec, ok := decisionByKB[r.KnowledgeBaseID]
		if !ok {
			continue
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = strings.TrimSpace(r.FileName)
		}
		if title == "" {
			title = r.KnowledgeID
		}
		lcStatus := lifecycleBlocked[r.KnowledgeID]

		if !dec.Allowed {
			if len(blockedHits) < limit {
				blockedHits = append(blockedHits, PermissionPreviewHit{
					KBID:             dec.KBID,
					KBName:           dec.KBName,
					SensitivityLevel: dec.SensitivityLevel,
					KnowledgeID:      r.KnowledgeID,
					Title:            title,
					LifecycleStatus:  defaultLifecycleStatus(lcStatus),
					BlockType:        "permission",
					BlockReason:      dec.Reason,
				})
			}
			continue
		}

		if lcStatus != "" {
			if len(blockedHits) < limit {
				blockedHits = append(blockedHits, PermissionPreviewHit{
					KBID:             dec.KBID,
					KBName:           dec.KBName,
					SensitivityLevel: dec.SensitivityLevel,
					KnowledgeID:      r.KnowledgeID,
					Title:            title,
					LifecycleStatus:  lcStatus,
					BlockType:        "lifecycle",
					BlockReason:      lifecycleBlockReasonCN(lcStatus),
				})
			}
			continue
		}

		if len(allowedHits) < limit {
			allowedHits = append(allowedHits, PermissionPreviewHit{
				KBID:             dec.KBID,
				KBName:           dec.KBName,
				SensitivityLevel: dec.SensitivityLevel,
				KnowledgeID:      r.KnowledgeID,
				Title:            title,
				Snippet:          extractPreviewSnippet(r.Content, query, 120),
				LifecycleStatus:  "published",
			})
		}
	}

	return allowedHits, blockedHits
}

type kbDocStat struct {
	total     int
	published int
	blocked   int
}

func (h *DepartmentsHandler) loadKBDocStats(ctx context.Context, tenantID uint64) (map[string]kbDocStat, map[string]string) {
	stats := make(map[string]kbDocStat)
	blocked := make(map[string]string)
	if !h.db.Migrator().HasTable("knowledges") {
		return stats, blocked
	}

	var docRows []struct {
		ID              string `gorm:"column:id"`
		KnowledgeBaseID string `gorm:"column:knowledge_base_id"`
	}
	_ = h.db.WithContext(ctx).Table("knowledges").
		Where("tenant_id = ? AND deleted_at IS NULL", tenantID).
		Select("id, knowledge_base_id").
		Scan(&docRows).Error

	lcByDoc := make(map[string]docreview.LifecycleRow)
	if h.db.Migrator().HasTable("doc_lifecycle") {
		var lrows []struct {
			KnowledgeID   string     `gorm:"column:knowledge_id"`
			Status        string     `gorm:"column:status"`
			EffectiveFrom *time.Time `gorm:"column:effective_from"`
			EffectiveTo   *time.Time `gorm:"column:effective_to"`
		}
		_ = h.db.WithContext(ctx).Table("doc_lifecycle").
			Select("knowledge_id, status, effective_from, effective_to").
			Scan(&lrows).Error
		for _, lr := range lrows {
			lcByDoc[lr.KnowledgeID] = docreview.LifecycleRow{
				Status:        lr.Status,
				EffectiveFrom: lr.EffectiveFrom,
				EffectiveTo:   lr.EffectiveTo,
			}
		}
	}

	now := time.Now()
	for _, d := range docRows {
		st := stats[d.KnowledgeBaseID]
		st.total++
		if lr, hasLC := lcByDoc[d.ID]; hasLC {
			if !docreview.IsRetrievable(&lr, now) {
				st.blocked++
				reasonStatus := lr.Status
				if lr.Status == string(docreview.StatusPublished) && lr.EffectiveTo != nil && now.After(*lr.EffectiveTo) {
					reasonStatus = string(docreview.StatusExpired)
				}
				blocked[d.ID] = reasonStatus
			} else {
				st.published++
			}
		} else {
			st.published++
		}
		stats[d.KnowledgeBaseID] = st
	}
	return stats, blocked
}

func (h *DepartmentsHandler) loadDeptNameMap(ctx context.Context) map[int64]string {
	out := make(map[int64]string)
	if !h.db.Migrator().HasTable("wecom_department") {
		return out
	}
	var rows []struct {
		DeptID int64  `gorm:"column:dept_id"`
		Name   string `gorm:"column:name"`
	}
	_ = h.db.WithContext(ctx).Table("wecom_department").Select("dept_id, name").Scan(&rows).Error
	for _, r := range rows {
		out[r.DeptID] = r.Name
	}
	return out
}

func (h *DepartmentsHandler) loadDeptNodes(ctx context.Context) []retrieval.DeptNode {
	if !h.db.Migrator().HasTable("wecom_department") {
		return nil
	}
	var nodes []retrieval.DeptNode
	_ = h.db.WithContext(ctx).Table("wecom_department").
		Select("dept_id AS id, parent_id").
		Scan(&nodes).Error
	return nodes
}

func (h *DepartmentsHandler) loadKBVisibilityMap(ctx context.Context) map[string]string {
	out := make(map[string]string)
	if !h.db.Migrator().HasTable("kb_visibility") {
		return out
	}
	var rows []struct {
		KBID  string `gorm:"column:kb_id"`
		Level string `gorm:"column:level"`
	}
	_ = h.db.WithContext(ctx).Table("kb_visibility").Select("kb_id, level").Scan(&rows).Error
	for _, r := range rows {
		out[r.KBID] = r.Level
	}
	return out
}

func (h *DepartmentsHandler) loadKBSensitivityMap(ctx context.Context) map[string]string {
	out := make(map[string]string)
	if !h.db.Migrator().HasTable("kb_sensitivity") {
		return out
	}
	var rows []struct {
		KBID  string `gorm:"column:kb_id"`
		Level string `gorm:"column:level"`
	}
	_ = h.db.WithContext(ctx).Table("kb_sensitivity").Select("kb_id, level").Scan(&rows).Error
	for _, r := range rows {
		out[r.KBID] = r.Level
	}
	return out
}

func (h *DepartmentsHandler) loadKBDeptGrantsMap(ctx context.Context) map[string][]retrieval.DeptGrant {
	out := make(map[string][]retrieval.DeptGrant)
	if !h.db.Migrator().HasTable("kb_dept_grant") {
		return out
	}
	var rows []struct {
		KBID            string `gorm:"column:kb_id"`
		DeptID          int64  `gorm:"column:dept_id"`
		IncludeChildren bool   `gorm:"column:include_children"`
	}
	_ = h.db.WithContext(ctx).Table("kb_dept_grant").
		Select("kb_id, dept_id, include_children").
		Scan(&rows).Error
	for _, r := range rows {
		out[r.KBID] = append(out[r.KBID], retrieval.DeptGrant{
			DeptID:          r.DeptID,
			IncludeChildren: r.IncludeChildren,
		})
	}
	return out
}

type whitelistRow struct {
	KBID        string `gorm:"column:kb_id"`
	SubjectType string `gorm:"column:subject_type"`
	SubjectID   string `gorm:"column:subject_id"`
}

func (h *DepartmentsHandler) loadKBWhitelistMap(ctx context.Context) map[string][]whitelistRow {
	out := make(map[string][]whitelistRow)
	if !h.db.Migrator().HasTable("kb_whitelist_entry") {
		return out
	}
	var rows []whitelistRow
	_ = h.db.WithContext(ctx).Table("kb_whitelist_entry").
		Select("kb_id, subject_type, subject_id").
		Scan(&rows).Error
	for _, r := range rows {
		out[r.KBID] = append(out[r.KBID], r)
	}
	return out
}

func (h *DepartmentsHandler) loadMCPEndpointIndex(ctx context.Context, tenantID uint64) map[string]*types.MCPEndpoint {
	idx := make(map[string]*types.MCPEndpoint)
	if !h.db.Migrator().HasTable("mcp_endpoints") {
		return idx
	}
	var eps []types.MCPEndpoint
	_ = h.db.WithContext(ctx).Table("mcp_endpoints").
		Where("tenant_id = ? AND deleted_at IS NULL AND bound_user_id <> ''", tenantID).
		Order("enabled DESC, updated_at DESC").
		Find(&eps).Error
	for i := range eps {
		ep := eps[i]
		key := strings.ToLower(strings.TrimSpace(ep.BoundUserID))
		if key != "" {
			if _, exists := idx[key]; !exists {
				idx[key] = &ep
			}
		}
	}
	return idx
}

func findBoundEndpoint(idx map[string]*types.MCPEndpoint, localID, wecomID, email string) *types.MCPEndpoint {
	for _, candidate := range []string{localID, wecomID, email} {
		key := strings.ToLower(strings.TrimSpace(candidate))
		if key == "" {
			continue
		}
		if ep, ok := idx[key]; ok {
			return ep
		}
	}
	return nil
}

func matchWhitelist(
	localUserID, wecomUserID string,
	deptIDs []int64,
	allNodes []retrieval.DeptNode,
	entries []whitelistRow,
) bool {
	if len(entries) == 0 {
		return false
	}
	deptGrants := make([]retrieval.DeptGrant, 0)
	for _, e := range entries {
		if e.SubjectType == "user" {
			if (localUserID != "" && e.SubjectID == localUserID) || (wecomUserID != "" && e.SubjectID == wecomUserID) {
				return true
			}
		}
		if e.SubjectType == "dept" {
			if did, err := strconv.ParseInt(e.SubjectID, 10, 64); err == nil {
				deptGrants = append(deptGrants, retrieval.DeptGrant{DeptID: did, IncludeChildren: true})
			}
		}
	}
	return len(deptGrants) > 0 && len(deptIDs) > 0 && retrieval.DeptAuthorized(deptIDs, allNodes, deptGrants)
}

func formatAuthorizedTargets(
	vis string, grants []retrieval.DeptGrant, wl []whitelistRow, deptNames map[int64]string,
) string {
	switch vis {
	case "public":
		return "全员公开"
	case "whitelist":
		if len(wl) == 0 {
			return "空白名单（禁止所有人）"
		}
		parts := make([]string, 0, len(wl))
		for _, e := range wl {
			if e.SubjectType == "dept" {
				if did, err := strconv.ParseInt(e.SubjectID, 10, 64); err == nil && deptNames[did] != "" {
					parts = append(parts, "部门:"+deptNames[did])
					continue
				}
			}
			parts = append(parts, e.SubjectType+":"+e.SubjectID)
		}
		return strings.Join(parts, "、")
	default:
		if len(grants) == 0 {
			return "未指定部门"
		}
		parts := make([]string, 0, len(grants))
		for _, g := range grants {
			name := deptNames[g.DeptID]
			if name == "" {
				name = fmt.Sprintf("部门#%d", g.DeptID)
			}
			parts = append(parts, name)
		}
		return strings.Join(parts, "、")
	}
}

func visibilityLabelCN(vis string) string {
	switch vis {
	case "public":
		return "全员公开"
	case "whitelist":
		return "白名单限定"
	default:
		return "部门限定"
	}
}

func defaultLifecycleStatus(lc string) string {
	if lc == "" {
		return "published"
	}
	return lc
}

func lifecycleBlockReasonCN(status string) string {
	switch status {
	case string(docreview.StatusDraft):
		return "生命周期拦截：文档处于草稿状态，尚未发布不可检索"
	case string(docreview.StatusInReview):
		return "生命周期拦截：文档审核中，尚未生效不可检索"
	case string(docreview.StatusExpired):
		return "生命周期拦截：文档已过期，系统已自动退出检索"
	case string(docreview.StatusSuperseded):
		return "生命周期拦截：文档已被新版本废止替代，禁止召回"
	case string(docreview.StatusArchived):
		return "生命周期拦截：文档已归档停用，禁止召回"
	default:
		return "生命周期拦截：文档不在生效状态，已自动排除"
	}
}

func extractPreviewSnippet(content, query string, maxRunes int) string {
	clean := strings.Join(strings.Fields(content), " ")
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	lowerClean := strings.ToLower(clean)
	idx := strings.Index(lowerClean, strings.ToLower(query))
	if idx < 0 {
		return string(runes[:maxRunes]) + "..."
	}
	runePos := utf8.RuneCountInString(clean[:idx])
	start := runePos - maxRunes/3
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
	}
	prefix := ""
	suffix := ""
	if start > 0 {
		prefix = "..."
	}
	if end < len(runes) {
		suffix = "..."
	}
	return prefix + string(runes[start:end]) + suffix
}

func appendUniqueStr(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
