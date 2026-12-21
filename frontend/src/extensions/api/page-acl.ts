import { get, put } from '@/utils/request'

export interface PageDefinition {
  key: string
  label: string
  desc: string
  group: 'workspace' | 'governance' | 'system' | string
}

export interface RoleDefinition {
  key: string
  label: string
  desc: string
}

export interface EffectivePageACL {
  role: string
  is_system_admin: boolean
  is_system_auditor: boolean
  allowed_pages: string[]
  default_home: string
}

export interface PageACLPoliciesResp {
  pages: PageDefinition[]
  roles: RoleDefinition[]
  policies: Record<string, string[]>
  defaults: Record<string, string[]>
  global_modules?: string[]
  locked_global_pages?: string[]
}

export function getEffectivePageACL() {
  return get<EffectivePageACL>('/api/v1/ext/page-acl/effective')
}

export function getPageACLPolicies() {
  return get<PageACLPoliciesResp>('/api/v1/ext/page-acl/policies')
}

export function savePageACLPolicies(
  policies?: Record<string, string[]>,
  globalModules?: string[],
) {
  const payload: Record<string, unknown> = {}
  if (policies) payload.policies = policies
  if (globalModules) payload.global_modules = globalModules
  return put<Record<string, string[]>>('/api/v1/ext/page-acl/policies', payload)
}
