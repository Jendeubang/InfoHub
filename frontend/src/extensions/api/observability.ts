// 系统监控 API（阶段 4，additive-only）
import { get } from '@/utils/request'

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
