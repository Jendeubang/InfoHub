import type { RouteRecordRaw } from 'vue-router'

// 文档治理页面（T-14/T-25/T-26）—— additively merged into /platform children.
export const extensionRoutes: RouteRecordRaw[] = [
  {
    path: 'doc-governance',
    name: 'docGovernance',
    component: () => import('./views/DocGovernance.vue'),
    meta: { requiresInit: true, requiresAuth: true },
  },
]
