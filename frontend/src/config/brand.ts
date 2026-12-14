// 运行时白标品牌配置（单一镜像零代码贴牌交付）
// 启动时从 GET /api/v1/system/branding 动态加载，请求失败或离线时优雅回退默认中文品牌。
// 保持 BRAND 为响应式对象，100% 兼容现有所有 `BRAND.name` / `BRAND.knowledgeBase` 引用。
import { reactive } from 'vue'

export interface RuntimeBranding {
  name: string
  knowledgeBase: string
  pageTitle: string
  description: string
  logoUrl: string
  faviconUrl: string
  copyright: string
  supportContact: string
  edition: string
  loaded: boolean
}

export const BRAND = reactive<RuntimeBranding>({
  name: 'InfoHub',
  knowledgeBase: 'InfoHub 知识库',
  pageTitle: 'InfoHub',
  description: 'InfoHub 企业知识中台与智能问答助手',
  logoUrl: '',
  faviconUrl: '',
  copyright: '',
  supportContact: '',
  edition: 'enterprise',
  loaded: false,
})

function applyDocumentBranding() {
  if (typeof document === 'undefined') return
  if (BRAND.pageTitle) {
    document.title = BRAND.pageTitle
  }
  if (BRAND.faviconUrl) {
    let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
    if (!link) {
      link = document.createElement('link')
      link.rel = 'icon'
      document.head.appendChild(link)
    }
    link.href = BRAND.faviconUrl
  }
}

let brandingPromise: Promise<void> | null = null

export function loadRuntimeBranding(): Promise<void> {
  if (brandingPromise) return brandingPromise
  brandingPromise = (async () => {
    try {
      const controller = new AbortController()
      const timer = setTimeout(() => controller.abort(), 3000)
      const resp = await fetch('/api/v1/system/branding', {
        method: 'GET',
        headers: { Accept: 'application/json' },
        signal: controller.signal,
      })
      clearTimeout(timer)
      if (!resp.ok) return
      const payload = await resp.json()
      const data = payload?.data
      if (!data || typeof data !== 'object') return
      if (typeof data.name === 'string' && data.name.trim()) BRAND.name = data.name.trim()
      if (typeof data.knowledge_base === 'string' && data.knowledge_base.trim()) {
        BRAND.knowledgeBase = data.knowledge_base.trim()
      }
      if (typeof data.page_title === 'string' && data.page_title.trim()) {
        BRAND.pageTitle = data.page_title.trim()
      }
      if (typeof data.description === 'string' && data.description.trim()) {
        BRAND.description = data.description.trim()
      }
      if (typeof data.logo_url === 'string') BRAND.logoUrl = data.logo_url.trim()
      if (typeof data.favicon_url === 'string') BRAND.faviconUrl = data.favicon_url.trim()
      if (typeof data.copyright === 'string') BRAND.copyright = data.copyright.trim()
      if (typeof data.support_contact === 'string') BRAND.supportContact = data.support_contact.trim()
      if (typeof data.edition === 'string' && data.edition.trim()) BRAND.edition = data.edition.trim()
      BRAND.loaded = true
      applyDocumentBranding()
    } catch {
      // 网络异常或离线构建时保持内置默认值，不阻塞首屏渲染
    }
  })()
  return brandingPromise
}

export default BRAND
