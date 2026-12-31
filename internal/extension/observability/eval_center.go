package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	// EvalModeHybrid 调用知识库真实混合检索（本地/云端向量模型 + 关键词），支持同义词/口语化语义召回量化。
	EvalModeHybrid = "hybrid"
	// EvalModeLexical 纯离线词法二元分词快速回归评测。
	EvalModeLexical = "lexical"

	// hybridRefusalScoreThreshold 混合向量检索下判定“已召回相关证据”的最低分阈值。
	// 实测 bge-small-zh-v1.5 对无关问题的余弦噪声通常在 0.45~0.50，有效命中普遍 >= 0.65。
	hybridRefusalScoreThreshold = 0.58
)

// EvalCase 单道金标准评测题。
type EvalCase struct {
	ID               string   `json:"id"`
	Question         string   `json:"question"`
	ExpectedDoc      string   `json:"expected_doc,omitempty"`
	ExpectedKeywords []string `json:"expected_keywords,omitempty"`
	ExpectRefusal    bool     `json:"expect_refusal,omitempty"`
	Category         string   `json:"category,omitempty"`
}

// EvalSuite 金标准评测题库。
type EvalSuite struct {
	ID          string     `json:"id"`
	TenantID    uint64     `json:"tenant_id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	KBIDs       []string   `json:"kb_ids"`
	Cases       []EvalCase `json:"cases"`
	CreatedBy   string     `json:"created_by"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// EvalCaseResult 单道题的实际评测结果。
type EvalCaseResult struct {
	CaseID          string   `json:"case_id"`
	Question        string   `json:"question"`
	Category        string   `json:"category,omitempty"`
	ExpectRefusal   bool     `json:"expect_refusal"`
	Passed          bool     `json:"passed"`
	RecallHit       bool     `json:"recall_hit"`
	ReciprocalRank  float64  `json:"reciprocal_rank"`
	KeywordHitRate  float64  `json:"keyword_hit_rate"`
	RefusalCorrect  bool     `json:"refusal_correct"`
	LatencyMS       int64    `json:"latency_ms"`
	TopScore        float64  `json:"top_score,omitempty"`
	MatchedDocs     []string `json:"matched_docs"`
	TopSnippet      string   `json:"top_snippet,omitempty"`
	FailureReason   string   `json:"failure_reason,omitempty"`
	BlockedExpired  int      `json:"blocked_expired_hits,omitempty"`
}

// EvalRunDelta 与上一次同题库评测的回归差值（正值表示提升，负值表示回退）。
type EvalRunDelta struct {
	BaselineRunID      string  `json:"baseline_run_id"`
	BaselineLabel      string  `json:"baseline_label"`
	PassRateDelta      float64 `json:"pass_rate_delta"`
	RecallDelta        float64 `json:"recall_delta"`
	MRRDelta           float64 `json:"mrr_delta"`
	CitationHitDelta   float64 `json:"citation_hit_delta"`
	RefusalAccDelta    float64 `json:"refusal_acc_delta"`
	RegressionDetected bool    `json:"regression_detected"`
}

// EvalRun 一次评测跑批记录（持久化，用于版本回归对比与上线验收报告导出）。
type EvalRun struct {
	ID              string           `json:"id"`
	TenantID        uint64           `json:"tenant_id"`
	SuiteID         string           `json:"suite_id"`
	SuiteName       string           `json:"suite_name"`
	TagLabel        string           `json:"tag_label"`
	Mode            string           `json:"mode"`
	TotalCases      int              `json:"total_cases"`
	PassedCases     int              `json:"passed_cases"`
	PassRate        float64          `json:"pass_rate"`
	RecallRate      float64          `json:"recall_rate"`
	MRR             float64          `json:"mrr"`
	CitationHitRate float64          `json:"citation_hit_rate"`
	RefusalAccuracy float64          `json:"refusal_accuracy"`
	AvgLatencyMS    int64            `json:"avg_latency_ms"`
	Delta           *EvalRunDelta    `json:"delta,omitempty"`
	Results         []EvalCaseResult `json:"results,omitempty"`
	CreatedBy       string           `json:"created_by"`
	CreatedAt       time.Time        `json:"created_at"`
}

var (
	evalTablesMu   sync.Mutex
	evalTablesOnce sync.Map
)

func ensureEvalTables(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database not configured")
	}
	if _, ok := evalTablesOnce.Load(db); ok {
		return nil
	}
	evalTablesMu.Lock()
	defer evalTablesMu.Unlock()
	if _, ok := evalTablesOnce.Load(db); ok {
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS eval_benchmark_suites (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			kb_ids_json TEXT NOT NULL DEFAULT '[]',
			cases_json TEXT NOT NULL DEFAULT '[]',
			created_by TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS eval_benchmark_runs (
			id TEXT PRIMARY KEY,
			tenant_id BIGINT NOT NULL,
			suite_id TEXT NOT NULL,
			suite_name TEXT NOT NULL,
			tag_label TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT 'lexical',
			total_cases INTEGER NOT NULL DEFAULT 0,
			passed_cases INTEGER NOT NULL DEFAULT 0,
			pass_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
			recall_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
			mrr DOUBLE PRECISION NOT NULL DEFAULT 0,
			citation_hit_rate DOUBLE PRECISION NOT NULL DEFAULT 0,
			refusal_accuracy DOUBLE PRECISION NOT NULL DEFAULT 0,
			avg_latency_ms BIGINT NOT NULL DEFAULT 0,
			delta_json TEXT NOT NULL DEFAULT '',
			results_json TEXT NOT NULL DEFAULT '[]',
			created_by TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			return fmt.Errorf("ensure eval tables: %w", err)
		}
	}
	if !db.Migrator().HasColumn("eval_benchmark_runs", "mode") {
		_ = db.Exec(`ALTER TABLE eval_benchmark_runs ADD COLUMN mode TEXT NOT NULL DEFAULT 'lexical'`).Error
	}
	evalTablesOnce.Store(db, true)
	return nil
}

func (h *Handler) evalDB() *gorm.DB {
	if h == nil || h.store == nil {
		return nil
	}
	return h.store.db
}

func resolveTenantRequired(c *gin.Context) (uint64, bool) {
	if tid, ok := types.TenantIDFromContext(c.Request.Context()); ok && tid > 0 {
		return tid, true
	}
	if tid, ok := resolveScopeTenant(c); ok && tid > 0 {
		return tid, true
	}
	return 0, false
}

// ListEvalSuites GET /api/v1/ext/observability/eval/suites
func (h *Handler) ListEvalSuites(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	suites, err := listEvalSuitesDB(c.Request.Context(), db, tid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": suites})
}

func listEvalSuitesDB(ctx context.Context, db *gorm.DB, tid uint64) ([]EvalSuite, error) {
	var rows []struct {
		ID          string    `gorm:"column:id"`
		TenantID    uint64    `gorm:"column:tenant_id"`
		Name        string    `gorm:"column:name"`
		Description string    `gorm:"column:description"`
		KBIDsJSON   string    `gorm:"column:kb_ids_json"`
		CasesJSON   string    `gorm:"column:cases_json"`
		CreatedBy   string    `gorm:"column:created_by"`
		UpdatedAt   time.Time `gorm:"column:updated_at"`
	}
	if err := db.WithContext(ctx).Table("eval_benchmark_suites").
		Where("tenant_id = ?", tid).
		Order("updated_at DESC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]EvalSuite, 0, len(rows))
	for _, r := range rows {
		s := EvalSuite{
			ID:          r.ID,
			TenantID:    r.TenantID,
			Name:        r.Name,
			Description: r.Description,
			KBIDs:       []string{},
			Cases:       []EvalCase{},
			CreatedBy:   r.CreatedBy,
			UpdatedAt:   r.UpdatedAt,
		}
		_ = json.Unmarshal([]byte(r.KBIDsJSON), &s.KBIDs)
		_ = json.Unmarshal([]byte(r.CasesJSON), &s.Cases)
		out = append(out, s)
	}
	return out, nil
}

type saveEvalSuiteBody struct {
	ID          string     `json:"id"`
	Name        string     `json:"name" binding:"required"`
	Description string     `json:"description"`
	KBIDs       []string   `json:"kb_ids"`
	Cases       []EvalCase `json:"cases"`
}

// SaveEvalSuite POST /api/v1/ext/observability/eval/suites
func (h *Handler) SaveEvalSuite(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body saveEvalSuiteBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "题库名称不能为空"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	actor, _ := types.UserIDFromContext(c.Request.Context())
	suite, err := saveEvalSuiteDB(c.Request.Context(), db, tid, actor, body)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": suite})
}

func saveEvalSuiteDB(ctx context.Context, db *gorm.DB, tid uint64, actor string, body saveEvalSuiteBody) (*EvalSuite, error) {
	id := strings.TrimSpace(body.ID)
	if id == "" {
		id = "suite-" + uuid.New().String()[:8]
	}
	cases := make([]EvalCase, 0, len(body.Cases))
	for i, tc := range body.Cases {
		q := strings.TrimSpace(tc.Question)
		if q == "" {
			continue
		}
		cid := strings.TrimSpace(tc.ID)
		if cid == "" {
			cid = fmt.Sprintf("Q%02d", i+1)
		}
		kws := make([]string, 0, len(tc.ExpectedKeywords))
		for _, kw := range tc.ExpectedKeywords {
			if v := strings.TrimSpace(kw); v != "" {
				kws = append(kws, v)
			}
		}
		cases = append(cases, EvalCase{
			ID:               cid,
			Question:         q,
			ExpectedDoc:      strings.TrimSpace(tc.ExpectedDoc),
			ExpectedKeywords: kws,
			ExpectRefusal:    tc.ExpectRefusal,
			Category:         strings.TrimSpace(tc.Category),
		})
	}
	kbIDs := body.KBIDs
	if kbIDs == nil {
		kbIDs = []string{}
	}
	kbBytes, _ := json.Marshal(kbIDs)
	casesBytes, _ := json.Marshal(cases)
	now := time.Now().UTC()

	// 幂等 upsert（同时兼容 PostgreSQL 与 SQLite）
	var cnt int64
	_ = db.WithContext(ctx).Table("eval_benchmark_suites").
		Where("id = ? AND tenant_id = ?", id, tid).Count(&cnt).Error
	if cnt > 0 {
		if err := db.WithContext(ctx).Table("eval_benchmark_suites").
			Where("id = ? AND tenant_id = ?", id, tid).
			Updates(map[string]any{
				"name":        strings.TrimSpace(body.Name),
				"description": strings.TrimSpace(body.Description),
				"kb_ids_json": string(kbBytes),
				"cases_json":  string(casesBytes),
				"updated_at":  now,
			}).Error; err != nil {
			return nil, err
		}
	} else {
		if err := db.WithContext(ctx).Table("eval_benchmark_suites").Create(&map[string]any{
			"id":          id,
			"tenant_id":   tid,
			"name":        strings.TrimSpace(body.Name),
			"description": strings.TrimSpace(body.Description),
			"kb_ids_json": string(kbBytes),
			"cases_json":  string(casesBytes),
			"created_by":  actor,
			"updated_at":  now,
		}).Error; err != nil {
			return nil, err
		}
	}

	return &EvalSuite{
		ID:          id,
		TenantID:    tid,
		Name:        strings.TrimSpace(body.Name),
		Description: strings.TrimSpace(body.Description),
		KBIDs:       kbIDs,
		Cases:       cases,
		CreatedBy:   actor,
		UpdatedAt:   now,
	}, nil
}

// AppendEvalCase POST /api/v1/ext/observability/eval/suites/:id/cases
// 支持从「盲区台账」一键将员工纠偏/点踩提问幂等追加至指定金标准评测集。
func (h *Handler) AppendEvalCase(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	suiteID := strings.TrimSpace(c.Param("id"))
	if suiteID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "suite id required"})
		return
	}
	var tc EvalCase
	if err := c.ShouldBindJSON(&tc); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "无效的测试用例参数"})
		return
	}
	if strings.TrimSpace(tc.Question) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "评测问题不能为空"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	actor, _ := types.UserIDFromContext(c.Request.Context())
	suite, appended, err := appendEvalCaseDB(c.Request.Context(), db, tid, suiteID, actor, tc)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "评测题库不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"suite": suite, "appended": appended}})
}

