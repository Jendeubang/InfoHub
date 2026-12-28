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

// 第 3.5 步：RAG 质量定时回归策略与退化告警
export interface EvalRegressionSchedule {
  id: string
  tenant_id: number
  suite_id: string
  suite_name?: string
  enabled: boolean
  mode: EvalMode
  interval_hours: number
  min_pass_rate: number
  max_drop_delta: number
  notify_on_regression: boolean
  last_run_at?: string | null
  last_run_id?: string
  last_status?: 'never' | 'passed' | 'regressed' | 'error' | string
  last_summary?: string
  next_run_at?: string | null
  updated_by?: string
  updated_at: string
}

export async function listEvalSchedules(): Promise<EvalRegressionSchedule[]> {
  const res = await get<Envelope<EvalRegressionSchedule[]>>('/api/v1/ext/observability/eval/schedules')
  return (res as any)?.data || []
}

export async function upsertEvalSchedule(payload: {
  suite_id: string
  enabled: boolean
  mode?: EvalMode
  interval_hours?: number
  min_pass_rate?: number
  max_drop_delta?: number
  notify_on_regression?: boolean
}): Promise<EvalRegressionSchedule> {
  const res = await put<Envelope<EvalRegressionSchedule>>('/api/v1/ext/observability/eval/schedules', payload)
  return (res as any)?.data
}

export async function triggerEvalSchedule(id: string): Promise<{ run: EvalRun; regressed: boolean }> {
  const res = await post<Envelope<{ run: EvalRun; regressed: boolean }>>(
    `/api/v1/ext/observability/eval/schedules/${encodeURIComponent(id)}/trigger`,
    {},
  )
  return (res as any)?.data
}

// 第 5 步：业务运维与数据库健康进阶巡检
export interface SlowTraceItem {
  id: string
  user_id: string
  duration_ms: number
  status: string
  error_count: number
  models?: string[]
  started_at: string
}

export interface TraceSLA {
  days: number
  total_traces: number
  error_traces: number
  error_rate: number
  avg_ms: number
  p50_ms: number
  p95_ms: number
  p99_ms: number
  slow_traces: SlowTraceItem[]
}

export interface SlowQueryItem {
  pid: number
  state: string
  duration_sec: number
  query: string
}

export interface TableStatItem {
  table_name: string
  label: string
  row_count: number
  total_bytes: number
}

export interface DatabaseHealth {
  driver: string
  db_size_bytes: number
  active_connections: number
  idle_connections: number
  max_connections: number
  connection_usage_pct: number
  cache_hit_ratio: number
  slow_queries: SlowQueryItem[]
  table_stats: TableStatItem[]
}

export interface TLSHealth {
  target?: string
  subject?: string
  issuer?: string
  not_after?: string | null
  days_left: number
  status: 'ok' | 'warning' | 'critical' | 'unconfigured' | 'error' | string
  error?: string
}

export interface BackupHealth {
  status: 'ok' | 'stale' | 'host_managed' | 'error' | string
  backup_dir?: string
  snapshot_name?: string
  created_at?: string | null
  age_hours: number
  data_files_count: number
  table_counts?: Record<string, number>
  drill_command: string
  message?: string
}

export interface GovernanceSummary {
  failed_docs_count: number
  total_docs_count?: number
  ocr_image_docs_count?: number
  active_eval_schedules: number
  regressed_eval_schedules: number
  latest_eval_pass_rate: number
  latest_eval_suite?: string
  latest_eval_at?: string | null
  has_eval_run: boolean
}

export interface OpsHealthOverview {
  generated_at: string
  trace_sla: TraceSLA
  database: DatabaseHealth
  tls: TLSHealth
  backup: BackupHealth
  governance: GovernanceSummary
}

export async function getOpsHealthOverview(days = 7): Promise<OpsHealthOverview> {
  const res = await get<Envelope<OpsHealthOverview>>(`/api/v1/ext/observability/ops-health?days=${days}`)
  return (res as any)?.data
}

// 盲区一键追加金标准评测集
export async function appendEvalCase(
  suiteId: string,
  payload: EvalCase,
): Promise<{ suite: EvalSuite; appended: boolean }> {
  const res = await post<Envelope<{ suite: EvalSuite; appended: boolean }>>(
    `/api/v1/ext/observability/eval/suites/${encodeURIComponent(suiteId)}/cases`,
    payload,
  )
  return (res as any)?.data
}

// 企业同义词与术语词典（全渠道 BM25 扩展）
export interface GlossaryTerm {
  id: string
  tenant_id: number
  canonical: string
  aliases: string[]
  builtin: boolean
  updated_at?: string
}

export async function listGlossaryTerms(): Promise<GlossaryTerm[]> {
  const res = await get<Envelope<GlossaryTerm[]>>('/api/v1/ext/observability/glossary/terms')
  return (res as any)?.data || []
}

export async function upsertGlossaryTerm(payload: {
  id?: string
  canonical: string
  aliases?: string[]
  aliases_text?: string
}): Promise<GlossaryTerm> {
  const res = await put<Envelope<GlossaryTerm>>('/api/v1/ext/observability/glossary/terms', payload)
  return (res as any)?.data
}

export async function deleteGlossaryTerm(id: string): Promise<void> {
  await del(`/api/v1/ext/observability/glossary/terms/${encodeURIComponent(id)}`)
}

// 企业微信机器人「消息」MCP 6 天续期提醒
export interface MCPRenewalReminder {
  id: string
  title: string
  enabled: boolean
  interval_days: number
  notify_hour: number
  target_chat_ids: string
  webhook_url: string
  last_authorized_at: string
  last_reminded_at?: string | null
  next_remind_at: string
  updated_at: string
  sidecar_ready?: boolean
}

export async function getMCPRenewalReminder(): Promise<MCPRenewalReminder> {
  const res = await get<Envelope<MCPRenewalReminder>>('/api/v1/ext/observability/reminders/mcp-renewal')
  return (res as any)?.data
}

export async function updateMCPRenewalReminder(payload: {
  enabled: boolean
  interval_days: number
  notify_hour: number
  target_chat_ids: string
  webhook_url: string
}): Promise<MCPRenewalReminder> {
  const res = await put<Envelope<MCPRenewalReminder>>('/api/v1/ext/observability/reminders/mcp-renewal', payload)
  return (res as any)?.data
}

export async function resetMCPRenewalReminder(): Promise<MCPRenewalReminder> {
  const res = await post<Envelope<MCPRenewalReminder>>('/api/v1/ext/observability/reminders/mcp-renewal/reset', {})
  return (res as any)?.data
}

export async function testMCPRenewalReminder(): Promise<{ delivered_channels: string[] }> {
  const res = await post<Envelope<{ delivered_channels: string[] }>>('/api/v1/ext/observability/reminders/mcp-renewal/test', {})
  return (res as any)?.data
}
