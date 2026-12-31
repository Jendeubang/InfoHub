// 图片检索 API：支持「搜图里的文字（零费用本地 RapidOCR）」与「以图搜相似图」
import { get, post } from '@/utils/request'

export interface ImageSearchResult {
  id: string
  content: string
  knowledge_id: string
  knowledge_title: string
  knowledge_base_id: string
  chunk_type: string
  score: number
  image_info?: string
  matched_images?: Array<{ chunk_id: string; knowledge_base_id: string; url: string }>
}

export interface OCRImageItem {
  chunk_id: string
  knowledge_id: string
  knowledge_base_id: string
  kb_name: string
  knowledge_title: string
  url: string
  caption: string
  ocr_text: string
  snippet: string
  updated_at: string
}

export interface OCRImageSearchResponse {
  query: string
  total: number
  with_ocr_total: number
  items: OCRImageItem[]
}

export interface BackfillOCRStats {
  scanned: number
  updated: number
  empty: number
  failed: number
}

type Envelope<T> = {
  success: boolean
  data: T
  error?: { message: string }
}

/**
 * 跨授权知识库搜索画廊图片 OCR 识别文字、描述与来源文档标题。
 */
export async function searchImagesByOCR(params: {
  q?: string
  kbIds?: string[]
  limit?: number
  offset?: number
}): Promise<OCRImageSearchResponse> {
  const qs = new URLSearchParams()
  if (params.q && params.q.trim()) qs.set('q', params.q.trim())
  if (params.kbIds && params.kbIds.length > 0) qs.set('kb_ids', params.kbIds.join(','))
  qs.set('limit', String(params.limit || 24))
  if (params.offset && params.offset > 0) qs.set('offset', String(params.offset))
  const response = await get<Envelope<OCRImageSearchResponse>>(`/api/v1/ext/image-search/ocr?${qs.toString()}`)
  if (!response.success) {
    throw new Error(response.error?.message || '图片文字检索失败')
  }
  return response.data || { query: params.q || '', total: 0, with_ocr_total: 0, items: [] }
}

/**
 * 管理员触发：对缺失 OCR 文本的画廊图片执行零费用本地 RapidOCR 批量补识。
 */
export async function triggerBackfillGalleryOCR(limit = 50): Promise<BackfillOCRStats> {
  const response = await post<Envelope<BackfillOCRStats>>(
    `/api/v1/ext/chat-capture/backfill-ocr?limit=${encodeURIComponent(String(limit))}`,
    {},
  )
  if (!response.success) {
    throw new Error(response.error?.message || '补全图片 OCR 失败')
  }
  return response.data
}

/**
 * 用图片检索知识库。
 * @param imageBase64 data URI（data:image/xxx;base64,...）或纯 base64
 * @param knowledgeBaseIds 限定知识库；空数组表示全部有权限的库
 */
export async function searchByImage(
  imageBase64: string,
  knowledgeBaseIds: string[],
  matchCount = 10,
): Promise<ImageSearchResult[]> {
  // 后端强制要求检索范围非空：至少传一个知识库 ID
  if (!knowledgeBaseIds.length) {
    throw new Error('请先选择或等待加载知识库')
  }
  const body: Record<string, unknown> = {
    query_image: imageBase64,
    knowledge_base_ids: knowledgeBaseIds,
    match_count: matchCount,
  }
  const response = await post<Envelope<ImageSearchResult[]>>(
    '/api/v1/knowledge-search',
    body,
  )
  if (!response.success) {
    throw new Error(response.error?.message || '图片检索失败')
  }
  return response.data || []
}
