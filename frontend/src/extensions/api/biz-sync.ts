import { get, post, put, del } from '@/utils/request'

export type BizConnectorType = 'sql_postgres' | 'sql_mysql' | 'http_api'
export type BizAuthType = 'none' | 'bearer' | 'api_key_header' | 'basic'
export type SensitivityLevel = 'PUBLIC' | 'INTERNAL' | 'SENSITIVE' | 'RESTRICTED'

export interface BizConnectorConfig {
  host?: string
  port?: number
  database?: string
  username?: string
  ssl_mode?: string
  sql_query?: string

  endpoint_url?: string
  http_method?: 'GET' | 'POST'
  auth_type?: BizAuthType
  auth_header?: string
  headers?: Record<string, string>
  request_body?: string
  items_path?: string
  cursor_param?: string
  cursor_in_query?: boolean

  external_id_field?: string
  title_template?: string
  content_template?: string
  source_url_template?: string
  cursor_field?: string
  max_rows?: number
}

export interface BizConnectorView {
  id: string
  tenant_id: number
  name: string
  source_system: string
  connector_type: BizConnectorType
  target_kb_id: string
  sensitivity_level: SensitivityLevel
  owner_dept_id?: number
  config: BizConnectorConfig
  has_secret: boolean
  sync_interval_minutes: number
  enabled: boolean
  last_cursor: string
  last_run_at?: string
  last_run_status: string
  last_run_message: string
  updated_by: string
  created_at: string
  updated_at: string
}

export interface BizConnectorInput {
  id?: string
  name: string
  source_system: string
  connector_type: BizConnectorType
  target_kb_id: string
  sensitivity_level: SensitivityLevel
  owner_dept_id?: number
  config: BizConnectorConfig
  secret?: string
  clear_secret?: boolean
  sync_interval_minutes: number
  enabled?: boolean
  cursor?: string
}

export interface BizSyncRun {
  id: string
  tenant_id: number
  connector_id: string
  connector_name: string
  source_system: string
  trigger_type: string
  status: string
  fetched_count: number
  created_count: number
  updated_count: number
  unchanged_count: number
  failed_count: number
  cursor_before: string
  cursor_after: string
  error_message: string
  duration_ms: number
  started_at: string
  finished_at?: string
}

export interface OpenAPIIngestLog {
  id: string
  tenant_id: number
  kb_id: string
  external_id: string
  knowledge_id: string
  source_system: string
  connector_id: string
  trigger_type: string
  action: string
  status: string
  title: string
  source_url: string
  has_snapshot: boolean
  format: string
  sensitivity_level: string
  error_code?: string
  error_message?: string
  duration_ms: number
  created_at: string
}

export interface BizSyncOverview {
  total_connectors: number
  enabled_connectors: number
  failed_connectors: number
  ingest_7d: {
    window_days: number
    total: number
    success: number
    failed: number
    replayable: number
    success_rate: number
    by_source: Array<{
      source_system: string
      total: number
      success: number
      failed: number
      last_ingest_at: string
    }>
  }
}

export interface BizTestPreviewItem {
  external_id: string
  title: string
  content: string
  source_url: string
  cursor?: string
}

export interface BizTestResult {
  sample_count: number
  fields: string[]
  previews: BizTestPreviewItem[]
}

const BASE = '/api/v1/ext/biz-sync'

export async function getBizSyncOverview(): Promise<BizSyncOverview> {
  const res: any = await get(`${BASE}/overview`)
  return res?.data
}

export async function listBizConnectors(): Promise<BizConnectorView[]> {
  const res: any = await get(`${BASE}/connectors`)
  return Array.isArray(res?.data) ? res.data : []
}

export async function createBizConnector(data: BizConnectorInput): Promise<BizConnectorView> {
  const res: any = await post(`${BASE}/connectors`, data)
  return res?.data
}

export async function updateBizConnector(id: string, data: BizConnectorInput): Promise<BizConnectorView> {
  const res: any = await put(`${BASE}/connectors/${encodeURIComponent(id)}`, data)
  return res?.data
}

export async function deleteBizConnector(id: string): Promise<void> {
  await del(`${BASE}/connectors/${encodeURIComponent(id)}`)
}

export async function testBizConnector(data: BizConnectorInput): Promise<BizTestResult> {
  const res: any = await post(`${BASE}/connectors/test`, data)
  return res?.data
}

export async function runBizConnector(id: string): Promise<BizSyncRun> {
  const res: any = await post(`${BASE}/connectors/${encodeURIComponent(id)}/run`, {})
  return res?.data
}

export async function listBizSyncRuns(connectorId?: string, limit = 50): Promise<BizSyncRun[]> {
  const qs = new URLSearchParams({ limit: String(limit) })
  if (connectorId) qs.set('connector_id', connectorId)
  const res: any = await get(`${BASE}/runs?${qs.toString()}`)
  return Array.isArray(res?.data) ? res.data : []
}

export async function listIngestLogs(params: {
  source_system?: string
  status?: string
  trigger_type?: string
  external_id?: string
  limit?: number
}): Promise<OpenAPIIngestLog[]> {
  const qs = new URLSearchParams()
  if (params.source_system) qs.set('source_system', params.source_system)
  if (params.status) qs.set('status', params.status)
  if (params.trigger_type) qs.set('trigger_type', params.trigger_type)
  if (params.external_id) qs.set('external_id', params.external_id)
  qs.set('limit', String(params.limit || 50))
  const res: any = await get(`${BASE}/ingest-logs?${qs.toString()}`)
  return Array.isArray(res?.data) ? res.data : []
}

export async function replayIngestLog(id: string): Promise<{ success: boolean; data?: any; error?: { message: string } }> {
  return (await post(`${BASE}/ingest-logs/${encodeURIComponent(id)}/replay`, {})) as any
}
