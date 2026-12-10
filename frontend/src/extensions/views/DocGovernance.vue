<template>
  <div class="doc-governance">
    <div class="section-header">
      <h2>{{ t("docGovernance.title") }}</h2>
      <span class="section-desc">{{ t("docGovernance.desc") }}</span>
    </div>

    <t-tabs v-model="activeTab">
      <!-- T-26 文档台账 -->
      <t-tab-panel value="ledger" :label="t('docGovernance.ledger')">
        <div class="toolbar">
          <t-select v-model="statusFilter" :placeholder="t('docGovernance.status')" clearable style="width: 160px">
            <t-option v-for="s in statuses" :key="s.value" :value="s.value" :label="s.label" />
          </t-select>
          <t-select v-model="expiringDays" :placeholder="t('docGovernance.expiring')" clearable style="width: 180px">
            <t-option :value="7" :label="t('docGovernance.days7')" />
            <t-option :value="30" :label="t('docGovernance.days30')" />
            <t-option :value="90" :label="t('docGovernance.days90')" />
          </t-select>
          <t-button size="small" @click="loadLedger">{{ t("docGovernance.refresh") }}</t-button>
        </div>
        <t-table
          row-key="id"
          :data="pagedLedger"
          :columns="ledgerColumns"
          :loading="loading"
          hover
          stripe
          size="small"
        >
          <template #status="{ row }">
            <t-tag :theme="statusTheme(row.status)" variant="light">{{ statusLabel(row.status) }}</t-tag>
          </template>
          <template #effective_from="{ row }">
            <span>{{ formatDateOnly(row.effective_from) }}</span>
          </template>
          <template #effective_to="{ row }">
            <span>{{ formatDateOnly(row.effective_to) }}</span>
          </template>
          <template #op="{ row }">
            <t-button size="small" variant="text" theme="primary" @click="openReview(row)">{{ t("docGovernance.chooseAction") }}</t-button>
          </template>
        </t-table>
        <t-pagination v-model="page" :total="ledger.length" :page-size="20" size="small" />
      </t-tab-panel>

      <!-- T-25 审核发布流 -->
      <t-tab-panel value="review" :label="t('docGovernance.review')">
        <div v-if="!selected" class="empty-hint">{{ t("docGovernance.selectDoc") }}</div>
        <div v-else class="review-panel">
          <div class="review-doc">
            <strong>{{ selected.doc_no }} {{ selected.doc_version }}</strong>
            <t-tag :theme="statusTheme(selected.status)" variant="light">{{ statusLabel(selected.status) }}</t-tag>
            <span v-if="selected.effective_from">{{ t("docGovernance.effective") }}：{{ formatDateOnly(selected.effective_from) }}</span>
          </div>
          <t-form :data="transitionForm" label-width="110px" style="max-width: 520px">
            <t-form-item :label="t('docGovernance.action')">
              <t-select v-model="transitionForm.event" :placeholder="t('docGovernance.chooseAction')">
                <t-option v-for="e in allowedEvents" :key="e.value" :value="e.value" :label="e.label" />
              </t-select>
            </t-form-item>
            <t-form-item v-if="transitionForm.event === 'approve'" :label="t('docGovernance.effective')">
              <t-date-picker v-model="transitionForm.effective_from" value-type="YYYY-MM-DD" style="width: 100%" />
            </t-form-item>
            <t-form-item v-if="['reject', 'deactivate'].includes(transitionForm.event)" :label="t('docGovernance.reason')" >
              <t-textarea v-model="transitionForm.reason" :rows="2" :placeholder="t('docGovernance.reasonRequired')" />
            </t-form-item>
            <t-form-item>
              <t-button theme="primary" :loading="submitting" :disabled="!transitionForm.event" @click="doTransition">
                {{ t("docGovernance.submit") }}
              </t-button>
            </t-form-item>
          </t-form>
        </div>
      </t-tab-panel>

      <!-- T-14 部门授权 -->
      <t-tab-panel value="auth" :label="t('docGovernance.auth')">
        <div class="toolbar">
          <t-select v-model="authKb" :placeholder="t('docGovernance.kbPlaceholder')" style="width: 260px" @change="loadVisibility">
            <t-option v-for="kb in kbs" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
          <t-select v-model="visibility" :placeholder="t('docGovernance.visibility')" style="width: 160px">
            <t-option value="public" :label="t('docGovernance.public')" />
            <t-option value="dept" :label="t('docGovernance.dept')" />
            <t-option value="whitelist" :label="t('docGovernance.whitelist')" />
          </t-select>
          <t-button theme="primary" size="small" :disabled="!authKb" @click="saveVisibility">{{ t("docGovernance.save") }}</t-button>
        </div>
        <div v-if="visibility === 'dept'" class="dept-tree-wrap">
          <div class="dept-hint">{{ t("docGovernance.deptHint") }}</div>
          <t-tree :data="deptTree" checkable :value="checkedDepts" @change="onDeptChange" />
        </div>
        <div v-if="visibility === 'whitelist'" class="whitelist-wrap">
          <div class="dept-hint">{{ t("docGovernance.whitelistHint") }}</div>
          <div class="toolbar">
            <t-select v-model="wlSubjectType" :placeholder="t('docGovernance.subjectType')" style="width: 120px" @change="wlSubjectId = ''">
              <t-option value="user" :label="t('docGovernance.user')" />
              <t-option value="dept" :label="t('docGovernance.dept')" />
            </t-select>
            <t-select v-model="wlSubjectId" :placeholder="t('docGovernance.selectSubject')" filterable style="width: 280px">
              <t-option
                v-for="o in filteredWhitelistOptions"
                :key="`${o.subject_type}:${o.subject_id}`"
                :value="o.subject_id"
                :label="o.label"
              />
            </t-select>
            <t-button size="small" :disabled="!wlSubjectId || !authKb" @click="addWhitelistEntry">{{ t("docGovernance.add") }}</t-button>
            <t-button size="small" theme="primary" :disabled="!authKb" @click="saveVisibility">{{ t("docGovernance.saveWhitelist") }}</t-button>
          </div>
          <t-table row-key="key" :data="whitelistRows" :columns="whitelistColumns" size="small" hover stripe>
            <template #op="{ row }">
              <t-button size="small" variant="text" theme="danger" @click="removeWhitelistEntry(row.key)">{{ t("docGovernance.remove") }}</t-button>
            </template>
          </t-table>
        </div>
      </t-tab-panel>
    </t-tabs>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
