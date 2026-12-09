// Package modelrouter 实现敏感数据本地推理 / 非敏感数据云端 API 混合部署的
// 确定性两阶段模型路由守卫（Stage 2）。
//
// 核心不变量：
//  1. 敏感级别 PUBLIC(S0) < INTERNAL(S1) < SENSITIVE(S2) < RESTRICTED(S3)，与可见性正交。
//  2. Phase A（检索前）按 MAX(部门基线, 请求 KB 级别) 决定；Phase B（检索命中片段后）
//     按 MAX(Phase A, 命中文档级别) 单调抬升；Rerank 与 LLM 均归 Phase B。
//  3. Fail-Closed：任何缺失/非法/查询异常一律置为 RESTRICTED(S3) 强制本地；
//     本地模型不可用时明确返回 ErrLocalModelUnavailable，绝不静默降级走云。
//  4. 唯一本地白名单：仅 models.source == "local" 视为本地模型。
//  5. 双重云门禁：需同时满足 DB cloud_enabled=true 且环境变量 HYBRID_CLOUD_EGRESS_ENABLED=true，
//     且仅 PUBLIC/INTERNAL（<= cloud_allowed_max_level）允许走云。
package modelrouter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	EnvCloudEgressEnabled = "HYBRID_CLOUD_EGRESS_ENABLED"

	StageLLM             = "LLM"
	StageRerank          = "Rerank"
	StageVLM             = "VLM"
	StageASR             = "ASR"
	StageQueryUnderstand = "QueryUnderstand"

	EndpointLocal  = "local"
	EndpointRemote = "remote"
)

var (
	// ErrLocalModelUnavailable 表示当前请求必须本地推理，但未配置或找不到可用的 source=local 模型。
	// 调用方必须明确向用户报错“本地推理服务暂不可用”，严禁静默降级至云端模型。
	ErrLocalModelUnavailable = errors.New("敏感数据本地推理服务暂不可用，已阻止降级至云端模型")

	globalRouter atomic.Pointer[Router]
)

// SetGlobalRouter 注册进程级混合路由器（由 container 启动时注入）。
func SetGlobalRouter(r *Router) { globalRouter.Store(r) }

// GetGlobalRouter 获取进程级混合路由器；未注册返回 nil。
func GetGlobalRouter() *Router { return globalRouter.Load() }

// ModelCatalogLister 抽象模型查询接口（由 interfaces.ModelService 满足）。
type ModelCatalogLister interface {
	GetModelByID(ctx context.Context, id string) (*types.Model, error)
	ListModels(ctx context.Context) ([]*types.Model, error)
}

// Router 是无状态（仅持 Store + AuditService）的确定性混合路由引擎。
type Router struct {
	store Store
	audit interfaces.AuditLogService
	// cloudEnvOverride 仅用于单测覆盖环境变量；生产为 nil（实时读 EnvCloudEgressEnabled）。
	cloudEnvOverride *bool
}

func NewRouter(store Store, audit interfaces.AuditLogService) *Router {
	return &Router{store: store, audit: audit}
}

// CloudEnvUnlocked 判断部署环境变量是否已解锁云端出站通道。
func (r *Router) CloudEnvUnlocked() bool {
	if r != nil && r.cloudEnvOverride != nil {
		return *r.cloudEnvOverride
	}
	v := strings.TrimSpace(os.Getenv(EnvCloudEgressEnabled))
	return strings.EqualFold(v, "true") || v == "1"
}

// IsCloudAllowed 判断在当前配置与部署门禁下，指定密级是否允许路由到云端模型池。
func (r *Router) IsCloudAllowed(cfg *RoutingConfig, level types.SensitivityLevel) bool {
	if level.RequiresLocal() {
		return false
	}
	if cfg == nil || !cfg.CloudEnabled {
		return false
	}
	if !r.CloudEnvUnlocked() {
		return false
	}
	maxLv, ok := types.ParseSensitivityLevel(string(cfg.CloudAllowedMaxLevel))
	if !ok || maxLv.RequiresLocal() {
		return false
	}
	return level.Rank() <= maxLv.Rank()
}

