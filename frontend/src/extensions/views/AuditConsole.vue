<template>
  <div class="audit-console">
    <header class="audit-header">
      <h2>{{ t('menu.auditConsole') }}</h2>
      <t-alert
        theme="info"
        message="记录系统内所有用户的错误操作行为，数据由系统写入，不可修改，管理员可查看。"
      />
    </header>

    <div class="audit-actions">
      <t-button theme="default" size="small" :loading="loading" @click="load(true)">刷新</t-button>
      <t-button theme="primary" size="small" :loading="exporting" @click="doExport">导出（双人复核）</t-button>
    </div>

    <section class="audit-filters">
      <t-input v-model="keyword" placeholder="输入操作内容" clearable @enter="load(true)" />
      <t-select v-model="action" placeholder="全部类型" clearable :options="actionOptions" />
      <span class="date-sep">从</span>
      <t-input v-model="from" placeholder="请选择开始日期" clearable />
      <span class="date-sep">至</span>
      <t-input v-model="to" placeholder="请选择结束日期" clearable />
      <t-button theme="primary" class="search-btn" @click="load(true)">搜索</t-button>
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
        <span class="mono time-cell">{{ formatTime(row.created_at) }}</span>
      </template>
      <template #actor="{ row }">
        <div class="user-cell">
          <span class="user-avatar">{{ avatarLetter(row) }}</span>
          <span class="user-meta">
            <span class="user-name">{{ userInfo(row).name }}</span>
            <span class="user-email">{{ userInfo(row).email }}</span>
          </span>
        </div>
      </template>
      <template #action="{ row }">
        <span class="type-cell">{{ actionLabel(row.action) }}</span>
      </template>
      <template #operation="{ row }">
        <div class="op-content">
          <div
            v-for="(line, index) in operationLines(row)"
            :key="index"
            class="op-line"
            :class="{ 'op-title': index === 0 }"
          >
            <span>{{ line.label }}</span><span class="op-value">{{ line.value }}</span>
          </div>
        </div>
      </template>
      <template #ip="{ row }">
        <span class="mono ip-cell">{{ rowIP(row) }}</span>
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
import { listAllUsers } from '@/api/system'
import { listKnowledgeBases } from '@/api/knowledge-base'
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
const userMap = ref<Record<string, { username: string; email: string }>>({})
const kbMap = ref<Record<string, string>>({})

const actionLabels: Record<string, string> = {
  'chat.asked': 'AI 问答',
  'user.login': '登录',
  'user.logout': '登出',
  'user.login_failed': '登录失败',
  'user.status_changed': '用户启停',
  'role.changed': '角色变更',
  'system.auditor_set': '审计员设置',
  'audit.exported': '审计导出',
  'approval.dual_granted': '双人复核',
  'rbac.access_denied': '越权拒绝',
  'system.admin_promoted': '管理员授予',
  'system.admin_revoked': '管理员撤销',
}

const targetTypeLabels: Record<string, string> = {
  kb: '知识库',
  knowledge_base: '知识库',
  knowledge: '知识库',
  dataset: '知识库',
  user: '用户',
  account: '用户',
  role: '角色',
  doc: '文档',
  document: '文档',
  file: '文件',
  tenant: '租户',
  session: '会话',
  model: '模型',
  audit: '审计日志',
  approval: '审批',
}

const outcomeLabels: Record<string, string> = {
  success: '成功',
  ok: '成功',
  allowed: '允许',
  failed: '失败',
  failure: '失败',
  denied: '拒绝',
  error: '错误',
}

interface OperationLine {
  label: string
  value: string
}

function actionLabel(value?: string): string {
  if (!value) return '未知动作'
  return actionLabels[value] ?? `${value}（未分类）`
}

function pickDetailText(details: Record<string, unknown>, keys: string[]): string {
  for (const key of keys) {
    const value = details[key]
    if (typeof value === 'string' && value.trim()) return value.trim()
    if (typeof value === 'number') return String(value)
  }
  return ''
}

function oneLine(text: string, max = 60): string {
  const flat = text.replace(/\s+/g, ' ').trim()
  return flat.length > max ? `${flat.slice(0, max)}…` : flat
}

function rowDetails(row: AuditRow): Record<string, any> {
  if (!row.details) return {}
  if (typeof row.details === 'string') {
    try { return JSON.parse(row.details) } catch { return {} }
  }
  return row.details
}

function rowIP(row: AuditRow): string {
  return pickDetailText(rowDetails(row), ['client_ip', 'ip', 'remote_ip']) || '—'
}

function userInfo(row: AuditRow): { name: string; email: string } {
  const id = row.actor_user_id || ''
  if (!id || id === 'system') return { name: 'system', email: 'system' }
  const user = userMap.value[id]
  if (user) return { name: user.username || id, email: user.email || '' }
  const snapshot = rowDetails(row).actor_snapshot
  if (snapshot && typeof snapshot === 'object') {
    const name = (snapshot as Record<string, unknown>).username || (snapshot as Record<string, unknown>).user_id
    const email = (snapshot as Record<string, unknown>).email
    return { name: name ? String(name) : id, email: email ? String(email) : '' }
  }
  return { name: id.length > 8 ? id.slice(0, 8) : id, email: row.actor_role || '' }
}

function avatarLetter(row: AuditRow): string {
  const name = userInfo(row).name || '?'
  return name.charAt(0).toUpperCase()
}

