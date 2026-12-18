package modelrouter

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/lexiangsync/hookbus"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

type Handler struct {
	store    Store
	router   *Router
	modelSvc interfaces.ModelService
}

func NewHandler(store Store, router *Router, modelSvc interfaces.ModelService) *Handler {
	return &Handler{store: store, router: router, modelSvc: modelSvc}
}

// GetConfig 返回当前混合部署路由配置、环境变量解锁状态与可用模型清单。
func (h *Handler) GetConfig(c *gin.Context) {
	ctx := c.Request.Context()
	cfg, err := h.store.GetConfig(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	var models []*types.Model
	if h.modelSvc != nil {
		models, _ = h.modelSvc.ListModels(ctx)
	}
	type modelSummary struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Type   string `json:"type"`
		Source string `json:"source"`
		Local  bool   `json:"is_local"`
	}
	modelList := make([]modelSummary, 0, len(models))
	for _, m := range models {
		if m == nil {
			continue
		}
		modelList = append(modelList, modelSummary{
			ID:     m.ID,
			Name:   m.Name,
			Type:   string(m.Type),
			Source: string(m.Source),
			Local:  types.IsLocalModel(m),
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"config":             cfg,
			"cloud_env_unlocked": h.router.CloudEnvUnlocked(),
			"cloud_effective":    cfg.CloudEnabled && h.router.CloudEnvUnlocked(),
			"models":             modelList,
		},
	})
}

type updateConfigBody struct {
	CloudEnabled          bool   `json:"cloud_enabled"`
	CloudAllowedMaxLevel  string `json:"cloud_allowed_max_level"`
	LocalChatModelID      string `json:"local_chat_model_id"`
	LocalRerankModelID    string `json:"local_rerank_model_id"`
	LocalVLMModelID       string `json:"local_vlm_model_id"`
	LocalASRModelID       string `json:"local_asr_model_id"`
	CloudWhitelistDomains string `json:"cloud_whitelist_domains"`
}

// UpdateConfig 更新混合部署路由策略（强校验本地模型槽位必须是 source=local）。
func (h *Handler) UpdateConfig(c *gin.Context) {
	ctx := c.Request.Context()
	var body updateConfigBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	maxLv := types.SensitivityInternal
	if strings.TrimSpace(body.CloudAllowedMaxLevel) != "" {
		parsed, ok := types.ParseSensitivityLevel(body.CloudAllowedMaxLevel)
		if !ok || parsed.RequiresLocal() {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "cloud_allowed_max_level must be PUBLIC or INTERNAL"})
			return
		}
		maxLv = parsed
	}
	// 强校验：配置到本地槽位的模型必须是 source=local，严禁把远端模型登记到本地槽位。
	if h.modelSvc != nil {
		slotChecks := []struct {
			name string
			id   string
		}{
			{"local_chat_model_id", body.LocalChatModelID},
			{"local_rerank_model_id", body.LocalRerankModelID},
			{"local_vlm_model_id", body.LocalVLMModelID},
			{"local_asr_model_id", body.LocalASRModelID},
		}
		for _, slot := range slotChecks {
			id := strings.TrimSpace(slot.id)
			if id == "" {
				continue
			}
			m, err := h.modelSvc.GetModelByID(ctx, id)
			if err != nil || m == nil {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": slot.name + " model not found"})
				return
			}
			if !types.IsLocalModel(m) {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": slot.name + " must be a local model (source=local)"})
				return
			}
		}
	}
	actor, _ := types.UserIDFromContext(ctx)
	cfg := &RoutingConfig{
		ID:                    1,
		CloudEnabled:          body.CloudEnabled,
		CloudAllowedMaxLevel:  maxLv,
		LocalChatModelID:      strings.TrimSpace(body.LocalChatModelID),
		LocalRerankModelID:    strings.TrimSpace(body.LocalRerankModelID),
		LocalVLMModelID:       strings.TrimSpace(body.LocalVLMModelID),
		LocalASRModelID:       strings.TrimSpace(body.LocalASRModelID),
		CloudWhitelistDomains: strings.TrimSpace(body.CloudWhitelistDomains),
		UpdatedBy:             actor,
	}
	if err := h.store.SaveConfig(ctx, cfg); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": cfg})
}

// ListLevels 返回全部部门基线与知识库敏感级别配置。
func (h *Handler) ListLevels(c *gin.Context) {
	ctx := c.Request.Context()
	depts, err := h.store.ListDeptLevels(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	kbs, err := h.store.ListKBLevels(ctx)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	kbEmbeddings := map[string]string{}
	if reader, ok := h.store.(KBEmbeddingReader); ok {
		if embMap, eErr := reader.ListKBEmbeddingModelIDs(ctx); eErr == nil {
			kbEmbeddings = embMap
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"departments":     depts,
			"knowledge_bases": kbs,
			"kb_embeddings":   kbEmbeddings,
		},
	})
}

type setLevelBody struct {
	Level string `json:"level" binding:"required"`
}

func (h *Handler) SetDeptLevel(c *gin.Context) {
	deptID, err := strconv.ParseInt(c.Param("dept_id"), 10, 64)
	if err != nil || deptID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid dept_id"})
		return
	}
	var body setLevelBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "level is required"})
		return
	}
	lv, ok := types.ParseSensitivityLevel(body.Level)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "level must be PUBLIC/INTERNAL/SENSITIVE/RESTRICTED"})
		return
	}
	actor, _ := types.UserIDFromContext(c.Request.Context())
	if err := h.store.SetDeptLevel(c.Request.Context(), deptID, lv, actor); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"dept_id": deptID, "level": lv}})
}

func (h *Handler) SetKBLevel(c *gin.Context) {
	kbID := strings.TrimSpace(c.Param("kb_id"))
	if kbID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "kb_id is required"})
		return
	}
	var body setLevelBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "level is required"})
		return
	}
	lv, ok := types.ParseSensitivityLevel(body.Level)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "level must be PUBLIC/INTERNAL/SENSITIVE/RESTRICTED"})
		return
	}
	// 合规硬守卫：升级为「内部敏感 / 核心机密」前，该知识库当前绑定的向量模型必须为本地模型，防止文档在向量化阶段出域。
	if err := h.router.ValidateKBUpgradeToLevel(c.Request.Context(), h.modelSvc, kbID, lv); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	actor, _ := types.UserIDFromContext(c.Request.Context())
	if err := h.store.SetKBLevel(c.Request.Context(), kbID, lv, actor); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	tenantID, _ := types.TenantIDFromContext(c.Request.Context())
	hookbus.NotifyKBLevelChanged(c.Request.Context(), tenantID, kbID, string(lv))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"kb_id": kbID, "level": lv}})
}

func (h *Handler) SetDocLevel(c *gin.Context) {
	docID := strings.TrimSpace(c.Param("knowledge_id"))
	if docID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "knowledge_id is required"})
		return
	}
	var body setLevelBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "level is required"})
		return
	}
	lv, ok := types.ParseSensitivityLevel(body.Level)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "level must be PUBLIC/INTERNAL/SENSITIVE/RESTRICTED"})
		return
	}
	if err := h.store.SetDocLevel(c.Request.Context(), docID, lv); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	tenantID, _ := types.TenantIDFromContext(c.Request.Context())
	hookbus.NotifyDocLevelChanged(c.Request.Context(), tenantID, docID, string(lv))
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"knowledge_id": docID, "level": lv}})
}