// EvaluatePhaseA 在检索前基于“用户部门基线 + 请求 KB 密级 + KB 授权部门基线”计算 Phase A 密级。
// 任意查询异常或目标 KB 缺失密级一律按 fail-closed 置为 RESTRICTED(S3)。
func (r *Router) EvaluatePhaseA(ctx context.Context, kbIDs []string) (types.SensitivityLevel, *types.HybridRoutingState) {
	ctx, st := types.WithHybridRoutingState(ctx)
	if r == nil || r.store == nil {
		st.SetPhaseA(types.SensitivityRestricted, kbIDs, true, "LEVEL_TIMEOUT")
		return types.SensitivityRestricted, st
	}

	levels := make([]types.SensitivityLevel, 0, len(kbIDs)+2)
	degraded := false
	anomalyReason := ""

	// 1. 解析用户所属部门基线
	uid, _ := types.BoundLocalUserIDFromContext(ctx)
	if uid == "" {
		uid, _ = types.UserIDFromContext(ctx)
	}
	if uid != "" {
		deptIDs, err := r.store.GetUserDeptIDs(ctx, uid)
		if err != nil {
			degraded = true
			anomalyReason = "LEVEL_TIMEOUT"
			levels = append(levels, types.SensitivityRestricted)
		} else if len(deptIDs) > 0 {
			deptLevels, dErr := r.store.GetDeptLevels(ctx, deptIDs)
			if dErr != nil {
				degraded = true
				anomalyReason = "LEVEL_TIMEOUT"
				levels = append(levels, types.SensitivityRestricted)
			} else {
				for _, lv := range deptLevels {
					valid, deg := types.FailClosedSensitivityLevel(string(lv))
					if deg {
						degraded = true
						anomalyReason = "LEVEL_INVALID"
					}
					levels = append(levels, valid)
				}
			}
		}
	}

	// 2. 解析每一个请求 KB 的密级（未配置密级视为缺失 -> RESTRICTED fail-closed）
	if len(kbIDs) > 0 {
		kbLevels, err := r.store.GetKBLevels(ctx, kbIDs)
		if err != nil {
			degraded = true
			anomalyReason = "LEVEL_TIMEOUT"
			levels = append(levels, types.SensitivityRestricted)
		} else {
			for _, kbID := range kbIDs {
				lv, exists := kbLevels[kbID]
				if !exists {
					degraded = true
					if anomalyReason == "" {
						anomalyReason = "LEVEL_MISSING"
					}
					levels = append(levels, types.SensitivityRestricted)
					continue
				}
				valid, deg := types.FailClosedSensitivityLevel(string(lv))
				if deg {
					degraded = true
					anomalyReason = "LEVEL_INVALID"
				}
				levels = append(levels, valid)
			}
		}
	} else if len(levels) == 0 {
		// 纯闲聊无 KB 且无部门密级基线：默认 INTERNAL(S1)
		levels = append(levels, types.SensitivityInternal)
	}

	finalLv := types.MaxSensitivityLevel(levels...)
	st.SetPhaseA(finalLv, kbIDs, degraded, anomalyReason)
	return finalLv, st
}

