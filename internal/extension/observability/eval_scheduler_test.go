package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestEvalScheduler_CRUDDueRunAndRegressionAlert(t *testing.T) {
	db := setupEvalTestDB(t)
	ctx := context.Background()
	if err := ensureEvalTables(db); err != nil {
		t.Fatalf("ensureEvalTables: %v", err)
	}
	if err := ensureEvalScheduleTable(db); err != nil {
		t.Fatalf("ensureEvalScheduleTable: %v", err)
	}

	suite, err := saveEvalSuiteDB(ctx, db, 10000, "admin", saveEvalSuiteBody{
		Name: "定时回归测试题库",
		Cases: []EvalCase{
			{
				ID:               "Q01",
				Question:         "2026差旅报销住宿上限和餐饮补贴是多少？",
				ExpectedDoc:      "2026差旅报销制度",
				ExpectedKeywords: []string{"600", "120"},
			},
		},
	})
	if err != nil {
		t.Fatalf("save suite: %v", err)
	}

	// 1. 创建启用中的策略（周期 24h，阈值 80%）
	minPass := 0.8
	notify := true
	sched, err := upsertEvalScheduleDB(ctx, db, 10000, "admin", upsertEvalScheduleBody{
		SuiteID:            suite.ID,
		Enabled:            true,
		Mode:               EvalModeLexical,
		IntervalHours:      24,
		MinPassRate:        &minPass,
		NotifyOnRegression: &notify,
	})
	if err != nil {
		t.Fatalf("upsert schedule: %v", err)
	}
	if !sched.Enabled || sched.IntervalHours != 24 || sched.NextRunAt == nil {
		t.Fatalf("unexpected schedule: %+v", sched)
	}

	// 2. 未到期时不重复触发
	var alerts []EvalRegressionAlert
	alertFn := func(_ context.Context, ev EvalRegressionAlert) {
		alerts = append(alerts, ev)
	}
	ex0, reg0 := RunDueEvalSchedulesOnce(ctx, db, nil, alertFn)
	if ex0 != 0 || reg0 != 0 {
		t.Fatalf("expected 0 due schedules before next_run_at, got ex=%d reg=%d", ex0, reg0)
	}

	// 3. 人工把 next_run_at 拨到过去，模拟到期自动运行（正常通过不告警）
	past := time.Now().UTC().Add(-1 * time.Hour)
	if err := db.Exec(`UPDATE eval_regression_schedules SET next_run_at = ? WHERE id = ?`, past, sched.ID).Error; err != nil {
		t.Fatalf("update next_run_at: %v", err)
	}
	ex1, reg1 := RunDueEvalSchedulesOnce(ctx, db, nil, alertFn)
	if ex1 != 1 || reg1 != 0 || len(alerts) != 0 {
		t.Fatalf("expected 1 passed schedule and 0 alerts, got ex=%d reg=%d alerts=%d", ex1, reg1, len(alerts))
	}

	// 4. 删除核心证据切片，模拟质量退化 -> 应触发退化状态与告警回调
	if err := db.Exec(`DELETE FROM chunks WHERE id = 'c1'`).Error; err != nil {
		t.Fatalf("delete chunk: %v", err)
	}
	if err := db.Exec(`UPDATE eval_regression_schedules SET next_run_at = ? WHERE id = ?`, past, sched.ID).Error; err != nil {
		t.Fatalf("update next_run_at 2: %v", err)
	}
	ex2, reg2 := RunDueEvalSchedulesOnce(ctx, db, nil, alertFn)
	if ex2 != 1 || reg2 != 1 || len(alerts) != 1 {
		t.Fatalf("expected regression alert on drop, got ex=%d reg=%d alerts=%d", ex2, reg2, len(alerts))
	}
	if alerts[0].PassRate != 0 || alerts[0].BaselineLabel == "" {
		t.Fatalf("unexpected alert payload: %+v", alerts[0])
	}

	// 5. 验证列表回显状态为 regressed
	list, err := listEvalSchedulesDB(ctx, db, 10000)
	if err != nil || len(list) != 1 || list[0].LastStatus != "regressed" {
		t.Fatalf("expected regressed schedule in list, got %+v err=%v", list, err)
	}
}

type stubObsGuards struct{}

func (stubObsGuards) Viewer() gin.HandlerFunc      { return func(c *gin.Context) { c.Next() } }
func (stubObsGuards) Admin() gin.HandlerFunc       { return func(c *gin.Context) { c.Next() } }
func (stubObsGuards) SystemAdmin() gin.HandlerFunc { return func(c *gin.Context) { c.Next() } }

func TestEvalScheduler_HTTPAndTenantIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEvalTestDB(t)
	_ = ensureEvalTables(db)
	_ = ensureEvalScheduleTable(db)

	suite, err := saveEvalSuiteDB(context.Background(), db, 10000, "admin", saveEvalSuiteBody{
		Name:  "租户A题库",
		Cases: []EvalCase{{ID: "Q1", Question: "火星怎么报销？", ExpectRefusal: true}},
	})
	if err != nil {
		t.Fatalf("save suite: %v", err)
	}

	store := NewStoreWithDB(db)
	h := NewHandler(store)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := c.Request.Context()
		if c.GetHeader("X-Tenant") == "10000" {
			ctx = context.WithValue(ctx, types.TenantIDContextKey, uint64(10000))
		} else if c.GetHeader("X-Tenant") == "20000" {
			ctx = context.WithValue(ctx, types.TenantIDContextKey, uint64(20000))
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	RegisterRoutes(r.Group("/api/v1"), h, stubObsGuards{})

	// 租户 20000 尝试给租户 10000 的题库配置策略必须被拒绝
	bodyCross, _ := json.Marshal(map[string]any{"suite_id": suite.ID, "enabled": true, "interval_hours": 168})
	wCross := httptest.NewRecorder()
	reqCross := httptest.NewRequest(http.MethodPut, "/api/v1/ext/observability/eval/schedules", bytes.NewReader(bodyCross))
	reqCross.Header.Set("Content-Type", "application/json")
	reqCross.Header.Set("X-Tenant", "20000")
	r.ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on cross-tenant suite_id, got %d body=%s", wCross.Code, wCross.Body.String())
	}

	// 租户 10000 正常创建并立即演练触发
	wPut := httptest.NewRecorder()
	reqPut := httptest.NewRequest(http.MethodPut, "/api/v1/ext/observability/eval/schedules", bytes.NewReader(bodyCross))
	reqPut.Header.Set("Content-Type", "application/json")
	reqPut.Header.Set("X-Tenant", "10000")
	r.ServeHTTP(wPut, reqPut)
	if wPut.Code != http.StatusOK {
		t.Fatalf("expected 200 upsert, got %d body=%s", wPut.Code, wPut.Body.String())
	}
	var putResp struct {
		Success bool                   `json:"success"`
		Data    EvalRegressionSchedule `json:"data"`
	}
	if err := json.Unmarshal(wPut.Body.Bytes(), &putResp); err != nil || putResp.Data.ID == "" {
		t.Fatalf("invalid upsert resp: %s", wPut.Body.String())
	}

	wTrig := httptest.NewRecorder()
	reqTrig := httptest.NewRequest(http.MethodPost, "/api/v1/ext/observability/eval/schedules/"+putResp.Data.ID+"/trigger", nil)
	reqTrig.Header.Set("X-Tenant", "10000")
	r.ServeHTTP(wTrig, reqTrig)
	if wTrig.Code != http.StatusOK {
		t.Fatalf("expected 200 trigger, got %d body=%s", wTrig.Code, wTrig.Body.String())
	}
}
