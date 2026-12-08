// 乐享同步 API（M6）—— /api/v1/sync。
// 项目 get()/post() 返回整个响应体，这里统一显式解包 { success, data }，
// 并把服务端 error.code/message 转成前端可判定的 SyncApiError。
import { get, post } from '@/utils/request'
import {
  SyncApiError,
  toSyncApiError,
  unwrapSyncEnvelope,
  type SyncEnvelope,
} from '../syncShared'

export {
  ALL_CONTENT_TYPES,
  SYNC_ERROR_CODES,
  SyncApiError,
  toSyncApiError,
  unwrapSyncEnvelope,
} from '../syncShared'
export type {
  ContentResult,
  ContentType,
  JobsResult,
  MappingResult,
  RuntimeMode,
  SaveMappingPayload,
  SourceType,
  SyncErrorCode,
  SyncJob,
  SyncMapping,
  SyncResult,
  SyncState,
  SyncStatusResult,
  TriggerResult,
} from '../syncShared'

const BASE = '/api/v1/sync'

async function syncRequest<T>(call: () => Promise<unknown>): Promise<T> {
  try {
    const response = await call()
    return unwrapSyncEnvelope<T>(response as SyncEnvelope<T>)
  } catch (e) {
    if (e instanceof SyncApiError) throw e
    throw toSyncApiError(e)
  }
}

function queryString(params: Record<string, string | number | undefined | null>): string {
  const q = new URLSearchParams()
  Object.entries(params).forEach(([key, value]) => {
    if (value !== undefined && value !== null && value !== '') q.set(key, String(value))
  })
  const tail = q.toString()
  return tail ? `?${tail}` : ''
}

export function getMappings(): Promise<import('../syncShared').MappingResult> {
  return syncRequest(() => get(`${BASE}/mapping`))
}

/** 保存映射（整批提交，additive-only；后端按需取用字段）。 */
export function saveMappings(
  mappings: import('../syncShared').SaveMappingPayload[],
): Promise<import('../syncShared').MappingResult> {
  return syncRequest(() => post(`${BASE}/mapping`, { mappings }))
}

/** 单条保存兼容入口：同时带上 mapping 与顶层字段，适配单条/整批两种后端实现。 */
export function saveMapping(
  mapping: import('../syncShared').SaveMappingPayload,
): Promise<import('../syncShared').MappingResult> {
  return syncRequest(() => post(`${BASE}/mapping`, { mapping, ...mapping, mappings: [mapping] }))
}

export function getSyncStatus(
  params: { source_type: import('../syncShared').SourceType; source_id: string },
): Promise<import('../syncShared').SyncStatusResult> {
  return syncRequest(() => get(`${BASE}/status${queryString(params)}`))
}

export function listSyncJobs(
  params: { limit?: number; source_type?: import('../syncShared').SourceType } = {},
): Promise<import('../syncShared').JobsResult> {
  return syncRequest(() => get(`${BASE}/jobs${queryString(params)}`))
}

export function triggerSync(
  payload: { source_type: import('../syncShared').SourceType; source_id: string; source_version?: string },
): Promise<import('../syncShared').TriggerResult> {
  return syncRequest(() => post(`${BASE}/trigger`, payload))
}

export function retryJob(jobId: string): Promise<import('../syncShared').TriggerResult> {
  return syncRequest(() => post(`${BASE}/retry`, { job_id: jobId }))
}

export interface ReplayPayload {
  job_id?: string
  page_key?: string
  reason?: string
}

export function replayDeadLetter(payload: ReplayPayload): Promise<import('../syncShared').TriggerResult> {
  return syncRequest(() => post(`${BASE}/deadletter/replay`, payload))
}

export interface BlockedDecidePayload {
  job_id: string
  decision: 'allow' | 'deny'
  reason?: string
  operator?: string
}

export function decideBlocked(
  payload: BlockedDecidePayload,
): Promise<import('../syncShared').TriggerResult> {
  return syncRequest(() => post(`${BASE}/blocked/decide`, payload))
}
