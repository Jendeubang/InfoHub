// 群聊双模式自动沉淀 API —— /api/v1/chat-capture
import { del, get, post, put } from '@/utils/request'
import type { SensitivityLevel } from '@/config/sensitivityLevel'

const BASE = '/api/v1/chat-capture'

export type ReviewDecision = 'approve' | 'reject'
export type CaptureMode = 'summary' | 'per_message' | 'both'
export type PublishMode = 'manual_review' | 'auto_publish'
export type PeriodType = 'daily' | 'weekly' | 'monthly'

export interface PeriodArchive {
  id: string
  tenant_id?: number
  chat_id: string
  group_name: string
  period_type: PeriodType
  period_key: string
  target_kb_id: string
  knowledge_id: string
  content_hash: string
  summary_markdown: string
  source_count: number
  parse_status?: string
  parse_error?: string
  updated_at: string
}

export interface RollupResult {
  chat_id: string
  group_name: string
  daily_updated: number
  weekly_updated: number
  monthly_updated: number
  skipped: number
  titles?: string[]
}

export interface GroupCaptureConfig {
  chat_id: string
  tenant_id?: number
  group_name: string
  target_kb_id: string
  sensitivity_level: SensitivityLevel
  capture_mode: CaptureMode
  publish_mode: PublishMode
  summary_window_minutes: number
  auto_save_images?: boolean
  auto_save_files?: boolean
  min_image_bytes?: number
  enabled: boolean
  updated_by?: string
  updated_at?: string
}

export interface UpsertGroupConfigPayload {
  chat_id: string
  group_name?: string
  target_kb_id: string
  sensitivity_level?: SensitivityLevel
  capture_mode?: CaptureMode
  publish_mode?: PublishMode
  summary_window_minutes?: number
  auto_save_images?: boolean
  auto_save_files?: boolean
  min_image_bytes?: number
  enabled?: boolean
}

export interface ImportPayload {
  group_id: string
  hours: number
  kb_id?: string
  capture_mode?: CaptureMode | ''
}

export interface ImportResult {
  imported?: number
  accepted?: number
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
  record_kind: 'message' | 'summary' | string
  sensitivity_level: SensitivityLevel | string
  target_kb_id: string
  content: string
  asr_text: string
  status: string
  reviewer: string
  reason: string
  raw: Record<string, unknown>
}

export interface CandidatesResult {
  candidates: ChatCandidate[]
  total?: number
}

export interface ReviewPayload {
  candidate_ids: string[]
  decision: ReviewDecision
  reason?: string
}

export interface ReviewResult {
  decision?: string
  document_title?: string
  reviewer?: string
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
  if (response.success === false || (error !== undefined && error !== null)) {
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
    record_kind: firstString(record, ['record_kind']) || 'message',
    sensitivity_level: firstString(record, ['sensitivity_level']) || 'SENSITIVE',
    target_kb_id: firstString(record, ['target_kb_id', 'kb_id']),
    content: firstString(record, ['content', 'text', 'body', 'message']),
    asr_text: firstString(record, ['asr_text', 'asr', 'transcript', 'speech_text']),
    status: firstString(record, ['status', 'state', 'review_status']) || 'pending',
    reviewer: firstString(record, ['reviewer']),
    reason: firstString(record, ['reason']),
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
      ...(payload.kb_id ? { kb_id: payload.kb_id } : {}),
      ...(payload.capture_mode ? { capture_mode: payload.capture_mode } : {}),
    }),
  )
}

export function reviewCandidates(payload: ReviewPayload): Promise<ReviewResult> {
  return chatCaptureRequest<ReviewResult>(() =>
    post(`${BASE}/review`, {
      candidate_ids: payload.candidate_ids,
      decision: payload.decision,
      ...(payload.reason && payload.reason.trim() ? { reason: payload.reason.trim() } : {}),
    }),
  )
}

export function listGroupConfigs(): Promise<GroupCaptureConfig[]> {
  return chatCaptureRequest<{ groups?: GroupCaptureConfig[] }>(() =>
    get(`${BASE}/groups`),
  ).then((data) => (Array.isArray(data?.groups) ? data.groups : []))
}

export function upsertGroupConfig(payload: UpsertGroupConfigPayload): Promise<GroupCaptureConfig> {
  return chatCaptureRequest<GroupCaptureConfig>(() => put(`${BASE}/groups`, payload))
}

export function deleteGroupConfig(chatId: string): Promise<void> {
  return chatCaptureRequest<void>(() =>
    del(`${BASE}/groups/${encodeURIComponent(chatId)}`),
  )
}

export function summarizeGroup(chatId: string): Promise<ChatCandidate | null> {
  return chatCaptureRequest<Record<string, any> | null>(() =>
    post(`${BASE}/groups/${encodeURIComponent(chatId)}/summarize`, {}),
  ).then((data) => (data ? normalizeCandidate(data) : null))
}

export function listPeriodArchives(
  params: { chat_id?: string; period_type?: PeriodType | ''; limit?: number } = {},
): Promise<PeriodArchive[]> {
  return chatCaptureRequest<{ archives?: PeriodArchive[] }>(() =>
    get(`${BASE}/archives${queryString(params)}`),
  ).then((data) => (Array.isArray(data?.archives) ? data.archives : []))
}

export function triggerGroupRollup(chatId: string, days = 35): Promise<RollupResult> {
  return chatCaptureRequest<RollupResult>(() =>
    post(`${BASE}/groups/${encodeURIComponent(chatId)}/rollup`, { days }),
  )
}
