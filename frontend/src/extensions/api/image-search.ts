// 以图搜图 API（基于上游 knowledge-search 的 query_image 能力）
import { post } from '@/utils/request'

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

type Envelope<T> = {
  success: boolean
  data: T
  error?: { message: string }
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
