package observability

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

const (
	defaultEvalIntervalHours = 168 // 默认每周回归一次
	minEvalIntervalHours     = 1
	maxEvalIntervalHours     = 720
	defaultEvalMinPassRate   = 0.80
	defaultEvalMaxDropDelta  = 0.03
	evalSchedulerLockKey     = int64(748291038481)
)

// EvalRegressionAlert 描述一次定时 RAG 质量回归退化告警事件。
type EvalRegressionAlert struct {
	TenantID      uint64
	SuiteID       string
	SuiteName     string
	RunID         string
	Mode          string
	PassRate      float64
	RecallRate    float64
	MRR           float64
	MinPassRate   float64
	BaselineLabel string
	PassRateDelta float64
	RecallDelta   float64
	Reason        string
}

// EvalRegressionAlertFunc 由容器装配注入（如转发至企业微信运维告警），避免包间循环依赖。
type EvalRegressionAlertFunc func(ctx context.Context, ev EvalRegressionAlert)

// EvalRegressionSchedule 记录单套评测题库的定时自动回归策略与上次执行结果。
type EvalRegressionSchedule struct {
	ID                 string     `json:"id"`
	TenantID           uint64     `json:"tenant_id"`
	SuiteID            string     `json:"suite_id"`
	SuiteName          string     `json:"suite_name,omitempty"`
	Enabled            bool       `json:"enabled"`
	Mode               string     `json:"mode"`
	IntervalHours      int        `json:"interval_hours"`
	MinPassRate        float64    `json:"min_pass_rate"`
	MaxDropDelta       float64    `json:"max_drop_delta"`
	NotifyOnRegression bool       `json:"notify_on_regression"`
	LastRunAt          *time.Time `json:"last_run_at,omitempty"`
	LastRunID          string     `json:"last_run_id,omitempty"`
	LastStatus         string     `json:"last_status,omitempty"` // never | passed | regressed | error
	LastSummary        string     `json:"last_summary,omitempty"`
	NextRunAt          *time.Time `json:"next_run_at,omitempty"`
	UpdatedBy          string     `json:"updated_by,omitempty"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

var (
	evalScheduleTableMu   sync.Mutex
	evalScheduleTableOnce sync.Map
)

func ensureEvalScheduleTable(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database not configured")
	}
	if _, ok := evalScheduleTableOnce.Load(db); ok {
		return nil
	}
	evalScheduleTableMu.Lock()
	defer evalScheduleTableMu.Unlock()
	if _, ok := evalScheduleTableOnce.Load(db); ok {
		return nil
	}
	stmt := `CREATE TABLE IF NOT EXISTS eval_regression_schedules (
		id TEXT PRIMARY KEY,
		tenant_id BIGINT NOT NULL,
		suite_id TEXT NOT NULL,
		enabled BOOLEAN NOT NULL DEFAULT FALSE,
		mode TEXT NOT NULL DEFAULT 'hybrid',
		interval_hours INTEGER NOT NULL DEFAULT 168,
		min_pass_rate DOUBLE PRECISION NOT NULL DEFAULT 0.80,
		max_drop_delta DOUBLE PRECISION NOT NULL DEFAULT 0.03,
		notify_on_regression BOOLEAN NOT NULL DEFAULT TRUE,
		last_run_at TIMESTAMP NULL,
		last_run_id TEXT NOT NULL DEFAULT '',
		last_status TEXT NOT NULL DEFAULT 'never',
		last_summary TEXT NOT NULL DEFAULT '',
		next_run_at TIMESTAMP NULL,
		updated_by TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE (tenant_id, suite_id)
	)`
	if err := db.Exec(stmt).Error; err != nil {
		return fmt.Errorf("ensure eval_regression_schedules: %w", err)
	}
	evalScheduleTableOnce.Store(db, true)
	return nil
}

type evalScheduleRow struct {
	ID                 string     `gorm:"column:id"`
	TenantID           uint64     `gorm:"column:tenant_id"`
	SuiteID            string     `gorm:"column:suite_id"`
	Enabled            bool       `gorm:"column:enabled"`
	Mode               string     `gorm:"column:mode"`
	IntervalHours      int        `gorm:"column:interval_hours"`
	MinPassRate        float64    `gorm:"column:min_pass_rate"`
	MaxDropDelta       float64    `gorm:"column:max_drop_delta"`
	NotifyOnRegression bool       `gorm:"column:notify_on_regression"`
	LastRunAt          *time.Time `gorm:"column:last_run_at"`
	LastRunID          string     `gorm:"column:last_run_id"`
	LastStatus         string     `gorm:"column:last_status"`
	LastSummary        string     `gorm:"column:last_summary"`
	NextRunAt          *time.Time `gorm:"column:next_run_at"`
	UpdatedBy          string     `gorm:"column:updated_by"`
	UpdatedAt          time.Time  `gorm:"column:updated_at"`
}

func (r evalScheduleRow) toModel(suiteNames map[string]string) EvalRegressionSchedule {
	return EvalRegressionSchedule{
		ID:                 r.ID,
		TenantID:           r.TenantID,
		SuiteID:            r.SuiteID,
		SuiteName:          suiteNames[r.SuiteID],
		Enabled:            r.Enabled,
		Mode:               r.Mode,
		IntervalHours:      r.IntervalHours,
		MinPassRate:        r.MinPassRate,
		MaxDropDelta:       r.MaxDropDelta,
		NotifyOnRegression: r.NotifyOnRegression,
		LastRunAt:          r.LastRunAt,
		LastRunID:          r.LastRunID,
		LastStatus:         r.LastStatus,
		LastSummary:        r.LastSummary,
		NextRunAt:          r.NextRunAt,
		UpdatedBy:          r.UpdatedBy,
		UpdatedAt:          r.UpdatedAt,
	}
}

type upsertEvalScheduleBody struct {
	SuiteID            string   `json:"suite_id" binding:"required"`
	Enabled            bool     `json:"enabled"`
	Mode               string   `json:"mode"`
	IntervalHours      int      `json:"interval_hours"`
	MinPassRate        *float64 `json:"min_pass_rate"`
	MaxDropDelta       *float64 `json:"max_drop_delta"`
	NotifyOnRegression *bool    `json:"notify_on_regression"`
}

func clampScheduleParams(body upsertEvalScheduleBody) (mode string, interval int, minPass float64, maxDrop float64, notify bool) {
	mode = strings.ToLower(strings.TrimSpace(body.Mode))
	if mode != EvalModeLexical {
		mode = EvalModeHybrid
	}
	interval = body.IntervalHours
	if interval <= 0 {
		interval = defaultEvalIntervalHours
	}
	if interval < minEvalIntervalHours {
		interval = minEvalIntervalHours
	}
	if interval > maxEvalIntervalHours {
		interval = maxEvalIntervalHours
	}
	minPass = defaultEvalMinPassRate
	if body.MinPassRate != nil {
		minPass = *body.MinPassRate
	}
	if minPass < 0 {
		minPass = 0
	}
	if minPass > 1 {
		minPass = 1
	}
	maxDrop = defaultEvalMaxDropDelta
	if body.MaxDropDelta != nil {
		maxDrop = *body.MaxDropDelta
	}
	if maxDrop < 0.005 {
		maxDrop = 0.005
	}
	if maxDrop > 0.5 {
		maxDrop = 0.5
	}
	notify = true
	if body.NotifyOnRegression != nil {
		notify = *body.NotifyOnRegression
	}
	return mode, interval, round4(minPass), round4(maxDrop), notify
}

// ListEvalSchedules GET /api/v1/ext/observability/eval/schedules
func (h *Handler) ListEvalSchedules(c *gin.Context) {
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
	if err := ensureEvalScheduleTable(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	list, err := listEvalSchedulesDB(c.Request.Context(), db, tid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": list})
}

func listEvalSchedulesDB(ctx context.Context, db *gorm.DB, tid uint64) ([]EvalRegressionSchedule, error) {
	var rows []evalScheduleRow
	if err := db.WithContext(ctx).Table("eval_regression_schedules").
		Where("tenant_id = ?", tid).
		Order("updated_at DESC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	suiteNames := map[string]string{}
	if suites, err := listEvalSuitesDB(ctx, db, tid); err == nil {
		for _, s := range suites {
			suiteNames[s.ID] = s.Name
		}
	}
	out := make([]EvalRegressionSchedule, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.toModel(suiteNames))
	}
	return out, nil
}

// UpsertEvalSchedule PUT /api/v1/ext/observability/eval/schedules
func (h *Handler) UpsertEvalSchedule(c *gin.Context) {
	tid, ok := resolveTenantRequired(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "tenant required"})
		return
	}
	var body upsertEvalScheduleBody
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.SuiteID) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "suite_id 不能为空"})
		return
	}
	db := h.evalDB()
	if err := ensureEvalTables(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	if err := ensureEvalScheduleTable(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	actor, _ := types.UserIDFromContext(c.Request.Context())
	sched, err := upsertEvalScheduleDB(c.Request.Context(), db, tid, actor, body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": sched})
}

func upsertEvalScheduleDB(ctx context.Context, db *gorm.DB, tid uint64, actor string, body upsertEvalScheduleBody) (*EvalRegressionSchedule, error) {
	suiteID := strings.TrimSpace(body.SuiteID)
	var suiteCnt int64
	if err := db.WithContext(ctx).Table("eval_benchmark_suites").
		Where("id = ? AND tenant_id = ?", suiteID, tid).Count(&suiteCnt).Error; err != nil {
		return nil, err
	}
	if suiteCnt == 0 {
		return nil, fmt.Errorf("未找到当前租户下的评测题库 %s", suiteID)
	}

	mode, interval, minPass, maxDrop, notify := clampScheduleParams(body)
	now := time.Now().UTC()
	var nextRun *time.Time
	if body.Enabled {
		t := now.Add(time.Duration(interval) * time.Hour)
		nextRun = &t
	}

	var existing evalScheduleRow
	err := db.WithContext(ctx).Table("eval_regression_schedules").
		Where("tenant_id = ? AND suite_id = ?", tid, suiteID).
		Limit(1).Scan(&existing).Error
	if err != nil {
		return nil, err
	}
	id := existing.ID
	if id == "" {
		id = "sched-" + uuid.New().String()[:8]
		rec := map[string]any{
			"id":                   id,
			"tenant_id":            tid,
			"suite_id":             suiteID,
			"enabled":              body.Enabled,
			"mode":                 mode,
			"interval_hours":       interval,
			"min_pass_rate":        minPass,
			"max_drop_delta":       maxDrop,
			"notify_on_regression": notify,
			"last_status":          "never",
			"next_run_at":          nextRun,
			"updated_by":           actor,
			"updated_at":           now,
		}
		if err := db.WithContext(ctx).Table("eval_regression_schedules").Create(&rec).Error; err != nil {
			return nil, err
		}
	} else {
		updates := map[string]any{
			"enabled":              body.Enabled,
			"mode":                 mode,
			"interval_hours":       interval,
			"min_pass_rate":        minPass,
			"max_drop_delta":       maxDrop,
			"notify_on_regression": notify,
			"next_run_at":          nextRun,
			"updated_by":           actor,
			"updated_at":           now,
		}
		if err := db.WithContext(ctx).Table("eval_regression_schedules").
			Where("id = ? AND tenant_id = ?", id, tid).Updates(updates).Error; err != nil {
			return nil, err
		}
	}

	var refreshed evalScheduleRow
	_ = db.WithContext(ctx).Table("eval_regression_schedules").
		Where("id = ? AND tenant_id = ?", id, tid).Limit(1).Scan(&refreshed).Error
	suiteNames := map[string]string{}
	if suites, sErr := listEvalSuitesDB(ctx, db, tid); sErr == nil {
		for _, s := range suites {
			suiteNames[s.ID] = s.Name
		}
	}
	out := refreshed.toModel(suiteNames)
	return &out, nil
}

// TriggerEvalSchedule POST /api/v1/ext/observability/eval/schedules/:id/trigger
func (h *Handler) TriggerEvalSchedule(c *gin.Context) {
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
	if err := ensureEvalScheduleTable(db); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	actor, _ := types.UserIDFromContext(c.Request.Context())
	run, regressed, err := TriggerEvalScheduleNow(
		c.Request.Context(), db, tid, c.Param("id"), actor, h.searcher, h.alertFn,
	)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"run":       run,
			"regressed": regressed,
		},
	})
}

// TriggerEvalScheduleNow 立即执行指定租户的一条回归策略并回写状态与触发退化告警。
func TriggerEvalScheduleNow(
	ctx context.Context,
	db *gorm.DB,
	tid uint64,
	scheduleID string,
	actor string,
	searcher EvalHybridSearcher,
	alertFn EvalRegressionAlertFunc,
) (*EvalRun, bool, error) {
	var row evalScheduleRow
	if err := db.WithContext(ctx).Table("eval_regression_schedules").
		Where("id = ? AND tenant_id = ?", scheduleID, tid).
		Limit(1).Scan(&row).Error; err != nil {
		return nil, false, err
	}
	if row.ID == "" {
		return nil, false, fmt.Errorf("未找到回归策略 %s", scheduleID)
	}
	if strings.TrimSpace(actor) == "" {
		actor = "system:eval-scheduler"
	}
	return runSingleEvalSchedule(ctx, db, row, actor, searcher, alertFn)
}

// RunDueEvalSchedulesOnce 扫描并执行所有已到期的定时 RAG 回归策略，返回 (executed, regressed)。
func RunDueEvalSchedulesOnce(
	ctx context.Context,
	db *gorm.DB,
	searcher EvalHybridSearcher,
	alertFn EvalRegressionAlertFunc,
) (int, int) {
	if db == nil {
		return 0, 0
	}
	if err := ensureEvalTables(db); err != nil {
		logger.Warnf(ctx, "[InfoHub][EvalScheduler] ensure eval tables failed: %v", err)
		return 0, 0
	}
	if err := ensureEvalScheduleTable(db); err != nil {
		logger.Warnf(ctx, "[InfoHub][EvalScheduler] ensure schedule table failed: %v", err)
		return 0, 0
	}

	if db.Dialector.Name() == "postgres" {
		var acquired bool
		if err := db.WithContext(ctx).Raw("SELECT pg_try_advisory_lock(?)", evalSchedulerLockKey).Scan(&acquired).Error; err != nil || !acquired {
			return 0, 0
		}
		defer func() { _ = db.Exec("SELECT pg_advisory_unlock(?)", evalSchedulerLockKey).Error }()
	}

	now := time.Now().UTC()
	var due []evalScheduleRow
	if err := db.WithContext(ctx).Table("eval_regression_schedules").
		Where("enabled = ? AND (next_run_at IS NULL OR next_run_at <= ?)", true, now).
		Order("updated_at ASC").
		Limit(20).
		Scan(&due).Error; err != nil {
		logger.Warnf(ctx, "[InfoHub][EvalScheduler] query due schedules failed: %v", err)
		return 0, 0
	}

	executed, regressed := 0, 0
	for _, s := range due {
		_, isRegressed, err := runSingleEvalSchedule(ctx, db, s, "system:eval-scheduler", searcher, alertFn)
		if err != nil {
			logger.Warnf(ctx, "[InfoHub][EvalScheduler] run schedule=%s suite=%s failed: %v", s.ID, s.SuiteID, err)
			continue
		}
		executed++
		if isRegressed {
			regressed++
		}
	}
	return executed, regressed
}

func runSingleEvalSchedule(
	ctx context.Context,
	db *gorm.DB,
	s evalScheduleRow,
	actor string,
	searcher EvalHybridSearcher,
	alertFn EvalRegressionAlertFunc,
) (*EvalRun, bool, error) {
	now := time.Now().UTC()
	interval := s.IntervalHours
	if interval <= 0 {
		interval = defaultEvalIntervalHours
	}
	nextRun := now.Add(time.Duration(interval) * time.Hour)
	tagLabel := fmt.Sprintf("定时回归-%s", now.In(shanghaiLocation()).Format("01-02 15:04"))

	run, err := executeEvalSuiteDBWithSearcher(ctx, db, s.TenantID, s.SuiteID, tagLabel, s.Mode, actor, searcher)
	if err != nil {
		_ = db.WithContext(ctx).Table("eval_regression_schedules").
			Where("id = ?", s.ID).
			Updates(map[string]any{
				"last_run_at":  now,
				"last_status":  "error",
				"last_summary": trimRunesObs(err.Error(), 180),
				"next_run_at":  nextRun,
				"updated_at":   now,
			}).Error
		return nil, false, err
	}

	reasons := make([]string, 0, 3)
	if run.PassRate < s.MinPassRate {
		reasons = append(reasons, fmt.Sprintf("通过率 %.1f%% 低于红线 %.1f%%", run.PassRate*100, s.MinPassRate*100))
	}
	if run.Delta != nil {
		if run.Delta.PassRateDelta <= -s.MaxDropDelta {
			reasons = append(reasons, fmt.Sprintf("较基线通过率下跌 %.1f%%", -run.Delta.PassRateDelta*100))
		}
		if run.Delta.RecallDelta <= -s.MaxDropDelta {
			reasons = append(reasons, fmt.Sprintf("较基线召回率下跌 %.1f%%", -run.Delta.RecallDelta*100))
		}
		if run.Delta.RegressionDetected && len(reasons) == 0 {
			reasons = append(reasons, "基线回归对比标记为退化")
		}
	}
	regressed := len(reasons) > 0
	status := "passed"
	if regressed {
		status = "regressed"
	}
	summary := fmt.Sprintf("通过率 %.1f%% / 召回率 %.1f%% / MRR %.3f（%s）", run.PassRate*100, run.RecallRate*100, run.MRR, run.Mode)
	if regressed {
		summary = strings.Join(reasons, "；") + " | " + summary
	}

	_ = db.WithContext(ctx).Table("eval_regression_schedules").
		Where("id = ?", s.ID).
		Updates(map[string]any{
			"last_run_at":  now,
			"last_run_id":  run.ID,
			"last_status":  status,
			"last_summary": trimRunesObs(summary, 240),
			"next_run_at":  nextRun,
			"updated_at":   now,
		}).Error

	if regressed && s.NotifyOnRegression && alertFn != nil {
		ev := EvalRegressionAlert{
			TenantID:    s.TenantID,
			SuiteID:     s.SuiteID,
			SuiteName:   run.SuiteName,
			RunID:       run.ID,
			Mode:        run.Mode,
			PassRate:    run.PassRate,
			RecallRate:  run.RecallRate,
			MRR:         run.MRR,
			MinPassRate: s.MinPassRate,
			Reason:      strings.Join(reasons, "；"),
		}
		if run.Delta != nil {
			ev.BaselineLabel = run.Delta.BaselineLabel
			ev.PassRateDelta = run.Delta.PassRateDelta
			ev.RecallDelta = run.Delta.RecallDelta
		}
		alertFn(ctx, ev)
	}

	return run, regressed, nil
}

// StartEvalRegressionLoop 启动后台 RAG 质量定时回归循环（启动 2 分钟后首次检查，之后每 30 分钟检查到期策略）。
func (h *Handler) StartEvalRegressionLoop(ctx context.Context) {
	if h == nil || h.store == nil || h.store.db == nil {
		return
	}
	go func() {
		timer := time.NewTimer(2 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				executed, regressed := RunDueEvalSchedulesOnce(ctx, h.store.db, h.searcher, h.alertFn)
				if executed > 0 {
					logger.Infof(ctx, "[InfoHub][EvalScheduler] finished due suites=%d regressed=%d", executed, regressed)
				}
				timer.Reset(30 * time.Minute)
			}
		}
	}()
}

func shanghaiLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}
