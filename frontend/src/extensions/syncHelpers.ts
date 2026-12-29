// 乐享同步页面状态聚合 / 表单校验纯函数（M6）。
// 从视图中抽出，便于组件测试直接覆盖：状态聚合、表单校验、runtime_mode 全选、denied 证据。
import {
  ALL_CONTENT_TYPES,
  SYNC_ERROR_CODES,
  type ContentResult,
  type ContentType,
  type RuntimeMode,
  type SourceType,
  type SyncJob,
  type SyncMapping,
  type SyncState,
} from './syncShared'

export const AUDIT_CONSOLE_PATH = '/platform/audit-console'

/** effective=real 仅当 source 与 writer 都为 real，后端 RuntimeMode 契约。 */
export function isRealMode(runtimeMode?: RuntimeMode | null): boolean {
  return runtimeMode?.effective === 'real'
}

export function isFakeMode(runtimeMode?: RuntimeMode | null): boolean {
  return runtimeMode?.effective === 'fake'
}

/** 真实模式四类强制全选：忽略入参，直接返回冻结全集副本。 */
export function effectiveContentTypes(
  runtimeMode: RuntimeMode | null | undefined,
  selected: ContentType[] = [],
): ContentType[] {
  if (isRealMode(runtimeMode)) return [...ALL_CONTENT_TYPES]
  return selected.filter((t, i) => ALL_CONTENT_TYPES.includes(t) && selected.indexOf(t) === i)
}

/** 真实模式下 content_types 只读；fake 模式允许子集。 */
export function contentTypeReadonly(runtimeMode?: RuntimeMode | null): boolean {
  return isRealMode(runtimeMode)
}

export interface AggregatedState {
  state: SyncState | 'unknown'
  result: string
  /** 是否允许展示「部分同步」徽标。 */
  partial: boolean
  /** 是否允许展示「已同步」。 */
  showSynced: boolean
  /** 是否展示正文硬核提示。 */
  bodyNotSynced: boolean
}

/** 聚合入参；result 仅在 v1 无分段时作为辅助判据（result='failed' 视为技术失败）。 */
export interface AggregateOptions {
  errorCode?: string
  state?: SyncState | string
  result?: string
}

/**
 * v1 历史任务是单正文语义，没有 content_results。此时 job.state 才是权威状态，
 * 不能再因为缺省 body 就判成 failed——否则 skipped/denied/blocked 会被错算成失败，
 * 任务行也会统一显示"失败"。仅技术失败（failed/dead/50301/result='failed'）优先。
 */
function aggregateWithoutSections(options: AggregateOptions): AggregatedState {
  const state = options.state
  const upstreamDown = options.errorCode === String(SYNC_ERROR_CODES.upstream)
    || options.errorCode === '50301'
  const technicalFailure = state === 'failed' || state === 'dead'
    || options.result === 'failed' || upstreamDown

  if (technicalFailure) {
    return { state: 'failed', result: 'failed', partial: false, showSynced: false, bodyNotSynced: true }
  }
  switch (state) {
    case 'denied':
      return { state: 'denied', result: 'denied', partial: false, showSynced: false, bodyNotSynced: true }
    case 'blocked':
      return { state: 'blocked', result: 'blocked', partial: false, showSynced: false, bodyNotSynced: true }
    case 'skipped':
      // v1 skipped 表示源文件未变化，正文仍在目标端，不算"正文未同步"。
      return { state: 'skipped', result: '', partial: false, showSynced: false, bodyNotSynced: false }
    case 'synced':
      return { state: 'synced', result: 'success', partial: false, showSynced: true, bodyNotSynced: false }
    case 'pending':
      return { state: 'pending', result: '', partial: false, showSynced: false, bodyNotSynced: true }
    case 'syncing':
      return { state: 'syncing', result: '', partial: false, showSynced: false, bodyNotSynced: true }
    default:
      return { state: 'unknown', result: '', partial: false, showSynced: false, bodyNotSynced: true }
  }
}

/**
 * 与后端 decideOverall 对齐：技术失败优先于部分成功；50301 永不显示 partial/synced；
 * 有 content_results 时 body 未 synced 即失败；只有非 body 的 skipped/denied 才算 partial。
 * 无 content_results 的 v1 任务改由 job.state 决定权威状态（见 aggregateWithoutSections）。
 */
export function aggregateContentResults(
  results: ContentResult[] = [],
  options: AggregateOptions = {},
): AggregatedState {
  if (!Array.isArray(results) || results.length === 0) {
    return aggregateWithoutSections(options)
  }

  const body = results.find((r) => r?.content_type === 'body')
  const anyFailed = results.some((r) => r?.state === 'failed' || r?.state === 'dead')
  const anyDenied = results.some((r) => r?.state === 'denied')
  const upstreamDown = options.errorCode === String(SYNC_ERROR_CODES.upstream)
    || options.errorCode === '50301'
  const technicalFailure = options.state === 'failed' || options.state === 'dead' || upstreamDown

  const base: AggregatedState = {
    state: 'failed',
    result: 'failed',
    partial: false,
    showSynced: false,
    bodyNotSynced: true,
  }

  if (technicalFailure || anyFailed) return base
  if (anyDenied) return { ...base, state: 'denied', result: 'denied' }
  if (!body || body.state !== 'synced') return base

  const partial = results.some(
    (r) => r?.content_type !== 'body' && (r.state === 'skipped' || r.state === 'denied'),
  )
  return {
    state: 'synced',
    result: 'success',
    partial,
    showSynced: true,
    bodyNotSynced: false,
  }
}

