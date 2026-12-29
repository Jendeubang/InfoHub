import assert from 'node:assert/strict'
import test from 'node:test'

import {
  ALL_CONTENT_TYPES,
  type ContentResult,
  type RuntimeMode,
  type SyncJob,
  type SyncMapping,
} from './syncShared'
import {
  AUDIT_CONSOLE_PATH,
  aggregateContentResults,
  canEnableMapping,
  contentTypeReadonly,
  deniedEvidence,
  effectiveContentTypes,
  isFakeMode,
  isRealMode,
  jobMetrics,
  sortMappingsUnconfirmedFirst,
  syncErrorMessage,
  validateMappingForm,
  type MappingFormValues,
} from './syncHelpers'

const real: RuntimeMode = { source_mode: 'real', writer_mode: 'real', effective: 'real' }
const fake: RuntimeMode = { source_mode: 'fake', writer_mode: 'fake', effective: 'fake' }
const mixed: RuntimeMode = { source_mode: 'real', writer_mode: 'fake', effective: 'fake' }

function section(type: ContentResult['content_type'], state: ContentResult['state'] = 'synced'): ContentResult {
  return { content_type: type, state, result: state === 'synced' ? 'success' : '' }
}

function validForm(overrides: Partial<MappingFormValues> = {}): MappingFormValues {
  return {
    kb_id: 'kb-1', source_type: 'kb_document', space_id: 'space-1', parent_entry_id: 'parent-1',
    content_types: [...ALL_CONTENT_TYPES], conflict_policy: 'overwrite',
    sync_confirmed: true, enabled: true,
    compliance: {
      conclusion: 'public', confirmed_by: 'alice', confirmed_at: '2026-05-01 10:00:00',
      basis: 'CL-02-001', cl02_signed: true, second_confirm: true,
    },
    ...overrides,
  }
}

test('runtime_mode: only effective=real forces all four types', () => {
  assert.equal(isRealMode(real), true)
  assert.equal(isRealMode(mixed), false)
  assert.equal(isRealMode(fake), false)
  assert.equal(isFakeMode(mixed), true)
  assert.equal(contentTypeReadonly(real), true)
  assert.equal(contentTypeReadonly(fake), false)
  assert.deepEqual(effectiveContentTypes(real, ['body']), ALL_CONTENT_TYPES)
  assert.deepEqual(effectiveContentTypes(mixed, ['body', 'faq']), ['body', 'faq'])
  // 去重与非法值过滤
  assert.deepEqual(effectiveContentTypes(fake, ['body', 'body', 'nope' as any]), ['body'])
})

test('runtime_mode: fake mode shows test banner and allows a subset', () => {
  const form = validForm({ content_types: ['body'], enabled: false, sync_confirmed: false })
  assert.deepEqual(validateMappingForm(form, fake), {})
  assert.deepEqual(validateMappingForm(form, real), { content_types: 'sync.form.realRequiresAll' })
})

test('form validation: required fields and fixed overwrite policy', () => {
  const errors = validateMappingForm(validForm({
    kb_id: '', source_type: '', space_id: '', parent_entry_id: '', conflict_policy: 'merge',
  }), fake)
  assert.equal(errors.kb_id, 'sync.form.requiredKb')
  assert.equal(errors.source_type, 'sync.form.requiredSourceType')
  assert.equal(errors.space_id, 'sync.form.requiredSpace')
  assert.equal(errors.parent_entry_id, 'sync.form.requiredParent')
  assert.equal(errors.conflict_policy, 'sync.form.fixedConflictPolicy')
})

test('form validation: legacy fixed-target mapping with mapping_id exempts requiredKb', () => {
  const errors = validateMappingForm(validForm({
    mapping_id: 'map-legacy-1',
    kb_id: '',
  }), fake)
  assert.equal(errors.kb_id, undefined)
  assert.equal(errors.enableBlocked, undefined)
})

test('form validation: enabling requires full compliance confirmation', () => {
  const errors = validateMappingForm(validForm({
    compliance: {
      conclusion: '', confirmed_by: '', confirmed_at: '', basis: '',
      cl02_signed: false, second_confirm: false,
    },
  }), fake)
  assert.equal(errors.conclusion, 'sync.form.requiredConclusion')
  assert.equal(errors.confirmed_by, 'sync.form.requiredConfirmer')
  assert.equal(errors.confirmed_at, 'sync.form.requiredConfirmedAt')
  assert.equal(errors.basis, 'sync.form.requiredBasis')
  assert.equal(errors.cl02_signed, 'sync.form.cl02NotSigned')
  assert.equal(errors.second_confirm, 'sync.form.secondConfirmRequired')
  assert.equal(errors.enableBlocked, 'sync.form.enableBlocked')
  assert.equal(canEnableMapping(validForm(), fake), true)
  assert.equal(canEnableMapping(validForm({ compliance: { ...validForm().compliance, cl02_signed: false } }), fake), false)
})

