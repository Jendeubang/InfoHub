// 企微会议纪要 & 微盘自动同步插件 API —— /api/v1/ext/wecom-workspace
import { del, get, post, put } from '@/utils/request'
import type { SensitivityLevel } from '@/config/sensitivityLevel'

const BASE = '/api/v1/ext/wecom-workspace'

export type WecomSourceType = 'meeting' | 'wemeet' | 'wedrive'

export interface WecomSyncConfig {
  id: string
  tenant_id?: number
  name: string
  source_type: WecomSourceType
  target_kb_id: string
  sensitivity_level: SensitivityLevel
  owner_dept_id?: number | null
  space_id?: string
  folder_id?: string
  lookback_hours: number
  sync_interval_minutes: number
  enabled: boolean
  last_sync_at?: string | null
  last_sync_status?: string
  last_sync_message?: string
  updated_at?: string
}

export interface UpsertWecomSyncConfigPayload {
  id?: string
  name: string
  source_type: WecomSourceType
  target_kb_id: string
  sensitivity_level?: SensitivityLevel
  owner_dept_id?: number | null
  space_id?: string
  folder_id?: string
  lookback_hours?: number
  sync_interval_minutes?: number
  enabled?: boolean
}

export interface WecomSyncItem {
  id: string
  config_id: string
  source_type: WecomSourceType
  external_id: string
  title: string
  knowledge_id: string
  target_kb_id: string
  status: string
  error_message?: string
  parse_status?: string
  parse_error?: string
  synced_at: string
}

export interface WecomSyncResult {
  config_id: string
  fetched: number
  created: number
  updated: number
  skipped: number
  failed: number
}

function unwrap<T>(resp: any): T {
  if (resp && typeof resp === 'object') {
    if (resp.success === false || resp.error) {
      const msg = typeof resp.error === 'string' ? resp.error : resp.error?.message || '请求失败'
      throw new Error(msg)
    }
    if ('data' in resp) return resp.data as T
  }
  return resp as T
}

export async function listWecomSyncConfigs(): Promise<WecomSyncConfig[]> {
  const res = unwrap<{ configs?: WecomSyncConfig[] }>(await get(`${BASE}/configs`))
  return Array.isArray(res?.configs) ? res.configs : []
}

export async function upsertWecomSyncConfig(payload: UpsertWecomSyncConfigPayload): Promise<WecomSyncConfig> {
  return unwrap<WecomSyncConfig>(await put(`${BASE}/configs`, payload))
}

export async function deleteWecomSyncConfig(id: string): Promise<void> {
  unwrap(await del(`${BASE}/configs/${encodeURIComponent(id)}`))
}

export async function triggerWecomSync(id: string): Promise<WecomSyncResult> {
  return unwrap<WecomSyncResult>(await post(`${BASE}/configs/${encodeURIComponent(id)}/sync`, {}))
}

export async function listWecomSyncItems(configId = '', limit = 50): Promise<WecomSyncItem[]> {
  const qs = new URLSearchParams()
  if (configId) qs.set('config_id', configId)
  if (limit) qs.set('limit', String(limit))
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  const res = unwrap<{ items?: WecomSyncItem[] }>(await get(`${BASE}/items${suffix}`))
  return Array.isArray(res?.items) ? res.items : []
}

export async function reparseKnowledgeDoc(knowledgeId: string): Promise<void> {
  unwrap(await post(`/api/v1/knowledge/${encodeURIComponent(knowledgeId)}/reparse`, {}))
}

export interface WemeetCredentialView {
  configured: boolean
  source: 'db' | 'env' | 'none'
  app_id: string
  sdk_id: string
  secret_id: string
  has_secret_key: boolean
  operator_id: string
  operator_id_type: number
  api_base: string
  webhook_token: string
  has_webhook_aes_key: boolean
  updated_by?: string
  updated_at?: string | null
}

export interface UpsertWemeetCredentialPayload {
  app_id: string
  sdk_id?: string
  secret_id: string
  secret_key?: string
  operator_id?: string
  operator_id_type?: number
  api_base?: string
  webhook_token?: string
  webhook_aes_key?: string
}

export interface WemeetTestResult {
  ok: boolean
  api_base: string
  total_records_24h: number
  message: string
}

export async function getWemeetCredential(): Promise<WemeetCredentialView> {
  return unwrap<WemeetCredentialView>(await get(`${BASE}/wemeet/credential`))
}

export async function saveWemeetCredential(payload: UpsertWemeetCredentialPayload): Promise<WemeetCredentialView> {
  return unwrap<WemeetCredentialView>(await put(`${BASE}/wemeet/credential`, payload))
}

export async function testWemeetCredential(payload?: Partial<UpsertWemeetCredentialPayload>): Promise<WemeetTestResult> {
  return unwrap<WemeetTestResult>(await post(`${BASE}/wemeet/test`, payload || {}))
}
