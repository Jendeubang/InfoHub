import type { RouteRecordRaw } from 'vue-router'

// 企业知识中台可插拔扩展子路由 —— 全部绑定 requiredCapability，由后端 /system/capabilities 统一驱动显隐。
export const extensionRoutes: RouteRecordRaw[] = [
  {
    path: 'doc-governance',
    name: 'docGovernance',
    component: () => import('./views/DocGovernance.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiresContributor: true, requiredCapability: 'extension.doc_governance' },
  },
  {
    path: 'observability',
    name: 'observability',
    component: () => import('./views/ObservabilityDashboard.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiresAdmin: true, requiredCapability: 'extension.observability' },
  },
  {
    path: 'image-search',
    name: 'imageSearch',
    component: () => import('./views/ImageSearch.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiredCapability: 'extension.image_search' },
  },
  {
    path: 'audit-console',
    name: 'auditConsole',
    component: () => import('./views/AuditConsole.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiresAuditReader: true },
  },
  // 混合部署敏感级别与模型路由配置（Stage 2）——系统管理员可配，审计员只读核查。
  {
    path: 'hybrid-routing',
    name: 'hybridRouting',
    component: () => import('./views/HybridRouting.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiresAuditReader: true, requiredCapability: 'extension.hybrid_routing' },
  },
  // 乐享同步映射配置与任务看板（二期能力，受 FEATURE_LEXIANG_SYNC_ENABLED 控制）——仅 systemAdmin 可见。
  {
    path: 'lexiang-sync',
    name: 'lexiangSync',
    component: () => import('./views/LexiangSync.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiresSystemAdmin: true, requiredCapability: 'extension.lexiang_sync' },
  },
  // 群聊沉淀：白名单群聊内容候选审核与双模式策略配置。
  {
    path: 'chat-capture',
    name: 'chatCapture',
    component: () => import('./views/ChatCapture.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiresSystemAdmin: true, requiredCapability: 'extension.chat_capture' },
  },
  // 企微会议纪要与微盘自动同步（可插拔插件包，受 FEATURE_WECOM_WORKSPACE_ENABLED 控制）。
  {
    path: 'wecom-workspace',
    name: 'wecomWorkspace',
    component: () => import('./views/WecomWorkspaceSync.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiresAdmin: true, requiredCapability: 'extension.wecom_workspace' },
  },
]