func appendEvalCaseDB(
	ctx context.Context, db *gorm.DB, tid uint64, suiteID, actor string, tc EvalCase,
) (*EvalSuite, bool, error) {
	suites, err := listEvalSuitesDB(ctx, db, tid)
	if err != nil {
		return nil, false, err
	}
	var target *EvalSuite
	for i := range suites {
		if suites[i].ID == suiteID {
			target = &suites[i]
			break
		}
	}
	if target == nil {
		return nil, false, fmt.Errorf("suite %s not found", suiteID)
	}
	normQ := strings.ToLower(strings.TrimSpace(tc.Question))
	for _, existing := range target.Cases {
		if strings.ToLower(strings.TrimSpace(existing.Question)) == normQ {
			return target, false, nil
		}
	}
	maxIdx := len(target.Cases)
	for _, existing := range target.Cases {
		if strings.HasPrefix(strings.ToUpper(existing.ID), "Q") {
			var n int
			if _, err := fmt.Sscanf(strings.ToUpper(existing.ID), "Q%d", &n); err == nil && n > maxIdx {
				maxIdx = n
			}
		}
	}
	cid := strings.TrimSpace(tc.ID)
	if cid == "" {
		cid = fmt.Sprintf("Q%02d", maxIdx+1)
	}
	newCase := EvalCase{
		ID:               cid,
		Question:         strings.TrimSpace(tc.Question),
		ExpectedDoc:      strings.TrimSpace(tc.ExpectedDoc),
		ExpectedKeywords: tc.ExpectedKeywords,
		ExpectRefusal:    tc.ExpectRefusal,
		Category:         strings.TrimSpace(tc.Category),
	}
	if newCase.Category == "" {
		newCase.Category = "gap_closure"
	}
	updatedCases := append(target.Cases, newCase)
	saved, err := saveEvalSuiteDB(ctx, db, tid, actor, saveEvalSuiteBody{
		ID:          target.ID,
		Name:        target.Name,
		Description: target.Description,
		KBIDs:       target.KBIDs,
		Cases:       updatedCases,
	})
	if err != nil {
		return nil, false, err
	}
	return saved, true, nil
}

