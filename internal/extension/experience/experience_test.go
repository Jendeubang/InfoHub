package experience

import (
	"context"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	return NewStore(db)
}

func TestExperienceStore_ModeIsolationAndDualRecall(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// 有限排产：成功 + 踩坑反例
	if _, err := s.Record(ctx, 1001, "planner-1", DecisionExperience{
		SourceSystem:   "scm_aps",
		SchedulingMode: ModeFiniteCapacity,
		ScenarioType:   ScenarioBottleneckOverload,
		Outcome:        OutcomeSuccess,
		Title:          "注塑A线超载优先合并同色批次",
		ContextSummary: "A线负载118%，瓶颈在2号注塑机",
		ActionTaken:    "合并同色号订单并安排周六加班4小时",
		LessonLearned:  "减少换模2次，瓶颈负载降至92%，交付零延期",
		Tags:           []string{"瓶颈超载", "换模优化"},
	}); err != nil {
		t.Fatalf("record finite success: %v", err)
	}
	if _, err := s.Record(ctx, 1001, "planner-1", DecisionExperience{
		SourceSystem:   "scm_aps",
		SchedulingMode: ModeFiniteCapacity,
		ScenarioType:   ScenarioBottleneckOverload,
		Outcome:        OutcomePitfall,
		Title:          "盲目跨线转产导致换模损耗超标",
		ContextSummary: "A线超载强行切至老旧C线",
		ActionTaken:    "未校验模具适配性直接跨线转产",
		LessonLearned:  "良率下降6%且换模耗时翻倍，严禁未核验模具转产",
		Tags:           []string{"瓶颈超载", "跨线"},
	}); err != nil {
		t.Fatalf("record finite pitfall: %v", err)
	}

	// 按订单需求排产：急单插单
	if _, err := s.Record(ctx, 1001, "planner-2", DecisionExperience{
		SourceSystem:   "scm_aps",
		SchedulingMode: ModeOrderDriven,
		ScenarioType:   ScenarioUrgentInsertOrder,
		Outcome:        OutcomeSuccess,
		Title:          "大客户急单优先拆单齐套分批交付",
		ContextSummary: "VIP订单插单，欠料1颗非核心包材",
		ActionTaken:    "先排齐套部分50%，其余待次日到料补排",
		LessonLearned:  "避免影响下游产线且保证大客户首批准交",
		Tags:           []string{"急单插单", "齐套"},
	}); err != nil {
		t.Fatalf("record order success: %v", err)
	}

	// 其他租户经验：必须被隔离
	if _, err := s.Record(ctx, 2002, "other", DecisionExperience{
		SchedulingMode: ModeFiniteCapacity,
		ScenarioType:   ScenarioBottleneckOverload,
		Outcome:        OutcomeSuccess,
		Title:          "其他租户保密排产方案",
		LessonLearned:  "不可泄漏",
	}); err != nil {
		t.Fatalf("record tenant 2002: %v", err)
	}

	// 召回有限排产：不应串出 order_driven 或租户 2002 案例。
	resp, err := s.Recall(ctx, 1001, RecallRequest{
		Query:          "注塑瓶颈机台超载怎么办",
		SchedulingMode: ModeFiniteCapacity,
		ScenarioType:   ScenarioBottleneckOverload,
	})
	if err != nil {
		t.Fatalf("recall finite: %v", err)
	}
	if len(resp.SuccessCases) != 1 || len(resp.PitfallCases) != 1 {
		t.Fatalf("expected 1 success + 1 pitfall, got %d / %d", len(resp.SuccessCases), len(resp.PitfallCases))
	}
	if resp.SuccessCases[0].SchedulingMode != ModeFiniteCapacity || resp.PitfallCases[0].SchedulingMode != ModeFiniteCapacity {
		t.Fatalf("mode isolation broken: %+v %+v", resp.SuccessCases, resp.PitfallCases)
	}
	if !strings.Contains(resp.PromptSummary, "可复用成功方案") || !strings.Contains(resp.PromptSummary, "历史踩坑反例") {
		t.Fatalf("unexpected prompt summary: %s", resp.PromptSummary)
	}
}

func TestExperienceStore_IdempotentAndArchive(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	first, err := s.Record(ctx, 1001, "u1", DecisionExperience{
		ExternalID:     "aps-evt-001",
		SchedulingMode: ModeOrderDriven,
		ScenarioType:   ScenarioMaterialShortage,
		Outcome:        OutcomeSuccess,
		Title:          "初版欠料方案",
		LessonLearned:  "先锁库存",
	})
	if err != nil {
		t.Fatalf("record first: %v", err)
	}
	second, err := s.Record(ctx, 1001, "u1", DecisionExperience{
		ExternalID:     "aps-evt-001",
		SchedulingMode: ModeOrderDriven,
		ScenarioType:   ScenarioMaterialShortage,
		Outcome:        OutcomeSuccess,
		Title:          "更新版欠料方案",
		LessonLearned:  "锁库存并通知供应商催料",
	})
	if err != nil {
		t.Fatalf("record second: %v", err)
	}
	if second.ID != first.ID || second.Title != "更新版欠料方案" {
		t.Fatalf("expected idempotent update, got first=%s second=%s title=%s", first.ID, second.ID, second.Title)
	}

	if err := s.UpdateStatus(ctx, 1001, second.ID, StatusArchived); err != nil {
		t.Fatalf("archive: %v", err)
	}
	recalled, err := s.Recall(ctx, 1001, RecallRequest{
		Query:          "欠料方案",
		SchedulingMode: ModeOrderDriven,
	})
	if err != nil {
		t.Fatalf("recall after archive: %v", err)
	}
	if len(recalled.SuccessCases) != 0 {
		t.Fatalf("archived experience must not be recalled, got %+v", recalled.SuccessCases)
	}
}
