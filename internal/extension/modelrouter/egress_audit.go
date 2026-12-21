package modelrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

// EgressCheckItem 单项全链路出网合规巡检结论。
type EgressCheckItem struct {
	Key           string   `json:"key"`
	Name          string   `json:"name"`
	Category      string   `json:"category"`
	Status        string   `json:"status"` // "pass" | "warn" | "fail"
	Summary       string   `json:"summary"`
	Detail        string   `json:"detail"`
	Remediation   string   `json:"remediation,omitempty"`
	AffectedItems []string `json:"affected_items,omitempty"`
}

// KBEmbeddingAuditRow 单个知识库的向量化出网合规明细。
type KBEmbeddingAuditRow struct {
	KBID              string `json:"kb_id"`
	KBName            string `json:"kb_name"`
	SensitivityLevel  string `json:"sensitivity_level"`
	EmbeddingModelID  string `json:"embedding_model_id"`
	EmbeddingName     string `json:"embedding_name"`
	EmbeddingSource   string `json:"embedding_source"`
	EmbeddingEndpoint string `json:"embedding_endpoint,omitempty"`
	IsLocal           bool   `json:"is_local"`
	IntranetEndpoint  bool   `json:"intranet_endpoint"`
	Compliant         bool   `json:"compliant"`
	Reason            string `json:"reason"`
}

// EgressAuditSummary 汇总计数。
type EgressAuditSummary struct {
	Total int `json:"total"`
	Pass  int `json:"pass"`
	Warn  int `json:"warn"`
	Fail  int `json:"fail"`
}

// EgressAuditResponse 全链路零出网合规自检报告。
type EgressAuditResponse struct {
	CheckedAt        string                `json:"checked_at"`
	OverallStatus    string                `json:"overall_status"` // "pass" | "warn" | "fail"
	Score            int                   `json:"score"`
	CloudEnvUnlocked bool                  `json:"cloud_env_unlocked"`
	CloudEffective   bool                  `json:"cloud_effective"`
	Summary          EgressAuditSummary    `json:"summary"`
	Items            []EgressCheckItem     `json:"items"`
	KBEmbeddingAudit []KBEmbeddingAuditRow `json:"kb_embedding_audit"`
}

