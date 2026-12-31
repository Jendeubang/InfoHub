package semantic

import "time"

const (
	DomainCockpit        = "cockpit"
	DomainFiniteCapacity = "finite_capacity"
	DomainOrderDriven    = "order_driven"
	DomainGeneral        = "general"
)

// MetricDef 描述一条租户级业务指标与计算口径。
type MetricDef struct {
	ID          string    `json:"id"`
	TenantID    uint64    `json:"tenant_id"`
	MetricKey   string    `json:"metric_key"`
	DisplayName string    `json:"display_name"`
	Domain      string    `json:"domain"`
	Aliases     []string  `json:"aliases"`
	Formula     string    `json:"formula"`
	Dimensions  []string  `json:"dimensions"`
	TableHint   string    `json:"table_hint,omitempty"`
	Caveats     string    `json:"caveats,omitempty"`
	Version     int       `json:"version"`
	IsBuiltin   bool      `json:"is_builtin"`
	UpdatedBy   string    `json:"updated_by,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AnswerTemplate 描述给下游 Agent 约束输出的标准化回答模板。
type AnswerTemplate struct {
	ID             string    `json:"id"`
	TenantID       uint64    `json:"tenant_id"`
	TemplateKey    string    `json:"template_key"`
	Name           string    `json:"name"`
	Domain         string    `json:"domain"`
	Sections       []string  `json:"sections"`
	PromptSpec     string    `json:"prompt_spec"`
	ForbiddenRules string    `json:"forbidden_rules,omitempty"`
	IsDefault      bool      `json:"is_default"`
	IsBuiltin      bool      `json:"is_builtin"`
	UpdatedBy      string    `json:"updated_by,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// HotQuestion 描述管理者/排产员高频决策问题清单条目。
type HotQuestion struct {
	ID              string    `json:"id"`
	TenantID        uint64    `json:"tenant_id"`
	Domain          string    `json:"domain"`
	Question        string    `json:"question"`
	CanonicalIntent string    `json:"canonical_intent,omitempty"`
	MetricKeys      []string  `json:"metric_keys"`
	TemplateKey     string    `json:"template_key,omitempty"`
	SortOrder       int       `json:"sort_order"`
	Enabled         bool      `json:"enabled"`
	IsBuiltin       bool      `json:"is_builtin"`
	UpdatedBy       string    `json:"updated_by,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// RewriteContextRequest 是 Query 改写与口径约束上下文接口的入参。
type RewriteContextRequest struct {
	Query  string `json:"query"`
	Domain string `json:"domain,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// RewriteContextResponse 返回可直接注入下游大模型/Agent 的确定性业务语义上下文。
type RewriteContextResponse struct {
	OriginalQuery    string          `json:"original_query"`
	Domain           string          `json:"domain"`
	ExpandedTerms    []string        `json:"expanded_terms"`
	MatchedMetrics   []MetricDef     `json:"matched_metrics"`
	MatchedQuestions []HotQuestion   `json:"matched_questions"`
	AnswerTemplate   *AnswerTemplate `json:"answer_template,omitempty"`
	ConstraintPrompt string          `json:"constraint_prompt"`
}

func normalizeDomain(raw string) string {
	switch raw {
	case DomainCockpit, DomainFiniteCapacity, DomainOrderDriven, DomainGeneral:
		return raw
	default:
		return ""
	}
}

// BuiltinMetrics 返回开箱预置的经营驾驶舱与两类排产（有限排产 / 按订单需求排产）核心口径。
func BuiltinMetrics() []MetricDef {
	return []MetricDef{
		{
			ID:          "builtin:gross_margin",
			MetricKey:   "gross_margin",
			DisplayName: "毛利率",
			Domain:      DomainCockpit,
			Aliases:     []string{"毛利", "综合毛利", "利润率", "拖累毛利"},
			Formula:     "(销售收入 - 材料成本 - 制造费用 - 直接人工) / 销售收入 × 100%",
			Dimensions:  []string{"客户", "工厂", "产品线", "月份"},
			TableHint:   "dm_sales_profit_monthly / v_gross_margin_detail",
			Caveats:     "严禁遗漏材料成本与制造费用分项；拖累金额为负值需标红提示，避免红绿方向反转。",
			Version:     1,
			IsBuiltin:   true,
		},
		{
			ID:          "builtin:sales_achievement_rate",
			MetricKey:   "sales_achievement_rate",
			DisplayName: "业绩达成率",
			Domain:      DomainCockpit,
			Aliases:     []string{"达成率", "销售达成", "目标完成率", "业绩不达标"},
			Formula:     "实际销售额 / 目标销售额 × 100%",
			Dimensions:  []string{"销售团队", "客户", "产品线", "月份"},
			TableHint:   "dm_sales_target_actual",
			Caveats:     "输出达成率时必须同时给出实际值、目标值、差额缺口与同比/环比。",
			Version:     1,
			IsBuiltin:   true,
		},
		{
			ID:          "builtin:bottleneck_load_rate",
			MetricKey:   "bottleneck_load_rate",
			DisplayName: "瓶颈工序负载率",
			Domain:      DomainFiniteCapacity,
			Aliases:     []string{"瓶颈负载", "机台负载", "产能负荷", "超载", "堵单"},
			Formula:     "瓶颈设备计划排产工时 / 可用有效产能工时 × 100%",
			Dimensions:  []string{"工厂", "车间", "产线", "瓶颈机台", "班次"},
			TableHint:   "aps_capacity_load_daily",
			Caveats:     "负载率超过 95% 触发有限排产超载预警，需对比加班、跨线转产与外协方案影响。",
			Version:     1,
			IsBuiltin:   true,
		},
		{
			ID:          "builtin:equipment_oee",
			MetricKey:   "equipment_oee",
			DisplayName: "设备综合效率 OEE",
			Domain:      DomainFiniteCapacity,
			Aliases:     []string{"OEE", "开机效率", "稼动率", "设备效率"},
			Formula:     "时间开动率 × 性能开动率 × 良品率",
			Dimensions:  []string{"车间", "产线", "设备", "班次"},
			TableHint:   "mes_equipment_oee_daily",
			Caveats:     "换型换模损耗需单独拆分，优先评估合并同规格批次降低非计划停机。",
			Version:     1,
			IsBuiltin:   true,
		},
		{
			ID:          "builtin:net_requirement",
			MetricKey:   "net_requirement",
			DisplayName: "订单净需求",
			Domain:      DomainOrderDriven,
			Aliases:     []string{"净需求", "MRP缺口", "待排产量", "需求重排"},
			Formula:     "毛需求 - 可用库存 - 在途采购量 + 安全库存",
			Dimensions:  []string{"订单号", "客户", "物料编码", "交期"},
			TableHint:   "mrp_net_requirement_snapshot",
			Caveats:     "计算前必须锁定最新实时可用库存与已审批在途单，避免重复排产或超量采购。",
			Version:     1,
			IsBuiltin:   true,
		},
		{
			ID:          "builtin:material_kitting_rate",
			MetricKey:   "material_kitting_rate",
			DisplayName: "订单齐套率",
			Domain:      DomainOrderDriven,
			Aliases:     []string{"齐套率", "齐套料", "欠料", "缺料"},
			Formula:     "已齐套 BOM 子件数 / 订单所需总 BOM 子件数 × 100%",
			Dimensions:  []string{"客户", "订单号", "物料编码", "供应商"},
			TableHint:   "scm_order_kitting_status",
			Caveats:     "关键长交期物料未齐套时不得直接下达产线开工，需优先提示替代料或拆单分批。",
			Version:     1,
			IsBuiltin:   true,
		},
	}
}

// BuiltinTemplates 返回预置的经营驾驶舱五层模板与排产多版推演对比模板。
func BuiltinTemplates() []AnswerTemplate {
	return []AnswerTemplate{
		{
			ID:          "builtin:cockpit_five_layer",
			TemplateKey: "cockpit_five_layer",
			Name:        "经营驾驶舱五层决策模板",
			Domain:      DomainCockpit,
			Sections:    []string{"1. 结论先行", "2. 关键指标", "3. 原因拆解", "4. 行动建议", "5. 后续追踪"},
			PromptSpec:  "请严格按五层结构输出：①结论先行（一句给出达成/缺口/趋势判断）；②关键指标（实际值、目标值、同比/环比、差额）；③原因拆解（按客户/工厂/产品线归因，列明Top正负贡献）；④行动建议（具体责任角色与动作）；⑤后续追踪（生成可跟踪待办与建议到期日）。",
			ForbiddenRules: "禁止只堆砌单一数字不给归因；禁止使用模糊空话（如“建议加强管理”）；负向拖累项不得标绿。",
			IsDefault:   true,
			IsBuiltin:   true,
		},
		{
			ID:          "builtin:aps_scenario_compare",
			TemplateKey: "aps_scenario_compare",
			Name:        "排产多版推演对比模板",
			Domain:      DomainFiniteCapacity,
			Sections:    []string{"1. 异常与约束摘要", "2. 多方案影响对比", "3. 历史正反经验佐证", "4. 推荐决策与人工确认项"},
			PromptSpec:  "请面向排产决策者精简输出：①异常与核心约束（区分有限产能瓶颈或订单齐套缺口）；②方案 A/B/C 影响对比表（库存天数、订单满足率、瓶颈负载率、利润/成本变化）；③引用历史成功方案与踩坑反例；④给出推荐选项及需人工一键确认的动作。",
			ForbiddenRules: "禁止要求排产员手动调几十个参数；必须呈现量化影响差异；不得忽略历史踩坑反例预警。",
			IsDefault:   true,
			IsBuiltin:   true,
		},
		{
			ID:          "builtin:order_driven_compare",
			TemplateKey: "order_driven_compare",
			Name:        "按订单需求重排推演模板",
			Domain:      DomainOrderDriven,
			Sections:    []string{"1. 订单与齐套缺口", "2. 插单/欠料影响推演", "3. 历史正反经验佐证", "4. 推荐方案与交期承诺"},
			PromptSpec:  "请围绕客户交期与齐套约束输出：①订单优先级、净需求与欠料料号清单；②重排方案对大客户准交率、库存天数与违约风险的连带影响对比；③命中历史成功与踩坑案例；④推荐决策及需确认的交期承诺。",
			ForbiddenRules: "禁止在未评估大客户连带延期风险的情况下直接建议盲目插单。",
			IsDefault:   true,
			IsBuiltin:   true,
		},
	}
}

// BuiltinHotQuestions 返回预置的管理者与排产高频决策问题清单。
func BuiltinHotQuestions() []HotQuestion {
	return []HotQuestion{
		{
			ID:              "builtin:hq_trend",
			Domain:          DomainCockpit,
			Question:        "经营趋势是增长还是放缓？",
			CanonicalIntent: "查询近月营收与目标达成趋势，给出同比环比与原因拆解",
			MetricKeys:      []string{"sales_achievement_rate", "gross_margin"},
			TemplateKey:     "cockpit_five_layer",
			SortOrder:       10,
			Enabled:         true,
			IsBuiltin:       true,
		},
		{
			ID:              "builtin:hq_sync",
			Domain:          DomainCockpit,
			Question:        "订单、出货、生产是否同步？",
			CanonicalIntent: "对比新接订单、实际产出与出货金额，识别在制积压或交付断层",
			MetricKeys:      []string{"sales_achievement_rate"},
			TemplateKey:     "cockpit_five_layer",
			SortOrder:       20,
			Enabled:         true,
			IsBuiltin:       true,
		},
		{
			ID:              "builtin:hq_customers",
			Domain:          DomainCockpit,
			Question:        "哪些客户在增长，哪些在拖累？",
			CanonicalIntent: "按客户维度排名营收与毛利变动，输出 Top 增长与 Top 拖累客户及建议动作",
			MetricKeys:      []string{"gross_margin", "sales_achievement_rate"},
			TemplateKey:     "cockpit_five_layer",
			SortOrder:       30,
			Enabled:         true,
			IsBuiltin:       true,
		},
		{
			ID:              "builtin:hq_yield",
			Domain:          DomainCockpit,
			Question:        "工单良率多少，不良集中在哪些工序？",
			CanonicalIntent: "按工序与设备统计良品率与报废损失，定位 Top 不良原因",
			MetricKeys:      []string{"equipment_oee"},
			TemplateKey:     "cockpit_five_layer",
			SortOrder:       40,
			Enabled:         true,
			IsBuiltin:       true,
		},
		{
			ID:              "builtin:hq_finite",
			Domain:          DomainFiniteCapacity,
			Question:        "瓶颈机台超载或故障时，有限排产如何调整最优？",
			CanonicalIntent: "基于有限产能约束输出加班、跨线、合并换模等多版推演方案及影响对比",
			MetricKeys:      []string{"bottleneck_load_rate", "equipment_oee"},
			TemplateKey:     "aps_scenario_compare",
			SortOrder:       50,
			Enabled:         true,
			IsBuiltin:       true,
		},
		{
			ID:              "builtin:hq_order",
			Domain:          DomainOrderDriven,
			Question:        "急单插单或物料不齐套时，按订单需求如何重排？",
			CanonicalIntent: "计算订单净需求与齐套率，评估插单/拆单对交期与库存的连带影响",
			MetricKeys:      []string{"net_requirement", "material_kitting_rate"},
			TemplateKey:     "order_driven_compare",
			SortOrder:       60,
			Enabled:         true,
			IsBuiltin:       true,
		},
	}
}