test('form validation: controlled conclusion cannot be enabled without CL-02 and second confirmation', () => {
  const restricted = validForm({
    compliance: { ...validForm().compliance, conclusion: 'restricted', cl02_signed: false },
  })
  assert.equal(validateMappingForm(restricted, real).cl02_signed, 'sync.form.cl02NotSigned')
  assert.equal(canEnableMapping(restricted, real), false)
})

test('state aggregation: body hard core — body not synced is always failed', () => {
  const results = [section('body', 'skipped'), section('summary')]
  const agg = aggregateContentResults(results)
  assert.equal(agg.state, 'failed')
  assert.equal(agg.partial, false)
  assert.equal(agg.showSynced, false)
  assert.equal(agg.bodyNotSynced, true)
})

test('state aggregation: partial only for non-body skipped/denied', () => {
  const partial = aggregateContentResults([section('body'), section('summary', 'skipped')])
  assert.equal(partial.state, 'synced')
  assert.equal(partial.partial, true)
  assert.equal(partial.showSynced, true)
  assert.equal(partial.bodyNotSynced, false)

  const bodyDenied = aggregateContentResults([section('body', 'denied'), section('faq')])
  assert.equal(bodyDenied.state, 'denied')
  assert.equal(bodyDenied.showSynced, false)

  const allSynced = aggregateContentResults([
    section('body'), section('summary'), section('faq'), section('attachment'),
  ])
  assert.equal(allSynced.partial, false)
})

test('state aggregation: technical failure wins; 50301 never shows partial/synced', () => {
  const upstream = aggregateContentResults(
    [section('body'), section('summary', 'skipped')],
    { errorCode: '50301', state: 'failed' },
  )
  assert.equal(upstream.state, 'failed')
  assert.equal(upstream.partial, false)
  assert.equal(upstream.showSynced, false)

  const failedSection = aggregateContentResults([section('body'), section('attachment', 'failed')])
  assert.equal(failedSection.state, 'failed')
  assert.equal(failedSection.showSynced, false)

  const denied = aggregateContentResults([section('body'), section('faq', 'denied')])
  assert.equal(denied.state, 'denied')
  assert.equal(denied.partial, false)
})

test('state aggregation: v1 without content_results uses job.state as authoritative', () => {
  const skipped = aggregateContentResults([], { state: 'skipped' })
  assert.equal(skipped.state, 'skipped')
  assert.equal(skipped.showSynced, false)
  assert.equal(skipped.bodyNotSynced, false)

  const denied = aggregateContentResults([], { state: 'denied' })
  assert.equal(denied.state, 'denied')
  assert.equal(denied.showSynced, false)
  assert.equal(denied.bodyNotSynced, true)

  const blocked = aggregateContentResults([], { state: 'blocked' })
  assert.equal(blocked.state, 'blocked')
  assert.equal(blocked.showSynced, false)
  assert.equal(blocked.bodyNotSynced, true)

  const synced = aggregateContentResults([], { state: 'synced', result: 'success' })
  assert.equal(synced.state, 'synced')
  assert.equal(synced.showSynced, true)
  assert.equal(synced.bodyNotSynced, false)

  // 非数组入参同样走 v1 分支，不再无条件失败。
  const noResults = aggregateContentResults(undefined, { state: 'skipped' })
  assert.equal(noResults.state, 'skipped')
})

test('state aggregation: v1 tech failure keeps priority; pending/syncing stay non-terminal', () => {
  const failed = aggregateContentResults([], { state: 'failed' })
  assert.equal(failed.state, 'failed')
  assert.equal(failed.bodyNotSynced, true)

  // dead 与 failed 同属技术失败分支；dead 计数仍由 job.state==='dead' 承担。
  const dead = aggregateContentResults([], { state: 'dead' })
  assert.equal(dead.state, 'failed')

  const upstream = aggregateContentResults([], { state: 'synced', errorCode: '50301' })
  assert.equal(upstream.state, 'failed')
  assert.equal(upstream.showSynced, false)

  const failedResult = aggregateContentResults([], { state: 'synced', result: 'failed' })
  assert.equal(failedResult.state, 'failed')
  assert.equal(failedResult.showSynced, false)

  const pending = aggregateContentResults([], { state: 'pending' })
  assert.equal(pending.state, 'pending')
  assert.equal(pending.showSynced, false)

  const syncing = aggregateContentResults([], { state: 'syncing' })
  assert.equal(syncing.state, 'syncing')
  assert.equal(syncing.showSynced, false)

  assert.equal(aggregateContentResults([]).state, 'unknown')
})

