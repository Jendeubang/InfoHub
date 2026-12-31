import { get, post, patch, del } from '@/utils/request'

export type SemanticDomain = 'cockpit' | 'finite_capacity' | 'order_driven' | 'general'

export interface SemanticMetricDef {
  id: string
  tenant_id: number
  metric_key: string
  display_name: string
  domain: SemanticDomain
  aliases: string[]
  formula: string
  dimensions: string[]
  table_hint?: string
  caveats?: string
  version: number
  is_builtin: boolean
  updated_by?: string
  updated_at?: string
}

export interface SemanticAnswerTemplate {
  id: string
  tenant_id: number
  template_key: string
  name: string
  domain: SemanticDomain
  sections: string[]
  prompt_spec: string
  forbidden_rules?: string
  is_default: boolean
  is_builtin: boolean
  updated_by?: string
  updated_at?: string
}

export interface SemanticHotQuestion {
  id: string
  tenant_id: number
  domain: SemanticDomain
  question: string
  canonical_intent?: string
  metric_keys: string[]
  template_key?: string
  sort_order: number
  enabled: boolean
  is_builtin: boolean
  updated_by?: string
  updated_at?: string
}

export interface RewriteContextResponse {
  original_query: string
  domain: string
  expanded_terms: string[]
  matched_metrics: SemanticMetricDef[]
  matched_questions: SemanticHotQuestion[]
  answer_template?: SemanticAnswerTemplate
  constraint_prompt: string
}

export const DOMAIN_OPTIONS: Array<{ value: SemanticDomain; label: string }> = [
  { value: 'cockpit', label: '经营决策（驾驶舱）' },
  { value: 'finite_capacity', label: '有限排产（产能/瓶颈）' },
  { value: 'order_driven', label: '按订单需求排产（齐套/交期）' },
  { value: 'general', label: '通用' },
]

export const DOMAIN_LABEL_MAP: Record<string, string> = {
  cockpit: '经营决策',
  finite_capacity: '有限排产',
  order_driven: '按订单排产',
  general: '通用',
}

export const SCENARIO_OPTIONS: Array<{ value: string; label: string; mode: SemanticDomain }> = [
  { value: 'bottleneck_overload', label: '瓶颈超载', mode: 'finite_capacity' },
  { value: 'changeover_opt', label: '换模合并优化', mode: 'finite_capacity' },
  { value: 'machine_fault', label: '设备故障/停工', mode: 'finite_capacity' },
  { value: 'capacity_supplement', label: '加班/调班/外协', mode: 'finite_capacity' },
  { value: 'urgent_insert_order', label: '急单/大客户插单', mode: 'order_driven' },
  { value: 'material_shortage', label: '欠料/齐套不足', mode: 'order_driven' },
  { value: 'order_change_split', label: '订单变更/拆单分批', mode: 'order_driven' },
  { value: 'quality_rework', label: '不良返工补单', mode: 'order_driven' },
  { value: 'kpi_anomaly', label: '经营指标异常', mode: 'cockpit' },
  { value: 'other', label: '其他场景', mode: 'general' },
]

export const SCENARIO_LABEL_MAP: Record<string, string> = Object.fromEntries(
  SCENARIO_OPTIONS.map((o) => [o.value, o.label]),
)

export async function listSemanticMetrics(domain?: string): Promise<SemanticMetricDef[]> {
  const qs = domain ? `?domain=${encodeURIComponent(domain)}` : ''
  const res = await get<{ success: boolean; data: SemanticMetricDef[] }>(`/api/v1/ext/semantic/metrics${qs}`)
  return res.data || []
}

export async function upsertSemanticMetric(payload: Partial<SemanticMetricDef>): Promise<SemanticMetricDef> {
  const res = await post<{ success: boolean; data: SemanticMetricDef }>('/api/v1/ext/semantic/metrics', payload)
  return res.data
}

export async function deleteSemanticMetric(id: string): Promise<void> {
  await del(`/api/v1/ext/semantic/metrics/${encodeURIComponent(id)}`)
}

export async function listSemanticTemplates(domain?: string): Promise<SemanticAnswerTemplate[]> {
  const qs = domain ? `?domain=${encodeURIComponent(domain)}` : ''
  const res = await get<{ success: boolean; data: SemanticAnswerTemplate[] }>(`/api/v1/ext/semantic/templates${qs}`)
  return res.data || []
}

