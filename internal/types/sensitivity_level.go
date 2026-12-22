package types

import (
	"context"
	"net"
	"net/url"
	"strings"
	"sync"
)

// SensitivityLevel 定义数据敏感级别（决定“数据去哪算”），与可见性（public/dept/whitelist，
// 决定“谁能看”）严格正交。字段与 API 统一使用英文枚举，UI 可展示 S0~S3 简称。
type SensitivityLevel string

const (
	SensitivityPublic     SensitivityLevel = "PUBLIC"     // S0: 公开，允许走云（需开关开启）
	SensitivityInternal   SensitivityLevel = "INTERNAL"   // S1: 内部，允许走云（需开关开启）
	SensitivitySensitive  SensitivityLevel = "SENSITIVE"  // S2: 敏感，永久强制本地推理
	SensitivityRestricted SensitivityLevel = "RESTRICTED" // S3: 受控/机密/未知默认，永久强制本地推理
)

// Rank 返回敏感级别单调序：PUBLIC(0) < INTERNAL(1) < SENSITIVE(2) < RESTRICTED(3)。
// 任何未知/非法值按 fail-closed 返回 3 (RESTRICTED)。
func (l SensitivityLevel) Rank() int {
	switch l {
	case SensitivityPublic:
		return 0
	case SensitivityInternal:
		return 1
	case SensitivitySensitive:
		return 2
	case SensitivityRestricted:
		return 3
	default:
		return 3
	}
}

// RequiresLocal 判断该密级是否永久强制本地推理（S2/S3 及任何非法值均返回 true）。
func (l SensitivityLevel) RequiresLocal() bool {
	return l.Rank() >= SensitivitySensitive.Rank()
}

// ParseSensitivityLevel 严格解析密级枚举；非法或空值返回 ("", false)。
func ParseSensitivityLevel(raw string) (SensitivityLevel, bool) {
	switch SensitivityLevel(strings.ToUpper(strings.TrimSpace(raw))) {
	case SensitivityPublic:
		return SensitivityPublic, true
	case SensitivityInternal:
		return SensitivityInternal, true
	case SensitivitySensitive:
		return SensitivitySensitive, true
	case SensitivityRestricted:
		return SensitivityRestricted, true
	default:
		return "", false
	}
}

// FailClosedSensitivityLevel 解析密级，空或非法一律降级为 RESTRICTED(S3) 并返回 degraded=true。
func FailClosedSensitivityLevel(raw string) (SensitivityLevel, bool) {
	if lv, ok := ParseSensitivityLevel(raw); ok {
		return lv, false
	}
	return SensitivityRestricted, true
}

// MaxSensitivityLevel 取多个密级的最大值；空输入按 fail-closed 返回 RESTRICTED(S3)。
func MaxSensitivityLevel(levels ...SensitivityLevel) SensitivityLevel {
	if len(levels) == 0 {
		return SensitivityRestricted
	}
	maxLv := levels[0]
	if _, ok := ParseSensitivityLevel(string(maxLv)); !ok {
		return SensitivityRestricted
	}
	for _, lv := range levels[1:] {
		if _, ok := ParseSensitivityLevel(string(lv)); !ok {
			return SensitivityRestricted
		}
		if lv.Rank() > maxLv.Rank() {
			maxLv = lv
		}
	}
	return maxLv
}

// IsLocalModel 唯一本地模型池白名单判定：
//  1. 显式标记 Source==ModelSourceLocal（如 Ollama）的模型；
//  2. 或走 OpenAI 兼容协议（Source==ModelSourceRemote）但 BaseURL 严格指向本机回环/
//     容器宿主机内网地址（localhost / 127.0.0.1 / ::1 / host.docker.internal）的自托管模型
//     （如云主机本机部署的 /opt/infohub-embed bge-small-zh-v1.5）。
//
// 任何外部域名或非回环 IP 一律按远端云模型处理（fail-closed）。
func IsLocalModel(m *Model) bool {
	if m == nil {
		return false
	}
	if m.Source == ModelSourceLocal {
		return true
	}
	return isLoopbackModelBaseURL(m.Parameters.BaseURL)
}

func isLoopbackModelBaseURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	if host == "localhost" || host == "host.docker.internal" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

// HybridRoutingState 保存单次请求的两阶段敏感级别与路由状态（请求级局部对象，绝不跨请求共享）。
type HybridRoutingState struct {
	mu                sync.Mutex
	PhaseALevel       SensitivityLevel
	FinalLevel        SensitivityLevel
	CloudAllowed      bool
	LevelDegraded     bool
	OverrideAttempted bool
	AnomalyReason     string
	KBIDs             []string
	HitDocLevels      map[string]SensitivityLevel
	StageEndpoints    map[string]string // stage(LLM/Rerank/VLM/QueryUnderstand/ASR) -> local|remote
}

