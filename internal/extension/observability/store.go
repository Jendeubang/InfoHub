// Package observability 提供请求级链路追踪与 token 成本统计。
package observability

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	defaultMaxTraces   = 500
	defaultMaxEvents   = 200
	defaultSummaryDays = 30
	maxSummaryDays     = 365
)

// Event 是一条流水线事件。
type Event struct {
	Time   time.Time              `json:"time"`
	Stage  string                 `json:"stage"`
	Action string                 `json:"action"`
	Fields map[string]interface{} `json:"fields,omitempty"`
}

// Trace 是一次问答请求的追踪记录。
type Trace struct {
	ID          string    `json:"id"`
	TenantID    uint64    `json:"tenant_id"`
	UserID      string    `json:"user_id"`
	SessionID   string    `json:"session_id"`
	StartedAt   time.Time `json:"started_at"`
	EndedAt     time.Time `json:"ended_at,omitempty"`
	DurationMS  int64     `json:"duration_ms,omitempty"`
	Events      []Event   `json:"events"`
	Models      []string  `json:"models,omitempty"`
	KBIDs       []string  `json:"kb_ids,omitempty"`
	PromptTok   int       `json:"prompt_tokens"`
	CompleteTok int       `json:"completion_tokens"`
	CostCNY     float64   `json:"cost_cny"`
	ErrorCount  int       `json:"error_count"`
	Status      string    `json:"status"`
}

// Price 是每 1000 token 的单价。
type Price struct {
	InputCNY  float64 `json:"input_cny_per_1k"`
	OutputCNY float64 `json:"output_cny_per_1k"`
}

// Summary 是成本与调用量汇总。
type Summary struct {
	Traces           int                  `json:"traces"`
	PromptTokens     int                  `json:"prompt_tokens"`
	CompletionTokens int                  `json:"completion_tokens"`
	EstimatedCostCNY float64              `json:"estimated_cost_cny"`
	ByModel          map[string]ModelStat `json:"by_model"`
	ByKB             map[string]ModelStat `json:"by_kb"`
	KBNames          map[string]string    `json:"kb_names,omitempty"`
	ModelNames       map[string]string    `json:"model_names,omitempty"`
}

// ModelStat 是按模型或知识库聚合的统计。
type ModelStat struct {
	Traces      int     `json:"traces"`
	PromptTok   int     `json:"prompt_tokens"`
	CompleteTok int     `json:"completion_tokens"`
	CostCNY     float64 `json:"cost_cny"`
}

// Store 保存最近的 traces。
//
// 内存 map 作为热缓存（有界 LRU/FIFO 淘汰，避免内存泄漏），db 非空时同时持久化到
// observability_traces 表，支持多副本查询与重启恢复。
type Store struct {
	mu         sync.Mutex
	traces     map[string]*Trace
	order      []string
	maxTraces  int
	maxEvents  int
	prices     map[string]Price
	db         *gorm.DB
	byRequest  map[string]string // request_id → trace_id，供 Finish 兜底查找
	reqByTrace map[string]string // trace_id → request_id，用于淘汰时同步清理 byRequest
}

// NewStore 创建内存 Store（兼容原有调用与单测）。
func NewStore() *Store {
	return NewStoreWithDB(nil)
}

// NewStoreWithDB 创建带持久化的 Store。db 为 nil 时退化为纯内存实现。
func NewStoreWithDB(db *gorm.DB) *Store {
	return &Store{
		traces:     make(map[string]*Trace),
		maxTraces:  defaultMaxTraces,
		maxEvents:  defaultMaxEvents,
		prices:     defaultPrices(),
		db:         db,
		byRequest:  make(map[string]string),
		reqByTrace: make(map[string]string),
	}
}