const { t } = useI18n()
import { MessagePlugin } from 'tdesign-vue-next'
import { formatDateOnly } from '@/utils'
import {
  listLedger, transition, listDepartments, listUsers, listKBs, getVisibility, setVisibility,
  listGrants, setGrants, listWhitelist, setWhitelist, type LifecycleRow,
} from '@/extensions/api/doc-governance'

const activeTab = ref('ledger')
const ledger = ref<LifecycleRow[]>([])
const loading = ref(false)
const statusFilter = ref<string>('')
const expiringDays = ref<number | undefined>(undefined)
const page = ref(1)
const selected = ref<LifecycleRow | null>(null)
const submitting = ref(false)

const pageSize = 20
const pagedLedger = computed(() => {
  const start = (page.value - 1) * pageSize
  return ledger.value.slice(start, start + pageSize)
})

const statuses = computed(() => [
  { value: 'published', label: t('docGovernance.published') },
  { value: 'draft', label: t('docGovernance.draft') },
  { value: 'in_review', label: t('docGovernance.in_review') },
  { value: 'superseded', label: t('docGovernance.superseded') },
  { value: 'expired', label: t('docGovernance.expired') },
  { value: 'archived', label: t('docGovernance.archived') },
])

const ledgerColumns = computed(() => [
  { colKey: 'doc_no', title: t('docGovernance.docNo'), width: 140 },
  { colKey: 'doc_version', title: t('docGovernance.version'), width: 90 },
  { colKey: 'status', title: t('docGovernance.status'), width: 120 },
  { colKey: 'effective_from', title: t('docGovernance.effective'), width: 130 },
  { colKey: 'effective_to', title: t('docGovernance.expiry'), width: 130 },
  { colKey: 'op', title: t('docGovernance.op'), width: 90 },
])

