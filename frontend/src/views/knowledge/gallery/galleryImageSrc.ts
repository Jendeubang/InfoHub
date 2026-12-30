import {
  buildProtectedFileRequest,
  isProviderFileURL,
  resolveProtectedFileAccess,
  type ProtectedFileRequest,
} from '../../../utils/protectedFileAccess.ts'

export interface GalleryImageRequestOptions {
  /** 请求后端生成压缩缩略图（仅用于画廊网格，不影响查看器原图）。 */
  thumb?: boolean
  /** 缩略图最长边像素（默认 480）。 */
  width?: number
}

const DEFAULT_THUMB_WIDTH = 480

/**
 * The proxy request that loads one gallery image, or null when the browser can
 * render the URL as is.
 *
 * Stored images are storage handles (local://, minio://, cos://, s3://,
 * storage://<backend>/..., resource://) that no browser can open; they go
 * through the knowledge-base file proxy, which is also what authorises a
 * viewer of a KB shared from another tenant. The scheme list is the one
 * protectedFileAccess owns, so the gallery cannot drift from chat and wiki.
 */
export function galleryImageRequest(
  rawUrl: string,
  kbId: string,
  options?: GalleryImageRequestOptions,
): ProtectedFileRequest | null {
  if (!rawUrl || !isProviderFileURL(rawUrl)) return null
  const req = buildProtectedFileRequest(rawUrl, resolveProtectedFileAccess({ mode: 'knowledgeBase', kbId }))
  if (!req || !options?.thumb) return req
  const width = options.width && options.width > 0 ? Math.round(options.width) : DEFAULT_THUMB_WIDTH
  const sep = req.url.includes('?') ? '&' : '?'
  return {
    ...req,
    url: `${req.url}${sep}thumb=1&w=${width}`,
  }
}