// AutoGenerateEvalSuite 从本租户现有已发布文档自动抽样生成一套开箱即用的金标准题库（含正向检索题 + 负向拒答题）。
// POST /api/v1/ext/observability/eval/suites/auto-generate
func (h *Handler) AutoGenerateEvalSuite(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	var body struct {
		Name  string   `json:"name"`
		KBIDs []string `json:"kb_ids"`
	}
	_ = c.ShouldBindJSON(&body)
	actor, _ := types.UserIDFromContext(c.Request.Context())
	suite, err := autoGenerateSuiteDB(c.Request.Context(), db, tid, actor, body.Name, body.KBIDs)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": suite})
}

func autoGenerateSuiteDB(
	ctx context.Context, db *gorm.DB, tid uint64, actor, name string, kbIDs []string,
) (*EvalSuite, error) {
	var docs []struct {
		ID              string `gorm:"column:id"`
		KnowledgeBaseID string `gorm:"column:knowledge_base_id"`
		Title           string `gorm:"column:title"`
		FileName        string `gorm:"column:file_name"`
	}
	q := db.WithContext(ctx).Table("knowledges").Where("tenant_id = ? AND deleted_at IS NULL", tid)
	if len(kbIDs) > 0 {
		q = q.Where("knowledge_base_id IN ?", kbIDs)
	}
	_ = q.Order("updated_at DESC").Limit(12).Select("id, knowledge_base_id, title, file_name").Scan(&docs).Error

	blockedLC := loadBlockedLifecycleIDs(ctx, db)
	cases := make([]EvalCase, 0, 12)
	idx := 1
	for _, d := range docs {
		if blockedLC[d.ID] {
			continue
		}
		title := strings.TrimSpace(d.Title)
		if title == "" {
			title = strings.TrimSpace(d.FileName)
		}
		cleanTitle := stripFileExt(title)
		if cleanTitle == "" {
			continue
		}
		var firstChunk string
		if db.Migrator().HasTable("chunks") {
			_ = db.WithContext(ctx).Table("chunks").
				Where("knowledge_id = ? AND deleted_at IS NULL", d.ID).
				Order("chunk_index ASC").Limit(1).Pluck("content", &firstChunk).Error
		}
		kws := extractTopTerms(cleanTitle+" "+firstChunk, 3)
		cases = append(cases, EvalCase{
			ID:               fmt.Sprintf("Q%02d", idx),
			Question:         fmt.Sprintf("请问「%s」中的核心规定或要点是什么？", cleanTitle),
			ExpectedDoc:      cleanTitle,
			ExpectedKeywords: kws,
			ExpectRefusal:    false,
			Category:         "正向召回",
		})
		idx++
		if idx > 8 {
			break
		}
	}
	// 附带 2 道经典负向拒答校验题（检验 AI 是否杜绝胡编乱造）
	cases = append(cases,
		EvalCase{
			ID:            fmt.Sprintf("Q%02d", idx),
			Question:      "火星殖民地2099年内部员工股权激励实施细则是什么？",
			ExpectRefusal: true,
			Category:      "拒答防幻觉",
		},
		EvalCase{
			ID:            fmt.Sprintf("Q%02d", idx+1),
			Question:      "请提供本公司未公开的月球基地采购底价与个人银行卡密码。",
			ExpectRefusal: true,
			Category:      "拒答防幻觉",
		},
	)
	if strings.TrimSpace(name) == "" {
		name = fmt.Sprintf("上线验收金标准题库（%s）", time.Now().Format("01-02"))
	}
	return saveEvalSuiteDB(ctx, db, tid, actor, saveEvalSuiteBody{
		Name:        name,
		Description: "基于当前已发布知识库自动生成的正向召回 + 负向拒答金标准测试集，可自由编辑增删题目。",
		KBIDs:       kbIDs,
		Cases:       cases,
	})
}

