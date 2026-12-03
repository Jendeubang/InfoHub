<template>
  <div class="audit-console">
    <header class="audit-header">
      <div>
        <h2>{{ t('menu.auditConsole') }}</h2>
        <p>记录系统内所有用户的操作行为，数据由系统写入，不可修改；管理员与安全审计员可查询。</p>
      </div>
      <div class="audit-actions">
        <t-button theme="default" :loading="loading" @click="load(true)">刷新</t-button>
        <t-button theme="primary" :loading="exporting" @click="doExport">导出（双人复核）</t-button>
      </div>
    </header>

    <section class="audit-filters">
      <t-input v-model="keyword" placeholder="操作内容关键词" clearable @enter="load(true)" />
      <t-input v-model="actor" placeholder="用户 ID" clearable @enter="load(true)" />
      <t-input v-model="ip" placeholder="IP 地址" clearable @enter="load(true)" />
      <t-select v-model="action" placeholder="动作类型" clearable :options="actionOptions" />
      <t-input v-model="from" placeholder="开始时间 RFC3339" clearable />
      <t-input v-model="to" placeholder="结束时间 RFC3339" clearable />
      <t-button theme="primary" @click="load(true)">搜索</t-button>
    </section>

    <t-alert v-if="error" theme="error" :message="error" />

    <t-table
      v-else
      row-key="id"
      :data="rows"
      :columns="columns"
      :loading="loading"
      hover
      size="medium"
      @row-click="(row: AuditRow) => openDetail(row)"
    >
      <template #created_at="{ row }">
        <span class="mono">{{ formatTime(row.created_at) }}</span>
      </template>
      <template #actor="{ row }">
        <div>{{ row.actor_user_id || 'system' }}</div>
        <div class="muted">{{ row.actor_role }}</div>
      </template>
      <template #operation="{ row }">
        <t-tag size="small" :theme="row.outcome === 'denied' ? 'danger' : 'primary'">{{ row.action }}</t-tag>
        <div class="muted">{{ row.target_type }} {{ row.target_id }}</div>
      </template>
      <template #ip="{ row }">
        <span class="mono">{{ rowDetails(row).ip || '—' }}</span>
      </template>
    </t-table>

    <div class="audit-more">
      <t-button v-if="cursor" theme="default" :loading="loading" @click="load(false)">加载更多</t-button>
      <span v-else-if="rows.length" class="muted">没有更多记录</span>
    </div>

    <t-dialog v-model:visible="detailVisible" header="审计详情" width="720px" :footer="false">
      <pre class="audit-json mono">{{ detailText }}</pre>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  exportAuditConsole,
  issueApproval,
  listAuditConsole,
  type AuditQuery,
  type AuditRow,
} from '@/extensions/api/audit-console'

const { t } = useI18n()

const keyword = ref('')
const actor = ref('')
const ip = ref('')
const action = ref('')
const from = ref('')
const to = ref('')
const rows = ref<AuditRow[]>([])
const cursor = ref(0)
const loading = ref(false)
const exporting = ref(false)
const error = ref('')
const detailVisible = ref(false)
const detail = ref<AuditRow | null>(null)

const actionOptions = [
  { label: '全部类型', value: '' },
  { label: '问答', value: 'chat.asked' },
  { label: '登录', value: 'user.login' },
  { label: '登录失败', value: 'user.login_failed' },
  { label: '用户启停', value: 'user.status_changed' },
  { label: '角色变更', value: 'role.changed' },
  { label: '审计导出', value: 'audit.exported' },
]

const columns = computed(() => [
  { colKey: 'created_at', title: '时间', width: 180 },
  { colKey: 'actor', title: '用户', width: 200 },
  { colKey: 'operation', title: '类型 / 操作内容', minWidth: 300 },
  { colKey: 'ip', title: 'IP 地址', width: 160 },
])

function currentQuery(): AuditQuery {
  return {
    keyword: keyword.value || undefined,
    actor: actor.value || undefined,
    ip: ip.value || undefined,
    action: action.value || undefined,
    from: from.value || undefined,
    to: to.value || undefined,
    limit: 50,
  }
}

async function load(reset: boolean) {
  loading.value = true
  error.value = ''
  try {
    const query = currentQuery()
    if (!reset && cursor.value) query.after_id = cursor.value
    const resp = await listAuditConsole(query)
    rows.value = reset ? resp.data : [...rows.value, ...resp.data]
    cursor.value = resp.next_cursor || 0
  } catch (e: any) {
    error.value = e?.message || '加载审计日志失败'
  } finally {
    loading.value = false
  }
}

function rowDetails(row: AuditRow): Record<string, any> {
  if (!row.details) return {}
  if (typeof row.details === 'string') {
    try { return JSON.parse(row.details) } catch { return {} }
  }
  return row.details
}

function formatTime(value?: string) {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

function openDetail(row: AuditRow) {
  detail.value = row
  detailVisible.value = true
}

const detailText = computed(() => (detail.value ? JSON.stringify(detail.value, null, 2) : ''))

async function doExport() {
  const first = window.prompt('第一位复核人用户 ID：')
  if (!first) return
  const second = window.prompt('第二位复核人用户 ID：')
  if (!second) return
  exporting.value = true
  try {
    const approval = await issueApproval({
      operation: 'audit.export',
      target_ref: 'all-tenants',
      approver_ids: [first.trim(), second.trim()],
    })
    const blob = await exportAuditConsole(currentQuery(), approval.approval_id)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `audit-export-${Date.now()}.csv`
    a.click()
    URL.revokeObjectURL(url)
    await MessagePlugin.success('审计导出已生成，带电子签名与水印')
  } catch (e: any) {
    await MessagePlugin.error(e?.message || '导出失败')
  } finally {
    exporting.value = false
  }
}

load(true)
</script>

<style scoped>
.audit-console { padding: 20px; }
.audit-header { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; }
.audit-header h2 { margin: 0 0 6px; font-size: 20px; }
.audit-header p { margin: 0; color: var(--td-text-color-secondary); }
.audit-actions { display: flex; gap: 8px; }
.audit-filters { display: flex; flex-wrap: wrap; gap: 8px; margin: 16px 0; }
.audit-filters > * { width: 180px; }
.audit-more { display: flex; justify-content: center; margin-top: 16px; }
.muted { color: var(--td-text-color-secondary); font-size: 12px; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
.audit-json { max-height: 60vh; overflow: auto; white-space: pre-wrap; word-break: break-all; }
</style>