func defaultPrices() map[string]Price {
	// 常用云端模型参考单价（人民币元 / 1K tokens，本地模型保持 0 费用；可通过 OBS_MODEL_PRICES 随时覆写）。
	return map[string]Price{
		"kimi-k3.1-pro":            {InputCNY: 0.004, OutputCNY: 0.016},
		"kimi-k3":                  {InputCNY: 0.004, OutputCNY: 0.016},
		"deepseek-v4.1-flash":      {InputCNY: 0.001, OutputCNY: 0.002},
		"deepseek-v4":              {InputCNY: 0.002, OutputCNY: 0.008},
		"deepseek-v3":              {InputCNY: 0.002, OutputCNY: 0.008},
		"deepseek-r1":              {InputCNY: 0.004, OutputCNY: 0.016},
		"qwen4-max":                {InputCNY: 0.004, OutputCNY: 0.012},
		"qwen3.8-max":              {InputCNY: 0.0024, OutputCNY: 0.0096},
		"qwen3.8-flash":            {InputCNY: 0.0003, OutputCNY: 0.0006},
		"qwen-plus":                {InputCNY: 0.0008, OutputCNY: 0.002},
		"qwen-turbo":               {InputCNY: 0.0003, OutputCNY: 0.0006},
		"qwen-max":                 {InputCNY: 0.0024, OutputCNY: 0.0096},
		"qwen3-vl-plus":            {InputCNY: 0.0015, OutputCNY: 0.0045},
		"qwen-vl-ocr":              {InputCNY: 0.0015, OutputCNY: 0.0045},
		"gte-rerank-v2":            {InputCNY: 0.0005, OutputCNY: 0},
		"qwen3.7-text-embedding":   {InputCNY: 0.0005, OutputCNY: 0},
		"qwen3-vl-embedding":       {InputCNY: 0.0005, OutputCNY: 0},
	}
}

// lookupPrice 依次按精确名、modelID、忽略大小写前缀匹配模型参考单价（本地模型返回 0）。
func (s *Store) lookupPrice(model, modelID string) Price {
	for _, key := range []string{model, modelID} {
		if key == "" {
			continue
		}
		if p, ok := s.prices[key]; ok {
			return p
		}
		lower := strings.ToLower(strings.TrimSpace(key))
		if p, ok := s.prices[lower]; ok {
			return p
		}
		bestLen := 0
		var best Price
		for k, p := range s.prices {
			kl := strings.ToLower(strings.TrimSpace(k))
			if kl != "" && strings.HasPrefix(lower, kl) && len(kl) > bestLen {
				bestLen = len(kl)
				best = p
			}
		}
		if bestLen > 0 {
			return best
		}
	}
	return Price{}
}

// SetPrice 设置模型单价（每 1000 token）。
func (s *Store) SetPrice(model string, price Price) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prices[model] = price
}

// traceID 优先使用请求级 RequestID，避免同一会话多轮问答互相覆盖 trace；
// 无 RequestID（如 IM/异步回调）时退回到 session-<id>。
func traceID(ctx context.Context, fields map[string]interface{}) string {
	if id, ok := types.RequestIDFromContext(ctx); ok && id != "" {
		return "request-" + id
	}
	if fields != nil {
		if sid, ok := fields["session_id"].(string); ok && sid != "" {
			return "session-" + sid
		}
	}
	if sid, ok := types.SessionIDFromContext(ctx); ok && sid != "" {
		return "session-" + sid
	}
	return ""
}

func (s *Store) getOrCreate(ctx context.Context, fields map[string]interface{}) *Trace {
	id := traceID(ctx, fields)
	if id == "" {
		return nil
	}
	now := time.Now()
	if trace, ok := s.traces[id]; ok {
		return trace
	}
	trace := &Trace{ID: id, StartedAt: now, Status: "running", Events: make([]Event, 0, 16)}
	if tenantID, ok := types.TenantIDFromContext(ctx); ok {
		trace.TenantID = tenantID
	}
	if userID, ok := types.UserIDFromContext(ctx); ok {
		trace.UserID = userID
	}
	if sessionID, ok := types.SessionIDFromContext(ctx); ok {
		trace.SessionID = sessionID
	} else if fields != nil {
		if sid, ok := fields["session_id"].(string); ok && sid != "" {
			trace.SessionID = sid
		}
	}
	s.traces[id] = trace
	if rid, ok := types.RequestIDFromContext(ctx); ok && rid != "" {
		s.byRequest[rid] = id
		s.reqByTrace[id] = rid
	}
	s.order = append(s.order, id)
	if len(s.order) > s.maxTraces {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.traces, oldest)
		if oldRid, ok := s.reqByTrace[oldest]; ok {
			delete(s.byRequest, oldRid)
			delete(s.reqByTrace, oldest)
		}
	}
	return trace
}