type hybridRoutingStateCtxKey struct{}

// WithHybridRoutingState 在请求 Context 中挂载隔离的混合路由状态。
func WithHybridRoutingState(ctx context.Context) (context.Context, *HybridRoutingState) {
	if existing := HybridRoutingStateFromContext(ctx); existing != nil {
		return ctx, existing
	}
	st := &HybridRoutingState{
		PhaseALevel:    SensitivityRestricted,
		FinalLevel:     SensitivityRestricted,
		HitDocLevels:   make(map[string]SensitivityLevel),
		StageEndpoints: make(map[string]string),
	}
	return context.WithValue(ctx, hybridRoutingStateCtxKey{}, st), st
}

// HybridRoutingStateFromContext 读取请求级混合路由状态。
func HybridRoutingStateFromContext(ctx context.Context) *HybridRoutingState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(hybridRoutingStateCtxKey{}).(*HybridRoutingState)
	return st
}

// SetPhaseA 记录 Phase A（检索前）的初始密级；级别单调不减。
func (s *HybridRoutingState) SetPhaseA(level SensitivityLevel, kbIDs []string, degraded bool, anomalyReason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PhaseALevel = level
	s.FinalLevel = level
	s.KBIDs = append([]string(nil), kbIDs...)
	if degraded {
		s.LevelDegraded = true
		if anomalyReason != "" {
			s.AnomalyReason = anomalyReason
		}
	}
}

// Elevate 单调抬升 FinalLevel（只升不降），并记录命中文档密级。
func (s *HybridRoutingState) Elevate(level SensitivityLevel, docLevels map[string]SensitivityLevel, degraded bool, anomalyReason string) SensitivityLevel {
	if s == nil {
		return level
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if level.Rank() > s.FinalLevel.Rank() {
		s.FinalLevel = level
	}
	for id, lv := range docLevels {
		s.HitDocLevels[id] = lv
	}
	if degraded {
		s.LevelDegraded = true
		if anomalyReason != "" {
			s.AnomalyReason = anomalyReason
		}
	}
	return s.FinalLevel
}

// MarkOverrideBlocked 记录客户端试图指定越权远端模型但被服务端拦截的防御事件。
func (s *HybridRoutingState) MarkOverrideBlocked() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OverrideAttempted = true
	if s.AnomalyReason == "" {
		s.AnomalyReason = "OVERRIDE_MODEL_REJECTED"
	}
}

// RecordStageEndpoint 记录某推理阶段实际绑定的端点类型（local / remote）。
func (s *HybridRoutingState) RecordStageEndpoint(stage, endpointType string) {
	if s == nil || stage == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.StageEndpoints[stage] = endpointType
}

// Snapshot 返回当前状态的只读深拷贝，供审计落库与断言使用。
func (s *HybridRoutingState) Snapshot() HybridRoutingSnapshot {
	if s == nil {
		return HybridRoutingSnapshot{
			PhaseALevel: SensitivityRestricted,
			FinalLevel:  SensitivityRestricted,
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	docs := make(map[string]SensitivityLevel, len(s.HitDocLevels))
	for k, v := range s.HitDocLevels {
		docs[k] = v
	}
	stages := make(map[string]string, len(s.StageEndpoints))
	for k, v := range s.StageEndpoints {
		stages[k] = v
	}
	return HybridRoutingSnapshot{
		PhaseALevel:       s.PhaseALevel,
		FinalLevel:        s.FinalLevel,
		CloudAllowed:      s.CloudAllowed,
		LevelDegraded:     s.LevelDegraded,
		OverrideAttempted: s.OverrideAttempted,
		AnomalyReason:     s.AnomalyReason,
		KBIDs:             append([]string(nil), s.KBIDs...),
		HitDocLevels:      docs,
		StageEndpoints:    stages,
	}
}

type HybridRoutingSnapshot struct {
	PhaseALevel       SensitivityLevel            `json:"phase_a_level"`
	FinalLevel        SensitivityLevel            `json:"final_level"`
	CloudAllowed      bool                        `json:"cloud_allowed"`
	LevelDegraded     bool                        `json:"level_degraded"`
	OverrideAttempted bool                        `json:"override_attempted"`
	AnomalyReason     string                      `json:"anomaly_reason,omitempty"`
	KBIDs             []string                    `json:"kb_ids,omitempty"`
	HitDocLevels      map[string]SensitivityLevel `json:"each_doc_level,omitempty"`
	StageEndpoints    map[string]string           `json:"endpoints,omitempty"`
}
