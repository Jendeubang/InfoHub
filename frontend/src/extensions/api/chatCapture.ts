// 群聊沉淀 API —— /api/v1/chat-capture
// 项目 get()/post() 返回整个响应体；这里统一解包 { success, data, error }，
// 并把服务端 error.code/message 转成前端可判定的 ChatCaptureApiError。
import { get, post } from '@/utils/request'

const BASE = '/api/v1/chat-capture'

/** 目标知识库由产品固定，页面只读展示。 */
export const CHAT_CAPTURE_KB_ID = '9c39eb00-646b-4fd3-9ce0-dd8500aaddd9'
export const CHAT_CAPTURE_KB_NAME = '群聊沉淀-测试'

export type ReviewDecision = 'approve' | 'reject'

export interface ImportPayload {
  group_id: string
  hours: number
  kb_id?: string
}

export interface ImportResult {
  imported?: number
  duplicates?: number
  skipped?: number
  [key: string]: unknown
}

export interface ChatCandidate {
  id: string
  msgid: string
  group_id: string
  group_name: string
  sender: string
  created_at: string
  msg_type: string
  content: string
  asr_text: string
  status: string
  raw: Record<string, unknown>
}

export interface CandidatesResult {
  candidates: ChatCandidate[]
  total?: number
}

export interface ReviewPayload {
  candidate_ids: string[]
  decision: ReviewDecision
  reviewer: string
  reason?: string
}

export interface ReviewResult {
  reviewed?: number
  published?: number
  rejected?: number
  [key: string]: unknown
}

export class ChatCaptureApiError extends Error {
  code?: string | number
  status?: number

  constructor(message: string, code?: string | number, status?: number) {
    super(message)
    this.name = 'ChatCaptureApiError'
    this.code = code
    this.status = status
  }
}

function envelopeError(response: Record<string, any>): ChatCaptureApiError | null {
  const error = response.error
  if (response.success === false || error !== undefined && error !== null) {
    const message =
      (typeof error === 'string' && error) ||
      (error && typeof error.message === 'string' && error.message) ||
      (typeof response.message === 'string' && response.message) ||
      'Chat capture request failed'
    const code = error && typeof error === 'object' ? error.code : undefined
    return new ChatCaptureApiError(message, code, response.status)
  }
  return null
}

/** 统一解包 { success, data, error }；兼容直接返回 data 的后端实现。 */
export function unwrapChatCaptureEnvelope<T>(response: unknown): T {
  if (response && typeof response === 'object') {
    const envelope = response as Record<string, any>
    const failure = envelopeError(envelope)
    if (failure) throw failure
    if (Object.prototype.hasOwnProperty.call(envelope, 'data')) return envelope.data as T
  }
  return response as T
}

function normalizeError(error: unknown): ChatCaptureApiError {
  if (error instanceof ChatCaptureApiError) return error
  const candidate = error as Record<string, any> | null
  return new ChatCaptureApiError(
    candidate?.message || String(error || 'Chat capture request failed'),
    candidate?.code ?? candidate?.error?.code,
    candidate?.status,
  )
}

async function chatCaptureRequest<T>(call: () => Promise<unknown>): Promise<T> {
  try {
    return unwrapChatCaptureEnvelope<T>(await call())
  } catch (error) {
    throw normalizeError(error)
  }
}

function firstString(record: Record<string, any>, keys: string[]): string {
  for (const key of keys) {
    const value = record[key]
    if (value !== undefined && value !== null && value !== '') return String(value)
  }
  return ''
}

/** 后端字段可能尚未完全对齐，这里做兼容归一化，页面只消费规范字段。 */
export function normalizeCandidate(raw: Record<string, any>): ChatCandidate {
  const record = raw && typeof raw === 'object' ? raw : {}
  return {
    id: firstString(record, ['id', 'candidate_id', 'msgid', 'message_id']),
    msgid: firstString(record, ['msgid', 'message_id', 'id', 'candidate_id']),
    group_id: firstString(record, ['group_id', 'chat_id', 'conversation_id']),
    group_name: firstString(record, ['group_name', 'group', 'chat_name']),
    sender: firstString(record, ['sender', 'sender_name', 'speaker', 'from', 'user_name']),
    created_at: firstString(record, ['created_at', 'sent_at', 'time', 'timestamp', 'date']),
    msg_type: firstString(record, ['msg_type', 'message_type', 'type', 'content_type']),
    content: firstString(record, ['content', 'text', 'body', 'message']),
    asr_text: firstString(record, ['asr_text', 'asr', 'transcript', 'speech_text']),
    status: firstString(record, ['status', 'state', 'review_status']) || 'pending',
    raw: record,
  }
}

function queryString(params: Record<string, string | number | undefined | null>): string {
  const query = new URLSearchParams()
  Object.entries(params).forEach(([key, value]) => {
    if (value !== undefined && value !== null && value !== '') query.set(key, String(value))
  })
  const tail = query.toString()
  return tail ? `?${tail}` : ''
}

export function listCandidates(
  params: { status?: string; group_id?: string; limit?: number } = {},
): Promise<CandidatesResult> {
  return chatCaptureRequest<CandidatesResult>(() =>
    get(`${BASE}/candidates${queryString(params)}`),
  ).then((data) => {
    const payload = (data ?? {}) as Record<string, any>
    const source = Array.isArray(payload)
      ? payload
      : payload.candidates ?? payload.items ?? payload.list ?? []
    const list = Array.isArray(source) ? source : []
    return {
      candidates: list
        .filter((item) => item && typeof item === 'object')
        .map((item) => normalizeCandidate(item as Record<string, any>)),
      total: typeof payload.total === 'number' ? payload.total : list.length,
    }
  })
}

export function importChat(payload: ImportPayload): Promise<ImportResult> {
  return chatCaptureRequest<ImportResult>(() =>
    post(`${BASE}/import`, {
      group_id: payload.group_id.trim(),
      hours: payload.hours,
      kb_id: payload.kb_id || CHAT_CAPTURE_KB_ID,
    }),
  )
}

export function reviewCandidates(payload: ReviewPayload): Promise<ReviewResult> {
  return chatCaptureRequest<ReviewResult>(() =>
    post(`${BASE}/review`, {
      candidate_ids: payload.candidate_ids,
      decision: payload.decision,
      reviewer: payload.reviewer.trim(),
      ...(payload.reason && payload.reason.trim() ? { reason: payload.reason.trim() } : {}),
    }),
  )
}