// cloneTrace 深拷贝 Trace（含切片与事件字段 map），消除锁外序列化或读取时的 Data Race。
func cloneTrace(t *Trace) Trace {
	if t == nil {
		return Trace{}
	}
	cp := *t
	if len(t.Models) > 0 {
		cp.Models = append([]string(nil), t.Models...)
	}
	if len(t.KBIDs) > 0 {
		cp.KBIDs = append([]string(nil), t.KBIDs...)
	}
	if len(t.Events) > 0 {
		cp.Events = make([]Event, len(t.Events))
		for i, ev := range t.Events {
			evCopy := ev
			if len(ev.Fields) > 0 {
				evCopy.Fields = make(map[string]interface{}, len(ev.Fields))
				for k, v := range ev.Fields {
					evCopy.Fields[k] = v
				}
			}
			cp.Events[i] = evCopy
		}
	}
	return cp
}

var safeFields = map[string]bool{
	"session_id": true, "user_id": true, "tenant_id": true,
	"query_preview": true, "rewrite_query": true, "intent": true,
	"search_targets": true, "combined_kb_count": true, "kb_ids": true,
	"hit_count": true, "candidate_cnt": true, "top_model_score": true,
	"merge_cnt": true, "rerank_cnt": true, "search_cnt": true,
	"top_k": true, "message_count": true, "chat_model": true,
	"rerank_model": true, "duration_ms": true, "error": true,
	"prompt_tokens": true, "completion_tokens": true, "total_tokens": true,
	"model": true, "citation_count": true, "has_image_evidence": true,
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}

func filterFields(fields map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{})
	for key, value := range fields {
		if !safeFields[key] {
			continue
		}
		if text, ok := value.(string); ok {
			out[key] = truncateRunes(text, 500)
			continue
		}
		out[key] = value
	}
	return out
}

// Record 追加一条事件。
func (s *Store) Record(ctx context.Context, stage, action string, fields map[string]interface{}) {
	s.mu.Lock()
	trace := s.getOrCreate(ctx, fields)
	if trace == nil {
		s.mu.Unlock()
		return
	}
	trace.Events = append(trace.Events, Event{
		Time: time.Now(), Stage: stage, Action: action, Fields: filterFields(fields),
	})
	if len(trace.Events) > s.maxEvents {
		trace.Events = trace.Events[len(trace.Events)-s.maxEvents:]
	}
	s.applyFields(trace, fields)
	snapshot := cloneTrace(trace)
	s.mu.Unlock()
	s.dbUpsert(&snapshot)
}

func (s *Store) applyFields(trace *Trace, fields map[string]interface{}) {
	if fields == nil {
		return
	}
	if model, ok := fields["chat_model"].(string); ok && model != "" {
		trace.Models = appendUnique(trace.Models, model)
	}
	if model, ok := fields["rerank_model"].(string); ok && model != "" {
		trace.Models = appendUnique(trace.Models, model)
	}
	if ids, ok := fields["kb_ids"].([]string); ok {
		for _, id := range ids {
			trace.KBIDs = appendUnique(trace.KBIDs, id)
		}
	}
	if v, ok := fields["prompt_tokens"].(int); ok {
		trace.PromptTok = v
	}
	if v, ok := fields["completion_tokens"].(int); ok {
		trace.CompleteTok = v
	}
	if errText, ok := fields["error"].(string); ok && errText != "" {
		trace.ErrorCount++
		trace.Status = "failed"
	}
}

