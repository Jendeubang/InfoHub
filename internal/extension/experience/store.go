package experience

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/extension/glossary"
)

// KnowledgeSyncFunc 可选钩子：将人工确认的经验卡渲染为 Markdown 同步写入知识库以触发向量检索。
type KnowledgeSyncFunc func(ctx context.Context, exp *DecisionExperience, markdown string) (knowledgeID string, err error)

// Store 维护决策经验库的结构化存储与双轨正反案例召回。
type Store struct {
	db       *gorm.DB
	initMu   sync.Mutex
	inited   bool
	initErr  error
	syncHook KnowledgeSyncFunc
}

// NewStore 创建决策经验存储实例。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// SetKnowledgeSyncHook 注入可选的知识库同步钩子。
func (s *Store) SetKnowledgeSyncHook(fn KnowledgeSyncFunc) {
	s.syncHook = fn
}

func (s *Store) ensureSchema(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("experience store database is not configured")
	}
	s.initMu.Lock()
	defer s.initMu.Unlock()
	if s.inited {
		return s.initErr
	}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS decision_experiences (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			external_id TEXT NOT NULL DEFAULT '',
			source_system TEXT NOT NULL DEFAULT 'web',
			scheduling_mode TEXT NOT NULL DEFAULT 'general',
			scenario_type TEXT NOT NULL DEFAULT 'other',
			outcome TEXT NOT NULL DEFAULT 'success',
			title TEXT NOT NULL,
			context_summary TEXT NOT NULL DEFAULT '',
			action_taken TEXT NOT NULL DEFAULT '',
			lesson_learned TEXT NOT NULL DEFAULT '',
			constraints_json TEXT NOT NULL DEFAULT '{}',
			impact_metrics_json TEXT NOT NULL DEFAULT '{}',
			tags_json TEXT NOT NULL DEFAULT '[]',
			confirmed_by TEXT NOT NULL DEFAULT '',
			department_id BIGINT NOT NULL DEFAULT 0,
			classification TEXT NOT NULL DEFAULT 'INTERNAL',
			knowledge_base_id TEXT NOT NULL DEFAULT '',
			knowledge_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'published',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_decision_exp_tenant_mode ON decision_experiences (tenant_id, scheduling_mode, status)`,
		`CREATE INDEX IF NOT EXISTS idx_decision_exp_tenant_ext ON decision_experiences (tenant_id, external_id)`,
	}
	for _, ddl := range ddls {
		if err := s.db.WithContext(ctx).Exec(ddl).Error; err != nil {
			s.initErr = fmt.Errorf("ensure experience schema: %w", err)
			return s.initErr
		}
	}
	s.inited = true
	return nil
}

type expRow struct {
	ID                string    `gorm:"column:id"`
	TenantID          uint64    `gorm:"column:tenant_id"`
	ExternalID        string    `gorm:"column:external_id"`
	SourceSystem      string    `gorm:"column:source_system"`
	SchedulingMode    string    `gorm:"column:scheduling_mode"`
	ScenarioType      string    `gorm:"column:scenario_type"`
	Outcome           string    `gorm:"column:outcome"`
	Title             string    `gorm:"column:title"`
	ContextSummary    string    `gorm:"column:context_summary"`
	ActionTaken       string    `gorm:"column:action_taken"`
	LessonLearned     string    `gorm:"column:lesson_learned"`
	ConstraintsJSON   string    `gorm:"column:constraints_json"`
	ImpactMetricsJSON string    `gorm:"column:impact_metrics_json"`
	TagsJSON          string    `gorm:"column:tags_json"`
	ConfirmedBy       string    `gorm:"column:confirmed_by"`
	DepartmentID      int64     `gorm:"column:department_id"`
	Classification    string    `gorm:"column:classification"`
	KnowledgeBaseID   string    `gorm:"column:knowledge_base_id"`
	KnowledgeID       string    `gorm:"column:knowledge_id"`
	Status            string    `gorm:"column:status"`
	CreatedAt         time.Time `gorm:"column:created_at"`
	UpdatedAt         time.Time `gorm:"column:updated_at"`
}

func (r expRow) toModel() DecisionExperience {
	var cons map[string]any
	if strings.TrimSpace(r.ConstraintsJSON) != "" {
		_ = json.Unmarshal([]byte(r.ConstraintsJSON), &cons)
	}
	var impact map[string]any
	if strings.TrimSpace(r.ImpactMetricsJSON) != "" {
		_ = json.Unmarshal([]byte(r.ImpactMetricsJSON), &impact)
	}
	var tags []string
	if strings.TrimSpace(r.TagsJSON) != "" {
		_ = json.Unmarshal([]byte(r.TagsJSON), &tags)
	}
	if tags == nil {
		tags = []string{}
	}
	return DecisionExperience{
		ID:                  r.ID,
		TenantID:            r.TenantID,
		ExternalID:          r.ExternalID,
		SourceSystem:        r.SourceSystem,
		SchedulingMode:      r.SchedulingMode,
		ScenarioType:        r.ScenarioType,
		Outcome:             r.Outcome,
		Title:               r.Title,
		ContextSummary:      r.ContextSummary,
		ActionTaken:         r.ActionTaken,
		LessonLearned:       r.LessonLearned,
		ConstraintsSnapshot: cons,
		ImpactMetrics:       impact,
		Tags:                tags,
		ConfirmedBy:         r.ConfirmedBy,
		DepartmentID:        r.DepartmentID,
		Classification:      r.Classification,
		KnowledgeBaseID:     r.KnowledgeBaseID,
		KnowledgeID:         r.KnowledgeID,
		Status:              r.Status,
		CreatedAt:           r.CreatedAt,
		UpdatedAt:           r.UpdatedAt,
	}
}

func marshalMap(m map[string]any) string {
	if len(m) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func marshalTags(tags []string) string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		v := strings.TrimSpace(t)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// Record 幂等写入或更新一条人工确认的决策经验卡；若携带 ExternalID 则按租户内幂等覆盖。
func (s *Store) Record(ctx context.Context, tenantID uint64, actor string, in DecisionExperience) (*DecisionExperience, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, fmt.Errorf("title is required")
	}
	mode := NormalizeMode(strings.TrimSpace(in.SchedulingMode))
	if mode == "" {
		mode = ModeGeneral
	}
	outcome := NormalizeOutcome(strings.TrimSpace(in.Outcome))
	if outcome == "" {
		outcome = OutcomeSuccess
	}
	scenario := strings.TrimSpace(in.ScenarioType)
	if scenario == "" {
		scenario = ScenarioOther
	}
	sourceSys := strings.TrimSpace(in.SourceSystem)
	if sourceSys == "" {
		sourceSys = "web"
	}
	confirmedBy := strings.TrimSpace(in.ConfirmedBy)
	if confirmedBy == "" {
		confirmedBy = actor
	}
	classification := NormalizeClassification(strings.ToUpper(strings.TrimSpace(in.Classification)))
	extID := strings.TrimSpace(in.ExternalID)
	now := time.Now().UTC()

	var existing expRow
	found := false
	if extID != "" {
		tx := s.db.WithContext(ctx).Table("decision_experiences").
			Where("tenant_id = ? AND external_id = ?", tenantID, extID).
			Limit(1).Scan(&existing)
		if tx.Error != nil {
			return nil, tx.Error
		}
		found = existing.ID != ""
	}

	tagsJSON := marshalTags(in.Tags)
	var cleanTags []string
	_ = json.Unmarshal([]byte(tagsJSON), &cleanTags)

	exp := &DecisionExperience{
		ID:                  existing.ID,
		TenantID:            tenantID,
		ExternalID:          extID,
		SourceSystem:        sourceSys,
		SchedulingMode:      mode,
		ScenarioType:        scenario,
		Outcome:             outcome,
		Title:               title,
		ContextSummary:      strings.TrimSpace(in.ContextSummary),
		ActionTaken:         strings.TrimSpace(in.ActionTaken),
		LessonLearned:       strings.TrimSpace(in.LessonLearned),
		ConstraintsSnapshot: in.ConstraintsSnapshot,
		ImpactMetrics:       in.ImpactMetrics,
		Tags:                cleanTags,
		ConfirmedBy:         confirmedBy,
		DepartmentID:        in.DepartmentID,
		Classification:      classification,
		KnowledgeBaseID:     strings.TrimSpace(in.KnowledgeBaseID),
		KnowledgeID:         existing.KnowledgeID,
		Status:              StatusPublished,
		CreatedAt:           existing.CreatedAt,
		UpdatedAt:           now,
	}

	if found {
		if err := s.db.WithContext(ctx).Table("decision_experiences").
			Where("id = ? AND tenant_id = ?", existing.ID, tenantID).
			Updates(map[string]any{
				"source_system":       exp.SourceSystem,
				"scheduling_mode":     exp.SchedulingMode,
				"scenario_type":       exp.ScenarioType,
				"outcome":             exp.Outcome,
				"title":               exp.Title,
				"context_summary":     exp.ContextSummary,
				"action_taken":        exp.ActionTaken,
				"lesson_learned":      exp.LessonLearned,
				"constraints_json":    marshalMap(exp.ConstraintsSnapshot),
				"impact_metrics_json": marshalMap(exp.ImpactMetrics),
				"tags_json":           tagsJSON,
				"confirmed_by":        exp.ConfirmedBy,
				"department_id":       exp.DepartmentID,
				"classification":      exp.Classification,
				"knowledge_base_id":   exp.KnowledgeBaseID,
				"status":              exp.Status,
				"updated_at":          now,
			}).Error; err != nil {
			return nil, err
		}
	} else {
		exp.ID = "exp-" + uuid.New().String()[:8]
		exp.CreatedAt = now
		if err := s.db.WithContext(ctx).Table("decision_experiences").Create(&map[string]any{
			"id":                  exp.ID,
			"tenant_id":           tenantID,
			"external_id":         exp.ExternalID,
			"source_system":       exp.SourceSystem,
			"scheduling_mode":     exp.SchedulingMode,
			"scenario_type":       exp.ScenarioType,
			"outcome":             exp.Outcome,
			"title":               exp.Title,
			"context_summary":     exp.ContextSummary,
			"action_taken":        exp.ActionTaken,
			"lesson_learned":      exp.LessonLearned,
			"constraints_json":    marshalMap(exp.ConstraintsSnapshot),
			"impact_metrics_json": marshalMap(exp.ImpactMetrics),
			"tags_json":           tagsJSON,
			"confirmed_by":        exp.ConfirmedBy,
			"department_id":       exp.DepartmentID,
			"classification":      exp.Classification,
			"knowledge_base_id":   exp.KnowledgeBaseID,
			"knowledge_id":        "",
			"status":              exp.Status,
			"created_at":          now,
			"updated_at":          now,
		}).Error; err != nil {
			return nil, err
		}
	}

	// 可选同步写入目标知识库，失败仅降级跳过不阻断结构化记录。
	if s.syncHook != nil && exp.KnowledgeBaseID != "" && exp.KnowledgeID == "" {
		if kid, err := s.syncHook(ctx, exp, RenderExperienceMarkdown(exp)); err == nil && kid != "" {
			exp.KnowledgeID = kid
			_ = s.db.WithContext(ctx).Table("decision_experiences").
				Where("id = ? AND tenant_id = ?", exp.ID, tenantID).
				Update("knowledge_id", kid).Error
		}
	}
	return exp, nil
}

// List 查询租户决策经验列表与统计摘要。
func (s *Store) List(ctx context.Context, tenantID uint64, f ListFilter) ([]DecisionExperience, ExperienceStats, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, ExperienceStats{}, err
	}
	q := s.db.WithContext(ctx).Table("decision_experiences").Where("tenant_id = ?", tenantID)
	if mode := NormalizeMode(strings.TrimSpace(f.SchedulingMode)); mode != "" {
		q = q.Where("scheduling_mode = ?", mode)
	}
	if sc := strings.TrimSpace(f.ScenarioType); sc != "" {
		q = q.Where("scenario_type = ?", sc)
	}
	if oc := NormalizeOutcome(strings.TrimSpace(f.Outcome)); oc != "" {
		q = q.Where("outcome = ?", oc)
	}
	if st := strings.TrimSpace(f.Status); st == StatusPublished || st == StatusArchived {
		q = q.Where("status = ?", st)
	}
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("(title LIKE ? OR context_summary LIKE ? OR action_taken LIKE ? OR lesson_learned LIKE ? OR tags_json LIKE ?)", like, like, like, like, like)
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var rows []expRow
	if err := q.Order("updated_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, ExperienceStats{}, err
	}
	items := make([]DecisionExperience, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.toModel())
	}
	stats, err := s.Stats(ctx, tenantID)
	if err != nil {
		return items, ExperienceStats{}, err
	}
	return items, stats, nil
}

// Stats 汇总租户内各排产模式与正反标签统计。
func (s *Store) Stats(ctx context.Context, tenantID uint64) (ExperienceStats, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return ExperienceStats{}, err
	}
	var rows []struct {
		SchedulingMode string `gorm:"column:scheduling_mode"`
		Outcome        string `gorm:"column:outcome"`
		Status         string `gorm:"column:status"`
	}
	if err := s.db.WithContext(ctx).Table("decision_experiences").
		Select("scheduling_mode, outcome, status").
		Where("tenant_id = ?", tenantID).
		Find(&rows).Error; err != nil {
		return ExperienceStats{}, err
	}
	var st ExperienceStats
	st.TotalCount = len(rows)
	for _, r := range rows {
		if r.Status == StatusPublished {
			st.PublishedCount++
		}
		switch r.SchedulingMode {
		case ModeFiniteCapacity:
			st.FiniteCapacityCount++
		case ModeOrderDriven:
			st.OrderDrivenCount++
		case ModeCockpit:
			st.CockpitCount++
		}
		if r.Outcome == OutcomeSuccess {
			st.SuccessCount++
		} else if r.Outcome == OutcomePitfall {
			st.PitfallCount++
		}
	}
	return st, nil
}

// UpdateStatus 切换经验状态（published / archived）。
func (s *Store) UpdateStatus(ctx context.Context, tenantID uint64, id, status string) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	if status != StatusPublished && status != StatusArchived {
		return fmt.Errorf("status must be published or archived")
	}
	res := s.db.WithContext(ctx).Table("decision_experiences").
		Where("id = ? AND tenant_id = ?", strings.TrimSpace(id), tenantID).
		Updates(map[string]any{"status": status, "updated_at": time.Now().UTC()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("experience not found")
	}
	return nil
}

// Recall 执行双轨正反案例召回：严格按 tenant_id + published（+ 可选 scheduling_mode）隔离，
// 分别排序返回 Top-K 成功方案与 Top-M 踩坑反例。
func (s *Store) Recall(ctx context.Context, tenantID uint64, req RecallRequest) (*RecallResponse, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	successLimit := req.SuccessLimit
	if successLimit <= 0 || successLimit > 10 {
		successLimit = 3
	}
	pitfallLimit := req.PitfallLimit
	if pitfallLimit <= 0 || pitfallLimit > 10 {
		pitfallLimit = 2
	}
	mode := NormalizeMode(strings.TrimSpace(req.SchedulingMode))
	scenario := strings.TrimSpace(req.ScenarioType)

	q := s.db.WithContext(ctx).Table("decision_experiences").
		Where("tenant_id = ? AND status = ?", tenantID, StatusPublished)
	if mode != "" {
		q = q.Where("scheduling_mode = ?", mode)
	}
	if req.DepartmentID > 0 {
		q = q.Where("(department_id = 0 OR department_id = ?)", req.DepartmentID)
	}

	var rows []expRow
	if err := q.Order("updated_at DESC").Limit(500).Find(&rows).Error; err != nil {
		return nil, err
	}

	query := strings.TrimSpace(req.Query)
	expanded := expandTerms(ctx, query)
	pool := strings.ToLower(query + " " + strings.Join(expanded, " "))
	qGrams := makeBigrams(pool)

	var successes []ScoredExperience
	var pitfalls []ScoredExperience
	for _, r := range rows {
		m := r.toModel()
		sc := scoreExperience(m, pool, qGrams, scenario)
		if query != "" && scenario == "" && sc <= 0 {
			continue
		}
		se := ScoredExperience{DecisionExperience: m, Score: sc}
		if m.Outcome == OutcomePitfall {
			pitfalls = append(pitfalls, se)
		} else {
			successes = append(successes, se)
		}
	}

	sortScored := func(list []ScoredExperience) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Score != list[j].Score {
				return list[i].Score > list[j].Score
			}
			return list[i].UpdatedAt.After(list[j].UpdatedAt)
		})
	}
	sortScored(successes)
	sortScored(pitfalls)

	if len(successes) > successLimit {
		successes = successes[:successLimit]
	}
	if len(pitfalls) > pitfallLimit {
		pitfalls = pitfalls[:pitfallLimit]
	}
	if successes == nil {
		successes = []ScoredExperience{}
	}
	if pitfalls == nil {
		pitfalls = []ScoredExperience{}
	}

	resp := &RecallResponse{
		Query:          query,
		SchedulingMode: mode,
		SuccessCases:   successes,
		PitfallCases:   pitfalls,
	}
	resp.PromptSummary = buildRecallSummary(resp)
	return resp, nil
}

func expandTerms(ctx context.Context, query string) []string {
	if query == "" {
		return nil
	}
	if ce := glossary.GetContextExpander(); ce != nil {
		return ce.ExpandContext(ctx, query, 6)
	}
	return glossary.ExpandDefault(query, 6)
}

func scoreExperience(m DecisionExperience, pool string, qGrams map[string]struct{}, scenario string) float64 {
	score := 0.0
	if scenario != "" && m.ScenarioType == scenario {
		score += 3.0
	}
	if pool == "" {
		return score + 0.1
	}
	doc := strings.ToLower(strings.Join([]string{
		m.Title, m.ContextSummary, m.ActionTaken, m.LessonLearned, strings.Join(m.Tags, " "),
	}, " "))
	if strings.Contains(doc, strings.TrimSpace(pool)) && strings.TrimSpace(pool) != "" {
		score += 4.0
	}
	for _, t := range m.Tags {
		tl := strings.ToLower(strings.TrimSpace(t))
		if tl != "" && strings.Contains(pool, tl) {
			score += 2.0
		}
	}
	overlap := gramOverlap(qGrams, makeBigrams(doc))
	if overlap >= 0.1 {
		score += overlap * 5.0
	}
	return score
}

func makeBigrams(s string) map[string]struct{} {
	clean := strings.Map(func(r rune) rune {
		if r <= ' ' || strings.ContainsRune("，。？！、；：\"'()（）[]【】-_/·", r) {
			return -1
		}
		return r
	}, s)
	runes := []rune(clean)
	out := make(map[string]struct{})
	if len(runes) < 2 {
		if len(runes) == 1 {
			out[string(runes)] = struct{}{}
		}
		return out
	}
	for i := 0; i < len(runes)-1; i++ {
		out[string(runes[i:i+2])] = struct{}{}
	}
	return out
}

func gramOverlap(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	hits := 0
	for k := range a {
		if _, ok := b[k]; ok {
			hits++
		}
	}
	if hits == 0 {
		return 0
	}
	denom := len(a)
	if len(b) < denom {
		denom = len(b)
	}
	return float64(hits) / float64(denom)
}

func buildRecallSummary(resp *RecallResponse) string {
	if len(resp.SuccessCases) == 0 && len(resp.PitfallCases) == 0 {
		return "暂无匹配的历史决策经验，请按当前约束多版推演并提醒人工确认。"
	}
	var b strings.Builder
	b.WriteString("【InfoHub 历史决策正反经验召回】\n")
	if len(resp.SuccessCases) > 0 {
		b.WriteString("\n✅ 可复用成功方案：\n")
		for _, c := range resp.SuccessCases {
			fmt.Fprintf(&b, "- [%s] %s：动作=%s；经验=%s\n", c.ScenarioType, c.Title, c.ActionTaken, c.LessonLearned)
		}
	}
	if len(resp.PitfallCases) > 0 {
		b.WriteString("\n⚠️ 历史踩坑反例（严禁重蹈覆辙）：\n")
		for _, c := range resp.PitfallCases {
			fmt.Fprintf(&b, "- [%s] %s：误操作=%s；避坑提示=%s\n", c.ScenarioType, c.Title, c.ActionTaken, c.LessonLearned)
		}
	}
	return strings.TrimSpace(b.String())
}

// RenderExperienceMarkdown 将决策经验渲染为便于知识库向量检索的标准 Markdown 卡片。
func RenderExperienceMarkdown(exp *DecisionExperience) string {
	label := "成功经验"
	if exp.Outcome == OutcomePitfall {
		label = "踩坑反例"
	}
	modeLabel := exp.SchedulingMode
	switch exp.SchedulingMode {
	case ModeFiniteCapacity:
		modeLabel = "有限排产"
	case ModeOrderDriven:
		modeLabel = "按订单需求排产"
	case ModeCockpit:
		modeLabel = "经营决策"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# [%s][%s] %s\n\n", modeLabel, label, exp.Title)
	fmt.Fprintf(&b, "- **来源系统**：%s\n", exp.SourceSystem)
	fmt.Fprintf(&b, "- **排产/业务模式**：%s\n", modeLabel)
	fmt.Fprintf(&b, "- **场景分类**：%s\n", exp.ScenarioType)
	fmt.Fprintf(&b, "- **密级**：%s\n", exp.Classification)
	fmt.Fprintf(&b, "- **确认人**：%s\n\n", exp.ConfirmedBy)
	if exp.ContextSummary != "" {
		fmt.Fprintf(&b, "## 异常与约束上下文\n%s\n\n", exp.ContextSummary)
	}
	if exp.ActionTaken != "" {
		fmt.Fprintf(&b, "## 采纳动作\n%s\n\n", exp.ActionTaken)
	}
	if len(exp.ImpactMetrics) > 0 {
		raw, _ := json.Marshal(exp.ImpactMetrics)
		fmt.Fprintf(&b, "## 实际影响指标\n```json\n%s\n```\n\n", string(raw))
	}
	if exp.LessonLearned != "" {
		fmt.Fprintf(&b, "## 复盘规则与避坑要点\n%s\n", exp.LessonLearned)
	}
	return b.String()
}
