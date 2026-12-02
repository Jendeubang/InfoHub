package observability

import (
	"context"
	"encoding/json"
	"time"

	"gorm.io/gorm/clause"
)

// traceRow 是 observability_traces 表的 GORM 映射。
type traceRow struct {
	ID               string    `gorm:"column:id;primaryKey"`
	TenantID         uint64    `gorm:"column:tenant_id"`
	UserID           string    `gorm:"column:user_id"`
	SessionID        string    `gorm:"column:session_id"`
	StartedAt        time.Time `gorm:"column:started_at"`
	EndedAt          *time.Time `gorm:"column:ended_at"`
	DurationMS       int64     `gorm:"column:duration_ms"`
	EventsJSON       string    `gorm:"column:events"`
	ModelsJSON       string    `gorm:"column:models"`
	KBIDsJSON        string    `gorm:"column:kb_ids"`
	PromptTokens     int       `gorm:"column:prompt_tokens"`
	CompletionTokens int       `gorm:"column:completion_tokens"`
	CostCNY          float64   `gorm:"column:cost_cny"`
	ErrorCount       int       `gorm:"column:error_count"`
	Status           string    `gorm:"column:status"`
	CreatedAt        time.Time `gorm:"column:created_at"`
	UpdatedAt        time.Time `gorm:"column:updated_at"`
}

func (traceRow) TableName() string { return "observability_traces" }

func (s *Store) dbUpsert(ctx context.Context, trace *Trace) {
	if s.db == nil || trace == nil || trace.ID == "" {
		return
	}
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
		Columns:   []clause.Column{{Name: "id"}},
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

// dbSnapshots 从 DB 读取最近 traces（时间倒序）。
func (s *Store) dbSnapshots(limit int) []Trace {
	if s.db == nil {
		return nil
	}
	if limit <= 0 {
		limit = defaultMaxTraces
	}
	var rows []traceRow
	if err := s.db.Order("started_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil
	}
	out := make([]Trace, 0, len(rows))
	for _, row := range rows {
		out = append(out, rowToTrace(row))
	}
	return out
}

// dbSummary 从 DB 聚合汇总。为保持响应结构一致，按模型/KB 的二次聚合在内存完成。
func (s *Store) dbSummary() Summary {
	summary := Summary{ByModel: map[string]ModelStat{}, ByKB: map[string]ModelStat{}}
	if s.db == nil {
		return summary
	}
	var rows []traceRow
	if err := s.db.Find(&rows).Error; err != nil {
		return summary
	}
	for _, row := range rows {
		t := rowToTrace(row)
		summary.Traces++
		summary.PromptTokens += t.PromptTok
		summary.CompletionTokens += t.CompleteTok
		summary.EstimatedCostCNY += t.CostCNY
		for _, model := range t.Models {
			stat := summary.ByModel[model]
			stat.Traces++
			stat.PromptTok += t.PromptTok
			stat.CompleteTok += t.CompleteTok
			stat.CostCNY += t.CostCNY
			summary.ByModel[model] = stat
		}
		for _, kb := range t.KBIDs {
			stat := summary.ByKB[kb]
			stat.Traces++
			stat.PromptTok += t.PromptTok
			stat.CompleteTok += t.CompleteTok
			stat.CostCNY += t.CostCNY
			summary.ByKB[kb] = stat
		}
	}
	return summary
}