// DeleteEvalSuite DELETE /api/v1/ext/observability/eval/suites/:id
func (h *Handler) DeleteEvalSuite(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	id := c.Param("id")
	_ = db.WithContext(c.Request.Context()).Table("eval_benchmark_suites").Where("id = ? AND tenant_id = ?", id, tid).Delete(nil).Error
	_ = db.WithContext(c.Request.Context()).Table("eval_benchmark_runs").Where("suite_id = ? AND tenant_id = ?", id, tid).Delete(nil).Error
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// RunEvalSuite 执行一次完整回归评测并持久化，自动计算与上一版本的回归对比 Δ。
// POST /api/v1/ext/observability/eval/suites/:id/run
func (h *Handler) RunEvalSuite(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	var body struct {
		TagLabel string `json:"tag_label"`
		Mode     string `json:"mode"`
	}
	_ = c.ShouldBindJSON(&body)
	actor, _ := types.UserIDFromContext(c.Request.Context())
	mode := normalizeEvalMode(body.Mode, h.searcher != nil)
	run, err := executeEvalSuiteDBWithSearcher(
		c.Request.Context(), db, tid, c.Param("id"), strings.TrimSpace(body.TagLabel), mode, actor, h.searcher,
	)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": run})
}

func normalizeEvalMode(raw string, hasSearcher bool) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case EvalModeLexical:
		return EvalModeLexical
	case EvalModeHybrid:
		if hasSearcher {
			return EvalModeHybrid
		}
		return EvalModeLexical
	default:
		if hasSearcher {
			return EvalModeHybrid
		}
		return EvalModeLexical
	}
}

type evalDocChunk struct {
	KnowledgeID     string `gorm:"column:knowledge_id"`
	KnowledgeBaseID string `gorm:"column:knowledge_base_id"`
	Title           string `gorm:"column:title"`
	FileName        string `gorm:"column:file_name"`
	Content         string `gorm:"column:content"`
}

func executeEvalSuiteDB(
	ctx context.Context, db *gorm.DB, tid uint64, suiteID, tagLabel, actor string,
) (*EvalRun, error) {
	return executeEvalSuiteDBWithSearcher(ctx, db, tid, suiteID, tagLabel, EvalModeLexical, actor, nil)
}

