// 系统监控 API（阶段 4，additive-only）
import { del, get, post, put } from '@/utils/request'

export interface ModelStat {
  traces: number
  prompt_tokens: number
  completion_tokens: number
  cost_cny: number
}

export interface ObservabilitySummary {
  traces: number
  prompt_tokens: number
  completion_tokens: number
  estimated_cost_cny: number
  by_model: Record<string, ModelStat>
  by_kb: Record<string, ModelStat>
  kb_names?: Record<string, string>
  model_names?: Record<string, string>
}

export interface ObservabilityTraceDetail {
  trace: ObservabilityTrace
  user_name?: string
  channel?: string
  user_query?: string
  rewrite_query?: string
  intent?: string
  assistant_answer?: string
  kb_names?: Record<string, string>
  model_names?: Record<string, string>
}

export interface TraceEvent {
  time: string
  stage: string
  action: string
  fields?: Record<string, unknown>
}

export interface ObservabilityTrace {
  id: string
  tenant_id: number
  user_id: string
  session_id: string
  started_at: string
  ended_at?: string
  duration_ms?: number
  events: TraceEvent[]
  models?: string[]
  kb_ids?: string[]
  prompt_tokens: number
  completion_tokens: number
  cost_cny: number
  error_count: number
  status: string
}

type Envelope<T> = {
  success: boolean
  data: T
}

export async function getObservabilitySummary(): Promise<ObservabilitySummary> {
  const response = await get<Envelope<ObservabilitySummary>>(
    '/api/v1/ext/observability/summary'
  )
  return response.data
}

export async function listObservabilityTraces(limit = 50): Promise<ObservabilityTrace[]> {
  const response = await get<Envelope<ObservabilityTrace[]>>(
    `/api/v1/ext/observability/traces?limit=${limit}`
  )
  return response.data || []
}

export async function getObservabilityTraceDetail(traceId: string): Promise<ObservabilityTraceDetail> {
  const response = await get<Envelope<ObservabilityTraceDetail>>(
    `/api/v1/ext/observability/traces/${encodeURIComponent(traceId)}`
  )
  return response.data
}

// 第 3 步：准确率评测与回归验收中心
export type EvalMode = 'hybrid' | 'lexical'

export interface EvalCase {
  id?: string
  question: string
  expected_doc?: string
  expected_keywords?: string[]
  expect_refusal?: boolean
  category?: string
}

export interface EvalSuite {
  id: string
  tenant_id: number
  name: string
  description: string
  kb_ids: string[]
  cases: EvalCase[]
  created_by: string
  updated_at: string
}

export interface EvalCaseResult {
  case_id: string
  question: string
  category?: string
  expect_refusal: boolean
  passed: boolean
  recall_hit: boolean
  reciprocal_rank: number
  keyword_hit_rate: number
  refusal_correct: boolean
  latency_ms: number
  top_score?: number
  matched_docs: string[]
  top_snippet?: string
  failure_reason?: string
  blocked_expired_hits?: number
}

export interface EvalRunDelta {
  baseline_run_id: string
  baseline_label: string
  pass_rate_delta: number
  recall_delta: number
  mrr_delta: number
  citation_hit_delta: number
  refusal_acc_delta: number
  regression_detected: boolean
}

export interface EvalRun {
  id: string
  tenant_id: number
  suite_id: string
  suite_name: string
  tag_label: string
  mode?: EvalMode
  total_cases: number
  passed_cases: number
  pass_rate: number
  recall_rate: number
  mrr: number
  citation_hit_rate: number
  refusal_accuracy: number
  avg_latency_ms: number
  delta?: EvalRunDelta | null
  results?: EvalCaseResult[]
  created_by: string
  created_at: string
}

export async function listEvalSuites(): Promise<EvalSuite[]> {
  const res = await get<Envelope<EvalSuite[]>>('/api/v1/ext/observability/eval/suites')
  return (res as any)?.data || []
}

export async function saveEvalSuite(payload: {
  id?: string
  name: string
  description?: string
  kb_ids?: string[]
  cases: EvalCase[]
}): Promise<EvalSuite> {
  const res = await post<Envelope<EvalSuite>>('/api/v1/ext/observability/eval/suites', payload)
  return (res as any)?.data
}

export async function autoGenerateEvalSuite(payload: { name?: string; kb_ids?: string[] } = {}): Promise<EvalSuite> {
  const res = await post<Envelope<EvalSuite>>('/api/v1/ext/observability/eval/suites/auto-generate', payload)
  return (res as any)?.data
}

export async function deleteEvalSuite(id: string): Promise<void> {
  await del(`/api/v1/ext/observability/eval/suites/${encodeURIComponent(id)}`)
}

export async function runEvalSuite(id: string, tagLabel?: string, mode: EvalMode = 'hybrid'): Promise<EvalRun> {
  const res = await post<Envelope<EvalRun>>(
    `/api/v1/ext/observability/eval/suites/${encodeURIComponent(id)}/run`,
    { tag_label: tagLabel || '', mode },
  )
  return (res as any)?.data
}

export async function listEvalRuns(suiteId?: string): Promise<EvalRun[]> {
  const q = suiteId ? `?suite_id=${encodeURIComponent(suiteId)}` : ''
  const res = await get<Envelope<EvalRun[]>>(`/api/v1/ext/observability/eval/runs${q}`)
  return (res as any)?.data || []
}

export async function getEvalRun(id: string): Promise<EvalRun> {
  const res = await get<Envelope<EvalRun>>(`/api/v1/ext/observability/eval/runs/${encodeURIComponent(id)}`)
  return (res as any)?.data
}

// 第 4 步：老板 ROI 经营看板与部门预算预警
export interface ROIKPIs {
  days: number
  total_questions: number
  active_users: number
  estimated_saved_hours: number
  self_service_rate: number
  feedback_total: number
  feedback_resolved: number
  gap_closure_rate: number
  total_docs: number
  retrievable_docs: number
  blocked_expired_docs: number
  expiring_30d_docs: number
  unowned_docs: number
  lexiang_synced_docs: number
  total_tokens: number
  total_cost_cny: number
  latest_eval_pass_rate: number
  latest_eval_recall_rate: number
  has_eval_run: boolean
}

export interface DeptBudgetStat {
  dept_id: number
  dept_name: string
  member_count: number
  active_askers: number
  questions: number
  monthly_tokens: number
  monthly_cost_cny: number
  monthly_token_limit: number
  monthly_cost_limit_cny: number
  usage_percent: number
  budget_status: 'unlimited' | 'ok' | 'warn' | 'exceeded'
}

export interface ROIGapItem {
  id: string
  query_text: string
  user_name: string
  status: string
  created_at: string
}

export interface ROIDocAlert {
  knowledge_id: string
  doc_no: string
  title: string
  owner_name: string
  alert_type: 'expired' | 'expiring_soon' | 'unowned'
  alert_label: string
  effective_to?: string
}

export interface ROIOverviewResponse {
  generated_at: string
  kpi: ROIKPIs
  dept_stats: DeptBudgetStat[]
  recent_gaps: ROIGapItem[]
  doc_alerts: ROIDocAlert[]
}

export async function getROIOverview(days = 30): Promise<ROIOverviewResponse> {
  const res = await get<Envelope<ROIOverviewResponse>>(`/api/v1/ext/observability/roi-overview?days=${days}`)
  return (res as any)?.data
}

export async function upsertDeptBudget(payload: {
  dept_id: number
  monthly_token_limit: number
  monthly_cost_limit_cny: number
}): Promise<void> {
  await put('/api/v1/ext/observability/dept-budgets', payload)
}
