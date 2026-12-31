package semantic

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/extension/glossary"
)

// Store 维护租户级业务指标口径、标准回答模板与高频决策问题清单。
type Store struct {
	db       *gorm.DB
	initMu   sync.Mutex
	inited   bool
	initErr  error
}

// NewStore 创建语义中心存储实例。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

func (s *Store) ensureSchema(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("semantic store database is not configured")
	}
	s.initMu.Lock()
	defer s.initMu.Unlock()
	if s.inited {
		return s.initErr
	}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS semantic_metric_defs (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			metric_key TEXT NOT NULL,
			display_name TEXT NOT NULL,
			domain TEXT NOT NULL DEFAULT 'general',
			aliases_json TEXT NOT NULL DEFAULT '[]',
			formula TEXT NOT NULL DEFAULT '',
			dimensions_json TEXT NOT NULL DEFAULT '[]',
			table_hint TEXT NOT NULL DEFAULT '',
			caveats TEXT NOT NULL DEFAULT '',
			version INTEGER NOT NULL DEFAULT 1,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_semantic_metric_tenant_key ON semantic_metric_defs (tenant_id, metric_key)`,
		`CREATE TABLE IF NOT EXISTS semantic_answer_templates (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			template_key TEXT NOT NULL,
			name TEXT NOT NULL,
			domain TEXT NOT NULL DEFAULT 'general',
			sections_json TEXT NOT NULL DEFAULT '[]',
			prompt_spec TEXT NOT NULL DEFAULT '',
			forbidden_rules TEXT NOT NULL DEFAULT '',
			is_default INTEGER NOT NULL DEFAULT 0,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_semantic_tpl_tenant_key ON semantic_answer_templates (tenant_id, template_key)`,
		`CREATE TABLE IF NOT EXISTS semantic_hot_questions (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			domain TEXT NOT NULL DEFAULT 'general',
			question TEXT NOT NULL,
			canonical_intent TEXT NOT NULL DEFAULT '',
			metric_keys_json TEXT NOT NULL DEFAULT '[]',
			template_key TEXT NOT NULL DEFAULT '',
			sort_order INTEGER NOT NULL DEFAULT 100,
			enabled INTEGER NOT NULL DEFAULT 1,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_semantic_hq_tenant ON semantic_hot_questions (tenant_id)`,
	}
	for _, ddl := range ddls {
		if err := s.db.WithContext(ctx).Exec(ddl).Error; err != nil {
			s.initErr = fmt.Errorf("ensure semantic schema: %w", err)
			return s.initErr
		}
	}
	s.inited = true
	return nil
}

func marshalStringSlice(items []string) string {
	cleaned := cleanStringSlice(items)
	b, _ := json.Marshal(cleaned)
	return string(b)
}

func unmarshalStringSlice(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return []string{}
	}
	return cleanStringSlice(out)
}

func cleanStringSlice(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, it := range items {
		v := strings.TrimSpace(it)
		if v == "" {
			continue
		}
		lk := strings.ToLower(v)
		if _, ok := seen[lk]; ok {
			continue
		}
		seen[lk] = struct{}{}
		out = append(out, v)
	}
	return out
}

// ListMetrics 返回租户可见的指标口径列表（内置默认项叠加租户覆盖与新增项）。
func (s *Store) ListMetrics(ctx context.Context, tenantID uint64, domain string) ([]MetricDef, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	var rows []struct {
		ID             string    `gorm:"column:id"`
		TenantID       uint64    `gorm:"column:tenant_id"`
		MetricKey      string    `gorm:"column:metric_key"`
		DisplayName    string    `gorm:"column:display_name"`
		Domain         string    `gorm:"column:domain"`
		AliasesJSON    string    `gorm:"column:aliases_json"`
		Formula        string    `gorm:"column:formula"`
		DimensionsJSON string    `gorm:"column:dimensions_json"`
		TableHint      string    `gorm:"column:table_hint"`
		Caveats        string    `gorm:"column:caveats"`
		Version        int       `gorm:"column:version"`
		UpdatedBy      string    `gorm:"column:updated_by"`
		UpdatedAt      time.Time `gorm:"column:updated_at"`
	}
	if err := s.db.WithContext(ctx).Table("semantic_metric_defs").
		Where("tenant_id = ?", tenantID).
		Order("updated_at DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}

	byKey := make(map[string]MetricDef)
	for _, b := range BuiltinMetrics() {
		b.TenantID = tenantID
		byKey[b.MetricKey] = b
	}
	for _, r := range rows {
		byKey[r.MetricKey] = MetricDef{
			ID:          r.ID,
			TenantID:    r.TenantID,
			MetricKey:   r.MetricKey,
			DisplayName: r.DisplayName,
			Domain:      r.Domain,
			Aliases:     unmarshalStringSlice(r.AliasesJSON),
			Formula:     r.Formula,
			Dimensions:  unmarshalStringSlice(r.DimensionsJSON),
			TableHint:   r.TableHint,
			Caveats:     r.Caveats,
			Version:     r.Version,
			IsBuiltin:   false,
			UpdatedBy:   r.UpdatedBy,
			UpdatedAt:   r.UpdatedAt,
		}
	}

	filterDomain := normalizeDomain(strings.TrimSpace(domain))
	out := make([]MetricDef, 0, len(byKey))
	for _, m := range byKey {
		if filterDomain != "" && m.Domain != filterDomain {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Domain != out[j].Domain {
			return out[i].Domain < out[j].Domain
		}
		return out[i].MetricKey < out[j].MetricKey
	})
	return out, nil
}

// UpsertMetric 按 (tenant_id, metric_key) 幂等新增或覆盖指标口径。
func (s *Store) UpsertMetric(ctx context.Context, tenantID uint64, actor string, in MetricDef) (*MetricDef, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	key := strings.TrimSpace(in.MetricKey)
	name := strings.TrimSpace(in.DisplayName)
	if key == "" || name == "" {
		return nil, fmt.Errorf("metric_key and display_name are required")
	}
	domain := normalizeDomain(strings.TrimSpace(in.Domain))
	if domain == "" {
		domain = DomainGeneral
	}
	now := time.Now().UTC()

	var existing struct {
		ID      string `gorm:"column:id"`
		Version int    `gorm:"column:version"`
	}
	tx := s.db.WithContext(ctx).Table("semantic_metric_defs").
		Where("tenant_id = ? AND metric_key = ?", tenantID, key).
		Limit(1).
		Scan(&existing)
	if tx.Error != nil {
		return nil, tx.Error
	}

	out := &MetricDef{
		ID:          existing.ID,
		TenantID:    tenantID,
		MetricKey:   key,
		DisplayName: name,
		Domain:      domain,
		Aliases:     cleanStringSlice(in.Aliases),
		Formula:     strings.TrimSpace(in.Formula),
		Dimensions:  cleanStringSlice(in.Dimensions),
		TableHint:   strings.TrimSpace(in.TableHint),
		Caveats:     strings.TrimSpace(in.Caveats),
		Version:     existing.Version + 1,
		IsBuiltin:   false,
		UpdatedBy:   actor,
		UpdatedAt:   now,
	}
	if existing.ID != "" {
		err := s.db.WithContext(ctx).Table("semantic_metric_defs").
			Where("id = ? AND tenant_id = ?", existing.ID, tenantID).
			Updates(map[string]any{
				"display_name":    out.DisplayName,
				"domain":          out.Domain,
				"aliases_json":    marshalStringSlice(out.Aliases),
				"formula":         out.Formula,
				"dimensions_json": marshalStringSlice(out.Dimensions),
				"table_hint":      out.TableHint,
				"caveats":         out.Caveats,
				"version":         out.Version,
				"updated_by":      actor,
				"updated_at":      now,
			}).Error
		if err != nil {
			return nil, err
		}
		return out, nil
	}

	out.ID = "met-" + uuid.New().String()[:8]
	out.Version = 1
	if err := s.db.WithContext(ctx).Table("semantic_metric_defs").Create(&map[string]any{
		"id":              out.ID,
		"tenant_id":       tenantID,
		"metric_key":      out.MetricKey,
		"display_name":    out.DisplayName,
		"domain":          out.Domain,
		"aliases_json":    marshalStringSlice(out.Aliases),
		"formula":         out.Formula,
		"dimensions_json": marshalStringSlice(out.Dimensions),
		"table_hint":      out.TableHint,
		"caveats":         out.Caveats,
		"version":         out.Version,
		"updated_by":      actor,
		"updated_at":      now,
	}).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteMetric 删除租户自定义指标口径（内置项不受影响，覆盖项删除后恢复内置默认）。
func (s *Store) DeleteMetric(ctx context.Context, tenantID uint64, id string) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	if strings.HasPrefix(id, "builtin:") {
		return fmt.Errorf("built-in metric cannot be deleted; save an override instead")
	}
	return s.db.WithContext(ctx).Table("semantic_metric_defs").
		Where("id = ? AND tenant_id = ?", strings.TrimSpace(id), tenantID).
		Delete(nil).Error
}

// ListTemplates 返回租户可见的回答模板列表（内置默认叠加租户覆盖）。
func (s *Store) ListTemplates(ctx context.Context, tenantID uint64, domain string) ([]AnswerTemplate, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	var rows []struct {
		ID             string    `gorm:"column:id"`
		TenantID       uint64    `gorm:"column:tenant_id"`
		TemplateKey    string    `gorm:"column:template_key"`
		Name           string    `gorm:"column:name"`
		Domain         string    `gorm:"column:domain"`
		SectionsJSON   string    `gorm:"column:sections_json"`
		PromptSpec     string    `gorm:"column:prompt_spec"`
		ForbiddenRules string    `gorm:"column:forbidden_rules"`
		IsDefault      int       `gorm:"column:is_default"`
		UpdatedBy      string    `gorm:"column:updated_by"`
		UpdatedAt      time.Time `gorm:"column:updated_at"`
	}
	if err := s.db.WithContext(ctx).Table("semantic_answer_templates").
		Where("tenant_id = ?", tenantID).
		Order("updated_at DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}

	byKey := make(map[string]AnswerTemplate)
	for _, b := range BuiltinTemplates() {
		b.TenantID = tenantID
		byKey[b.TemplateKey] = b
	}
	for _, r := range rows {
		byKey[r.TemplateKey] = AnswerTemplate{
			ID:             r.ID,
			TenantID:       r.TenantID,
			TemplateKey:    r.TemplateKey,
			Name:           r.Name,
			Domain:         r.Domain,
			Sections:       unmarshalStringSlice(r.SectionsJSON),
			PromptSpec:     r.PromptSpec,
			ForbiddenRules: r.ForbiddenRules,
			IsDefault:      r.IsDefault == 1,
			IsBuiltin:      false,
			UpdatedBy:      r.UpdatedBy,
			UpdatedAt:      r.UpdatedAt,
		}
	}

	filterDomain := normalizeDomain(strings.TrimSpace(domain))
	out := make([]AnswerTemplate, 0, len(byKey))
	for _, tpl := range byKey {
		if filterDomain != "" && tpl.Domain != filterDomain {
			continue
		}
		out = append(out, tpl)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Domain != out[j].Domain {
			return out[i].Domain < out[j].Domain
		}
		return out[i].TemplateKey < out[j].TemplateKey
	})
	return out, nil
}

// UpsertTemplate 按 (tenant_id, template_key) 幂等新增或覆盖回答模板。
func (s *Store) UpsertTemplate(ctx context.Context, tenantID uint64, actor string, in AnswerTemplate) (*AnswerTemplate, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	key := strings.TrimSpace(in.TemplateKey)
	name := strings.TrimSpace(in.Name)
	if key == "" || name == "" {
		return nil, fmt.Errorf("template_key and name are required")
	}
	domain := normalizeDomain(strings.TrimSpace(in.Domain))
	if domain == "" {
		domain = DomainGeneral
	}
	now := time.Now().UTC()
	isDef := 0
	if in.IsDefault {
		isDef = 1
	}

	var existing struct {
		ID string `gorm:"column:id"`
	}
	if err := s.db.WithContext(ctx).Table("semantic_answer_templates").
		Where("tenant_id = ? AND template_key = ?", tenantID, key).
		Limit(1).
		Scan(&existing).Error; err != nil {
		return nil, err
	}

	out := &AnswerTemplate{
		ID:             existing.ID,
		TenantID:       tenantID,
		TemplateKey:    key,
		Name:           name,
		Domain:         domain,
		Sections:       cleanStringSlice(in.Sections),
		PromptSpec:     strings.TrimSpace(in.PromptSpec),
		ForbiddenRules: strings.TrimSpace(in.ForbiddenRules),
		IsDefault:      in.IsDefault,
		IsBuiltin:      false,
		UpdatedBy:      actor,
		UpdatedAt:      now,
	}
	if existing.ID != "" {
		if err := s.db.WithContext(ctx).Table("semantic_answer_templates").
			Where("id = ? AND tenant_id = ?", existing.ID, tenantID).
			Updates(map[string]any{
				"name":            out.Name,
				"domain":          out.Domain,
				"sections_json":   marshalStringSlice(out.Sections),
				"prompt_spec":     out.PromptSpec,
				"forbidden_rules": out.ForbiddenRules,
				"is_default":      isDef,
				"updated_by":      actor,
				"updated_at":      now,
			}).Error; err != nil {
			return nil, err
		}
		return out, nil
	}
	out.ID = "tpl-" + uuid.New().String()[:8]
	if err := s.db.WithContext(ctx).Table("semantic_answer_templates").Create(&map[string]any{
		"id":              out.ID,
		"tenant_id":       tenantID,
		"template_key":    out.TemplateKey,
		"name":            out.Name,
		"domain":          out.Domain,
		"sections_json":   marshalStringSlice(out.Sections),
		"prompt_spec":     out.PromptSpec,
		"forbidden_rules": out.ForbiddenRules,
		"is_default":      isDef,
		"updated_by":      actor,
		"updated_at":      now,
	}).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteTemplate 删除租户自定义模板。
func (s *Store) DeleteTemplate(ctx context.Context, tenantID uint64, id string) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	if strings.HasPrefix(id, "builtin:") {
		return fmt.Errorf("built-in template cannot be deleted; save an override instead")
	}
	return s.db.WithContext(ctx).Table("semantic_answer_templates").
		Where("id = ? AND tenant_id = ?", strings.TrimSpace(id), tenantID).
		Delete(nil).Error
}

// ListHotQuestions 返回租户高频决策问题清单（内置问题 + 租户自定义问题）。
func (s *Store) ListHotQuestions(ctx context.Context, tenantID uint64, domain string) ([]HotQuestion, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	var rows []struct {
		ID              string    `gorm:"column:id"`
		TenantID        uint64    `gorm:"column:tenant_id"`
		Domain          string    `gorm:"column:domain"`
		Question        string    `gorm:"column:question"`
		CanonicalIntent string    `gorm:"column:canonical_intent"`
		MetricKeysJSON  string    `gorm:"column:metric_keys_json"`
		TemplateKey     string    `gorm:"column:template_key"`
		SortOrder       int       `gorm:"column:sort_order"`
		Enabled         int       `gorm:"column:enabled"`
		UpdatedBy       string    `gorm:"column:updated_by"`
		UpdatedAt       time.Time `gorm:"column:updated_at"`
	}
	if err := s.db.WithContext(ctx).Table("semantic_hot_questions").
		Where("tenant_id = ?", tenantID).
		Order("sort_order ASC, updated_at DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}

	filterDomain := normalizeDomain(strings.TrimSpace(domain))
	out := make([]HotQuestion, 0, len(rows)+8)
	for _, b := range BuiltinHotQuestions() {
		if filterDomain != "" && b.Domain != filterDomain {
			continue
		}
		b.TenantID = tenantID
		out = append(out, b)
	}
	for _, r := range rows {
		if filterDomain != "" && r.Domain != filterDomain {
			continue
		}
		out = append(out, HotQuestion{
			ID:              r.ID,
			TenantID:        r.TenantID,
			Domain:          r.Domain,
			Question:        r.Question,
			CanonicalIntent: r.CanonicalIntent,
			MetricKeys:      unmarshalStringSlice(r.MetricKeysJSON),
			TemplateKey:     r.TemplateKey,
			SortOrder:       r.SortOrder,
			Enabled:         r.Enabled == 1,
			IsBuiltin:       false,
			UpdatedBy:       r.UpdatedBy,
			UpdatedAt:       r.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SortOrder < out[j].SortOrder
	})
	return out, nil
}

// UpsertHotQuestion 新增或更新租户高频决策问题。
func (s *Store) UpsertHotQuestion(ctx context.Context, tenantID uint64, actor string, in HotQuestion) (*HotQuestion, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	q := strings.TrimSpace(in.Question)
	if q == "" {
		return nil, fmt.Errorf("question is required")
	}
	domain := normalizeDomain(strings.TrimSpace(in.Domain))
	if domain == "" {
		domain = DomainCockpit
	}
	now := time.Now().UTC()
	enabled := 1
	if in.ID != "" && !in.Enabled {
		enabled = 0
	}
	if in.SortOrder == 0 {
		in.SortOrder = 100
	}

	out := &HotQuestion{
		ID:              strings.TrimSpace(in.ID),
		TenantID:        tenantID,
		Domain:          domain,
		Question:        q,
		CanonicalIntent: strings.TrimSpace(in.CanonicalIntent),
		MetricKeys:      cleanStringSlice(in.MetricKeys),
		TemplateKey:     strings.TrimSpace(in.TemplateKey),
		SortOrder:       in.SortOrder,
		Enabled:         enabled == 1,
		IsBuiltin:       false,
		UpdatedBy:       actor,
		UpdatedAt:       now,
	}
	if out.ID != "" && !strings.HasPrefix(out.ID, "builtin:") {
		res := s.db.WithContext(ctx).Table("semantic_hot_questions").
			Where("id = ? AND tenant_id = ?", out.ID, tenantID).
			Updates(map[string]any{
				"domain":           out.Domain,
				"question":         out.Question,
				"canonical_intent": out.CanonicalIntent,
				"metric_keys_json": marshalStringSlice(out.MetricKeys),
				"template_key":     out.TemplateKey,
				"sort_order":       out.SortOrder,
				"enabled":          enabled,
				"updated_by":       actor,
				"updated_at":       now,
			})
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected > 0 {
			return out, nil
		}
	}

	out.ID = "hq-" + uuid.New().String()[:8]
	out.Enabled = true
	if err := s.db.WithContext(ctx).Table("semantic_hot_questions").Create(&map[string]any{
		"id":               out.ID,
		"tenant_id":        tenantID,
		"domain":           out.Domain,
		"question":         out.Question,
		"canonical_intent": out.CanonicalIntent,
		"metric_keys_json": marshalStringSlice(out.MetricKeys),
		"template_key":     out.TemplateKey,
		"sort_order":       out.SortOrder,
		"enabled":          1,
		"updated_by":       actor,
		"updated_at":       now,
	}).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteHotQuestion 删除租户自定义高频问题。
func (s *Store) DeleteHotQuestion(ctx context.Context, tenantID uint64, id string) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	if strings.HasPrefix(id, "builtin:") {
		return fmt.Errorf("built-in hot question cannot be deleted")
	}
	return s.db.WithContext(ctx).Table("semantic_hot_questions").
		Where("id = ? AND tenant_id = ?", strings.TrimSpace(id), tenantID).
		Delete(nil).Error
}

// BuildRewriteContext 结合租户同义词词典、指标口径库、高频问题与回答模板，
// 为驾驶舱问数 / 排产 Agent / WorkBuddy 生成确定性的 Query 改写与口径约束上下文。
func (s *Store) BuildRewriteContext(ctx context.Context, tenantID uint64, req RewriteContextRequest) (*RewriteContextResponse, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, fmt.Errorf("query is required")
	}
	limit := req.Limit
	if limit <= 0 || limit > 12 {
		limit = 5
	}
	domain := normalizeDomain(strings.TrimSpace(req.Domain))

	expanded := expandWithGlossary(ctx, query)
	pool := strings.ToLower(query + " " + strings.Join(expanded, " "))
	queryGrams := bigrams(pool)

	metrics, err := s.ListMetrics(ctx, tenantID, "")
	if err != nil {
		return nil, err
	}
	type scoredMetric struct {
		m     MetricDef
		score float64
	}
	var scoredM []scoredMetric
	for _, m := range metrics {
		sc := scoreMetric(m, pool, queryGrams, domain)
		if sc > 0 {
			scoredM = append(scoredM, scoredMetric{m: m, score: sc})
		}
	}
	sort.Slice(scoredM, func(i, j int) bool {
		return scoredM[i].score > scoredM[j].score
	})
	matchedMetrics := make([]MetricDef, 0, limit)
	for i := 0; i < len(scoredM) && i < limit; i++ {
		matchedMetrics = append(matchedMetrics, scoredM[i].m)
	}

	// 自动推断业务域
	resolvedDomain := domain
	if resolvedDomain == "" {
		if len(matchedMetrics) > 0 {
			resolvedDomain = matchedMetrics[0].Domain
		} else {
			resolvedDomain = inferDomainFromText(pool)
		}
	}

	questions, err := s.ListHotQuestions(ctx, tenantID, "")
	if err != nil {
		return nil, err
	}
	type scoredQ struct {
		q     HotQuestion
		score float64
	}
	var scoredQs []scoredQ
	for _, hq := range questions {
		if !hq.Enabled {
			continue
		}
		sc := scoreHotQuestion(hq, pool, queryGrams, resolvedDomain)
		if sc > 0.12 {
			scoredQs = append(scoredQs, scoredQ{q: hq, score: sc})
		}
	}
	sort.Slice(scoredQs, func(i, j int) bool {
		return scoredQs[i].score > scoredQs[j].score
	})
	matchedQs := make([]HotQuestion, 0, 3)
	for i := 0; i < len(scoredQs) && i < 3; i++ {
		matchedQs = append(matchedQs, scoredQs[i].q)
	}

	templates, err := s.ListTemplates(ctx, tenantID, "")
	if err != nil {
		return nil, err
	}
	var selectedTpl *AnswerTemplate
	if len(matchedQs) > 0 && matchedQs[0].TemplateKey != "" {
		for i := range templates {
			if templates[i].TemplateKey == matchedQs[0].TemplateKey {
				cp := templates[i]
				selectedTpl = &cp
				break
			}
		}
	}
	if selectedTpl == nil {
		for i := range templates {
			if templates[i].Domain == resolvedDomain && templates[i].IsDefault {
				cp := templates[i]
				selectedTpl = &cp
				break
			}
		}
	}
	if selectedTpl == nil && len(templates) > 0 {
		cp := templates[0]
		selectedTpl = &cp
	}

	resp := &RewriteContextResponse{
		OriginalQuery:    query,
		Domain:           resolvedDomain,
		ExpandedTerms:    expanded,
		MatchedMetrics:   matchedMetrics,
		MatchedQuestions: matchedQs,
		AnswerTemplate:   selectedTpl,
	}
	resp.ConstraintPrompt = buildConstraintPrompt(resp)
	return resp, nil
}

func expandWithGlossary(ctx context.Context, query string) []string {
	var raw []string
	if ce := glossary.GetContextExpander(); ce != nil {
		raw = ce.ExpandContext(ctx, query, 8)
	} else {
		raw = glossary.ExpandDefault(query, 8)
	}
	ql := strings.ToLower(strings.TrimSpace(query))
	out := make([]string, 0, len(raw))
	seen := map[string]struct{}{}
	for _, r := range raw {
		v := strings.TrimSpace(r)
		vl := strings.ToLower(v)
		if v == "" || vl == ql {
			continue
		}
		if _, ok := seen[vl]; ok {
			continue
		}
		seen[vl] = struct{}{}
		out = append(out, v)
	}
	return out
}

func inferDomainFromText(pool string) string {
	switch {
	case strings.Contains(pool, "插单") || strings.Contains(pool, "齐套") || strings.Contains(pool, "欠料") || strings.Contains(pool, "缺料") || strings.Contains(pool, "净需求"):
		return DomainOrderDriven
	case strings.Contains(pool, "瓶颈") || strings.Contains(pool, "负载") || strings.Contains(pool, "换模") || strings.Contains(pool, "换型") || strings.Contains(pool, "有限排产") || strings.Contains(pool, "oee"):
		return DomainFiniteCapacity
	default:
		return DomainCockpit
	}
}

func scoreMetric(m MetricDef, pool string, qGrams map[string]struct{}, domain string) float64 {
	score := 0.0
	nameL := strings.ToLower(m.DisplayName)
	if nameL != "" && strings.Contains(pool, nameL) {
		score += 5.0
	}
	if m.MetricKey != "" && strings.Contains(pool, strings.ToLower(m.MetricKey)) {
		score += 4.0
	}
	for _, a := range m.Aliases {
		al := strings.ToLower(strings.TrimSpace(a))
		if al != "" && strings.Contains(pool, al) {
			score += 3.5
		}
	}
	docText := strings.ToLower(m.DisplayName + " " + strings.Join(m.Aliases, " ") + " " + m.Formula + " " + m.Caveats)
	overlap := gramOverlap(qGrams, bigrams(docText))
	if overlap >= 0.14 {
		score += overlap * 4.0
	}
	if score > 0 && domain != "" && m.Domain == domain {
		score += 1.5
	}
	return score
}

func scoreHotQuestion(hq HotQuestion, pool string, qGrams map[string]struct{}, domain string) float64 {
	score := gramOverlap(qGrams, bigrams(strings.ToLower(hq.Question+" "+hq.CanonicalIntent)))
	if strings.Contains(pool, strings.ToLower(hq.Question)) {
		score += 1.0
	}
	if score > 0 && domain != "" && hq.Domain == domain {
		score += 0.15
	}
	return score
}

func bigrams(s string) map[string]struct{} {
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
	if utf8.RuneCountInString(clean) > 0 && len(out) == 0 {
		out[clean] = struct{}{}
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

func buildConstraintPrompt(resp *RewriteContextResponse) string {
	var b strings.Builder
	b.WriteString("【InfoHub 业务语义与口径约束】\n")
	b.WriteString("原始问题：" + resp.OriginalQuery + "\n")
	if len(resp.ExpandedTerms) > 0 {
		b.WriteString("同义词/术语扩展：" + strings.Join(resp.ExpandedTerms, " / ") + "\n")
	}
	if len(resp.MatchedMetrics) > 0 {
		b.WriteString("\n必须遵守的指标口径：\n")
		for _, m := range resp.MatchedMetrics {
			fmt.Fprintf(&b, "- %s（%s）：公式 = %s", m.DisplayName, m.MetricKey, m.Formula)
			if len(m.Dimensions) > 0 {
				fmt.Fprintf(&b, "；下钻维度 = %s", strings.Join(m.Dimensions, "/"))
			}
			if m.TableHint != "" {
				fmt.Fprintf(&b, "；建议表 = %s", m.TableHint)
			}
			if m.Caveats != "" {
				fmt.Fprintf(&b, "；口径红线：%s", m.Caveats)
			}
			b.WriteByte('\n')
		}
	}
	if resp.AnswerTemplate != nil {
		fmt.Fprintf(&b, "\n必须遵循回答模板「%s」：\n", resp.AnswerTemplate.Name)
		if len(resp.AnswerTemplate.Sections) > 0 {
			b.WriteString("结构：" + strings.Join(resp.AnswerTemplate.Sections, " → ") + "\n")
		}
		if resp.AnswerTemplate.PromptSpec != "" {
			b.WriteString("要求：" + resp.AnswerTemplate.PromptSpec + "\n")
		}
		if resp.AnswerTemplate.ForbiddenRules != "" {
			b.WriteString("禁忌：" + resp.AnswerTemplate.ForbiddenRules + "\n")
		}
	}
	return strings.TrimSpace(b.String())
}