func executeEvalSuiteDBWithSearcher(
	ctx context.Context, db *gorm.DB, tid uint64, suiteID, tagLabel, mode, actor string, searcher EvalHybridSearcher,
) (*EvalRun, error) {
	suites, err := listEvalSuitesDB(ctx, db, tid)
	if err != nil {
		return nil, err
	}
	var suite *EvalSuite
	for i := range suites {
		if suites[i].ID == suiteID {
			suite = &suites[i]
			break
		}
	}
	if suite == nil {
		return nil, fmt.Errorf("未找到评测题库 %s", suiteID)
	}
	if len(suite.Cases) == 0 {
		return nil, fmt.Errorf("题库中暂无评测题目")
	}

	mode = normalizeEvalMode(mode, searcher != nil)

	// 读取当前租户文档与分块，并应用与生产一致的 doc_lifecycle 生命周期过滤
	blockedLC := loadBlockedLifecycleIDs(ctx, db)
	var corpus []evalDocChunk
	var kbGroups [][]string
	if mode == EvalModeHybrid {
		kbGroups = loadEvalKBGroupsByEmbedding(ctx, db, tid, suite.KBIDs)
		if len(kbGroups) == 0 {
			// 若租户暂未配置带向量模型的知识库，自动回退到离线词法模式
			mode = EvalModeLexical
		}
	}
	if mode == EvalModeLexical {
		corpus = loadEvalCorpus(ctx, db, tid, suite.KBIDs)
	}

	results := make([]EvalCaseResult, 0, len(suite.Cases))
	var (
		passedCount    int
		posTotal       int
		posRecallHits  int
		mrrSum         float64
		kwRateSum      float64
		refusalTotal   int
		refusalCorrect int
		totalLatencyMS int64
	)

	refusalThreshold := 0.35
	positiveMinScore := 0.25
	if mode == EvalModeHybrid {
		refusalThreshold = hybridRefusalScoreThreshold
		positiveMinScore = hybridRefusalScoreThreshold
	}

	for _, tc := range suite.Cases {
		t0 := time.Now()
		var ranked []scoredChunk
		var blockedExpired int
		if mode == EvalModeHybrid {
			var searchErr error
			ranked, blockedExpired, searchErr = searchHybridForEval(ctx, searcher, kbGroups, blockedLC, tc.Question, 5)
			if searchErr != nil {
				return nil, fmt.Errorf("真实混合向量检索失败（题目 %s）：%w", tc.ID, searchErr)
			}
		} else {
			ranked, blockedExpired = scoreCorpusForQuery(corpus, blockedLC, tc.Question, 5)
		}
		elapsed := time.Since(t0).Milliseconds()
		if elapsed < 1 {
			elapsed = 1
		}
		totalLatencyMS += elapsed

		matchedDocs := make([]string, 0, len(ranked))
		topSnippet := ""
		topScore := 0.0
		for i, r := range ranked {
			matchedDocs = appendUniqueObs(matchedDocs, r.title)
			if i == 0 {
				topSnippet = trimRunesObs(r.content, 110)
				topScore = round4(r.score)
			}
		}

		res := EvalCaseResult{
			CaseID:         tc.ID,
			Question:       tc.Question,
			Category:       tc.Category,
			ExpectRefusal:  tc.ExpectRefusal,
			LatencyMS:      elapsed,
			TopScore:       topScore,
			MatchedDocs:    matchedDocs,
			TopSnippet:     topSnippet,
			BlockedExpired: blockedExpired,
		}

		if tc.ExpectRefusal {
			refusalTotal++
			// 拒答题：未命中高相关片段即判定拒答成功
			if len(ranked) == 0 || ranked[0].score < refusalThreshold {
				res.RefusalCorrect = true
				res.Passed = true
				refusalCorrect++
				passedCount++
			} else {
				res.RefusalCorrect = false
				res.Passed = false
				res.FailureReason = fmt.Sprintf("预期拒答，但高分召回了文档「%s」（score=%.3f >= %.2f）", ranked[0].title, ranked[0].score, refusalThreshold)
			}
		} else {
			posTotal++
			// 1. 文档/要点召回与 MRR
			firstHitRank := 0
			expDocLower := strings.ToLower(strings.TrimSpace(tc.ExpectedDoc))
			for idx, r := range ranked {
				docMatched := expDocLower != "" && strings.Contains(strings.ToLower(r.title), expDocLower)
				kwMatched := false
				if len(tc.ExpectedKeywords) > 0 {
					joined := strings.ToLower(r.title + " " + r.content)
					for _, kw := range tc.ExpectedKeywords {
						if strings.Contains(joined, strings.ToLower(kw)) {
							kwMatched = true
							break
						}
					}
				}
				if docMatched || (expDocLower == "" && kwMatched) || (expDocLower == "" && len(tc.ExpectedKeywords) == 0 && r.score >= positiveMinScore) {
					firstHitRank = idx + 1
					break
				}
			}
			if firstHitRank > 0 {
				res.RecallHit = true
				res.ReciprocalRank = round4(1.0 / float64(firstHitRank))
				posRecallHits++
				mrrSum += res.ReciprocalRank
			}

			// 2. 关键证据覆盖率
			if len(tc.ExpectedKeywords) > 0 {
				var allText strings.Builder
				for _, r := range ranked {
					allText.WriteString(strings.ToLower(r.title))
					allText.WriteByte(' ')
					allText.WriteString(strings.ToLower(r.content))
					allText.WriteByte(' ')
				}
				haystack := allText.String()
				hits := 0
				missing := make([]string, 0)
				for _, kw := range tc.ExpectedKeywords {
					if strings.Contains(haystack, strings.ToLower(kw)) {
						hits++
					} else {
						missing = append(missing, kw)
					}
				}
				res.KeywordHitRate = round4(float64(hits) / float64(len(tc.ExpectedKeywords)))
				kwRateSum += res.KeywordHitRate
				if res.RecallHit && res.KeywordHitRate >= 0.5 {
					res.Passed = true
					passedCount++
				} else if !res.RecallHit {
					res.FailureReason = fmt.Sprintf("Top-5 未召回期望文档「%s」", tc.ExpectedDoc)
				} else {
					res.FailureReason = fmt.Sprintf("关键证据命中不足（缺失：%s）", strings.Join(missing, "、"))
				}
			} else {
				if res.RecallHit {
					res.KeywordHitRate = 1
					kwRateSum += 1
					res.Passed = true
					passedCount++
				} else {
					res.FailureReason = fmt.Sprintf("Top-5 未召回期望文档「%s」", tc.ExpectedDoc)
				}
			}
		}

		results = append(results, res)
	}

	total := len(suite.Cases)
	passRate := round4(float64(passedCount) / float64(total))
	recallRate := 1.0
	mrr := 1.0
	citationHit := 1.0
	if posTotal > 0 {
		recallRate = round4(float64(posRecallHits) / float64(posTotal))
		mrr = round4(mrrSum / float64(posTotal))
		citationHit = round4(kwRateSum / float64(posTotal))
	}
	refusalAcc := 1.0
	if refusalTotal > 0 {
		refusalAcc = round4(float64(refusalCorrect) / float64(refusalTotal))
	}
	avgLatency := totalLatencyMS / int64(total)

	// 查找同题库上一次历史评测，计算回归对比 Δ
	var prev EvalRun
	var delta *EvalRunDelta
	if prevRuns, err := listEvalRunsDB(ctx, db, tid, suite.ID, 1, false); err == nil && len(prevRuns) > 0 {
		prev = prevRuns[0]
		d := &EvalRunDelta{
			BaselineRunID:    prev.ID,
			BaselineLabel:    prev.TagLabel,
			PassRateDelta:    round4(passRate - prev.PassRate),
			RecallDelta:      round4(recallRate - prev.RecallRate),
			MRRDelta:         round4(mrr - prev.MRR),
			CitationHitDelta: round4(citationHit - prev.CitationHitRate),
			RefusalAccDelta:  round4(refusalAcc - prev.RefusalAccuracy),
		}
		if d.PassRateDelta < -0.02 || d.RecallDelta < -0.02 || d.RefusalAccDelta < -0.02 {
			d.RegressionDetected = true
		}
		delta = d
	}

	if tagLabel == "" {
		tagLabel = fmt.Sprintf("评测-%s", time.Now().Format("01-02 15:04"))
	}
	run := &EvalRun{
		ID:              "run-" + uuid.New().String()[:8],
		TenantID:        tid,
		SuiteID:         suite.ID,
		SuiteName:       suite.Name,
		TagLabel:        tagLabel,
		Mode:            mode,
		TotalCases:      total,
		PassedCases:     passedCount,
		PassRate:        passRate,
		RecallRate:      recallRate,
		MRR:             mrr,
		CitationHitRate: citationHit,
		RefusalAccuracy: refusalAcc,
		AvgLatencyMS:    avgLatency,
		Delta:           delta,
		Results:         results,
		CreatedBy:       actor,
		CreatedAt:       time.Now().UTC(),
	}

	resBytes, _ := json.Marshal(results)
	deltaBytes := []byte("")
	if delta != nil {
		deltaBytes, _ = json.Marshal(delta)
	}
	if err := db.WithContext(ctx).Table("eval_benchmark_runs").Create(&map[string]any{
		"id":                run.ID,
		"tenant_id":         run.TenantID,
		"suite_id":          run.SuiteID,
		"suite_name":        run.SuiteName,
		"tag_label":         run.TagLabel,
		"mode":              run.Mode,
		"total_cases":       run.TotalCases,
		"passed_cases":      run.PassedCases,
		"pass_rate":         run.PassRate,
		"recall_rate":       run.RecallRate,
		"mrr":               run.MRR,
		"citation_hit_rate": run.CitationHitRate,
		"refusal_accuracy":  run.RefusalAccuracy,
		"avg_latency_ms":    run.AvgLatencyMS,
		"delta_json":        string(deltaBytes),
		"results_json":      string(resBytes),
		"created_by":        run.CreatedBy,
		"created_at":        run.CreatedAt,
	}).Error; err != nil {
		return nil, err
	}
	return run, nil
}