/** 未确认映射置顶（红），其余保持原顺序。 */
export function sortMappingsUnconfirmedFirst(mappings: SyncMapping[] = []): SyncMapping[] {
  return mappings
    .map((m, index) => ({ m, index }))
    .sort((a, b) => {
      const ua = a.m?.sync_confirmed === true ? 1 : 0
      const ub = b.m?.sync_confirmed === true ? 1 : 0
      return ua - ub || a.index - b.index
    })
    .map(({ m }) => m)
}

export type ComplianceConclusion = '' | 'public' | 'restricted'

export interface MappingFormValues {
  mapping_id?: string
  kb_id: string
  kb_name?: string
  source_type: SourceType | ''
  space_id: string
  parent_entry_id: string
  content_types: ContentType[]
  conflict_policy: string
  sync_confirmed: boolean
  enabled: boolean
  compliance: {
    conclusion: ComplianceConclusion
    confirmed_by: string
    confirmed_at: string
    basis: string
    /** CL-02 合规确认单已签署。 */
    cl02_signed: boolean
    /** 二次确认：信息真实且目标映射正确。 */
    second_confirm: boolean
  }
}

export type MappingFormErrors = Partial<Record<
  'kb_id' | 'source_type' | 'space_id' | 'parent_entry_id' | 'content_types'
  | 'conflict_policy' | 'conclusion' | 'confirmed_by' | 'confirmed_at'
  | 'basis' | 'cl02_signed' | 'second_confirm' | 'enableBlocked',
  string
>>

const VALID_SOURCE_TYPES: SourceType[] = ['kb_document', 'message_artifact']

/**
 * 映射表单校验。返回 key -> i18n key，组件可直接 t() 渲染。
 * 启用 / 确认同步前必须完成全部合规确认，否则 enableBlocked。
 */
export function validateMappingForm(
  form: MappingFormValues,
  runtimeMode?: RuntimeMode | null,
): MappingFormErrors {
  const errors: MappingFormErrors = {}
  // 既有固定目标映射（仅含 mapping_id 而未绑定单一 kb_id）免除 kb_id 必填，避免编辑时误拦截。
  const isLegacyFixedTarget = Boolean(form.mapping_id?.trim()) && !form.kb_id?.trim()
  if (!form.kb_id?.trim() && !isLegacyFixedTarget) errors.kb_id = 'sync.form.requiredKb'
  if (!form.source_type || !VALID_SOURCE_TYPES.includes(form.source_type)) {
    errors.source_type = 'sync.form.requiredSourceType'
  }
  if (!form.space_id?.trim()) errors.space_id = 'sync.form.requiredSpace'
  if (!form.parent_entry_id?.trim()) errors.parent_entry_id = 'sync.form.requiredParent'

  if (isRealMode(runtimeMode)) {
    // 真实模式强制四类；界面只读，这里校验原始提交值以防构造数据绕过。
    if (!ALL_CONTENT_TYPES.every((t) => (form.content_types || []).includes(t))) {
      errors.content_types = 'sync.form.realRequiresAll'
    }
  } else if (effectiveContentTypes(runtimeMode, form.content_types).length === 0) {
    errors.content_types = 'sync.form.requiredContentTypes'
  }

  if (form.conflict_policy !== 'overwrite') {
    errors.conflict_policy = 'sync.form.fixedConflictPolicy'
  }

  const c = form.compliance
  const needsCompliance = form.enabled || form.sync_confirmed
  if (needsCompliance) {
    if (!c.conclusion) errors.conclusion = 'sync.form.requiredConclusion'
    if (!c.confirmed_by?.trim()) errors.confirmed_by = 'sync.form.requiredConfirmer'
    if (!c.confirmed_at?.trim()) errors.confirmed_at = 'sync.form.requiredConfirmedAt'
    if (!c.basis?.trim()) errors.basis = 'sync.form.requiredBasis'
    if (!c.cl02_signed) errors.cl02_signed = 'sync.form.cl02NotSigned'
    if (!c.second_confirm) errors.second_confirm = 'sync.form.secondConfirmRequired'
    if (Object.keys(errors).length > 0) errors.enableBlocked = 'sync.form.enableBlocked'
  }
  return errors
}

/** 表单是否可启用（合规校验全部通过）。 */
export function canEnableMapping(
  form: MappingFormValues,
  runtimeMode?: RuntimeMode | null,
): boolean {
  const errors = validateMappingForm({ ...form, enabled: true }, runtimeMode)
  return Object.keys(errors).length === 0
}

