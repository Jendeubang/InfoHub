package observability

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// traceRow 是 observability_traces 表的 GORM 映射。
type traceRow struct {
	ID               string     `gorm:"column:id;primaryKey"`
	TenantID         uint64     `gorm:"column:tenant_id"`
	UserID           string     `gorm:"column:user_id"`
	SessionID        string     `gorm:"column:session_id"`
	StartedAt        time.Time  `gorm:"column:started_at"`
	EndedAt          *time.Time `gorm:"column:ended_at"`
	DurationMS       int64      `gorm:"column:duration_ms"`
	EventsJSON       string     `gorm:"column:events"`
	ModelsJSON       string     `gorm:"column:models"`
	KBIDsJSON        string     `gorm:"column:kb_ids"`
	PromptTokens     int        `gorm:"column:prompt_tokens"`
	CompletionTokens int        `gorm:"column:completion_tokens"`
	CostCNY          float64    `gorm:"column:cost_cny"`
	ErrorCount       int        `gorm:"column:error_count"`
	Status           string     `gorm:"column:status"`
	CreatedAt        time.Time  `gorm:"column:created_at"`
	UpdatedAt        time.Time  `gorm:"column:updated_at"`
}

func (traceRow) TableName() string { return "observability_traces" }

// traceMetricRow 仅投影聚合所需的轻量列（不拉取大体积 events JSON，彻底消除 OOM）。
type traceMetricRow struct {
	ID               string  `gorm:"column:id;primaryKey"`
	ModelsJSON       string  `gorm:"column:models"`
	KBIDsJSON        string  `gorm:"column:kb_ids"`
	PromptTokens     int     `gorm:"column:prompt_tokens"`
	CompletionTokens int     `gorm:"column:completion_tokens"`
	CostCNY          float64 `gorm:"column:cost_cny"`
}

func (traceMetricRow) TableName() string { return "observability_traces" }

// dbUpsert 使用独立超时上下文持久化，防止客户端取消 SSE/HTTP 请求导致 trace 永远卡在 running。
func (s *Store) dbUpsert(trace *Trace) {
	if s.db == nil || trace == nil || trace.ID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	events, _ := json.Marshal(trace.Events)
	models, _ := json.Marshal(trace.Models)
	kbIDs, _ := json.Marshal(trace.KBIDs)
	row := traceRow{
		ID: trace.ID, TenantID: trace.TenantID, UserID: trace.UserID,
		SessionID: trace.SessionID, StartedAt: trace.StartedAt,
		DurationMS: trace.DurationMS, EventsJSON: string(events),
		ModelsJSON: string(models), KBIDsJSON: string(kbIDs),
		PromptTokens: trace.PromptTok, CompletionTokens: trace.CompleteTok,
		CostCNY: trace.CostCNY, ErrorCount: trace.ErrorCount,
		Status: trace.Status, CreatedAt: trace.StartedAt, UpdatedAt: time.Now(),
	}
	if !trace.EndedAt.IsZero() {
		row.EndedAt = &trace.EndedAt
	}
	s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"duration_ms", "events", "models", "kb_ids", "prompt_tokens",
			"completion_tokens", "cost_cny", "error_count", "status",
			"ended_at", "updated_at",
		}),
	}).Create(&row)
}

func rowToTrace(row traceRow) Trace {
	t := Trace{
		ID: row.ID, TenantID: row.TenantID, UserID: row.UserID,
		SessionID: row.SessionID, StartedAt: row.StartedAt,
		DurationMS: row.DurationMS, PromptTok: row.PromptTokens,
		CompleteTok: row.CompletionTokens, CostCNY: row.CostCNY,
		ErrorCount: row.ErrorCount, Status: row.Status,
	}
	if row.EndedAt != nil {
		t.EndedAt = *row.EndedAt
	}
	_ = json.Unmarshal([]byte(row.EventsJSON), &t.Events)
	_ = json.Unmarshal([]byte(row.ModelsJSON), &t.Models)
	_ = json.Unmarshal([]byte(row.KBIDsJSON), &t.KBIDs)
	return t
}