const transitionForm = ref({ event: '', effective_from: '', reason: '' })

const allowedEvents = computed(() => {
  const s = selected.value?.status
  const all = [
    { value: 'submit_review', label: t('docGovernance.submitReview') },
    { value: 'approve', label: t('docGovernance.approve') },
    { value: 'reject', label: t('docGovernance.reject') },
    { value: 'deactivate', label: t('docGovernance.deactivate') },
    { value: 'archive', label: t('docGovernance.archive') },
  ]
  if (s === 'draft') return all.filter(e => e.value === 'submit_review')
  if (s === 'in_review') return all.filter(e => ['approve', 'reject'].includes(e.value))
  if (s === 'published') return all.filter(e => ['deactivate'].includes(e.value))
  if (s === 'expired' || s === 'superseded') return all.filter(e => e.value === 'archive')
  return []
})

function statusLabel(s: string) {
  const hit = statuses.value.find(x => x.value === s)
  return hit ? hit.label : s
}

function statusTheme(s: string): 'success' | 'warning' | 'default' | 'danger' {
  if (s === 'published') return 'success'
  if (s === 'in_review') return 'warning'
  if (s === 'draft') return 'default'
  return 'danger'
}

async function loadLedger() {
  loading.value = true
  try {
    const res = await listLedger({
      status: statusFilter.value || undefined,
      expiring_days: expiringDays.value,
    })
    ledger.value = res.data || []
    page.value = 1
  } catch (e: any) {
    MessagePlugin.error(e?.message || t('docGovernance.loadFailed'))
  } finally {
    loading.value = false
  }
}

function openReview(row: LifecycleRow) {
  selected.value = row
  transitionForm.value = { event: '', effective_from: '', reason: '' }
  activeTab.value = 'review'
}

async function doTransition() {
  if (!selected.value) return
  submitting.value = true
  try {
    const payload: any = { event: transitionForm.value.event }
    if (transitionForm.value.effective_from) payload.effective_from = transitionForm.value.effective_from
    if (transitionForm.value.reason) payload.reason = transitionForm.value.reason
    await transition(selected.value.knowledge_id, payload)
    MessagePlugin.success(t('docGovernance.updated'))
    await loadLedger()
    selected.value = null
    activeTab.value = 'ledger'
  } catch (e: any) {
    MessagePlugin.error(e?.message || t('docGovernance.failed'))
  } finally {
    submitting.value = false
  }
}

// T-14 部门授权
const kbs = ref<Array<{ id: string; name: string }>>([])
const authKb = ref('')
const visibility = ref<'public' | 'dept' | 'whitelist'>('dept')
const depts = ref<Array<{ id: number; name: string; parentid: number; order: number }>>([])
const users = ref<Array<{ userid: string; name: string; status: string }>>([])
const checkedDepts = ref<number[]>([])

// whitelist 编辑器
interface WhitelistRow {
  key: string
  subject_type: 'user' | 'dept'
  subject_id: string
  label: string
}
const wlSubjectType = ref<'user' | 'dept'>('user')
const wlSubjectId = ref('')
const whitelistRows = ref<WhitelistRow[]>([])
const whitelistColumns = computed(() => [
  { colKey: 'subject_type', title: t('docGovernance.subjectType'), width: 100 },
  { colKey: 'label', title: t('docGovernance.subject') },
  { colKey: 'subject_id', title: 'ID', width: 220 },
  { colKey: 'op', title: t('docGovernance.op'), width: 80 },
])

const whitelistOptions = computed(() => [
  ...users.value.map(u => ({ subject_type: 'user' as const, subject_id: u.userid, label: t('docGovernance.member', { id: u.userid }) + ` (${u.name})` })),
  ...depts.value.map(d => ({ subject_type: 'dept' as const, subject_id: String(d.id), label: t('docGovernance.department', { name: d.name, id: d.id }) })),
])

const filteredWhitelistOptions = computed(() =>
  whitelistOptions.value.filter(o => o.subject_type === wlSubjectType.value),
)