// RecordUsage 记录一次模型调用的 token 用量并重算成本。
func (s *Store) RecordUsage(ctx context.Context, model, modelID string, usage types.TokenUsage) {
	s.mu.Lock()
	trace := s.getOrCreate(ctx, nil)
	if trace == nil {
		s.mu.Unlock()
		return
	}
	trace.PromptTok += usage.PromptTokens
	trace.CompleteTok += usage.CompletionTokens
	name := model
	if name == "" {
		name = modelID
	}
	if name != "" {
		trace.Models = appendUnique(trace.Models, name)
	}
	price := s.lookupPrice(name, modelID)
	deltaCost := float64(usage.PromptTokens)/1000*price.InputCNY +
		float64(usage.CompletionTokens)/1000*price.OutputCNY
	trace.CostCNY += deltaCost
	snapshot := cloneTrace(trace)
	s.mu.Unlock()
	s.dbUpsert(&snapshot)
}

// RecordCompletedTrace 直接写入一条已完成的追踪记录（如企微 WorkBuddy MCP 问答调用），
// 同步更新热缓存与 observability_traces 表，使老板 ROI 看板与链路监控实时可见。
func (s *Store) RecordCompletedTrace(t *Trace) {
	if s == nil || t == nil || strings.TrimSpace(t.ID) == "" {
		return
	}
	now := time.Now()
	cp := cloneTrace(t)
	if cp.StartedAt.IsZero() {
		cp.StartedAt = now
	}
	if cp.EndedAt.IsZero() {
		cp.EndedAt = now
	}
	if cp.DurationMS <= 0 {
		cp.DurationMS = cp.EndedAt.Sub(cp.StartedAt).Milliseconds()
		if cp.DurationMS < 0 {
			cp.DurationMS = 0
		}
	}
	if strings.TrimSpace(cp.Status) == "" {
		if cp.ErrorCount > 0 {
			cp.Status = "failed"
		} else {
			cp.Status = "completed"
		}
	}
	if len(cp.Events) > s.maxEvents {
		cp.Events = cp.Events[len(cp.Events)-s.maxEvents:]
	}
	if cp.Events == nil {
		cp.Events = []Event{}
	}
	if cp.Models == nil {
		cp.Models = []string{}
	}
	if cp.KBIDs == nil {
		cp.KBIDs = []string{}
	}

	s.mu.Lock()
	if _, exists := s.traces[cp.ID]; !exists {
		s.order = append(s.order, cp.ID)
	}
	stored := cloneTrace(&cp)
	s.traces[cp.ID] = &stored
	if len(s.order) > s.maxTraces {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.traces, oldest)
		if oldRid, ok := s.reqByTrace[oldest]; ok {
			delete(s.byRequest, oldRid)
			delete(s.reqByTrace, oldest)
		}
	}
	s.mu.Unlock()
	s.dbUpsert(&cp)
}

// Finish 标记已有 trace 结束；没有事件时不要凭空造一条 trace。
func (s *Store) Finish(ctx context.Context) {
	s.mu.Lock()
	id := traceID(ctx, nil)
	if rid, ok := types.RequestIDFromContext(ctx); ok && rid != "" {
		if mapped := s.byRequest[rid]; mapped != "" {
			id = mapped
		}
	}
	s.mu.Unlock()
	s.finishByID(id)
}

// FinishSession 按会话 ID 结束 trace（IM/异步入口）。
func (s *Store) FinishSession(_ context.Context, sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	s.finishByID("session-" + sessionID)
}

func (s *Store) finishByID(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	trace, ok := s.traces[id]
	if !ok || trace == nil || !trace.EndedAt.IsZero() {
		s.mu.Unlock()
		return
	}
	trace.EndedAt = time.Now()
	trace.DurationMS = trace.EndedAt.Sub(trace.StartedAt).Milliseconds()
	if trace.Status == "running" {
		trace.Status = "completed"
	}
	if rid, exists := s.reqByTrace[id]; exists {
		delete(s.byRequest, rid)
		delete(s.reqByTrace, id)
	}
	snapshot := cloneTrace(trace)
	s.mu.Unlock()
	s.dbUpsert(&snapshot)
}

