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

export async function getObservabilitySummary() {
  return get<ObservabilitySummary>('/api/v1/ext/observability/summary')
}

export async function listObservabilityTraces(limit = 50) {
  return get<ObservabilityTrace[]>(`/api/v1/ext/observability/traces?limit=${limit}`)
}