// EgressAudit 执行全链路零出网合规巡检（只读，不修改任何配置）。
// GET /api/v1/system/admin/hybrid/egress-audit
func (h *Handler) EgressAudit(c *gin.Context) {
	ctx := c.Request.Context()
	tid, _ := types.TenantIDFromContext(ctx)
	var db *gorm.DB
	if sqlStore, ok := h.store.(*SQLStore); ok && sqlStore != nil {
		db = sqlStore.db
	}
	resp, err := h.runEgressAudit(ctx, db, tid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": resp})
}

func (h *Handler) runEgressAudit(ctx context.Context, db *gorm.DB, tenantID uint64) (*EgressAuditResponse, error) {
	cfg, err := h.store.GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	cloudEnvUnlocked := h.router != nil && h.router.CloudEnvUnlocked()
	cloudEffective := cfg.CloudEnabled && cloudEnvUnlocked

	var models []*types.Model
	if h.modelSvc != nil {
		models, _ = h.modelSvc.ListModels(ctx)
	}
	modelByID := make(map[string]*types.Model, len(models))
	for _, m := range models {
		if m != nil {
			modelByID[m.ID] = m
		}
	}

	items := make([]EgressCheckItem, 0, 8)

	// 1. 云端出网总闸
	items = append(items, auditCloudGate(cfg, cloudEnvUnlocked, cloudEffective))

	// 2. 对话推理模型 (LLM)
	items = append(items, auditChatModels(cfg, cloudEffective, models, modelByID))

	// 3. 向量化全链路 (Embedding)
	embItem, kbEmbRows := auditEmbeddingChain(ctx, db, tenantID, modelByID)
	items = append(items, embItem)

	// 4. 重排与查询改写 (Rerank)
	items = append(items, auditRerankChain(cfg, cloudEffective, models, modelByID))

	// 5. 语音转写与多模态 (ASR / VLM)
	items = append(items, auditASRVLMChain(cfg, cloudEffective, models, modelByID))

	// 6. 外部 MCP 工具与网络出站
	items = append(items, auditMCPEgress(ctx, db, tenantID))

	// 7. 乐享同步涉密闸门
	items = append(items, auditLexiangGate(ctx, db, tenantID))

	// 8. 群聊防串密、Swagger 与公网入口护栏
	items = append(items, auditChannelAndPublicGuards(ctx, db))

	summary := EgressAuditSummary{Total: len(items)}
	score := 100
	overall := "pass"
	for _, it := range items {
		switch it.Status {
		case "pass":
			summary.Pass++
		case "warn":
			summary.Warn++
			score -= 6
			if overall == "pass" {
				overall = "warn"
			}
		case "fail":
			summary.Fail++
			score -= 22
			overall = "fail"
		}
	}
	if score < 0 {
		score = 0
	}

	return &EgressAuditResponse{
		CheckedAt:        time.Now().Format(time.RFC3339),
		OverallStatus:    overall,
		Score:            score,
		CloudEnvUnlocked: cloudEnvUnlocked,
		CloudEffective:   cloudEffective,
		Summary:          summary,
		Items:            items,
		KBEmbeddingAudit: kbEmbRows,
	}, nil
}

func auditCloudGate(cfg *RoutingConfig, envUnlocked, effective bool) EgressCheckItem {
	if !effective {
		detail := "HYBRID_CLOUD_EGRESS_ENABLED 未解锁或应用云开关已关闭，所有推理请求默认锁死在企业内网本地模型池。"
		if envUnlocked {
			detail = "服务器环境变量允许云端通道，但当前混合路由应用开关处于关闭状态，未启用云端出网。"
		}
		return EgressCheckItem{
			Key:      "cloud_egress_gate",
			Name:     "云端出网总闸",
			Category: "网络与路由",
			Status:   "pass",
			Summary:  "纯内网锁定模式（零云端推理外发）",
			Detail:   detail,
		}
	}
	domains := strings.TrimSpace(cfg.CloudWhitelistDomains)
	if domains == "" {
		return EgressCheckItem{
			Key:         "cloud_egress_gate",
			Name:        "云端出网总闸",
			Category:    "网络与路由",
			Status:      "warn",
			Summary:     fmt.Sprintf("混合模式已开启（最高允许 %s 走云），未配置白名单域名", cfg.CloudAllowedMaxLevel),
			Detail:      "内部敏感/核心机密库仍永久锁定本地模型，但未限制云端 API 白名单域名。",
			Remediation: "建议在「混合路由策略」中填写允许的云端 API 白名单域名（如 dashscope.aliyuncs.com），或在不需要云模型时关闭云开关。",
		}
	}
	return EgressCheckItem{
		Key:      "cloud_egress_gate",
		Name:     "云端出网总闸",
		Category: "网络与路由",
		Status:   "warn",
		Summary:  fmt.Sprintf("混合合规模式（最高 %s 走云，已限白名单）", cfg.CloudAllowedMaxLevel),
		Detail:   fmt.Sprintf("仅允许 %s 及以下非涉密数据访问白名单云域名（%s）；SENSITIVE/RESTRICTED 资料永久强制本地。", cfg.CloudAllowedMaxLevel, domains),
	}
}

func auditChatModels(cfg *RoutingConfig, cloudEffective bool, models []*types.Model, byID map[string]*types.Model) EgressCheckItem {
	localCount := 0
	remoteNames := make([]string, 0)
	for _, m := range models {
		if m == nil || m.Type != types.ModelTypeKnowledgeQA {
			continue
		}
		if isModelLocalOrIntranet(m) {
			localCount++
		} else {
			remoteNames = append(remoteNames, m.Name)
		}
	}

	slotModel := byID[strings.TrimSpace(cfg.LocalChatModelID)]
	if slotModel != nil && types.IsLocalModel(slotModel) {
		return EgressCheckItem{
			Key:      "chat_llm",
			Name:     "对话推理模型 (LLM)",
			Category: "模型推理",
			Status:   "pass",
			Summary:  fmt.Sprintf("本地对话槽位已锁定：%s", slotModel.Name),
			Detail:   fmt.Sprintf("敏感/机密问答强制路由至本地模型 %s（本地可用对话模型 %d 个，远端 %d 个）。", slotModel.Name, localCount, len(remoteNames)),
		}
	}
	if localCount > 0 {
		return EgressCheckItem{
			Key:         "chat_llm",
			Name:        "对话推理模型 (LLM)",
			Category:    "模型推理",
			Status:      "pass",
			Summary:     fmt.Sprintf("已部署 %d 个内网本地对话模型（未显式固定槽位）", localCount),
			Detail:      "存在可用本地对话模型，纯本地路由可自动回退至本地模型池。",
			Remediation: "建议在「混合路由策略」中显式指定「本地对话模型 (LLM)」槽位，确保策略唯一确定。",
		}
	}
	if !cloudEffective {
		return EgressCheckItem{
			Key:         "chat_llm",
			Name:        "对话推理模型 (LLM)",
			Category:    "模型推理",
			Status:      "warn",
			Summary:     "纯检索 / WorkBuddy 算力模式（未配置中台本地 LLM）",
			Detail:      "中台未配置本地对话模型且已关闭云端出网：适合「WorkBuddy 员工 MCP 纯检索」零外发模式；如需在中台网页直接问答涉密库，需接入内网本地 LLM。",
			Remediation: "若仅通过 WorkBuddy 员工 MCP 检索可保持现状；如需中台直接问答涉密库，请接入内网 Ollama/vLLM 模型并标记 source=local。",
		}
	}
	return EgressCheckItem{
		Key:           "chat_llm",
		Name:          "对话推理模型 (LLM)",
		Category:      "模型推理",
		Status:        "fail",
		Summary:       "已开启云端通道但缺少本地对话模型兜底",
		Detail:        "检测到远端对话模型，但未配置本地 LLM，涉密/机密知识库在中台问答时将无法完成本地推理。",
		Remediation:   "请在「模型管理」接入内网本地对话模型，并在「混合路由策略」中绑定为本地对话模型。",
		AffectedItems: remoteNames,
	}
}

func auditEmbeddingChain(
	ctx context.Context, db *gorm.DB, tenantID uint64, modelByID map[string]*types.Model,
) (EgressCheckItem, []KBEmbeddingAuditRow) {
	rows := make([]KBEmbeddingAuditRow, 0)
	if db == nil || !db.Migrator().HasTable("knowledge_bases") {
		return EgressCheckItem{
			Key:      "embedding_chain",
			Name:     "文档向量化链路 (Embedding)",
			Category: "向量与索引",
			Status:   "pass",
			Summary:  "暂无知识库记录",
			Detail:   "当前空间尚未创建知识库。",
		}, rows
	}

	var kbs []struct {
		ID               string `gorm:"column:id"`
		Name             string `gorm:"column:name"`
		EmbeddingModelID string `gorm:"column:embedding_model_id"`
	}
	q := db.WithContext(ctx).Table("knowledge_bases").Where("deleted_at IS NULL")
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	_ = q.Order("name ASC").Select("id, name, embedding_model_id").Scan(&kbs).Error

	sensMap := make(map[string]types.SensitivityLevel)
	if db.Migrator().HasTable("kb_sensitivity") {
		var srows []struct {
			KBID  string `gorm:"column:kb_id"`
			Level string `gorm:"column:level"`
		}
		_ = db.WithContext(ctx).Table("kb_sensitivity").Select("kb_id, level").Scan(&srows).Error
		for _, sr := range srows {
			if lv, ok := types.ParseSensitivityLevel(sr.Level); ok {
				sensMap[sr.KBID] = lv
			}
		}
	}

	// 兜底：若 modelSvc 未返回某些模型，直接补查 models 表
	if len(modelByID) == 0 && db.Migrator().HasTable("models") {
		var dbModels []types.Model
		mq := db.WithContext(ctx).Table("models").Where("deleted_at IS NULL")
		if tenantID > 0 {
			mq = mq.Where("tenant_id = ?", tenantID)
		}
		_ = mq.Find(&dbModels).Error
		for i := range dbModels {
			m := dbModels[i]
			modelByID[m.ID] = &m
		}
	}

	failKBs := make([]string, 0)
	warnKBs := make([]string, 0)
	localCompliant := 0

	for _, kb := range kbs {
		lv, hasSens := sensMap[kb.ID]
		if !hasSens {
			// 未设置密级默认按最高保护 RESTRICTED 评估
			lv = types.SensitivityRestricted
		}
		m := modelByID[kb.EmbeddingModelID]
		row := KBEmbeddingAuditRow{
			KBID:             kb.ID,
			KBName:           kb.Name,
			SensitivityLevel: string(lv),
			EmbeddingModelID: kb.EmbeddingModelID,
		}
		if m == nil {
			row.EmbeddingName = "未绑定"
			row.Compliant = !lv.RequiresLocal()
			if lv.RequiresLocal() {
				row.Reason = "高密知识库尚未绑定本地向量模型"
				warnKBs = append(warnKBs, kb.Name+"（未绑定向量模型）")
			} else {
				row.Reason = "未绑定向量模型"
			}
		} else {
			baseURL := extractModelBaseURL(m)
			intranet := isIntranetURL(baseURL)
			isLocal := types.IsLocalModel(m)
			row.EmbeddingName = m.Name
			row.EmbeddingSource = string(m.Source)
			row.EmbeddingEndpoint = maskEndpointHost(baseURL)
			row.IsLocal = isLocal
			row.IntranetEndpoint = intranet

			switch {
			case isLocal:
				row.Compliant = true
				row.Reason = "本地向量模型（source=local），文档切片与检索向量 100% 不出内网"
				localCompliant++
			case intranet:
				row.Compliant = true
				localCompliant++
				row.Reason = "内网地址部署的本地向量服务（建议将模型 source 标记为 local 以解锁涉密库校验）"
				if lv.RequiresLocal() {
					warnKBs = append(warnKBs, kb.Name+"（内网地址但 source=remote）")
				}
			case lv.RequiresLocal():
				row.Compliant = false
				row.Reason = fmt.Sprintf("风险：密级 %s 绑定了公网云端向量模型 %s，文档切片向量化会出内网", lv, m.Name)
				failKBs = append(failKBs, fmt.Sprintf("%s（%s → %s）", kb.Name, lv, m.Name))
			default:
				row.Compliant = true
				row.Reason = fmt.Sprintf("非涉密库（%s）使用云端向量模型 %s", lv, m.Name)
				warnKBs = append(warnKBs, fmt.Sprintf("%s（非涉密，云端 %s）", kb.Name, m.Name))
			}
		}
		rows = append(rows, row)
	}

	if len(failKBs) > 0 {
		return EgressCheckItem{
			Key:           "embedding_chain",
			Name:          "文档向量化链路 (Embedding)",
			Category:      "向量与索引",
			Status:        "fail",
			Summary:       fmt.Sprintf("发现 %d 个涉密/高密知识库绑定了公网云端向量模型", len(failKBs)),
			Detail:        "涉密知识库若使用公网 Embedding API，文档分块正文会在建索引阶段发送到外部云厂商。",
			Remediation:   "请立即将这些知识库的向量模型切换为内网本地模型（如 bge-small-zh-v1.5 / bge-m3）并重新索引。",
			AffectedItems: failKBs,
		}, rows
	}
	if len(warnKBs) > 0 {
		return EgressCheckItem{
			Key:           "embedding_chain",
			Name:          "文档向量化链路 (Embedding)",
			Category:      "向量与索引",
			Status:        "warn",
			Summary:       fmt.Sprintf("%d/%d 个知识库走内网向量化，%d 项建议规范化", localCompliant, len(kbs), len(warnKBs)),
			Detail:        "未发现涉密资料向公网 Embedding 外发，但有部分知识库使用内网 API 形式（source=remote）或非涉密库走云向量。",
			Remediation:   "对内网自建 Embedding 模型，可在数据库中标记 source='local'，使密级升级校验全自动通过。",
			AffectedItems: warnKBs,
		}, rows
	}
	return EgressCheckItem{
		Key:      "embedding_chain",
		Name:     "文档向量化链路 (Embedding)",
		Category: "向量与索引",
		Status:   "pass",
		Summary:  fmt.Sprintf("全部 %d 个知识库 100%% 走内网本地向量化", len(kbs)),
		Detail:   "所有知识库的文档切片与查询向量均在内网本地计算，零公网外发。",
	}, rows
}

func auditRerankChain(cfg *RoutingConfig, cloudEffective bool, models []*types.Model, byID map[string]*types.Model) EgressCheckItem {
	localCount := 0
	remoteNames := make([]string, 0)
	for _, m := range models {
		if m == nil || m.Type != types.ModelTypeRerank {
			continue
		}
		if isModelLocalOrIntranet(m) {
			localCount++
		} else {
			remoteNames = append(remoteNames, m.Name)
		}
	}
	slot := byID[strings.TrimSpace(cfg.LocalRerankModelID)]
	if slot != nil && types.IsLocalModel(slot) {
		return EgressCheckItem{
			Key:      "rerank_rewrite",
			Name:     "重排与查询改写 (Rerank)",
			Category: "向量与索引",
			Status:   "pass",
			Summary:  fmt.Sprintf("本地重排槽位已锁定：%s", slot.Name),
			Detail:   "检索重排阶段完全在企业内网本地完成，候选片段绝不发送至外部云端。",
		}
	}
	if len(remoteNames) == 0 {
		summary := "未配置云端重排模型（纯内网检索，无重排出网风险）"
		if localCount > 0 {
			summary = fmt.Sprintf("全部 %d 个重排模型均部署在内网本地", localCount)
		}
		return EgressCheckItem{
			Key:      "rerank_rewrite",
			Name:     "重排与查询改写 (Rerank)",
			Category: "向量与索引",
			Status:   "pass",
			Summary:  summary,
			Detail:   "当前环境中不存在任何指向公网的重排模型。",
		}
	}
	if !cloudEffective {
		return EgressCheckItem{
			Key:           "rerank_rewrite",
			Name:          "重排与查询改写 (Rerank)",
			Category:      "向量与索引",
			Status:        "warn",
			Summary:       fmt.Sprintf("存在 %d 个云端重排模型配置（已被云出网总闸拦截）", len(remoteNames)),
			Detail:        "虽然云总闸当前关闭，但模型列表中仍留存远端 Rerank 配置。",
			Remediation:   "建议移除不用的公网重排模型或配置内网 bge-reranker-v2-m3 绑定到本地槽位。",
			AffectedItems: remoteNames,
		}
	}
	return EgressCheckItem{
		Key:           "rerank_rewrite",
		Name:          "重排与查询改写 (Rerank)",
		Category:      "向量与索引",
		Status:        "warn",
		Summary:       fmt.Sprintf("存在 %d 个云端重排模型，未锁定本地 Rerank 槽位", len(remoteNames)),
		Detail:        "混合模式下若涉密库触发重排而无本地 Rerank 槽位，会降级跳过重排或需人工核查。",
		Remediation:   "建议部署内网本地重排模型并绑定到「本地重排模型」槽位。",
		AffectedItems: remoteNames,
	}
}

func auditASRVLMChain(cfg *RoutingConfig, cloudEffective bool, models []*types.Model, byID map[string]*types.Model) EgressCheckItem {
	remoteMedia := make([]string, 0)
	localMedia := make([]string, 0)
	for _, m := range models {
		if m == nil || (m.Type != types.ModelTypeVLLM && m.Type != types.ModelTypeASR) {
			continue
		}
		if isModelLocalOrIntranet(m) {
			localMedia = append(localMedia, fmt.Sprintf("%s(%s)", m.Name, m.Type))
		} else {
			remoteMedia = append(remoteMedia, fmt.Sprintf("%s(%s)", m.Name, m.Type))
		}
	}
	asrBase := strings.TrimSpace(os.Getenv("ASR_BASE_URL"))
	if asrBase != "" && !isIntranetURL(asrBase) {
		remoteMedia = append(remoteMedia, "ASR_BASE_URL="+maskEndpointHost(asrBase))
	}
	if len(remoteMedia) == 0 {
		detail := "语音转写默认走内网 WeKnora-asr 容器，未检测到公网 VLM / ASR 模型外发配置。"
		if len(localMedia) > 0 {
			detail = fmt.Sprintf("内网本地多模态/语音模型：%s；未检测到公网外发配置。", strings.Join(localMedia, "、"))
		}
		return EgressCheckItem{
			Key:      "asr_vlm",
			Name:     "语音转写与多模态 (ASR / VLM)",
			Category: "多模态处理",
			Status:   "pass",
			Summary:  "语音与图像解析全内网闭环（零云端外发）",
			Detail:   detail,
		}
	}
	status := "warn"
	if cloudEffective && byID[strings.TrimSpace(cfg.LocalVLMModelID)] == nil && byID[strings.TrimSpace(cfg.LocalASRModelID)] == nil {
		status = "warn"
	}
	return EgressCheckItem{
		Key:           "asr_vlm",
		Name:          "语音转写与多模态 (ASR / VLM)",
		Category:      "多模态处理",
		Status:        status,
		Summary:       fmt.Sprintf("检测到 %d 个公网多模态/语音配置", len(remoteMedia)),
		Detail:        "如对涉密扫描件/语音启用云端 VLM/ASR，原始图像或音频可能出内网。",
		Remediation:   "涉密文档建议关闭知识库 VLM 或改绑内网本地视觉/语音模型（如 qwen3-vl / WeKnora-asr）。",
		AffectedItems: remoteMedia,
	}
}

func auditMCPEgress(ctx context.Context, db *gorm.DB, tenantID uint64) EgressCheckItem {
	externalMCPs := make([]string, 0)
	if db != nil && db.Migrator().HasTable("mcp_services") {
		var rows []struct {
			Name string `gorm:"column:name"`
			URL  string `gorm:"column:url"`
		}
		q := db.WithContext(ctx).Table("mcp_services").Where("enabled = ? AND deleted_at IS NULL", true)
		if tenantID > 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		_ = q.Select("name, url").Scan(&rows).Error
		for _, r := range rows {
			u := strings.TrimSpace(r.URL)
			if u != "" && !isIntranetURL(u) {
				externalMCPs = append(externalMCPs, fmt.Sprintf("%s (%s)", r.Name, maskEndpointHost(u)))
			}
		}
	}
	if len(externalMCPs) == 0 {
		return EgressCheckItem{
			Key:      "mcp_egress",
			Name:     "Agent 外部 MCP 工具出站",
			Category: "工具与生态",
			Status:   "pass",
			Summary:  "未启用任何公网出站 MCP 工具",
			Detail:   "当前租户无启用的公网外部 MCP 服务，Agent 不会把内部文档片段通过工具调用外发。",
		}
	}
	return EgressCheckItem{
		Key:           "mcp_egress",
		Name:          "Agent 外部 MCP 工具出站",
		Category:      "工具与生态",
		Status:        "warn",
		Summary:       fmt.Sprintf("已启用 %d 个外部公网 MCP 服务", len(externalMCPs)),
		Detail:        "已检测到启用中的公网 MCP 工具，请确认仅授权给非涉密智能体调用。",
		Remediation:   "如涉密智能体无需联网工具，请在智能体设置中关闭对应外部 MCP 勾选。",
		AffectedItems: externalMCPs,
	}
}

func auditLexiangGate(ctx context.Context, db *gorm.DB, tenantID uint64) EgressCheckItem {
	enabled := strings.EqualFold(strings.TrimSpace(os.Getenv("FEATURE_LEXIANG_SYNC_ENABLED")), "true")
	if !enabled {
		return EgressCheckItem{
			Key:      "lexiang_gate",
			Name:     "乐享单向同步涉密闸门",
			Category: "工具与生态",
			Status:   "pass",
			Summary:  "乐享同步功能未开启（零外部知识库同步）",
			Detail:   "FEATURE_LEXIANG_SYNC_ENABLED 未启用，所有文档仅存放在本地 PostgreSQL。",
		}
	}

	leakyMappings := make([]string, 0)
	activeCount := 0
	if db != nil && db.Migrator().HasTable("sync_target_mapping") {
		var mappings []struct {
			KBID        string `gorm:"column:knowledge_base_id"`
			DisplayName string `gorm:"column:display_name"`
		}
		q := db.WithContext(ctx).Table("sync_target_mapping").Where("enabled = ? AND deleted_at IS NULL", true)
		if tenantID > 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		_ = q.Select("knowledge_base_id, display_name").Scan(&mappings).Error
		activeCount = len(mappings)

		sensMap := make(map[string]types.SensitivityLevel)
		if db.Migrator().HasTable("kb_sensitivity") {
			var srows []struct {
				KBID  string `gorm:"column:kb_id"`
				Level string `gorm:"column:level"`
			}
			_ = db.WithContext(ctx).Table("kb_sensitivity").Select("kb_id, level").Scan(&srows).Error
			for _, sr := range srows {
				if lv, ok := types.ParseSensitivityLevel(sr.Level); ok {
					sensMap[sr.KBID] = lv
				}
			}
		}
		for _, m := range mappings {
			lv, ok := sensMap[m.KBID]
			if !ok {
				lv = types.SensitivityRestricted
			}
			if lv.RequiresLocal() {
				label := strings.TrimSpace(m.DisplayName)
				if label == "" {
					label = m.KBID
				}
				leakyMappings = append(leakyMappings, fmt.Sprintf("%s（密级 %s）", label, lv))
			}
		}
	}

	if len(leakyMappings) > 0 {
		return EgressCheckItem{
			Key:           "lexiang_gate",
			Name:          "乐享单向同步涉密闸门",
			Category:      "工具与生态",
			Status:        "fail",
			Summary:       fmt.Sprintf("发现 %d 个涉密/未标密库存在启用中的乐享映射", len(leakyMappings)),
			Detail:        "虽然同步引擎底层会 fail-closed 拦截，但仍应停用涉密库的同步映射配置，保持配置与策略完全一致。",
			Remediation:   "请前往「乐享同步」停用涉密知识库映射，或在「知识库敏感级别」中确认其密级。",
			AffectedItems: leakyMappings,
		}
	}
	return EgressCheckItem{
		Key:      "lexiang_gate",
		Name:     "乐享单向同步涉密闸门",
		Category: "工具与生态",
		Status:   "pass",
		Summary:  fmt.Sprintf("涉密零外发（%d 个已启用映射均为非涉密库）", activeCount),
		Detail:   "所有启用乐享同步的知识库均经密级核验为 PUBLIC / INTERNAL；涉密或升级密级文档将自动锁定本地并撤销远端副本。",
	}
}

func auditChannelAndPublicGuards(ctx context.Context, db *gorm.DB) EgressCheckItem {
	issues := make([]string, 0)
	ginMode := strings.TrimSpace(os.Getenv("GIN_MODE"))
	if ginMode != "" && !strings.EqualFold(ginMode, "release") {
		issues = append(issues, fmt.Sprintf("GIN_MODE=%s（Swagger 文档未关闭）", ginMode))
	}
	groupStrict := strings.TrimSpace(strings.ToLower(os.Getenv("IM_GROUP_STRICT_ISOLATION")))
	if groupStrict == "false" || groupStrict == "0" || groupStrict == "off" {
		issues = append(issues, "IM_GROUP_STRICT_ISOLATION 已关闭（群聊防串密未启用）")
	}
	if db != nil && db.Migrator().HasTable("system_settings") {
		var regMode string
		_ = db.WithContext(ctx).Table("system_settings").
			Where("key = ?", "auth.registration_mode").
			Select("value").Scan(&regMode).Error
		regMode = strings.Trim(strings.TrimSpace(regMode), `"`)
		if regMode == "self_serve" {
			issues = append(issues, "注册模式为 self_serve（公网开放注册）")
		}
	}

	if len(issues) > 0 {
		return EgressCheckItem{
			Key:           "channel_guard",
			Name:          "群聊防串密与公网入口护栏",
			Category:      "入口与合规",
			Status:        "warn",
			Summary:       fmt.Sprintf("发现 %d 项入口安全加固建议", len(issues)),
			Detail:        "生产环境建议保持 GIN_MODE=release、关闭公网开放注册并开启 IM 群聊防串密降级。",
			Remediation:   "请将注册模式改为 invite_register / invite_only，并确保生产环境变量 GIN_MODE=release。",
			AffectedItems: issues,
		}
	}
	return EgressCheckItem{
		Key:      "channel_guard",
		Name:     "群聊防串密与公网入口护栏",
		Category: "入口与合规",
		Status:   "pass",
		Summary:  "群聊防串密已开启、Swagger 已禁用、公网防开放注册已收口",
		Detail:   "IM 群聊默认仅答全员公开非涉密库，公网接口已关闭 Swagger 暴露与匿名自助注册。",
	}
}

func isModelLocalOrIntranet(m *types.Model) bool {
	if m == nil {
		return false
	}
	if types.IsLocalModel(m) {
		return true
	}
	return isIntranetURL(extractModelBaseURL(m))
}

func extractModelBaseURL(m *types.Model) string {
	if m == nil {
		return ""
	}
	if u := strings.TrimSpace(m.Parameters.BaseURL); u != "" {
		return u
	}
	// 兜底：从 JSON 序列化结构中尝试提取 base_url
	raw, err := json.Marshal(m.Parameters)
	if err != nil {
		return ""
	}
	var kv map[string]any
	if err := json.Unmarshal(raw, &kv); err == nil {
		if v, ok := kv["base_url"].(string); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isIntranetURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	if host == "localhost" || host == "host.docker.internal" || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local") {
		return true
	}
	// Docker Compose 内部服务名（无点号，如 weknora-asr、ollama）
	if !strings.Contains(host, ".") && !strings.Contains(host, ":") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func maskEndpointHost(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