// ElevatePhaseB 在检索命中文档后执行单调抬升（Rerank 与 LLM 均必须先经过此步骤）。
func (r *Router) ElevatePhaseB(ctx context.Context, hitKBIDs, hitDocIDs []string) types.SensitivityLevel {
	st := types.HybridRoutingStateFromContext(ctx)
	current := types.SensitivityRestricted
	if st != nil {
		current = st.Snapshot().FinalLevel
	}
	if r == nil || r.store == nil {
		if st != nil {
			return st.Elevate(types.SensitivityRestricted, nil, true, "LEVEL_TIMEOUT")
		}
		return types.SensitivityRestricted
	}

	elevated := current
	degraded := false
	anomalyReason := ""
	docLevelMap := make(map[string]types.SensitivityLevel)

	if len(hitKBIDs) > 0 {
		kbLevels, err := r.store.GetKBLevels(ctx, hitKBIDs)
		if err != nil {
			degraded = true
			anomalyReason = "LEVEL_TIMEOUT"
			elevated = types.SensitivityRestricted
		} else {
			for _, kbID := range hitKBIDs {
				if kbID == "" {
					continue
				}
				lv, exists := kbLevels[kbID]
				if !exists {
					degraded = true
					anomalyReason = "LEVEL_MISSING"
					elevated = types.SensitivityRestricted
					continue
				}
				valid, deg := types.FailClosedSensitivityLevel(string(lv))
				if deg {
					degraded = true
					anomalyReason = "LEVEL_INVALID"
				}
				elevated = types.MaxSensitivityLevel(elevated, valid)
			}
		}
	}

	if len(hitDocIDs) > 0 {
		docLevels, err := r.store.GetDocLevels(ctx, hitDocIDs)
		if err != nil {
			degraded = true
			anomalyReason = "LEVEL_TIMEOUT"
			elevated = types.SensitivityRestricted
		} else {
			for docID, lv := range docLevels {
				valid, deg := types.FailClosedSensitivityLevel(string(lv))
				if deg {
					degraded = true
					anomalyReason = "LEVEL_INVALID"
				}
				docLevelMap[docID] = valid
				elevated = types.MaxSensitivityLevel(elevated, valid)
			}
		}
	}

	if st != nil {
		return st.Elevate(elevated, docLevelMap, degraded, anomalyReason)
	}
	return elevated
}

// ResolveChatModel 在 resolveChatModelID / selectChatModelID 主拦截点统一裁决对话模型：
// - 拆除 prefers-remote；
// - 忽略越权指向远端模型的客户端 SummaryModelID override 并留痕审计；
// - 需要本地时仅选择 source=local 模型，找不到则 fail-closed 返回 ErrLocalModelUnavailable。
func (r *Router) ResolveChatModel(
	ctx context.Context,
	modelSvc ModelCatalogLister,
	kbIDs []string,
	requestedOverrideID string,
	preferredModelIDs ...string,
) (string, string, error) {
	level, st := r.EvaluatePhaseA(ctx, kbIDs)
	cfg, err := r.loadConfigFailClosed(ctx)
	if err != nil {
		level = types.SensitivityRestricted
		st.Elevate(level, nil, true, "LEVEL_TIMEOUT")
	}
	allowCloud := err == nil && r.IsCloudAllowed(cfg, level)
	st.CloudAllowed = allowCloud

	// 检查客户端传入的 SummaryModelID override
	overrideID := strings.TrimSpace(requestedOverrideID)
	if overrideID != "" {
		m, mErr := modelSvc.GetModelByID(ctx, overrideID)
		if mErr == nil && m != nil && m.Type == types.ModelTypeKnowledgeQA {
			if allowCloud || types.IsLocalModel(m) {
				ep := endpointOf(m)
				st.RecordStageEndpoint(StageLLM, ep)
				r.emitRoutingAudit(ctx, st, StageLLM, m.ID, ep, "success")
				return m.ID, ep, nil
			}
			// 越权 override：试图用云模型处理敏感或受限请求 → 拦截并审计
			st.MarkOverrideBlocked()
			logger.Warnf(ctx, "[ModelRouter] blocked unauthorized remote SummaryModelID override %s for level=%s", overrideID, level)
		}
	}

	// 允许走云（S0/S1 且双开关已开）：按首选顺序选择可用模型（可本地也可云端）
	if allowCloud {
		for _, id := range preferredModelIDs {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if m, mErr := modelSvc.GetModelByID(ctx, id); mErr == nil && m != nil && m.Type == types.ModelTypeKnowledgeQA {
				ep := endpointOf(m)
				st.RecordStageEndpoint(StageLLM, ep)
				r.emitRoutingAudit(ctx, st, StageLLM, m.ID, ep, "success")
				return m.ID, ep, nil
			}
		}
		models, lErr := modelSvc.ListModels(ctx)
		if lErr == nil {
			if m := types.PickChatModel(models, ""); m != nil {
				ep := endpointOf(m)
				st.RecordStageEndpoint(StageLLM, ep)
				r.emitRoutingAudit(ctx, st, StageLLM, m.ID, ep, "success")
				return m.ID, ep, nil
			}
		}
		return "", "", fmt.Errorf("no available chat model")
	}

	// 必须走本地（SENSITIVE/RESTRICTED 或云通道未启用）：严格只选 source=local
	localID, lErr := r.pickLocalModel(ctx, modelSvc, types.ModelTypeKnowledgeQA, cfg.LocalChatModelID, preferredModelIDs...)
	if lErr != nil {
		st.RecordStageEndpoint(StageLLM, EndpointLocal)
		r.emitRoutingAudit(ctx, st, StageLLM, "", EndpointLocal, "failed")
		return "", EndpointLocal, ErrLocalModelUnavailable
	}
	st.RecordStageEndpoint(StageLLM, EndpointLocal)
	r.emitRoutingAudit(ctx, st, StageLLM, localID, EndpointLocal, "success")
	return localID, EndpointLocal, nil
}