const deptTree = computed(() => buildTree(depts.value))

function buildTree(rows: Array<{ id: number; name: string; parentid: number }>) {
  const map = new Map<number, any>()
  rows.forEach(r => map.set(r.id, { value: r.id, label: r.name, children: [] }))
  const roots: any[] = []
  rows.forEach(r => {
    const node = map.get(r.id)!
    const parent = map.get(r.parentid)
    if (parent && parent !== node) parent.children.push(node)
    else roots.push(node)
  })
  return roots
}

function onDeptChange(val: any) {
  checkedDepts.value = Array.isArray(val) ? val.map(Number) : []
}

function whitelistLabel(type: 'user' | 'dept', id: string) {
  const hit = whitelistOptions.value.find(o => o.subject_type === type && o.subject_id === id)
  return hit?.label || id
}

function addWhitelistEntry() {
  if (!wlSubjectId.value) return
  const type = wlSubjectType.value
  const id = wlSubjectId.value
  const key = `${type}:${id}`
  if (whitelistRows.value.some(r => r.key === key)) return
  whitelistRows.value.push({ key, subject_type: type, subject_id: id, label: whitelistLabel(type, id) })
  wlSubjectId.value = ''
}

function removeWhitelistEntry(key: string) {
  whitelistRows.value = whitelistRows.value.filter(r => r.key !== key)
}

async function loadVisibility() {
  if (!authKb.value) return
  try {
    const [v, g, w] = await Promise.all([
      getVisibility(authKb.value), listGrants(authKb.value), listWhitelist(authKb.value),
    ])
    visibility.value = v.data?.level || 'dept'
    checkedDepts.value = (g.data || []).map(r => r.dept_id)
    whitelistRows.value = (w.data || []).map(e => ({
      key: `${e.subject_type}:${e.subject_id}`,
      subject_type: e.subject_type,
      subject_id: e.subject_id,
      label: whitelistLabel(e.subject_type, e.subject_id),
    }))
  } catch {
    visibility.value = 'dept'
    checkedDepts.value = []
    whitelistRows.value = []
  }
}

async function saveVisibility() {
  if (!authKb.value) return
  try {
    await setVisibility(authKb.value, visibility.value)
    if (visibility.value === 'dept') {
      await setGrants(authKb.value, checkedDepts.value)
    }
    if (visibility.value === 'whitelist') {
      await setWhitelist(
        authKb.value,
        whitelistRows.value.map(r => ({ subject_type: r.subject_type, subject_id: r.subject_id })),
      )
    }
    MessagePlugin.success(t('docGovernance.saved'))
  } catch (e: any) {
    MessagePlugin.error(e?.message || t('docGovernance.saveFail'))
  }
}

onMounted(async () => {
  await loadLedger()
  try {
    const [d, u, k] = await Promise.all([listDepartments(), listUsers(), listKBs()])
    depts.value = d.data || []
    users.value = u.data || []
    kbs.value = k.data || []
  } catch { /* 部门数据未同步时静默 */ }
})
</script>

<style scoped lang="less">
.doc-governance { padding: 24px; }
.section-header { margin-bottom: 16px; }
.section-header h2 { margin: 0 0 4px; font-size: 20px; font-weight: 600; }
.section-desc { color: var(--td-text-color-secondary); font-size: 12px; }
.toolbar { display: flex; gap: 12px; align-items: center; margin-bottom: 16px; }
.empty-hint { padding: 40px; text-align: center; color: var(--td-text-color-placeholder); }
.review-panel { padding: 16px; }
.review-doc { display: flex; gap: 12px; align-items: center; margin-bottom: 20px; }
.dept-tree-wrap { margin-top: 16px; padding: 16px; border: 1px solid var(--td-component-border); border-radius: var(--app-radius-md); }
.dept-hint { margin-bottom: 12px; color: var(--td-text-color-secondary); font-size: 12px; }
.whitelist-wrap { margin-top: 16px; padding: 16px; border: 1px solid var(--td-component-border); border-radius: var(--app-radius-md); }
</style>
