// 日志审计管理台 API（ADR-012 / T-39）
import { get, getDown, post } from '@/utils/request'

export interface AuditRow {
  id: number
  tenant_id: number
  actor_user_id: string
  actor_role: string
  action: string
  scope_type: string
  scope_id: string
  target_type: string
  target_id: string
  request_path: string
  request_method: string
  client_ip?: string
  outcome: string
  details: Record<string, unknown> | string | null
  created_at: string
  session_id?: string
  request_id?: string
}

export interface AuditListResponse {
  success: boolean
  data: AuditRow[]
  next_cursor?: number
  message?: string
}

export interface AuditQuery {
  after_id?: number
  limit?: number
  action?: string
  outcome?: string
  actor?: string
  keyword?: string
  ip?: string
  tenant_id?: number
  from?: string
  to?: string
}

export async function listAuditConsole(params: AuditQuery = {}): Promise<AuditListResponse> {
  const qs = new URLSearchParams()
  Object.entries(params).forEach(([key, value]) => {
    if (value !== undefined && value !== null && value !== '') qs.append(key, String(value))
  })
  const tail = qs.toString()
  const response = await get<AuditListResponse>(
    `/api/v1/system/admin/audit-log/all${tail ? `?${tail}` : ''}`,
  )
  return response as unknown as AuditListResponse
}

export interface ApprovalRequestItem {
  id: string
  tenant_id: number
  operation: string
  target_ref: string
  reason: string
  initiator_id: string
  approver1_id: string
  approver1_at?: string
  approver2_id: string
  approver2_at?: string
  status: 'pending' | 'approved' | 'consumed' | 'rejected' | 'expired'
  expires_at: string
  created_at: string
}

export async function createApprovalRequest(req: {
  operation: string
  target_ref?: string
  reason?: string
}): Promise<ApprovalRequestItem> {
  const response = await post<{ success: boolean; data: ApprovalRequestItem }>(
    '/api/v1/ext/auditguard/requests',
    req,
  )
  return (response as any)?.data ?? (response as any)
}

export async function listApprovalRequests(status?: string): Promise<ApprovalRequestItem[]> {
  const qs = status ? `?status=${encodeURIComponent(status)}` : ''
  const response = await get<{ success: boolean; data: ApprovalRequestItem[] }>(
    `/api/v1/ext/auditguard/requests${qs}`,
  )
  return (response as any)?.data ?? []
}

export async function approveApprovalRequest(id: string): Promise<ApprovalRequestItem> {
  const response = await post<{ success: boolean; data: ApprovalRequestItem }>(
    `/api/v1/ext/auditguard/requests/${encodeURIComponent(id)}/approve`,
    {},
  )
  return (response as any)?.data ?? (response as any)
}

export async function rejectApprovalRequest(id: string): Promise<ApprovalRequestItem> {
  const response = await post<{ success: boolean; data: ApprovalRequestItem }>(
    `/api/v1/ext/auditguard/requests/${encodeURIComponent(id)}/reject`,
    {},
  )
  return (response as any)?.data ?? (response as any)
}

export async function claimApprovalToken(id: string): Promise<{ approval_id: string; expires_at: string; request_id: string }> {
  const response = await post<{ approval_id: string; expires_at: string; request_id: string }>(
    `/api/v1/ext/auditguard/requests/${encodeURIComponent(id)}/token`,
    {},
  )
  return response as unknown as { approval_id: string; expires_at: string; request_id: string }
}

export async function exportAuditConsole(params: AuditQuery, approvalID: string): Promise<Blob> {
  const qs = new URLSearchParams()
  Object.entries(params).forEach(([key, value]) => {
    if (value !== undefined && value !== null && value !== '') qs.append(key, String(value))
  })
  qs.append('approval_id', approvalID)
  return getDown(`/api/v1/system/admin/audit-log/all/export?${qs.toString()}`)
}