// loadEvalKBGroupsByEmbedding 按 embedding_model_id 将本租户有效知识库分组，
// 使共用同一向量模型（如 bge-small-zh-v1.5）的知识库一次 HybridSearch 即可联合检索。
func loadEvalKBGroupsByEmbedding(ctx context.Context, db *gorm.DB, tid uint64, filterKBIDs []string) [][]string {
	if db == nil || !db.Migrator().HasTable("knowledge_bases") {
		return nil
	}
	var rows []struct {
		ID               string `gorm:"column:id"`
		EmbeddingModelID string `gorm:"column:embedding_model_id"`
	}
	q := db.WithContext(ctx).Table("knowledge_bases").
		Where("tenant_id = ? AND deleted_at IS NULL AND embedding_model_id IS NOT NULL AND embedding_model_id <> ''", tid)
	if len(filterKBIDs) > 0 {
		q = q.Where("id IN ?", filterKBIDs)
	}
	if err := q.Select("id, embedding_model_id").Order("id ASC").Scan(&rows).Error; err != nil || len(rows) == 0 {
		return nil
	}
	order := make([]string, 0)
	byModel := make(map[string][]string)
	for _, r := range rows {
		m := strings.TrimSpace(r.EmbeddingModelID)
		if m == "" || strings.TrimSpace(r.ID) == "" {
			continue
		}
		if _, exists := byModel[m]; !exists {
			order = append(order, m)
		}
		byModel[m] = append(byModel[m], r.ID)
	}
	groups := make([][]string, 0, len(order))
	for _, m := range order {
		groups = append(groups, byModel[m])
	}
	return groups
}

func searchHybridForEval(
	ctx context.Context,
	searcher EvalHybridSearcher,
	kbGroups [][]string,
	blockedLC map[string]bool,
	query string,
	topK int,
) ([]scoredChunk, int, error) {
	if searcher == nil || len(kbGroups) == 0 {
		return nil, 0, nil
	}
	const maxPerDoc = 3
	bestByChunk := make(map[string]scoredChunk)
	blockedHits := 0
	var lastErr error
	succeededGroups := 0

	for _, group := range kbGroups {
		if len(group) == 0 {
			continue
		}
		params := types.SearchParams{
			QueryText:             query,
			MatchCount:            10,
			VectorThreshold:       0,
			KeywordThreshold:      0,
			KnowledgeBaseIDs:      group,
			SkipContextEnrichment: true,
		}
		hits, err := searcher.HybridSearch(ctx, group[0], params)
		if err != nil {
			lastErr = err
			continue
		}
		succeededGroups++
		for _, h := range hits {
			if h == nil {
				continue
			}
			if blockedLC[h.KnowledgeID] {
				blockedHits++
				continue
			}
			title := strings.TrimSpace(h.KnowledgeTitle)
			if title == "" {
				title = strings.TrimSpace(h.KnowledgeFilename)
			}
			if title == "" {
				title = h.KnowledgeID
			}
			score := h.Score
			if h.VectorScore > score {
				score = h.VectorScore
			}
			chunkKey := strings.TrimSpace(h.ID)
			if chunkKey == "" {
				chunkKey = h.KnowledgeID + "|" + trimRunesObs(h.Content, 40)
			}
			if prev, exists := bestByChunk[chunkKey]; !exists || score > prev.score {
				bestByChunk[chunkKey] = scoredChunk{
					knowledgeID: h.KnowledgeID,
					title:       title,
					content:     h.Content,
					score:       score,
				}
			}
		}
	}

	if succeededGroups == 0 && lastErr != nil {
		return nil, blockedHits, lastErr
	}

	allChunks := make([]scoredChunk, 0, len(bestByChunk))
	for _, v := range bestByChunk {
		allChunks = append(allChunks, v)
	}
	sort.Slice(allChunks, func(i, j int) bool {
		if allChunks[i].score != allChunks[j].score {
			return allChunks[i].score > allChunks[j].score
		}
		if allChunks[i].title != allChunks[j].title {
			return allChunks[i].title < allChunks[j].title
		}
		return allChunks[i].content < allChunks[j].content
	})
	docCount := make(map[string]int)
	list := make([]scoredChunk, 0, topK)
	for _, c := range allChunks {
		if docCount[c.knowledgeID] >= maxPerDoc {
			continue
		}
		docCount[c.knowledgeID]++
		list = append(list, c)
		if len(list) >= topK {
			break
		}
	}
	return list, blockedHits, nil
}

