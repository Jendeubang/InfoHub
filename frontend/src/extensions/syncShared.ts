// 乐享同步共享类型 / 常量 / 信封处理（无 @/ 别名依赖，便于 node:test 直接加载）。
// api/sync.ts 负责网络层；视图与测试都从这里取纯逻辑。

export const SYNC_ERROR_CODES = {
  invalidParam: 40001,
  compliance: 40301,
  forbidden: 40302,
  notFound: 40401,
  conflict: 40901,
  rateLimited: 42901,
  internal: 50001,
  wal: 50002,
  upstream: 50301,
} as const

export type SyncErrorCode = (typeof SYNC_ERROR_CODES)[keyof typeof SYNC_ERROR_CODES]

export type ContentType = 'body' | 'summary' | 'faq' | 'attachment'
export const ALL_CONTENT_TYPES: ContentType[] = ['body', 'summary', 'faq', 'attachment']

export type SourceType = 'kb_document' | 'message_artifact'
export type SyncState = 'pending' | 'syncing' | 'synced' | 'failed' | 'skipped' | 'blocked' | 'denied' | 'dead'
export type SyncResult = 'success' | 'blocked' | 'denied' | 'failed' | ''

export interface RuntimeMode {
  source_mode: string
  writer_mode: string
  effective: string
}

export interface ContentResult {
  content_type: ContentType
  state: SyncState
  result: SyncResult
  reason?: string
  error_code?: string
  target_entry_id?: string
  target_hash?: string
}

/** 前段字段与后端 SyncTarget wire shape 一致，其余为可选展示字段。 */
export interface SyncMapping {
  mapping_id: string
  space_id: string
  parent_entry_id: string
  source_type?: SourceType
  tenant_id?: number
  kb_id?: string
  kb_name?: string
  content_types?: ContentType[]
  sync_confirmed?: boolean
  classification_path?: string
  enabled?: boolean
  target_entry_id?: string
  last_sync_state?: SyncState
  last_sync_at?: string
  sync_confirmed_by?: string
  sync_confirmed_at?: string
  sync_confirm_basis?: string
  compliance_conclusion?: 'public' | 'restricted' | string
  cl02_signed?: boolean
  conflict_policy?: string
  attachment_count?: number
  modified_at?: string
}

export interface MappingResult {
  runtime_mode: RuntimeMode
  mappings: SyncMapping[]
  modified_at?: string
}

export interface SyncStatusResult {
  source_type: SourceType
  source_id: string
  state: SyncState
  source_version?: string
  source_hash: string
  target_hash: string
  target_entry_id: string
  result: SyncResult
  decision?: 'allow' | 'deny' | string
  last_audit_id?: number | string | null
  last_sync_at?: string
  last_error?: string
  trigger?: string
  request_id?: string
  runtime_mode: RuntimeMode
  content_results?: ContentResult[]
  partial?: boolean
  content_revision?: number
  page_key?: string
  kb_id?: string
  error_code?: string
  alert_id?: string
  alert_message?: string
  attachment_count?: number
}

export interface SyncJob {
  job_id: string
  source_type: SourceType
  source_id: string
  kb_id?: string
  kb_name?: string
  mapping_id?: string
  state: SyncState
  result?: SyncResult
  decision?: 'allow' | 'deny' | string
  trigger?: string
  attempt?: number
  retry_count?: number
  cost_ms?: number
  source_hash?: string
  target_hash?: string
  target_entry_id?: string
  last_error?: string
  error_code?: string
  request_id?: string
  created_at?: string
  finished_at?: string
  content_results?: ContentResult[]
  partial?: boolean
  page_key?: string
  runtime_mode?: RuntimeMode
  last_audit_id?: number | string | null
  alert_id?: string
  alert_message?: string
  attachment_count?: number
}

export interface JobsResult {
  jobs: SyncJob[]
  request_id?: string
  runtime_mode?: RuntimeMode
}

export interface TriggerResult {
  accepted: boolean
  job_id: string
  dedup?: boolean
  state?: SyncState
  request_id?: string
}

export interface SaveMappingPayload extends SyncMapping {
  compliance_conclusion?: 'public' | 'restricted' | string
  compliance_confirmed_by?: string
  compliance_confirmed_at?: string
  compliance_basis?: string
  compliance_second_confirm?: boolean
  cl02_signed?: boolean
}

export interface SyncEnvelope<T> {
  success: boolean
  data: T
  error?: { code?: number | string; message?: string; details?: unknown }
}

/** 业务/HTTP 错误统一形态：code 为后端数字码，message 为可读文案。 */
export class SyncApiError extends Error {
  readonly code?: number
  readonly httpStatus?: number
  readonly details?: unknown

  constructor(message: string, code?: number, httpStatus?: number, details?: unknown) {
    super(message)
    this.name = 'SyncApiError'
    this.code = code
    this.httpStatus = httpStatus
    this.details = details
  }
}

/** 把 request 拦截器抛出的错误规范化；兼容 error.code 顶层与 error.error.code 嵌套。 */
export function toSyncApiError(e: unknown): SyncApiError {
  const raw = (e && typeof e === 'object' ? e : {}) as Record<string, any>
  const codeRaw = raw?.error?.code ?? raw?.code
  const code = codeRaw === undefined || codeRaw === null || codeRaw === '' ? undefined : Number(codeRaw)
  const message = raw?.error?.message || raw?.message || '同步服务请求失败'
  return new SyncApiError(
    message,
    Number.isFinite(code) ? code : undefined,
    typeof raw.status === 'number' ? raw.status : undefined,
    raw?.error?.details ?? raw?.details,
  )
}

/** 显式解包统一信封。success=false 也必须抛错，避免把错误信封当数据渲染。 */
export function unwrapSyncEnvelope<T>(response: SyncEnvelope<T> | null | undefined): T {
  if (!response || typeof response !== 'object' || !('success' in response)) {
    throw new SyncApiError('同步服务返回格式异常')
  }
  if (response.success === false) {
    const code = response.error?.code === undefined ? undefined : Number(response.error.code)
    throw new SyncApiError(
      response.error?.message || '同步服务返回失败',
      Number.isFinite(code) ? code : undefined,
      undefined,
      response.error?.details,
    )
  }
  return response.data
}
