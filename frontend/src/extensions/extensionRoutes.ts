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
]