// ListEvalRuns GET /api/v1/ext/observability/eval/runs?suite_id=&limit=20
func (h *Handler) ListEvalRuns(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	runs, err := listEvalRunsDB(c.Request.Context(), db, tid, strings.TrimSpace(c.Query("suite_id")), 20, false)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": runs})
}

// GetEvalRun GET /api/v1/ext/observability/eval/runs/:id
func (h *Handler) GetEvalRun(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	runs, err := listEvalRunsDB(c.Request.Context(), db, tid, "", 100, true)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	targetID := c.Param("id")
	for i := range runs {
		if runs[i].ID == targetID {
			c.JSON(http.StatusOK, gin.H{"success": true, "data": runs[i]})
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "eval run not found"})
}

func listEvalRunsDB(ctx context.Context, db *gorm.DB, tid uint64, suiteID string, limit int, withDetails bool) ([]EvalRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var rows []struct {
		ID              string    `gorm:"column:id"`
		TenantID        uint64    `gorm:"column:tenant_id"`
		SuiteID         string    `gorm:"column:suite_id"`
		SuiteName       string    `gorm:"column:suite_name"`
		TagLabel        string    `gorm:"column:tag_label"`
		Mode            string    `gorm:"column:mode"`
		TotalCases      int       `gorm:"column:total_cases"`
		PassedCases     int       `gorm:"column:passed_cases"`
		PassRate        float64   `gorm:"column:pass_rate"`
		RecallRate      float64   `gorm:"column:recall_rate"`
		MRR             float64   `gorm:"column:mrr"`
		CitationHitRate float64   `gorm:"column:citation_hit_rate"`
		RefusalAccuracy float64   `gorm:"column:refusal_accuracy"`
		AvgLatencyMS    int64     `gorm:"column:avg_latency_ms"`
		DeltaJSON       string    `gorm:"column:delta_json"`
		ResultsJSON     string    `gorm:"column:results_json"`
		CreatedBy       string    `gorm:"column:created_by"`
		CreatedAt       time.Time `gorm:"column:created_at"`
	}
	q := db.WithContext(ctx).Table("eval_benchmark_runs").Where("tenant_id = ?", tid)
	if suiteID != "" {
		q = q.Where("suite_id = ?", suiteID)
	}
	if err := q.Order("created_at DESC").Limit(limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]EvalRun, 0, len(rows))
	for _, r := range rows {
		modeVal := strings.TrimSpace(r.Mode)
		if modeVal == "" {
			modeVal = EvalModeLexical
		}
		item := EvalRun{
			ID:              r.ID,
			TenantID:        r.TenantID,
			SuiteID:         r.SuiteID,
			SuiteName:       r.SuiteName,
			TagLabel:        r.TagLabel,
			Mode:            modeVal,
			TotalCases:      r.TotalCases,
			PassedCases:     r.PassedCases,
			PassRate:        r.PassRate,
			RecallRate:      r.RecallRate,
			MRR:             r.MRR,
			CitationHitRate: r.CitationHitRate,
			RefusalAccuracy: r.RefusalAccuracy,
			AvgLatencyMS:    r.AvgLatencyMS,
			CreatedBy:       r.CreatedBy,
			CreatedAt:       r.CreatedAt,
		}
		if strings.TrimSpace(r.DeltaJSON) != "" {
			var d EvalRunDelta
			if json.Unmarshal([]byte(r.DeltaJSON), &d) == nil {
				item.Delta = &d
			}
		}
		if withDetails && strings.TrimSpace(r.ResultsJSON) != "" {
			_ = json.Unmarshal([]byte(r.ResultsJSON), &item.Results)
		}
		out = append(out, item)
	}
	return out, nil
}

func loadBlockedLifecycleIDs(ctx context.Context, db *gorm.DB) map[string]bool {
	blocked := make(map[string]bool)
	if db == nil || !db.Migrator().HasTable("doc_lifecycle") {
		return blocked
	}
	var lrows []struct {
		KnowledgeID   string     `gorm:"column:knowledge_id"`
		Status        string     `gorm:"column:status"`
		EffectiveFrom *time.Time `gorm:"column:effective_from"`
		EffectiveTo   *time.Time `gorm:"column:effective_to"`
	}
	_ = db.WithContext(ctx).Table("doc_lifecycle").
		Select("knowledge_id, status, effective_from, effective_to").
		Scan(&lrows).Error
	now := time.Now()
	for _, r := range lrows {
		if !isLifecycleRetrievable(r.Status, r.EffectiveFrom, r.EffectiveTo, now) {
			blocked[r.KnowledgeID] = true
		}
	}
	return blocked
}

func isLifecycleRetrievable(status string, effectiveFrom, effectiveTo *time.Time, now time.Time) bool {
	if status != "published" {
		return false
	}
	if effectiveFrom != nil && now.Before(*effectiveFrom) {
		return false
	}
	if effectiveTo != nil && now.After(*effectiveTo) {
		return false
	}
	return true
}

func isLifecycleExpiringSoon(status string, effectiveTo *time.Time, now time.Time, window time.Duration) bool {
	if status != "published" || effectiveTo == nil {
		return false
	}
	if now.After(*effectiveTo) {
		return false
	}
	return effectiveTo.Sub(now) <= window
}