// EnforceStageModel 二次守卫：在 prepareChatModel / Rerank / VLM / ASR 实际调用模型前
// 核验当前 Phase B FinalLevel 与候选模型端点的一致性；不一致则强制重绑到本地模型或拒绝。
func (r *Router) EnforceStageModel(
	ctx context.Context,
	modelSvc ModelCatalogLister,
	stage string,
	modelType types.ModelType,
	candidateModelID string,
) (string, string, error) {
	if r == nil || modelSvc == nil {
		return candidateModelID, EndpointLocal, nil
	}
	st := types.HybridRoutingStateFromContext(ctx)
	level := types.SensitivityRestricted
	if st != nil {
		level = st.Snapshot().FinalLevel
	}
	cfg, err := r.loadConfigFailClosed(ctx)
	if err != nil {
		level = types.SensitivityRestricted
	}
	allowCloud := err == nil && r.IsCloudAllowed(cfg, level)

	// 检查候选模型
	if id := strings.TrimSpace(candidateModelID); id != "" {
		if m, mErr := modelSvc.GetModelByID(ctx, id); mErr == nil && m != nil {
			if allowCloud || types.IsLocalModel(m) {
				ep := endpointOf(m)
				if st != nil {
					st.RecordStageEndpoint(stage, ep)
				}
				r.emitRoutingAudit(ctx, st, stage, m.ID, ep, "success")
				return m.ID, ep, nil
			}
			logger.Warnf(ctx, "[ModelRouter] stage=%s candidate model %s (source=%s) violates level=%s; forcing local",
				stage, m.ID, m.Source, level)
		}
	}

	if allowCloud {
		return candidateModelID, EndpointRemote, nil
	}

	configuredLocal := r.configuredLocalForStage(cfg, stage)
	localID, lErr := r.pickLocalModel(ctx, modelSvc, modelType, configuredLocal)
	if lErr != nil {
		if st != nil {
			st.RecordStageEndpoint(stage, EndpointLocal)
		}
		r.emitRoutingAudit(ctx, st, stage, "", EndpointLocal, "failed")
		return "", EndpointLocal, fmt.Errorf("%w (stage=%s)", ErrLocalModelUnavailable, stage)
	}
	if st != nil {
		st.RecordStageEndpoint(stage, EndpointLocal)
	}
	r.emitRoutingAudit(ctx, st, stage, localID, EndpointLocal, "success")
	return localID, EndpointLocal, nil
}