test('metrics: v1 history distribution (24 jobs) is not misread as mass failure', () => {
  const group = (prefix: string, state: SyncJob['state'], count: number): SyncJob[] =>
    Array.from({ length: count }, (_, i) => ({
      job_id: `${prefix}-${i + 1}`,
      source_type: 'kb_document',
      source_id: `s-${prefix}-${i + 1}`,
      state,
    }))
  const jobs: SyncJob[] = [
    ...group('failed', 'failed', 5),
    ...group('synced', 'synced', 6),
    ...group('skipped', 'skipped', 7),
    ...group('denied', 'denied', 4),
    ...group('blocked', 'blocked', 2),
  ]
  assert.equal(jobs.length, 24)
  const metrics = jobMetrics(jobs)
  assert.equal(metrics.total, 24)
  assert.equal(metrics.failed, 5)
  assert.equal(metrics.denied, 4)
  assert.equal(metrics.blocked, 2)
  assert.equal(metrics.pending, 0)
  assert.equal(metrics.dead, 0)
  assert.equal(metrics.successRate, 25)
})

test('denied evidence: three areas always derived with audit deep link', () => {
  const evidence = deniedEvidence({
    last_audit_id: 42, alert_id: 'alert-job-1', alert_message: 'classification=RESTRICTED',
    decision: 'deny', result: 'denied',
  })
  assert.equal(evidence.auditId, '42')
  assert.equal(evidence.auditDeepLink, `${AUDIT_CONSOLE_PATH}?audit_id=42`)
  assert.equal(evidence.alertId, 'alert-job-1')
  assert.equal(evidence.alertMessage, 'classification=RESTRICTED')
  assert.equal(evidence.complete, true)
  assert.equal(evidence.decision, 'deny')

  const partial = deniedEvidence({ job_id: 'job-2', last_error: 'upstream down' })
  assert.equal(partial.auditId, null)
  assert.equal(partial.auditDeepLink, null)
  assert.equal(partial.alertMessage, 'upstream down')
  assert.equal(partial.complete, false)
})

test('metrics: success rate excludes non-terminal jobs and counts partial/body-not-synced', () => {
  const job = (id: string, state: SyncJob['state'], results?: ContentResult[], errorCode?: string): SyncJob => ({
    job_id: id, source_type: 'kb_document', source_id: 's1', state,
    content_results: results, error_code: errorCode,
  })
  const jobs = [
    job('j1', 'synced', [section('body'), section('summary')]),
    job('j2', 'synced', [section('body'), section('faq', 'skipped')]),
    job('j3', 'failed', [section('body'), section('attachment', 'failed')], '50301'),
    job('j4', 'denied', [section('body'), section('summary', 'denied')]),
    job('j5', 'pending'),
  ]
  const metrics = jobMetrics(jobs)
  assert.equal(metrics.total, 5)
  assert.equal(metrics.pending, 1)
  assert.equal(metrics.failed, 1)
  assert.equal(metrics.denied, 1)
  assert.equal(metrics.partial, 1)
  assert.equal(metrics.bodyNotSynced, 2) // j3(body failed) + j5(no results)
  assert.equal(metrics.successRate, 50) // 2 synced / 4 terminal
  assert.equal(jobMetrics([]).successRate, 0)
})

test('unconfirmed mappings sort to the top and keep relative order', () => {
  const rows = [
    { mapping_id: 'a', sync_confirmed: true },
    { mapping_id: 'b', sync_confirmed: false },
    { mapping_id: 'c', sync_confirmed: false },
  ] as SyncMapping[]
  assert.deepEqual(sortMappingsUnconfirmedFirst(rows).map((m) => m.mapping_id), ['b', 'c', 'a'])
})

test('error codes: CL-02 / 40901 / 50301 mapped; 40902 never surfaced', () => {
  assert.match(syncErrorMessage(40301), /CL-02/)
  assert.match(syncErrorMessage(40901), /白名单|在途/)
  assert.match(syncErrorMessage(50301), /50301/)
  assert.equal(syncErrorMessage(40902), '同步操作失败')
  assert.equal(syncErrorMessage(undefined, 'boom'), 'boom')
})