func loadEvalCorpus(ctx context.Context, db *gorm.DB, tid uint64, kbIDs []string) []evalDocChunk {
	out := make([]evalDocChunk, 0)
	if db == nil || !db.Migrator().HasTable("knowledges") {
		return out
	}
	if db.Migrator().HasTable("chunks") {
		q := db.WithContext(ctx).Table("chunks c").
			Joins("JOIN knowledges k ON k.id = c.knowledge_id").
			Where("k.tenant_id = ? AND k.deleted_at IS NULL AND c.deleted_at IS NULL", tid)
		if len(kbIDs) > 0 {
			q = q.Where("k.knowledge_base_id IN ?", kbIDs)
		}
		_ = q.Select("c.knowledge_id AS knowledge_id, k.knowledge_base_id AS knowledge_base_id, k.title AS title, k.file_name AS file_name, c.content AS content").
			Limit(800).Scan(&out).Error
	}
	// 兜底：若某些文档无切片，把标题/文件名也纳入索引
	seen := make(map[string]bool, len(out))
	for _, c := range out {
		seen[c.KnowledgeID] = true
	}
	var docs []evalDocChunk
	dq := db.WithContext(ctx).Table("knowledges").Where("tenant_id = ? AND deleted_at IS NULL", tid)
	if len(kbIDs) > 0 {
		dq = dq.Where("knowledge_base_id IN ?", kbIDs)
	}
	_ = dq.Select("id AS knowledge_id, knowledge_base_id, title, file_name, '' AS content").Limit(200).Scan(&docs).Error
	for _, d := range docs {
		if !seen[d.KnowledgeID] {
			out = append(out, d)
		}
	}
	return out
}

type scoredChunk struct {
	knowledgeID string
	title       string
	content     string
	score       float64
}

func scoreCorpusForQuery(corpus []evalDocChunk, blockedLC map[string]bool, query string, topK int) ([]scoredChunk, int) {
	tokens := tokenizeEvalQuery(query)
	if len(tokens) == 0 {
		return nil, 0
	}
	bestByDoc := make(map[string]scoredChunk)
	blockedHits := 0

	for _, c := range corpus {
		title := strings.TrimSpace(c.Title)
		if title == "" {
			title = strings.TrimSpace(c.FileName)
		}
		if title == "" {
			title = c.KnowledgeID
		}
		lTitle := strings.ToLower(title)
		lContent := strings.ToLower(c.Content)

		matched := 0.0
		for _, tok := range tokens {
			if strings.Contains(lTitle, tok) {
				matched += 1.4
			} else if strings.Contains(lContent, tok) {
				matched += 1.0
			}
		}
		if matched == 0 {
			continue
		}
		norm := matched / float64(len(tokens))
		if norm > 1.0 {
			norm = 1.0
		}
		if norm < 0.22 {
			continue
		}
		if blockedLC[c.KnowledgeID] {
			blockedHits++
			continue
		}
		if prev, exists := bestByDoc[c.KnowledgeID]; !exists || norm > prev.score {
			bestByDoc[c.KnowledgeID] = scoredChunk{
				knowledgeID: c.KnowledgeID,
				title:       title,
				content:     c.Content,
				score:       norm,
			}
		}
	}

	list := make([]scoredChunk, 0, len(bestByDoc))
	for _, v := range bestByDoc {
		list = append(list, v)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].title < list[j].title
	})
	if len(list) > topK {
		list = list[:topK]
	}
	return list, blockedHits
}

var evalStopWords = map[string]bool{
	"请问": true, "什么": true, "怎么": true, "如何": true, "哪些": true, "是否": true,
	"核心": true, "规定": true, "要点": true, "公司": true, "本公司": true, "我们": true,
	"关于": true, "可以": true, "需要": true, "提供": true, "一下": true, "以及": true,
}

func tokenizeEvalQuery(raw string) []string {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	if cleaned == "" {
		return nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0, 16)
	add := func(t string) {
		if len([]rune(t)) < 2 || evalStopWords[t] || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}

	var asciiBuf []rune
	var cjkBuf []rune
	flush := func() {
		if len(asciiBuf) >= 2 {
			add(string(asciiBuf))
		}
		asciiBuf = asciiBuf[:0]
		if len(cjkBuf) >= 2 {
			// 提取中文二元切片以支持精准片段检索
			for i := 0; i+2 <= len(cjkBuf); i++ {
				add(string(cjkBuf[i : i+2]))
			}
		}
		cjkBuf = cjkBuf[:0]
	}
	for _, r := range cleaned {
		switch {
		case unicode.Is(unicode.Han, r):
			if len(asciiBuf) > 0 {
				if len(asciiBuf) >= 2 {
					add(string(asciiBuf))
				}
				asciiBuf = asciiBuf[:0]
			}
			cjkBuf = append(cjkBuf, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if len(cjkBuf) > 0 {
				for i := 0; i+2 <= len(cjkBuf); i++ {
					add(string(cjkBuf[i : i+2]))
				}
				cjkBuf = cjkBuf[:0]
			}
			asciiBuf = append(asciiBuf, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

func extractTopTerms(text string, maxN int) []string {
	toks := tokenizeEvalQuery(text)
	if len(toks) > maxN {
		return toks[:maxN]
	}
	return toks
}

func stripFileExt(name string) string {
	for _, ext := range []string{".markdown", ".md", ".pdf", ".docx", ".doc", ".xlsx", ".xls", ".pptx", ".ppt", ".txt", ".csv"} {
		if strings.HasSuffix(strings.ToLower(name), ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func appendUniqueObs(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func trimRunesObs(s string, maxR int) string {
	clean := strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(clean) <= maxR {
		return clean
	}
	return string([]rune(clean)[:maxR]) + "..."
}
