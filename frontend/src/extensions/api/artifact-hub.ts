import { del, get, getDown, post } from '@/utils/request'

export type GeneratedArtifactFormat = 'pdf' | 'docx' | 'xlsx' | 'md'

export interface GeneratedArtifactItem {
  id: string
  tenant_id: number
  owner_user_id: string
  owner_name: string
  source_channel: string // 'web' | 'im_wecom' | 'im_bot' | 'manual'
  session_id: string
  session_title: string
  message_id: string
  title: string
  file_name: string
  file_type: string // '.pdf' | '.docx' | '.xlsx' | '.md'
  mime_type: string
  file_size: number
  content_markdown?: string
  created_at: string
}

export interface GeneratedArtifactListResp {
  success: boolean
  data: GeneratedArtifactItem[]
  total: number
  page: number
  page_size: number
  can_view_all: boolean
}

export function listGeneratedArtifacts(params: {
  keyword?: string
  fileTypes?: string[]
  source?: string
  scope?: 'mine' | 'all'
  page?: number
  pageSize?: number
} = {}) {
  const query: Record<string, string | number> = {}
  if (params.keyword?.trim()) query.keyword = params.keyword.trim()
  if (params.fileTypes?.length) query.file_types = params.fileTypes.join(',')
  if (params.source && params.source !== 'all') query.source = params.source
  if (params.scope) query.scope = params.scope
  if (params.page) query.page = params.page
  if (params.pageSize) query.page_size = params.pageSize
  return get<GeneratedArtifactListResp>('/api/v1/ext/artifacts', { params: query })
}

export function createGeneratedArtifact(payload: {
  title: string
  content: string
  format: GeneratedArtifactFormat
  session_id?: string
  session_title?: string
  message_id?: string
  source_channel?: string
}) {
  return post<GeneratedArtifactItem>('/api/v1/ext/artifacts', payload)
}

export function getGeneratedArtifactContent(id: string) {
  return get<GeneratedArtifactItem>(`/api/v1/ext/artifacts/${encodeURIComponent(id)}/content`)
}

export function downloadGeneratedArtifact(id: string, format?: GeneratedArtifactFormat): Promise<Blob> {
  const q = format ? `?format=${encodeURIComponent(format)}` : ''
  return getDown(`/api/v1/ext/artifacts/${encodeURIComponent(id)}/download${q}`)
}

export function deleteGeneratedArtifact(id: string) {
  return del(`/api/v1/ext/artifacts/${encodeURIComponent(id)}`)
}

export function archiveArtifactToKB(id: string, kbId: string) {
  return post<{ knowledge_id: string; pending_approval: boolean }>(
    `/api/v1/ext/artifacts/${encodeURIComponent(id)}/archive-kb`,
    { kb_id: kbId },
  )
}
