package semantic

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

func TestSemanticStore_TenantIsolationAndOverride(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// 租户 1001 覆盖毛利率口径并新增自定义指标。
	updated, err := s.UpsertMetric(ctx, 1001, "admin-a", MetricDef{
		MetricKey:   "gross_margin",
		DisplayName: "毛利率（含税口径）",
		Domain:      DomainCockpit,
		Aliases:     []string{"含税毛利"},
		Formula:     "(含税销售收入 - 材料成本 - 制造费用) / 含税销售收入",
		Caveats:     "租户1001专用口径",
	})
	if err != nil {
		t.Fatalf("upsert override: %v", err)
	}
	if updated.IsBuiltin || updated.Version != 1 {
		t.Fatalf("unexpected override result: %+v", updated)
	}

	if _, err := s.UpsertMetric(ctx, 1001, "admin-a", MetricDef{
		MetricKey:   "scrap_cost",
		DisplayName: "报废成本率",
		Domain:      DomainFiniteCapacity,
		Formula:     "报废金额 / 总产值",
	}); err != nil {
		t.Fatalf("upsert custom: %v", err)
	}

	// 租户 1001 可见覆盖后的毛利率与自定义报废成本率。
	m1, err := s.ListMetrics(ctx, 1001, "")
	if err != nil {
		t.Fatalf("list 1001: %v", err)
	}
	foundCustom := false
	foundOverride := false
	for _, m := range m1 {
		if m.MetricKey == "scrap_cost" {
			foundCustom = true
		}
		if m.MetricKey == "gross_margin" && strings.Contains(m.DisplayName, "含税口径") {
			foundOverride = true
		}
	}
	if !foundCustom || !foundOverride {
		t.Fatalf("expected override and custom metric for tenant 1001, got %+v", m1)
	}

	// 租户 2002 看不到租户 1001 的覆盖与自定义项。
	m2, err := s.ListMetrics(ctx, 2002, "")
	if err != nil {
		t.Fatalf("list 2002: %v", err)
	}
	for _, m := range m2 {
		if m.MetricKey == "scrap_cost" {
			t.Fatalf("tenant isolation violated: tenant 2002 saw scrap_cost")
		}
		if m.MetricKey == "gross_margin" && !m.IsBuiltin {
			t.Fatalf("tenant isolation violated: tenant 2002 saw overridden gross_margin")
		}
	}

	// 删除覆盖项后恢复内置默认。
	if err := s.DeleteMetric(ctx, 1001, updated.ID); err != nil {
		t.Fatalf("delete override: %v", err)
	}
	m1After, _ := s.ListMetrics(ctx, 1001, DomainCockpit)
	for _, m := range m1After {
		if m.MetricKey == "gross_margin" && !m.IsBuiltin {
			t.Fatalf("expected builtin gross_margin restored after delete")
		}
	}
}

func TestBuildRewriteContext_CockpitAndScheduling(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// 1. 经营驾驶舱问数：毛利拖累 -> 命中 gross_margin + 五层模板。
	cockpitResp, err := s.BuildRewriteContext(ctx, 1001, RewriteContextRequest{
		Query: "10月毛利为什么拖累业绩不达标？",
	})
	if err != nil {
		t.Fatalf("cockpit context: %v", err)
	}
	if cockpitResp.Domain != DomainCockpit {
		t.Fatalf("domain = %q, want cockpit", cockpitResp.Domain)
	}
	hasGrossMargin := false
	hasAchievement := false
	for _, m := range cockpitResp.MatchedMetrics {
		if m.MetricKey == "gross_margin" {
			hasGrossMargin = true
		}
		if m.MetricKey == "sales_achievement_rate" {
			hasAchievement = true
		}
	}
	if !hasGrossMargin || !hasAchievement {
		t.Fatalf("expected both gross_margin and sales_achievement_rate matched, got %+v", cockpitResp.MatchedMetrics)
	}
	if cockpitResp.AnswerTemplate == nil || cockpitResp.AnswerTemplate.TemplateKey != "cockpit_five_layer" {
		t.Fatalf("expected cockpit_five_layer template, got %+v", cockpitResp.AnswerTemplate)
	}
	if !strings.Contains(cockpitResp.ConstraintPrompt, "材料成本") || !strings.Contains(cockpitResp.ConstraintPrompt, "结论先行") {
		t.Fatalf("constraint prompt missing expected rules: %s", cockpitResp.ConstraintPrompt)
	}

	// 2. 有限排产：瓶颈机台超载 -> 命中 bottleneck_load_rate + 排产推演模板。
	finiteResp, err := s.BuildRewriteContext(ctx, 1001, RewriteContextRequest{
		Query: "瓶颈机台超载了怎么调整有限排产？",
	})
	if err != nil {
		t.Fatalf("finite context: %v", err)
	}
	if finiteResp.Domain != DomainFiniteCapacity {
		t.Fatalf("domain = %q, want finite_capacity", finiteResp.Domain)
	}
	if len(finiteResp.MatchedMetrics) == 0 || finiteResp.MatchedMetrics[0].MetricKey != "bottleneck_load_rate" {
		t.Fatalf("expected bottleneck_load_rate matched first, got %+v", finiteResp.MatchedMetrics)
	}
	if finiteResp.AnswerTemplate == nil || finiteResp.AnswerTemplate.TemplateKey != "aps_scenario_compare" {
		t.Fatalf("expected aps_scenario_compare template, got %+v", finiteResp.AnswerTemplate)
	}

	// 3. 按订单需求排产：急单插单与欠料 -> 命中 net_requirement / material_kitting_rate + order_driven_compare。
	orderResp, err := s.BuildRewriteContext(ctx, 1001, RewriteContextRequest{
		Query:  "大客户急单插单导致欠料不齐套，净需求怎么重排？",
		Domain: DomainOrderDriven,
	})
	if err != nil {
		t.Fatalf("order context: %v", err)
	}
	if orderResp.AnswerTemplate == nil || orderResp.AnswerTemplate.TemplateKey != "order_driven_compare" {
		t.Fatalf("expected order_driven_compare template, got %+v", orderResp.AnswerTemplate)
	}
}
