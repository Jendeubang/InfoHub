import { get, post, patch } from '@/utils/request'

export interface QaFeedbackRecord {
  id: string
  tenant_id: number
  session_id: string
  message_id: string
  request_id: string
  user_id: string
  user_name: string
  channel: string
  rating: 'up' | 'down'
  reason_category: string
  comment: string
  query_text: string
  answer_text: string
  knowledge_base_id: string
  status: 'open' | 'resolved_faq' | 'ignored'
  resolved_knowledge_id?: string
  resolved_by?: string
  resolved_at?: string
  created_at: string
  updated_at: string
}

export interface QaFeedbackSummary {
  total_count: number
  up_count: number
  down_count: number
  satisfaction_rate: number
  open_gap_count: number
  resolved_faq_count: number
}

export interface SubmitQaFeedbackPayload {
  session_id?: string
  message_id?: string
  request_id?: string
  rating: 'up' | 'down'
  reason_category?: string
  comment?: string
  query_text?: string
  answer_text?: string
  knowledge_base_id?: string
  channel?: string
}

export interface ResolveFaqPayload {
  target_kb_id: string
  question: string
  answer: string
  title?: string
}

export const FEEDBACK_REASON_OPTIONS = [
  { value: 'inaccurate', label: '回答不准确 / 有误' },
  { value: 'missing_knowledge', label: '知识库缺少对应资料' },
  { value: 'outdated', label: '引用的制度或数据已过期' },
  { value: 'irrelevant', label: '答非所问 / 没命中重点' },
  { value: 'permission_issue', label: '权限拦截异常' },
  { value: 'other', label: '其他问题' },
] as const

export async function submitQaFeedback(payload: SubmitQaFeedbackPayload): Promise<QaFeedbackRecord> {
  const res = await post<{ success: boolean; data: QaFeedbackRecord }>('/api/v1/ext/qa-feedback', payload)
  return res.data
}

export async function getMyQaFeedback(messageIds: string[]): Promise<Record<string, 'up' | 'down'>> {
  if (!messageIds.length) return {}
  const res = await get<{ success: boolean; data: Record<string, 'up' | 'down'> }>(
    `/api/v1/ext/qa-feedback/mine?message_ids=${encodeURIComponent(messageIds.join(','))}`
  )
  return res.data || {}
}

export async function listQaFeedbackGaps(params?: {
  rating?: string
  status?: string
  category?: string
  limit?: number
}): Promise<{ summary: QaFeedbackSummary; items: QaFeedbackRecord[] }> {
  const q = new URLSearchParams()
  if (params?.rating) q.set('rating', params.rating)
  if (params?.status) q.set('status', params.status)
  if (params?.category) q.set('category', params.category)
  if (params?.limit) q.set('limit', String(params.limit))
  const res = await get<{ success: boolean; data: { summary: QaFeedbackSummary; items: QaFeedbackRecord[] } }>(
    `/api/v1/ext/qa-feedback/gaps?${q.toString()}`
  )
  return res.data || {
    summary: { total_count: 0, up_count: 0, down_count: 0, satisfaction_rate: 0, open_gap_count: 0, resolved_faq_count: 0 },
    items: [],
  }
}

export async function resolveQaGapToFaq(id: string, payload: ResolveFaqPayload): Promise<{
  feedback_id: string
  knowledge_id: string
  target_kb_id: string
  file_name: string
}> {
  const res = await post<{ success: boolean; data: any }>(`/api/v1/ext/qa-feedback/${encodeURIComponent(id)}/resolve-faq`, payload)
  return res.data
}

export async function updateQaGapStatus(id: string, status: 'open' | 'ignored'): Promise<void> {
  await patch(`/api/v1/ext/qa-feedback/${encodeURIComponent(id)}/status`, { status })
}
