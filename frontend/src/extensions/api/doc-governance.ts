// 文档治理 API（T-14/T-25/T-26）—— 后端扩展接口，additive-only。
import { del, get, post, put } from '@/utils/request'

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
  kb_name?: string
  folder_path?: string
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

export async function listLedger(params: { status?: string; kb_id?: string; expiring_days?: number; limit?: number } = {}) {
  const q = new URLSearchParams()
  if (params.status) q.set('status', params.status)
  if (params.kb_id) q.set('kb_id', params.kb_id)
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

export async function batchAssignDocOwner(payload: {
  knowledge_ids: string[]
  owner_wecom_userid: string
  owner_name?: string
}) {
  return post<{ updated: number; owner_wecom_userid: string; owner_name: string }>(
    '/api/v1/ext/doc/owners/batch',
    payload,
  )
}

export interface FolderOwnerRule {
  kb_id: string
  kb_name?: string
  folder_path: string
  owner_wecom_userid: string
  owner_name: string
  include_subfolders: boolean
  updated_by?: string
  updated_at?: string
}

export async function listFolderOwners(kbId?: string) {
  const q = kbId ? `?kb_id=${encodeURIComponent(kbId)}` : ''
  return get<{ rules: FolderOwnerRule[]; folders: string[] }>(`/api/v1/ext/doc/folder-owners${q}`)
}

export async function assignFolderDocOwner(payload: {
  kb_id: string
  folder_path: string
  include_subfolders?: boolean
  owner_wecom_userid: string
  owner_name?: string
}) {
  return post<{
    kb_id: string
    folder_path: string
    include_subfolders: boolean
    updated_docs: number
    owner_wecom_userid: string
    owner_name: string
  }>('/api/v1/ext/doc/owners/by-folder', payload)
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

// 知识库文件夹三档权限与上传/删除审核
export interface FolderManagerRule {
  kb_id: string
  kb_name?: string
  folder_path: string
  tenant_id: number
  manager_ids: string[]
  manager_names: string[]
  editor_ids?: string[]
  editor_names?: string[]
  require_upload_review: boolean
  require_delete_review: boolean
  updated_by?: string
  updated_at?: string
}

export interface DocChangeApproval {
  id: string
  tenant_id: number
  kb_id: string
  kb_name: string
  folder_path: string
  knowledge_id: string
  doc_title: string
  action_type: 'upload' | 'delete'
  status: 'pending' | 'approved' | 'rejected'
  requested_by: string
  requester_name: string
  reason: string
  reviewer_ids: string[]
  reviewer_names: string[]
  reviewed_by?: string
  reviewer_name?: string
  review_comment?: string
  can_review: boolean
  is_admin_proxy?: boolean
  created_at: string
  reviewed_at?: string | null
}

export async function listFolderManagers(kbId?: string) {
  const q = kbId ? `?kb_id=${encodeURIComponent(kbId)}` : ''
  return get<FolderManagerRule[]>(`/api/v1/ext/doc/folder-managers${q}`)
}

export async function saveFolderManager(payload: {
  kb_id: string
  folder_path: string
  manager_ids: string[]
  editor_ids?: string[]
  require_upload_review?: boolean
  require_delete_review?: boolean
}) {
  return put<FolderManagerRule | null>('/api/v1/ext/doc/folder-managers', payload)
}

export async function deleteFolderManager(kbId: string, folderPath: string) {
  const q = new URLSearchParams({ kb_id: kbId, folder_path: folderPath })
  return del(`/api/v1/ext/doc/folder-managers?${q.toString()}`)
}

export async function listDocApprovals(params: { status?: string; action_type?: string; kb_id?: string } = {}) {
  const q = new URLSearchParams()
  if (params.status) q.set('status', params.status)
  if (params.action_type) q.set('action_type', params.action_type)
  if (params.kb_id) q.set('kb_id', params.kb_id)
  const qs = q.toString()
  return get<{ items: DocChangeApproval[]; pending_count: number }>(`/api/v1/ext/doc/approvals${qs ? `?${qs}` : ''}`)
}

export async function decideDocApproval(id: string, payload: { decision: 'approve' | 'reject'; comment?: string }) {
  return post<DocChangeApproval>(`/api/v1/ext/doc/approvals/${encodeURIComponent(id)}/decide`, payload)
}

export async function batchDecideDocApprovals(payload: {
  ids: string[]
  decision: 'approve' | 'reject'
  comment?: string
}) {
  return post<{ succeeded: number; failed: number; failures?: Array<{ id: string; error: string }> }>(
    '/api/v1/ext/doc/approvals/batch-decide',
    payload,
  )
}

// 中台注册账号 ↔ 企业微信通讯录成员手动绑定
export interface AccountBindingRow {
  local_user_id: string
  username: string
  email: string
  tenant_role: string
  is_active: boolean
  wecom_userid: string
  wecom_name: string
  wecom_departments: string[]
  wecom_status?: string
}

export interface WecomBindOption {
  userid: string
  name: string
  status: string
  departments: string[]
  bound_local_user_id?: string
}

export async function listAccountBindings() {
  return get<{ accounts: AccountBindingRow[]; wecom_options: WecomBindOption[] }>('/api/v1/ext/wecom/account-bindings')
}

export async function saveAccountBinding(localUserId: string, wecomUserId: string) {
  return put('/api/v1/ext/wecom/account-bindings', {
    local_user_id: localUserId,
    wecom_userid: wecomUserId,
  })
}