function operationLines(row: AuditRow): OperationLine[] {
  const details = rowDetails(row)
  const label = actionLabel(row.action)

  if (row.action === 'chat.asked') {
    const questionID = row.request_id || pickDetailText(details, ['request_id', 'question_id']) || ''
    const rawIDs = details.knowledge_base_ids
    const kbIDs: string[] = Array.isArray(rawIDs)
      ? rawIDs.map((v) => String(v))
      : pickDetailText(details, ['knowledge_base_id', 'kb_id'])
        ? [pickDetailText(details, ['knowledge_base_id', 'kb_id'])]
        : []
    const kbID = kbIDs[0] || ''
    const kbName = kbMap.value[kbID] || pickDetailText(details, ['knowledge_base_name', 'kb_name']) || '—'
    return [
      { label: '', value: '新增 AI 问答' },
      { label: '问题ID：', value: questionID || '—' },
      { label: '所使用的知识库：', value: kbName },
      { label: '所属知识库ID：', value: kbID || '—' },
    ]
  }

  const rawType = row.target_type || '对象'
  const typeLabel = targetTypeLabels[rawType] || targetTypeLabels[rawType.toLowerCase()] || rawType
  const outcome = outcomeLabels[row.outcome] || row.outcome || '未知'
  return [
    { label: '', value: `新增 ${label}` },
    { label: '对象：', value: row.target_id ? `${typeLabel} / ${row.target_id}` : typeLabel },
    { label: '结果：', value: outcome },
  ]
}

const actionOptions = [
  { label: '全部类型', value: '' },
  { label: 'AI 问答', value: 'chat.asked' },
  { label: '登录', value: 'user.login' },
  { label: '登出', value: 'user.logout' },
  { label: '登录失败', value: 'user.login_failed' },
  { label: '用户启停', value: 'user.status_changed' },
  { label: '角色变更', value: 'role.changed' },
  { label: '审计员设置', value: 'system.auditor_set' },
  { label: '审计导出', value: 'audit.exported' },
  { label: '双人复核', value: 'approval.dual_granted' },
  { label: '越权拒绝', value: 'rbac.access_denied' },
  { label: '管理员授予', value: 'system.admin_promoted' },
  { label: '管理员撤销', value: 'system.admin_revoked' },
]

const columns = computed(() => [
  { colKey: 'created_at', title: '时间', width: 170 },
  { colKey: 'actor', title: '用户', width: 210 },
  { colKey: 'action', title: '类型', width: 110 },
  { colKey: 'operation', title: '操作内容', minWidth: 420 },
  { colKey: 'ip', title: 'IP地址', width: 130 },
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

async function loadUsers() {
  try {
    const resp = await listAllUsers({ offset: 0, limit: 1000 })
    const map: Record<string, { username: string; email: string }> = {}
    ;(resp.users || []).forEach((u: any) => {
      map[u.id] = { username: u.username, email: u.email }
    })
    userMap.value = map
  } catch {
    // Auditor accounts may not have user-management permission; fall back to
    // actor IDs / actor snapshots already stored in the audit row.
  }
}

async function loadKbNames() {
  try {
    const resp: any = await listKnowledgeBases({ creator: 'all' })
    const list: any[] = resp?.data?.items || resp?.data?.knowledge_bases || (Array.isArray(resp?.data) ? resp.data : []) || []
    const map: Record<string, string> = {}
    list.forEach((kb: any) => {
      if (kb?.id && kb?.name) map[kb.id] = kb.name
    })
    kbMap.value = map
  } catch {
    // Fall back to knowledge-base IDs when the account cannot list KBs.
  }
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

void loadUsers()
void loadKbNames()
load(true)
</script>

<style scoped>
.audit-console { padding: 20px; }
.audit-header h2 { margin: 0 0 12px; font-size: 20px; }
.audit-actions { display: flex; justify-content: flex-end; gap: 8px; margin-bottom: 12px; }
.audit-filters { display: flex; align-items: center; gap: 8px; margin-bottom: 14px; }
.audit-filters > :deep(.t-input),
.audit-filters > :deep(.t-select) { width: 180px; }
.audit-filters .date-sep { color: var(--td-text-color-secondary); font-size: 13px; }
.audit-filters .search-btn { background: #00b42a; border-color: #00b42a; }
.audit-filters .search-btn:hover { background: #23c343; border-color: #23c343; }
.time-cell { font-size: 12px; white-space: nowrap; }
.user-cell { display: flex; align-items: center; gap: 8px; }
.user-avatar {
  width: 24px; height: 24px; border-radius: 50%;
  background: #00b42a; color: #fff;
  display: inline-flex; align-items: center; justify-content: center;
  font-size: 12px; font-weight: 600; flex: 0 0 auto;
}
.user-meta { display: flex; flex-direction: column; line-height: 16px; }
.user-name { font-size: 13px; color: var(--td-text-color-primary); }
.user-email { font-size: 11px; color: var(--td-text-color-secondary); }
.type-cell { font-size: 13px; color: var(--td-text-color-primary); }
.op-content { display: flex; flex-direction: column; gap: 1px; }
.op-line { font-size: 12px; line-height: 18px; color: var(--td-text-color-secondary); }
.op-title { color: var(--td-text-color-primary); font-weight: 500; }
.op-value { color: #00a870; }
.ip-cell { font-size: 12px; white-space: nowrap; }
.audit-more { display: flex; justify-content: center; margin-top: 16px; }
.muted { color: var(--td-text-color-secondary); font-size: 12px; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
.audit-json { max-height: 60vh; overflow: auto; white-space: pre-wrap; word-break: break-all; }
</style>
