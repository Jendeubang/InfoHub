import type { RouteRecordRaw } from 'vue-router'

// 文档治理页面（T-14/T-25/T-26）—— 增量合并到 /platform 的子路由。
export const extensionRoutes: RouteRecordRaw[] = [
  {
    path: 'doc-governance',
    name: 'docGovernance',
    component: () => import('./views/DocGovernance.vue'),
    meta: { requiresInit: true, requiresAuth: true },
  },
  {
    path: 'observability',
    name: 'observability',
    component: () => import('./views/ObservabilityDashboard.vue'),
    meta: { requiresInit: true, requiresAuth: true },
  },
  {
    path: 'image-search',
    name: 'imageSearch',
    component: () => import('./views/ImageSearch.vue'),
    meta: { requiresInit: true, requiresAuth: true },
  },
  {
    path: 'audit-console',
    name: 'auditConsole',
    component: () => import('./views/AuditConsole.vue'),
    meta: { requiresInit: true, requiresAuth: true },
  },
  // 乐享同步映射配置与任务看板（M6）——仅 systemAdmin 可见。
  {
    path: 'lexiang-sync',
    name: 'lexiangSync',
    component: () => import('./views/LexiangSync.vue'),
    meta: { requiresInit: true, requiresAuth: true, requiresSystemAdmin: true },
  },
]
