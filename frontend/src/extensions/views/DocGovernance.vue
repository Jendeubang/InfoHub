<template>
  <div class="doc-governance">
    <div class="section-header">
      <h2>文档治理</h2>
      <span class="section-desc">受控文件的生命周期、审核与部门授权</span>
    </div>

    <t-tabs v-model="activeTab">
      <!-- T-26 文档台账 -->
      <t-tab-panel value="ledger" label="文档台账">
        <div class="toolbar">
          <t-select v-model="statusFilter" placeholder="状态" clearable style="width: 160px">
            <t-option v-for="s in statuses" :key="s.value" :value="s.value" :label="s.label" />
          </t-select>
          <t-select v-model="expiringDays" placeholder="临期筛选" clearable style="width: 180px">
            <t-option :value="7" label="7 天内失效" />
            <t-option :value="30" label="30 天内失效" />
            <t-option :value="90" label="90 天内失效" />
          </t-select>
          <t-button size="small" @click="loadLedger">刷新</t-button>
        </div>
        <t-table
          row-key="id"
          :data="ledger"
          :columns="ledgerColumns"
          :loading="loading"
          hover
          stripe
          size="small"
        >
          <template #status="{ row }">
            <t-tag :theme="statusTheme(row.status)" variant="light">{{ row.status }}</t-tag>
          </template>
          <template #op="{ row }">
            <t-button size="small" variant="text" theme="primary" @click="openReview(row)">审核</t-button>
          </template>
        </t-table>
        <t-pagination v-model="page" :total="ledger.length" :page-size="20" size="small" />
      </t-tab-panel>

      <!-- T-25 审核发布流 -->
      <t-tab-panel value="review" label="审核发布">
        <div v-if="!selected" class="empty-hint">请在「文档台账」中选择一份文档</div>
        <div v-else class="review-panel">
          <div class="review-doc">
            <strong>{{ selected.doc_no }} {{ selected.doc_version }}</strong>
            <t-tag :theme="statusTheme(selected.status)" variant="light">{{ selected.status }}</t-tag>
            <span v-if="selected.effective_from">生效：{{ selected.effective_from.slice(0, 10) }}</span>
          </div>
          <t-form :data="transitionForm" label-width="110px" style="max-width: 520px">
            <t-form-item label="操作">
              <t-select v-model="transitionForm.event" placeholder="选择操作">
                <t-option v-for="e in allowedEvents" :key="e.value" :value="e.value" :label="e.label" />
              </t-select>
            </t-form-item>
            <t-form-item v-if="transitionForm.event === 'approve'" label="生效日期">
              <t-date-picker v-model="transitionForm.effective_from" value-type="YYYY-MM-DD" style="width: 100%" />
            </t-form-item>
            <t-form-item v-if="['reject', 'deactivate'].includes(transitionForm.event)" label="原因">
              <t-textarea v-model="transitionForm.reason" :rows="2" placeholder="必须填写" />
            </t-form-item>
            <t-form-item>
              <t-button theme="primary" :loading="submitting" :disabled="!transitionForm.event" @click="doTransition">
                提交
              </t-button>
            </t-form-item>
          </t-form>
        </div>
      </t-tab-panel>

      <!-- T-14 部门授权 -->
      <t-tab-panel value="auth" label="部门授权">
        <div class="toolbar">
          <t-select v-model="authKb" placeholder="选择知识库" style="width: 260px" @change="loadVisibility">
            <t-option v-for="kb in kbs" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
          <t-select v-model="visibility" placeholder="可见性" style="width: 160px">
            <t-option value="public" label="全员可见" />
            <t-option value="dept" label="部门可见" />
            <t-option value="whitelist" label="指定人可见" />
          </t-select>
          <t-button theme="primary" size="small" :disabled="!authKb" @click="saveVisibility">保存</t-button>
        </div>
        <div v-if="visibility === 'dept'" class="dept-tree-wrap">
          <div class="dept-hint">部门授权数据由企微通讯录同步产生，勾选后将用于检索过滤（当前后端 API 已支持）。</div>
          <t-tree :data="deptTree" checkable :value="checkedDepts" @change="onDeptChange" />
        </div>
      </t-tab-panel>
    </t-tabs>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  listLedger, transition, listDepartments, listKBs, getVisibility, setVisibility,
  listGrants, setGrants, type LifecycleRow,
} from '@/extensions/api/doc-governance'

const activeTab = ref('ledger')
const ledger = ref<LifecycleRow[]>([])
const loading = ref(false)
const statusFilter = ref<string>('')
const expiringDays = ref<number | undefined>(undefined)
const page = ref(1)
const selected = ref<LifecycleRow | null>(null)
const submitting = ref(false)

const statuses = [
  { value: 'published', label: '已发布' },
  { value: 'draft', label: '草稿' },
  { value: 'in_review', label: '待审核' },
  { value: 'superseded', label: '已被替代' },
  { value: 'expired', label: '已失效' },
  { value: 'archived', label: '已归档' },
]

const ledgerColumns = [
  { colKey: 'doc_no', title: '文件编号', width: 140 },
  { colKey: 'doc_version', title: '版本', width: 90 },
  { colKey: 'status', title: '状态', width: 120 },
  { colKey: 'effective_from', title: '生效日期', width: 130 },
  { colKey: 'effective_to', title: '失效日期', width: 130 },
  { colKey: 'op', title: '操作', width: 90 },
]

const transitionForm = ref({ event: '', effective_from: '', reason: '' })

const allowedEvents = computed(() => {
  const s = selected.value?.status
  const all = [
    { value: 'submit_review', label: '提交审核' },
    { value: 'approve', label: '批准发布' },
    { value: 'reject', label: '驳回' },
    { value: 'deactivate', label: '停用' },
    { value: 'archive', label: '归档' },
  ]
  if (s === 'draft') return all.filter(e => e.value === 'submit_review')
  if (s === 'in_review') return all.filter(e => ['approve', 'reject'].includes(e.value))
  if (s === 'published') return all.filter(e => ['deactivate'].includes(e.value))
  if (s === 'expired' || s === 'superseded') return all.filter(e => e.value === 'archive')
  return []
})

function statusTheme(s: string) {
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
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载台账失败')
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
    MessagePlugin.success('状态已更新')
    await loadLedger()
    selected.value = null
    activeTab.value = 'ledger'
  } catch (e: any) {
    MessagePlugin.error(e?.message || '操作失败')
  } finally {
    submitting.value = false
  }
}

// T-14 部门授权
const kbs = ref<Array<{ id: string; name: string }>>([])
const authKb = ref('')
const visibility = ref<'public' | 'dept' | 'whitelist'>('dept')
const depts = ref<Array<{ id: number; name: string; parentid: number; order: number }>>([])
const checkedDepts = ref<number[]>([])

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

async function loadVisibility() {
  if (!authKb.value) return
  try {
    const [v, g] = await Promise.all([getVisibility(authKb.value), listGrants(authKb.value)])
    visibility.value = v.data?.level || 'dept'
    checkedDepts.value = (g.data || []).map(r => r.dept_id)
  } catch { visibility.value = 'dept' }
}

async function saveVisibility() {
  if (!authKb.value) return
  try {
    await setVisibility(authKb.value, visibility.value)
    if (visibility.value === 'dept') {
      await setGrants(authKb.value, checkedDepts.value)
    }
    MessagePlugin.success('可见性与部门授权已保存')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存失败')
  }
}

onMounted(async () => {
  await loadLedger()
  try {
    const [d, k] = await Promise.all([listDepartments(), listKBs()])
    depts.value = d.data || []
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
</style>