func (r *Router) loadConfigFailClosed(ctx context.Context) (*RoutingConfig, error) {
	if r == nil || r.store == nil {
		return defaultRoutingConfig(), errors.New("router store unavailable")
	}
	cfg, err := r.store.GetConfig(ctx)
	if err != nil || cfg == nil {
		return defaultRoutingConfig(), fmt.Errorf("load hybrid routing config: %w", err)
	}
	return cfg, nil
}

func (r *Router) configuredLocalForStage(cfg *RoutingConfig, stage string) string {
	if cfg == nil {
		return ""
	}
	switch stage {
	case StageLLM, StageQueryUnderstand:
		return cfg.LocalChatModelID
	case StageRerank:
		return cfg.LocalRerankModelID
	case StageVLM:
		return cfg.LocalVLMModelID
	case StageASR:
		return cfg.LocalASRModelID
	default:
		return ""
	}
}

func (r *Router) pickLocalModel(
	ctx context.Context,
	modelSvc ModelCatalogLister,
	modelType types.ModelType,
	configuredLocalID string,
	preferredIDs ...string,
) (string, error) {
	checkIDs := make([]string, 0, 1+len(preferredIDs))
	if id := strings.TrimSpace(configuredLocalID); id != "" {
		checkIDs = append(checkIDs, id)
	}
	checkIDs = append(checkIDs, preferredIDs...)
	for _, id := range checkIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if m, err := modelSvc.GetModelByID(ctx, id); err == nil && m != nil &&
			m.Type == modelType && types.IsLocalModel(m) {
			return m.ID, nil
		}
	}
	models, err := modelSvc.ListModels(ctx)
	if err != nil {
		return "", err
	}
	for _, m := range models {
		if m != nil && m.Type == modelType && types.IsLocalModel(m) {
			return m.ID, nil
		}
	}
	return "", ErrLocalModelUnavailable
}

func endpointOf(m *types.Model) string {
	if types.IsLocalModel(m) {
		return EndpointLocal
	}
	return EndpointRemote
}

// emitRoutingAudit 写入路由决策元数据审计（严格不记录任何 prompt 或片段正文）。
func (r *Router) emitRoutingAudit(
	ctx context.Context,
	st *types.HybridRoutingState,
	stage, modelID, endpointType, result string,
) {
	if r == nil || r.audit == nil {
		return
	}
	snap := st.Snapshot()
	tenantID, _ := types.TenantIDFromContext(ctx)
	actorID, _ := types.BoundLocalUserIDFromContext(ctx)
	if actorID == "" {
		actorID, _ = types.UserIDFromContext(ctx)
	}
	payload := map[string]any{
		"stage":              stage,
		"model_id":           modelID,
		"phase_a_level":      string(snap.PhaseALevel),
		"final_level":        string(snap.FinalLevel),
		"endpoint_type":      endpointType,
		"allow_egress":       snap.CloudAllowed && endpointType == EndpointRemote,
		"level_degraded":     snap.LevelDegraded,
		"override_attempted": snap.OverrideAttempted,
		"anomaly_reason":     snap.AnomalyReason,
		"kb_ids":             snap.KBIDs,
		"each_doc_level":     snap.HitDocLevels,
		"endpoints":          snap.StageEndpoints,
		"timestamp":          time.Now().UTC().Format(time.RFC3339),
		"result":             result,
	}
	raw, _ := json.Marshal(payload)
	outcome := types.AuditOutcomeSuccess
	if result != "success" {
		outcome = types.AuditOutcomeFailed
	}
	_ = r.audit.Log(ctx, &types.AuditLog{
		TenantID:    tenantID,
		ActorUserID: actorID,
		Action:      types.AuditAction("routing.decision"),
		TargetType:  "model_routing",
		TargetID:    stage,
		Outcome:     outcome,
		Details:     types.JSON(raw),
	})
}