// Snapshots 返回最近的 traces（时间倒序，无租户过滤，供单测或超管调用）。
func (s *Store) Snapshots(limit int) []Trace {
	return s.SnapshotsForTenant(0, limit)
}

// SnapshotsForTenant 按租户返回最近的 traces（tenantID==0 表示全局）。
func (s *Store) SnapshotsForTenant(tenantID uint64, limit int) []Trace {
	if s.db != nil {
		if out := s.dbSnapshots(tenantID, limit); out != nil {
			return out
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > s.maxTraces {
		limit = s.maxTraces
	}
	out := make([]Trace, 0, limit)
	for i := len(s.order) - 1; i >= 0 && len(out) < limit; i-- {
		trace := s.traces[s.order[i]]
		if trace == nil {
			continue
		}
		if tenantID > 0 && trace.TenantID != tenantID {
			continue
		}
		out = append(out, cloneTrace(trace))
	}
	return out
}

// Summary 返回汇总统计（默认近 30 天，无租户过滤）。
func (s *Store) Summary() Summary {
	return s.SummaryForTenant(0, defaultSummaryDays)
}

// SummaryForTenant 返回指定租户在近 days 天内的成本与调用量汇总。
func (s *Store) SummaryForTenant(tenantID uint64, days int) Summary {
	if days <= 0 {
		days = defaultSummaryDays
	}
	if days > maxSummaryDays {
		days = maxSummaryDays
	}
	if s.db != nil {
		summary := s.dbSummary(tenantID, days)
		kbIDs := make([]string, 0, len(summary.ByKB))
		for id := range summary.ByKB {
			kbIDs = append(kbIDs, id)
		}
		modelIDs := make([]string, 0, len(summary.ByModel))
		for id := range summary.ByModel {
			modelIDs = append(modelIDs, id)
		}
		summary.KBNames, summary.ModelNames = s.ResolveCatalogNames(kbIDs, modelIDs)
		return summary
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().AddDate(0, 0, -days)
	summary := Summary{ByModel: map[string]ModelStat{}, ByKB: map[string]ModelStat{}}
	for _, trace := range s.traces {
		if trace == nil {
			continue
		}
		if tenantID > 0 && trace.TenantID != tenantID {
			continue
		}
		if !trace.StartedAt.IsZero() && trace.StartedAt.Before(cutoff) {
			continue
		}
		summary.Traces++
		summary.PromptTokens += trace.PromptTok
		summary.CompletionTokens += trace.CompleteTok
		summary.EstimatedCostCNY += trace.CostCNY
		for _, model := range trace.Models {
			stat := summary.ByModel[model]
			stat.Traces++
			stat.PromptTok += trace.PromptTok
			stat.CompleteTok += trace.CompleteTok
			stat.CostCNY += trace.CostCNY
			summary.ByModel[model] = stat
		}
		for _, kb := range trace.KBIDs {
			stat := summary.ByKB[kb]
			stat.Traces++
			stat.PromptTok += trace.PromptTok
			stat.CompleteTok += trace.CompleteTok
			stat.CostCNY += trace.CostCNY
			summary.ByKB[kb] = stat
		}
	}
	return summary
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// ParsePrices 从 "model=in:out,model2=in:out" 解析单价。
func ParsePrices(raw string) map[string]Price {
	out := map[string]Price{}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		parts := strings.SplitN(item, "=", 2)
		if len(parts) != 2 {
			continue
		}
		rates := strings.SplitN(parts[1], ":", 2)
		if len(rates) != 2 {
			continue
		}
		var in, outRate float64
		if _, err := fmt.Sscanf(rates[0], "%f", &in); err != nil {
			continue
		}
		if _, err := fmt.Sscanf(rates[1], "%f", &outRate); err != nil {
			continue
		}
		out[strings.TrimSpace(parts[0])] = Price{InputCNY: in, OutputCNY: outRate}
	}
	return out
}

// SortModels 返回稳定排序的模型名列表。
func SortModels(stats map[string]ModelStat) []string {
	names := make([]string, 0, len(stats))
	for name := range stats {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
