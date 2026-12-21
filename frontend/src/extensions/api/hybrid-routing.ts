import { get, put } from '@/utils/request'
import type { SensitivityLevel } from '@/config/sensitivityLevel'

export interface HybridRoutingConfig {
  id: number
  cloud_enabled: boolean
  cloud_allowed_max_level: 'PUBLIC' | 'INTERNAL'
  local_chat_model_id: string
  local_rerank_model_id: string
  local_vlm_model_id: string
  local_asr_model_id: string
  cloud_whitelist_domains: string
  updated_by?: string
  updated_at?: string
}

export interface HybridModelSummary {
  id: string
  name: string
  type: string
  source: string
  is_local: boolean
}

export interface HybridConfigResponse {
  config: HybridRoutingConfig
  cloud_env_unlocked: boolean
  cloud_effective: boolean
  models: HybridModelSummary[]
}

export interface DeptSensitivityRow {
  dept_id: number
  level: SensitivityLevel
  updated_by?: string
  updated_at?: string
}

export interface KBSensitivityRow {
  kb_id: string
  level: SensitivityLevel
  updated_by?: string
  updated_at?: string
}

export async function getHybridConfig(): Promise<HybridConfigResponse> {
  const res = await get<{ success: boolean; data: HybridConfigResponse }>('/api/v1/system/admin/hybrid/config')
  return (res as any)?.data
}

export async function updateHybridConfig(payload: Partial<HybridRoutingConfig>): Promise<HybridRoutingConfig> {
  const res = await put<{ success: boolean; data: HybridRoutingConfig }>('/api/v1/system/admin/hybrid/config', payload)
  return (res as any)?.data
}

export async function listHybridLevels(): Promise<{
  departments: DeptSensitivityRow[]
  knowledge_bases: KBSensitivityRow[]
  kb_embeddings?: Record<string, string>
}> {
  const res = await get<{
    success: boolean
    data: { departments: DeptSensitivityRow[]; knowledge_bases: KBSensitivityRow[]; kb_embeddings?: Record<string, string> }
  }>('/api/v1/system/admin/hybrid/levels')
  return (res as any)?.data ?? { departments: [], knowledge_bases: [], kb_embeddings: {} }
}

export async function setDeptSensitivity(deptId: number, level: SensitivityLevel): Promise<void> {
  await put(`/api/v1/system/admin/hybrid/levels/dept/${deptId}`, { level })
}

export async function setKBSensitivity(kbId: string, level: SensitivityLevel): Promise<void> {
  await put(`/api/v1/system/admin/hybrid/levels/kb/${encodeURIComponent(kbId)}`, { level })
}

export interface EgressCheckItem {
  key: string
  name: string
  category: string
  status: 'pass' | 'warn' | 'fail'
  summary: string
  detail: string
  remediation?: string
  affected_items?: string[]
}

export interface KBEmbeddingAuditRow {
  kb_id: string
  kb_name: string
  sensitivity_level: string
  embedding_model_id: string
  embedding_name: string
  embedding_source: string
  embedding_endpoint?: string
  is_local: boolean
  intranet_endpoint: boolean
  compliant: boolean
  reason: string
}

export interface EgressAuditResult {
  checked_at: string
  overall_status: 'pass' | 'warn' | 'fail'
  score: number
  cloud_env_unlocked: boolean
  cloud_effective: boolean
  summary: {
    total: number
    pass: number
    warn: number
    fail: number
  }
  items: EgressCheckItem[]
  kb_embedding_audit: KBEmbeddingAuditRow[]
}

export async function getEgressAudit(): Promise<EgressAuditResult> {
  const res = await get<{ success: boolean; data: EgressAuditResult }>('/api/v1/system/admin/hybrid/egress-audit')
  return (res as any)?.data ?? (res as any)
}
