import { get, post, put, del } from '@/utils/request'

export type McpEndpointToolGroup = 'retrieve' | 'chat' | 'wiki' | 'ingest'

export interface McpEndpoint {
  id: string
  tenant_id: number
  name: string
  description: string
  enabled: boolean
  token_hint: string
  knowledge_base_ids: string[]
  tools: string[]
  default_agent_id: string
  bound_user_id?: string
  rate_limit_per_minute: number
  /** Public path the MCP client connects to, relative to the server origin. */
  path: string
  last_used_at?: string | null
  created_at: string
  updated_at: string
  /** Only present on create / rotate responses; shown once. */
  token?: string
}

export interface McpEndpointToolDefinition {
  name: string
  group: McpEndpointToolGroup
  destructive: boolean
}

export interface McpEndpointToolCatalog {
  groups: McpEndpointToolGroup[]
  tools: McpEndpointToolDefinition[]
  default_tools: string[]
}

export interface McpEndpointPayload {
  name?: string
  description?: string
  enabled?: boolean
  knowledge_base_ids?: string[]
  tools?: string[]
  default_agent_id?: string
  bound_user_id?: string
  rate_limit_per_minute?: number
}

interface Envelope<T> {
  success: boolean
  data: T
}

export function listMcpEndpoints() {
  return get<Envelope<McpEndpoint[]>>('/api/v1/mcp-endpoints')
}

export function getMcpEndpointToolCatalog() {
  return get<Envelope<McpEndpointToolCatalog>>('/api/v1/mcp-endpoints/tools')
}

export function createMcpEndpoint(data: McpEndpointPayload) {
  return post<Envelope<McpEndpoint>>('/api/v1/mcp-endpoints', data)
}

export function updateMcpEndpoint(id: string, data: McpEndpointPayload) {
  return put<Envelope<McpEndpoint>>(`/api/v1/mcp-endpoints/${id}`, data)
}

export function deleteMcpEndpoint(id: string) {
  return del(`/api/v1/mcp-endpoints/${id}`)
}

export function rotateMcpEndpointToken(id: string) {
  return post<Envelope<McpEndpoint>>(`/api/v1/mcp-endpoints/${id}/rotate-token`, {})
}

export interface BoundUserCandidate {
  userid: string
  name: string
  status?: string
}

/** 可选拉取企微已同步员工列表，用于 MCP 端点绑定具体员工（无权限或未同步时静默返回空数组）。 */
export async function listBoundUserCandidates(): Promise<BoundUserCandidate[]> {
  try {
    const res: any = await get<any>('/api/v1/ext/wecom/users')
    const list = Array.isArray(res) ? res : (Array.isArray(res?.data) ? res.data : [])
    return list.filter((u: any) => u && u.userid && (!u.status || u.status === 'active'))
  } catch {
    return []
  }
}

/** 获取当前登录员工专属的 WorkBuddy MCP 端点（员工自助，无需管理员权限）。 */
export function getMyWorkBuddyEndpoint() {
  return get<Envelope<McpEndpoint | null>>('/api/v1/mcp-endpoints/me')
}

/** 员工自助一键生成（或重置令牌）绑定自身身份的 WorkBuddy 纯检索 MCP 端点。 */
export function provisionMyWorkBuddyEndpoint(rotate = false) {
  return post<Envelope<McpEndpoint>>('/api/v1/mcp-endpoints/me/provision', { rotate })
}
