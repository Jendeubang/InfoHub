// 文档治理 API（T-14/T-25/T-26）—— 后端扩展接口，additive-only。
import { get, post, put } from '@/utils/request'

export interface LifecycleRow {
  id: string
  knowledge_id: string
  knowledge_base_id: string
  tenant_id: number
  doc_no: string
  doc_version: string
  status: 'draft' | 'in_review' | 'published' | 'superseded' | 'expired' | 'archived'
  owner_dept_id?: number | null
  effective_from?: string | null
  effective_to?: string | null
  reviewed_by?: string
  reviewed_at?: string | null
  published_at?: string | null
  title?: string
  file_name?: string
  file_type?: string
  owner_dept_name?: string
  owner_wecom_userid?: string
  owner_name?: string
  retrievable?: boolean
  retrieval_status_label?: string
}

export interface TransitionPayload {
  event: string
  actor_id?: string
  actor_dept_ids?: number[]
  effective_from?: string
  reason?: string
}

export async function listLedger(params: { status?: string; expiring_days?: number; limit?: number } = {}) {
  const q = new URLSearchParams()
  if (params.status) q.set('status', params.status)
  if (params.expiring_days) q.set('expiring_days', String(params.expiring_days))
  if (params.limit) q.set('limit', String(params.limit))
  const query = q.toString()
  return get<LifecycleRow[]>(`/api/v1/ext/doc/ledger${query ? `?${query}` : ''}`)
}

export async function transition(knowledgeId: string, payload: TransitionPayload) {
  return post<LifecycleRow>(`/api/v1/ext/doc/${encodeURIComponent(knowledgeId)}/transition`, payload)
}

export async function assignDocOwner(
  knowledgeId: string,
  payload: { owner_wecom_userid: string; owner_name?: string },
) {
  return put(`/api/v1/ext/doc/${encodeURIComponent(knowledgeId)}/owner`, payload)
}

export async function listDepartments() {
  return get<Array<{ id: number; name: string; parentid: number; order: number }>>(
    '/api/v1/ext/wecom/departments'
  )
}

export async function listUsers() {
  return get<Array<{ userid: string; name: string; status: string }>>(
    '/api/v1/ext/wecom/users'
  )
}

export async function listGrants(kbId: string) {
  return get<Array<{ dept_id: number; include_children: boolean }>>(
    `/api/v1/ext/wecom/grants?kb_id=${encodeURIComponent(kbId)}`
  )
}

export async function setGrants(kbId: string, deptIds: number[], includeChildren = false) {
  return put(`/api/v1/ext/wecom/grants`, {
    kb_id: kbId, dept_ids: deptIds, include_children: includeChildren,
  })
}

export async function listWhitelist(kbId: string) {
  return get<Array<{ subject_type: 'user' | 'dept'; subject_id: string }>>(
    `/api/v1/ext/wecom/whitelist?kb_id=${encodeURIComponent(kbId)}`
  )
}

export async function setWhitelist(
  kbId: string, entries: Array<{ subject_type: 'user' | 'dept'; subject_id: string }>
) {
  return put('/api/v1/ext/wecom/whitelist', { kb_id: kbId, entries })
}

export async function listKBs() {
  return get<Array<{ id: string; name: string }>>('/api/v1/ext/wecom/kb-list')
}

export async function getVisibility(kbId: string) {
  return get<{ kb_id: string; level: 'public' | 'dept' | 'whitelist' }>(
    `/api/v1/ext/wecom/visibility/${encodeURIComponent(kbId)}`
  )
}

export async function setVisibility(kbId: string, level: 'public' | 'dept' | 'whitelist') {
  return put(`/api/v1/ext/wecom/visibility/${encodeURIComponent(kbId)}`, { level })
}

export interface ContactsSyncStats {
  departments: number
  users: number
  disabled: number
  duration: string
  synced_at: string
}

export async function syncWecomContacts() {
  return post<ContactsSyncStats>('/api/v1/ext/wecom/contacts/sync', {})
}

// 权限透视镜（三视角沙盘模拟：Web/私聊、WorkBuddy 员工 MCP、群聊防串密）
export type PermissionPreviewScenario = 'dm_web' | 'workbuddy_mcp' | 'group_bot'

export interface PreviewSubjectItem {
  source: 'wecom' | 'local'
  wecom_userid?: string
  local_user_id?: string
  name: string
  email?: string
  status: 'active' | 'disabled'
  departments: string[]
  mcp_provisioned: boolean
  mcp_enabled: boolean
  mcp_endpoint_name?: string
  mcp_token_hint?: string
}

export interface PermissionPreviewMCPInfo {
  status: 'bound_active' | 'bound_disabled' | 'not_provisioned'
  endpoint_id?: string
  endpoint_name?: string
  token_hint?: string
  tools?: string[]
  knowledge_base_ids?: string[]
  last_used_at?: string | null
  note: string
}

export interface PermissionPreviewKBDecision {
  kb_id: string
  kb_name: string
  visibility: 'public' | 'dept' | 'whitelist' | string
  sensitivity_level: 'PUBLIC' | 'INTERNAL' | 'SENSITIVE' | 'RESTRICTED' | string
  allowed: boolean
  warning: boolean
  decision_code: string
  reason: string
  total_docs: number
  published_docs: number
  blocked_lifecycle_docs: number
  authorized_targets?: string
}

export interface PermissionPreviewHit {
  kb_id: string
  kb_name: string
  sensitivity_level: string
  knowledge_id: string
  title: string
  snippet?: string
  lifecycle_status: string
  block_type?: 'permission' | 'lifecycle' | string
  block_reason?: string
}

export interface PermissionPreviewResult {
  subject: PreviewSubjectItem
  scenario: PermissionPreviewScenario
  query: string
  mcp: PermissionPreviewMCPInfo
  summary: {
    total_kbs: number
    allowed_kbs: number
    denied_kbs: number
    allowed_hit_docs: number
    blocked_hit_docs: number
  }
  kb_decisions: PermissionPreviewKBDecision[]
  allowed_hits: PermissionPreviewHit[]
  blocked_hits: PermissionPreviewHit[]
}

export async function listPermissionPreviewSubjects() {
  return get<PreviewSubjectItem[]>('/api/v1/ext/wecom/permission-preview/subjects')
}

export async function runPermissionPreview(payload: {
  wecom_userid?: string
  local_user_id?: string
  scenario: PermissionPreviewScenario
  query?: string
  limit?: number
}) {
  return post<PermissionPreviewResult>('/api/v1/ext/wecom/permission-preview', payload)
}
