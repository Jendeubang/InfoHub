package experience

import "time"

// 排产与业务决策模式（一级隔离维度，防止有限排产与按订单需求排产经验串话）。
const (
	ModeFiniteCapacity = "finite_capacity" // 有限排产（产能/瓶颈/换模约束）
	ModeOrderDriven    = "order_driven"    // 按订单需求排产（交期/净需求/齐套约束）
	ModeCockpit        = "cockpit"         // 经营决策
	ModeGeneral        = "general"         // 通用
)

// 细分业务场景类型。
const (
	// 有限排产场景
	ScenarioBottleneckOverload = "bottleneck_overload"
	ScenarioChangeoverOpt      = "changeover_opt"
	ScenarioMachineFault       = "machine_fault"
	ScenarioCapacitySupplement = "capacity_supplement"

	// 按订单需求排产场景
	ScenarioUrgentInsertOrder = "urgent_insert_order"
	ScenarioMaterialShortage  = "material_shortage"
	ScenarioOrderChangeSplit  = "order_change_split"
	ScenarioQualityRework     = "quality_rework"

	// 经营/通用场景
	ScenarioKPIAnomaly = "kpi_anomaly"
	ScenarioOther      = "other"
)

const (
	OutcomeSuccess = "success" // 成功经验
	OutcomePitfall = "pitfall" // 踩坑反例
)

const (
	StatusPublished = "published"
	StatusArchived  = "archived"
)

const (
	ClassificationPublic     = "PUBLIC"
	ClassificationInternal   = "INTERNAL"
	ClassificationSensitive  = "SENSITIVE"
	ClassificationRestricted = "RESTRICTED"
)

// DecisionExperience 代表一条经人工确认沉淀的排产或经营决策经验卡片。
type DecisionExperience struct {
	ID                  string         `json:"id"`
	TenantID            uint64         `json:"tenant_id"`
	ExternalID          string         `json:"external_id,omitempty"`
	SourceSystem        string         `json:"source_system"`
	SchedulingMode      string         `json:"scheduling_mode"`
	ScenarioType        string         `json:"scenario_type"`
	Outcome             string         `json:"outcome"`
	Title               string         `json:"title"`
	ContextSummary      string         `json:"context_summary"`
	ActionTaken         string         `json:"action_taken"`
	LessonLearned       string         `json:"lesson_learned"`
	ConstraintsSnapshot map[string]any `json:"constraints_snapshot,omitempty"`
	ImpactMetrics       map[string]any `json:"impact_metrics,omitempty"`
	Tags                []string       `json:"tags"`
	ConfirmedBy         string         `json:"confirmed_by"`
	DepartmentID        int64          `json:"department_id,omitempty"`
	Classification      string         `json:"classification"`
	KnowledgeBaseID     string         `json:"knowledge_base_id,omitempty"`
	KnowledgeID         string         `json:"knowledge_id,omitempty"`
	Status              string         `json:"status"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
}

// ScoredExperience 携带召回相关度分数的经验条目。
type ScoredExperience struct {
	DecisionExperience
	Score float64 `json:"score"`
}

// ExperienceStats 统计各模式与正反标签沉淀规模。
type ExperienceStats struct {
	TotalCount          int `json:"total_count"`
	PublishedCount      int `json:"published_count"`
	FiniteCapacityCount int `json:"finite_capacity_count"`
	OrderDrivenCount    int `json:"order_driven_count"`
	CockpitCount        int `json:"cockpit_count"`
	SuccessCount        int `json:"success_count"`
	PitfallCount        int `json:"pitfall_count"`
}

// ListFilter 列表查询条件。
type ListFilter struct {
	SchedulingMode string
	ScenarioType   string
	Outcome        string
	Status         string
	Keyword        string
	Limit          int
}

// RecallRequest 排产推演或经营决策前的双轨正反经验召回请求。
type RecallRequest struct {
	Query          string `json:"query"`
	SchedulingMode string `json:"scheduling_mode,omitempty"`
	ScenarioType   string `json:"scenario_type,omitempty"`
	DepartmentID   int64  `json:"department_id,omitempty"`
	SuccessLimit   int    `json:"success_limit,omitempty"`
	PitfallLimit   int    `json:"pitfall_limit,omitempty"`
}

// RecallResponse 返回 Top-N 成功方案与 Top-M 踩坑反例及可直接注入 Prompt 的摘要。
type RecallResponse struct {
	Query          string             `json:"query"`
	SchedulingMode string             `json:"scheduling_mode,omitempty"`
	SuccessCases   []ScoredExperience `json:"success_cases"`
	PitfallCases   []ScoredExperience `json:"pitfall_cases"`
	PromptSummary  string             `json:"prompt_summary"`
}

// NormalizeMode 规范化排产/业务模式。
func NormalizeMode(raw string) string {
	switch raw {
	case ModeFiniteCapacity, ModeOrderDriven, ModeCockpit, ModeGeneral:
		return raw
	default:
		return ""
	}
}

// NormalizeOutcome 规范化正反标签。
func NormalizeOutcome(raw string) string {
	switch raw {
	case OutcomeSuccess, OutcomePitfall:
		return raw
	default:
		return ""
	}
}

// NormalizeClassification 规范化四级密级。
func NormalizeClassification(raw string) string {
	switch raw {
	case ClassificationPublic, ClassificationInternal, ClassificationSensitive, ClassificationRestricted:
		return raw
	default:
		return ClassificationInternal
	}
}