export async function upsertSemanticTemplate(payload: Partial<SemanticAnswerTemplate>): Promise<SemanticAnswerTemplate> {
  const res = await post<{ success: boolean; data: SemanticAnswerTemplate }>('/api/v1/ext/semantic/templates', payload)
  return res.data
}

export async function listSemanticHotQuestions(domain?: string): Promise<SemanticHotQuestion[]> {
  const qs = domain ? `?domain=${encodeURIComponent(domain)}` : ''
  const res = await get<{ success: boolean; data: SemanticHotQuestion[] }>(`/api/v1/ext/semantic/hot-questions${qs}`)
  return res.data || []
}

export async function upsertSemanticHotQuestion(payload: Partial<SemanticHotQuestion>): Promise<SemanticHotQuestion> {
  const res = await post<{ success: boolean; data: SemanticHotQuestion }>('/api/v1/ext/semantic/hot-questions', payload)
  return res.data
}

export async function deleteSemanticHotQuestion(id: string): Promise<void> {
  await del(`/api/v1/ext/semantic/hot-questions/${encodeURIComponent(id)}`)
}

export async function previewSemanticContext(payload: {
  query: string
  domain?: string
  limit?: number
}): Promise<RewriteContextResponse> {
  const res = await post<{ success: boolean; data: RewriteContextResponse }>('/api/v1/ext/semantic/context', payload)
  return res.data
}

export interface DecisionExperience {
  id: string
  tenant_id: number
  external_id?: string
  source_system: string
  scheduling_mode: SemanticDomain
  scenario_type: string
  outcome: 'success' | 'pitfall'
  title: string
  context_summary: string
  action_taken: string
  lesson_learned: string
  constraints_snapshot?: Record<string, any>
  impact_metrics?: Record<string, any>
  tags: string[]
  confirmed_by: string
  classification: string
  status: 'published' | 'archived'
  created_at: string
  updated_at: string
}

export interface ExperienceStats {
  total_count: number
  published_count: number
  finite_capacity_count: number
  order_driven_count: number
  cockpit_count: number
  success_count: number
  pitfall_count: number
}

export interface RecallResponse {
  query: string
  scheduling_mode?: string
  success_cases: Array<DecisionExperience & { score: number }>
  pitfall_cases: Array<DecisionExperience & { score: number }>
  prompt_summary: string
}

export async function listDecisionExperiences(params?: {
  scheduling_mode?: string
  scenario_type?: string
  outcome?: string
  status?: string
  keyword?: string
}): Promise<{ stats: ExperienceStats; items: DecisionExperience[] }> {
  const q = new URLSearchParams()
  if (params?.scheduling_mode) q.set('scheduling_mode', params.scheduling_mode)
  if (params?.scenario_type) q.set('scenario_type', params.scenario_type)
  if (params?.outcome) q.set('outcome', params.outcome)
  if (params?.status) q.set('status', params.status)
  if (params?.keyword) q.set('keyword', params.keyword)
  const res = await get<{ success: boolean; data: { stats: ExperienceStats; items: DecisionExperience[] } }>(
    `/api/v1/ext/experiences?${q.toString()}`,
  )
  return res.data || {
    stats: {
      total_count: 0,
      published_count: 0,
      finite_capacity_count: 0,
      order_driven_count: 0,
      cockpit_count: 0,
      success_count: 0,
      pitfall_count: 0,
    },
    items: [],
  }
}

export async function recordDecisionExperience(payload: Partial<DecisionExperience>): Promise<DecisionExperience> {
  const res = await post<{ success: boolean; data: DecisionExperience }>('/api/v1/ext/experiences', payload)
  return res.data
}

export async function updateDecisionExperienceStatus(id: string, status: 'published' | 'archived'): Promise<void> {
  await patch(`/api/v1/ext/experiences/${encodeURIComponent(id)}/status`, { status })
}

export async function recallDecisionExperiences(payload: {
  query: string
  scheduling_mode?: string
  scenario_type?: string
  success_limit?: number
  pitfall_limit?: number
}): Promise<RecallResponse> {
  const res = await post<{ success: boolean; data: RecallResponse }>('/api/v1/ext/experiences/recall', payload)
  return res.data
}