export interface DeniedEvidence {
  /** 证据一：deny 审计 id 与深链。 */
  auditId: string | null
  auditDeepLink: string | null
  /** 证据二：告警关联 id。 */
  alertId: string
  /** 证据三：告警内容。 */
  alertMessage: string
  decision: string
  result: string
  /** 三证据是否齐全。 */
  complete: boolean
}

type EvidenceSource = Partial<SyncJob> & Record<string, unknown>

function stringifyEvidence(value: unknown): string {
  if (value === undefined || value === null) return ''
  if (typeof value === 'string') return value
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  if (typeof value === 'object') {
    try { return JSON.stringify(value) } catch { return '' }
  }
  return ''
}

/**
 * denied 三证据区常驻：deny 审计（+ 深链）、alert_id、告警。
 * 字段可能来自 job 行或审计详情，全部做可选兜底。
 */
export function deniedEvidence(source: EvidenceSource = {}): DeniedEvidence {
  const auditRaw = source.last_audit_id ?? source.audit_id ?? source.deny_audit_id
  const auditId = auditRaw === undefined || auditRaw === null || auditRaw === '' ? null : String(auditRaw)
  const alertId = stringifyEvidence(source.alert_id)
  const alertMessage = stringifyEvidence(source.alert_message ?? source.alert ?? source.last_error)
  const decision = stringifyEvidence(source.decision)
  const result = stringifyEvidence(source.result)
  return {
    auditId,
    auditDeepLink: auditId ? `${AUDIT_CONSOLE_PATH}?audit_id=${encodeURIComponent(auditId)}` : null,
    alertId,
    alertMessage,
    decision,
    result,
    complete: Boolean(auditId && alertId && alertMessage),
  }
}

export interface JobMetrics {
  total: number
  successRate: number
  pending: number
  failed: number
  dead: number
  blocked: number
  denied: number
  partial: number
  bodyNotSynced: number
}

/** 指标卡聚合。success_rate 以终态任务为分母，无终态时为 0。 */
export function jobMetrics(jobs: SyncJob[] = []): JobMetrics {
  const metrics: JobMetrics = {
    total: jobs.length,
    successRate: 0,
    pending: 0,
    failed: 0,
    dead: 0,
    blocked: 0,
    denied: 0,
    partial: 0,
    bodyNotSynced: 0,
  }
  let terminal = 0
  let succeeded = 0
  jobs.forEach((job) => {
    const agg = aggregateContentResults(job?.content_results || [], {
      errorCode: job?.error_code,
      state: job?.state,
    })
    const notStarted = job?.state === 'pending' || job?.state === 'syncing'
    if (notStarted) metrics.pending += 1
    // pending/syncing 没有终态聚合结果，不能因为缺省 body 就记成失败。
    if (!notStarted && agg.state === 'failed') metrics.failed += 1
    if (job?.state === 'dead' || agg.state === 'dead') metrics.dead += 1
    if (job?.state === 'blocked') metrics.blocked += 1
    if (job?.state === 'denied' || agg.state === 'denied') metrics.denied += 1
    if (agg.partial || job?.partial === true) metrics.partial += 1
    if (Array.isArray(job?.content_results) && agg.bodyNotSynced) metrics.bodyNotSynced += 1

    if (job?.state !== 'pending' && job?.state !== 'syncing') {
      terminal += 1
      if (agg.showSynced) succeeded += 1
    }
  })
  metrics.successRate = terminal === 0 ? 0 : Math.round((succeeded / terminal) * 1000) / 10
  return metrics
}

/** 错误码 → 中文运营文案；40902 禁止出现，统一降级为通用失败。 */
export function syncErrorMessage(code?: number | string, fallback?: string): string {
  const messages: Record<number, string> = {
    [SYNC_ERROR_CODES.invalidParam]: '参数错误，请检查映射配置',
    [SYNC_ERROR_CODES.compliance]: '合规拒绝（CL-02）：受控内容不得同步，请完成合规确认后再试',
    [SYNC_ERROR_CODES.forbidden]: '无权限执行该同步操作',
    [SYNC_ERROR_CODES.notFound]: '同步任务或映射不存在',
    [SYNC_ERROR_CODES.conflict]: '目标超出固定白名单或存在在途任务，请稍后重试',
    [SYNC_ERROR_CODES.rateLimited]: '同步请求过于频繁，请稍后重试',
    [SYNC_ERROR_CODES.internal]: '同步服务内部错误，请稍后重试',
    [SYNC_ERROR_CODES.wal]: '审计预写失败（50002），本次同步未调用乐享，请重试',
    [SYNC_ERROR_CODES.upstream]: '上游服务不可用（50301），附件暂不可同步，请稍后重试',
  }
  if (code === undefined || code === null) return fallback || '同步操作失败'
  const n = Number(code)
  if (!Number.isFinite(n) || n === 40902) return fallback || '同步操作失败'
  return messages[n] || fallback || `同步操作失败（${n}）`
}