// dbSnapshots 从 DB 读取最近 traces（时间倒序、按租户隔离、强制上限）。
func (s *Store) dbSnapshots(tenantID uint64, limit int) []Trace {
	if s.db == nil {
		return nil
	}
	if limit <= 0 {
		limit = defaultMaxTraces
	}
	if limit > 1000 {
		limit = 1000
	}
	q := s.db.Model(&traceRow{})
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	var rows []traceRow
	if err := q.Order("started_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil
	}
	out := make([]Trace, 0, len(rows))
	for _, row := range rows {
		out = append(out, rowToTrace(row))
	}
	return out
}

// dbSummary 使用 SQL 聚合总额 + 分批仅投影轻量列（忽略 events 大字段），
// 严格限制时间窗口与租户范围，彻底消除全表 Find 引发的 OOM。
func (s *Store) dbSummary(tenantID uint64, days int) Summary {
	summary := Summary{ByModel: map[string]ModelStat{}, ByKB: map[string]ModelStat{}}
	if s.db == nil {
		return summary
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	base := s.db.Model(&traceRow{}).Where("started_at >= ?", cutoff)
	if tenantID > 0 {
		base = base.Where("tenant_id = ?", tenantID)
	}

	var agg struct {
		Traces      int     `gorm:"column:traces"`
		PromptTok   int     `gorm:"column:prompt_tokens"`
		CompleteTok int     `gorm:"column:completion_tokens"`
		CostCNY     float64 `gorm:"column:cost_cny"`
	}
	if err := base.Select(
		"COUNT(*) AS traces, COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens, " +
			"COALESCE(SUM(completion_tokens), 0) AS completion_tokens, COALESCE(SUM(cost_cny), 0) AS cost_cny",
	).Scan(&agg).Error; err != nil {
		return summary
	}
	summary.Traces = agg.Traces
	summary.PromptTokens = agg.PromptTok
	summary.CompletionTokens = agg.CompleteTok
	summary.EstimatedCostCNY = agg.CostCNY
	if agg.Traces == 0 {
		return summary
	}

	var batch []traceMetricRow
	q := s.db.Model(&traceMetricRow{}).
		Select("id", "models", "kb_ids", "prompt_tokens", "completion_tokens", "cost_cny").
		Where("started_at >= ?", cutoff)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	_ = q.FindInBatches(&batch, 500, func(_ *gorm.DB, _ int) error {
		for _, row := range batch {
			var models, kbIDs []string
			_ = json.Unmarshal([]byte(row.ModelsJSON), &models)
			_ = json.Unmarshal([]byte(row.KBIDsJSON), &kbIDs)
			for _, model := range models {
				stat := summary.ByModel[model]
				stat.Traces++
				stat.PromptTok += row.PromptTokens
				stat.CompleteTok += row.CompletionTokens
				stat.CostCNY += row.CostCNY
				summary.ByModel[model] = stat
			}
			seenKB := make(map[string]struct{}, len(kbIDs))
			uniqueKBs := make([]string, 0, len(kbIDs))
			for _, kb := range kbIDs {
				if kb == "" {
					continue
				}
				if _, ok := seenKB[kb]; ok {
					continue
				}
				seenKB[kb] = struct{}{}
				uniqueKBs = append(uniqueKBs, kb)
			}
			if len(uniqueKBs) > 0 {
				share := 1.0 / float64(len(uniqueKBs))
				splitPrompt := int(math.Round(float64(row.PromptTokens) * share))
				splitComplete := int(math.Round(float64(row.CompletionTokens) * share))
				splitCost := row.CostCNY * share
				for _, kb := range uniqueKBs {
					stat := summary.ByKB[kb]
					stat.Traces++
					stat.PromptTok += splitPrompt
					stat.CompleteTok += splitComplete
					stat.CostCNY += splitCost
					summary.ByKB[kb] = stat
				}
			}
		}
		return nil
	})
	return summary
}
