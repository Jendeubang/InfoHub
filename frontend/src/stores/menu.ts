import { reactive, ref, computed, watch } from 'vue'
import { defineStore } from 'pinia'
import i18n from '@/i18n'
import { useAuthStore } from '@/stores/auth'
import { useDeploymentCapabilitiesStore } from '@/stores/deploymentCapabilities'
import { getEffectivePageACL } from '@/extensions/api/page-acl'
import type { DeploymentCapabilityKey } from '@/config/deploymentCapabilities'
import type { QuestionOrigin } from '@/utils/questionOrigin'

type MenuChild = Record<string, any>

interface MenuItem {
  title: string
  titleKey?: string
  icon: string
  path: string
  childrenPath?: string
  children?: MenuChild[]
  requiredCapability?: DeploymentCapabilityKey
}

const createMenuChildren = () => reactive<MenuChild[]>([])

export const useMenuStore = defineStore('menuStore', () => {
  const menuArr = reactive<MenuItem[]>([
    {
      title: '',
      titleKey: 'menu.newChat',
      icon: 'prefixIcon',
      path: 'creatChat',
      childrenPath: 'chat',
      children: createMenuChildren()
    },
    { title: '', titleKey: 'menu.knowledgeBase', icon: 'zhishiku', path: 'knowledge-bases' },
    // 产物库不再硬绑定沙盒，默认承接机器人生成文档/PDF及技能沙盒产物
    { title: '', titleKey: 'menu.artifacts', icon: 'artifact', path: 'artifacts' },
    { title: '', titleKey: 'menu.agents', icon: 'agent', path: 'agents', requiredCapability: 'agents' },
    { title: '', titleKey: 'menu.automations', icon: 'automation', path: 'automations' },
    { title: '', titleKey: 'toolbox.title', icon: 'toolbox', path: 'toolbox' },
    { title: '', titleKey: 'menu.organizations', icon: 'organization', path: 'organizations', requiredCapability: 'organizations' },
    { title: '', titleKey: 'menu.docGovernance', icon: 'doc-governance', path: 'doc-governance', requiredCapability: 'extension.doc_governance' },
    // 乐享同步：二期能力（FEATURE_LEXIANG_SYNC_ENABLED=true 且 systemAdmin 时暴露入口）。
    { title: '', titleKey: 'menu.lexiangSync', icon: 'lexiang-sync', path: 'lexiang-sync', requiredCapability: 'extension.lexiang_sync' },
    { title: '', titleKey: 'menu.chatCapture', icon: 'chat-capture', path: 'chat-capture', requiredCapability: 'extension.chat_capture' },
    { title: '', titleKey: 'menu.wecomWorkspace', icon: 'wecom-workspace', path: 'wecom-workspace', requiredCapability: 'extension.wecom_workspace' },
    { title: '', titleKey: 'menu.observability', icon: 'observability', path: 'observability', requiredCapability: 'extension.observability' },
    { title: '', titleKey: 'menu.auditConsole', icon: 'audit-console', path: 'audit-console' },
    { title: '', titleKey: 'menu.hybridRouting', icon: 'hybrid-routing', path: 'hybrid-routing', requiredCapability: 'extension.hybrid_routing' },
    // 图片检索：搜图里的文字（零费用本地 OCR）与以图搜相似图，受 FEATURE_IMAGE_SEARCH_ENABLED 控制。
    { title: '', titleKey: 'menu.imageSearch', icon: 'file', path: 'image-search', requiredCapability: 'extension.image_search' },
    { title: '', titleKey: 'menu.settings', icon: 'setting', path: 'settings' },
    { title: '', titleKey: 'menu.logout', icon: 'logout', path: 'logout' }
  ])

  const isFirstSession = ref(false)
  const firstQuery = ref('')
  const firstMentionedItems = ref<any[]>([])
  const firstModelId = ref('')
  const firstImageFiles = ref<any[]>([])
  const firstAttachmentFiles = ref<any[]>([])
  const firstQuestionOrigin = ref<QuestionOrigin | null>(null)
  const prefillQuery = ref('')

  const applyMenuTranslations = () => {
    menuArr.forEach(item => {
      if (item.titleKey) {
        item.title = i18n.global.t(item.titleKey)
      }
    })
  }

  applyMenuTranslations()

  watch(
    () => [
      i18n.global.locale.value,
      i18n.global.messages?.value?.[
        i18n.global.locale.value as keyof typeof i18n.global.messages.value
      ],
    ],
    () => {
      applyMenuTranslations()
    },
  )

  const liteHiddenPaths = new Set(['logout', 'organizations'])

  // 角色-页面可见性矩阵（由后端 /api/v1/ext/page-acl/effective 动态下发）
  const allowedPages = ref<Set<string> | null>(null)
  const defaultHomePath = ref<string>('/platform/knowledge-bases')
  const pageAclTenantKey = ref<string>('')
  let pageAclInFlight: Promise<void> | null = null

  const loadPageACL = async (force = false) => {
    const authStore = useAuthStore()
    if (!authStore.isLoggedIn) {
      allowedPages.value = null
      pageAclTenantKey.value = ''
      return
    }
    const cacheKey = `${authStore.user?.id || ''}:${authStore.effectiveTenantId || ''}:${authStore.currentTenantRole || ''}`
    if (!force && allowedPages.value && pageAclTenantKey.value === cacheKey) {
      return
    }
    if (!force && pageAclInFlight) {
      return pageAclInFlight
    }
    pageAclInFlight = (async () => {
      try {
        const res = await getEffectivePageACL()
        const pages = res?.data?.allowed_pages
        if (Array.isArray(pages)) {
          allowedPages.value = new Set(pages)
          pageAclTenantKey.value = cacheKey
          if (res?.data?.default_home) {
            defaultHomePath.value = res.data.default_home
          }
        }
      } catch {
        // 降级保留内置角色判定
      } finally {
        pageAclInFlight = null
      }
    })()
    return pageAclInFlight
  }

  const isPageAllowed = (pageKey: string): boolean => {
    const authStore = useAuthStore()
    if (pageKey === 'logout') return !authStore.isLiteMode
    if (allowedPages.value) {
      return allowedPages.value.has(pageKey)
    }
    if (authStore.isSystemAdmin) return true
    // 未加载到远程策略时回退内置角色规则
    if (pageKey === 'organizations' && !authStore.hasRole('admin')) return false
    if (pageKey === 'doc-governance' && !authStore.hasRole('contributor')) return false
    if ((pageKey === 'observability' || pageKey === 'wecom-workspace') && !authStore.hasRole('admin')) return false
    if ((pageKey === 'audit-console' || pageKey === 'hybrid-routing') && !authStore.isSystemAuditor) return false
    if (pageKey === 'lexiang-sync' || pageKey === 'chat-capture') return false
    return true
  }

  // 左侧菜单可见项：结合部署能力开关与管理员配置的角色页面权限矩阵
  const visibleMenuArr = computed(() => {
    const authStore = useAuthStore()
    const deploymentCapabilities = useDeploymentCapabilitiesStore()
    return menuArr.filter(item => {
      if (authStore.isLiteMode && liteHiddenPaths.has(item.path)) {
        return false
      }
      if (!isPageAllowed(item.path)) {
        return false
      }
      if (!deploymentCapabilities.isSupported(item.requiredCapability)) {
        return false
      }
      return true
    })
  })

  const chatMenuIndex = menuArr.findIndex(item => item.path === 'creatChat')

  const clearMenuArr = () => {
    const chatMenu = menuArr[chatMenuIndex]
    if (chatMenu && chatMenu.children) {
      chatMenu.children = createMenuChildren()
    }
  }

  const updatemenuArr = (obj: any) => {
    const chatMenu = menuArr[chatMenuIndex]
    if (!chatMenu.children) {
      chatMenu.children = createMenuChildren()
    }
    const exists = chatMenu.children.some((item: MenuChild) => item.id === obj.id)
    if (!exists) {
      chatMenu.children.push(obj)
    }
  }

  const updataMenuChildren = (item: MenuChild) => {
    const chatMenu = menuArr[chatMenuIndex]
    if (!chatMenu.children) {
      chatMenu.children = createMenuChildren()
    }
    chatMenu.children.unshift(item)
  }

  const updatasessionTitle = (sessionId: string, title: string) => {
    const chatMenu = menuArr[chatMenuIndex]
    chatMenu.children?.forEach((item: MenuChild) => {
      if (item.id === sessionId) {
        item.title = title
        item.isNoTitle = false
      }
    })
  }

  const changeIsFirstSession = (payload: boolean) => {
    isFirstSession.value = payload
  }

  const changeFirstQuery = (payload: string, mentionedItems: any[] = [], modelId: string = '', imageFiles: any[] = [], attachmentFiles: any[] = [], questionOrigin: QuestionOrigin | null = null) => {
    firstQuery.value = payload
    firstMentionedItems.value = mentionedItems
    firstModelId.value = modelId
    firstImageFiles.value = imageFiles
    firstAttachmentFiles.value = attachmentFiles
    firstQuestionOrigin.value = questionOrigin
  }

  const setPrefillQuery = (q: string) => {
    prefillQuery.value = q
  }

  const consumePrefillQuery = () => {
    const q = prefillQuery.value
    prefillQuery.value = ''
    return q
  }

  return {
    menuArr,
    visibleMenuArr,
    allowedPages,
    defaultHomePath,
    loadPageACL,
    isPageAllowed,
    isFirstSession,
    firstQuery,
    firstMentionedItems,
    firstModelId,
    firstImageFiles,
    firstAttachmentFiles,
    firstQuestionOrigin,
    prefillQuery,
    clearMenuArr,
    updatemenuArr,
    updataMenuChildren,
    updatasessionTitle,
    changeIsFirstSession,
    changeFirstQuery,
    setPrefillQuery,
    consumePrefillQuery
  }
})
