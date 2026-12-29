<template>
  <div class="audit-console">
    <header class="audit-header">
      <div class="audit-heading">
        <h2>{{ t('menu.auditConsole') }}</h2>
        <p class="audit-desc">记录关键操作与 AI 问答审计日志，由系统自动写入且不可篡改，仅管理员与审计员可查看。</p>
      </div>
      <div class="audit-actions">
        <t-button theme="default" size="small" :loading="loading" @click="load(true)">刷新</t-button>
        <t-button theme="primary" size="small" :loading="exporting" @click="openApprovalModal">双人复核审批 / 导出</t-button>
      </div>
    </header>

    <section class="audit-filters">
      <t-input v-model="keyword" placeholder="输入操作内容" clearable @enter="load(true)" />
      <t-select v-model="action" placeholder="全部类型" clearable :options="actionOptions" />
      <span class="date-sep">从</span>
      <t-date-picker v-model="from" value-type="YYYY-MM-DD" placeholder="请选择开始日期" clearable />
      <span class="date-sep">至</span>
      <t-date-picker v-model="to" value-type="YYYY-MM-DD" placeholder="请选择结束日期" clearable />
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
      @row-click="(ctx: { row: AuditRow }) => openDetail(ctx.row)"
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

    <t-dialog v-model:visible="approvalVisible" header="双人复核审批工单（审计导出）" width="760px" :footer="false">
      <div class="approval-panel">
        <t-alert
          theme="info"
          message="发起导出工单后，须由两位不同的系统管理员分别使用本人账号登录并点击「同意复核」，达标后发起人可领取单次令牌导出带电子签名与水印的 CSV。"
        />
        <div class="approval-create">
          <t-input v-model="approvalReason" placeholder="填写本次导出事由（例如：月度合规审计抽检）" clearable />
          <t-button theme="primary" :loading="approvalLoading" @click="submitApprovalRequest">发起导出申请</t-button>
          <t-button theme="default" :loading="approvalLoading" @click="loadApprovalRequests">刷新工单</t-button>
        </div>
        <div v-if="!approvalRequests.length" class="muted">暂无导出审批工单</div>
        <div v-else class="approval-list">
          <div v-for="req in approvalRequests" :key="req.id" class="approval-card">
            <div class="approval-card__head">
              <span class="mono">{{ req.id }}</span>
              <t-tag :theme="req.status === 'approved' ? 'success' : req.status === 'pending' ? 'warning' : 'default'" variant="light">
                {{ req.status }}
              </t-tag>
            </div>
            <div class="approval-card__meta">
              <span>操作：{{ req.operation }}</span>
              <span>发起人：{{ req.initiator_id }}</span>
              <span>复核进度：{{ (req.approver1_id ? 1 : 0) + (req.approver2_id ? 1 : 0) }}/2</span>
              <span>到期：{{ formatTime(req.expires_at) }}</span>
            </div>
            <div v-if="req.reason" class="approval-card__reason">事由：{{ req.reason }}</div>
            <div class="approval-card__ops">
              <t-button
                v-if="authStore.isSystemAdmin && req.status === 'pending'"
                size="small"
                theme="primary"
                :loading="approvalLoading"
                @click="onApproveRequest(req.id)"
              >
                同意复核
              </t-button>
              <t-button
                v-if="authStore.isSystemAdmin && req.status === 'pending'"
                size="small"
                theme="danger"
                variant="outline"
                :loading="approvalLoading"
                @click="onRejectRequest(req.id)"
              >
                驳回
              </t-button>
              <t-button
                v-if="req.status === 'approved'"
                size="small"
                theme="success"
                :loading="exporting"
                @click="doExportWithRequest(req.id)"
              >
                领取令牌并导出 CSV
              </t-button>
            </div>
          </div>
        </div>
      </div>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { listAllUsers } from '@/api/system'
import { useAuthStore } from '@/stores/auth'
import { useAssistantPageContext } from '@/composables/useAssistantPageContext'
import { formatDateTime as formatDateTimeUtil, parseDateSafe } from '@/utils'
import {
  approveApprovalRequest,
  claimApprovalToken,
  createApprovalRequest,
  exportAuditConsole,
  listApprovalRequests,
  listAuditConsole,
  rejectApprovalRequest,
  type ApprovalRequestItem,
  type AuditQuery,
  type AuditRow,
} from '@/extensions/api/audit-console'

const { t } = useI18n()
const route = useRoute()
const authStore = useAuthStore()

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
const approvalVisible = ref(false)

useAssistantPageContext(() => ({
  page: 'audit_console',
  section: approvalVisible.value ? 'approvals' : 'logs',
}))
const approvalLoading = ref(false)
const approvalReason = ref('')
const approvalRequests = ref<ApprovalRequestItem[]>([])
const userMap = ref<Record<string, { username: string; email: string }>>({})

const actionLabels: Record<string, string> = {
  // 截图核心动作
  'chat.session_created': 'AI 会话',
  'session.created': 'AI 会话',
  'chat.asked': 'AI 问答',
  // 用户与权限
  'user.login': '登录',
  'user.logout': '登出',
  'user.login_failed': '登录失败',
  'user.status_changed': '用户启停',
  'role.changed': '角色变更',
  'system.auditor_set': '审计员设置',
  'audit.exported': '审计导出',
  'approval.dual_granted': '双人复核',
  'system.admin_promoted': '管理员授予',
  'system.admin_revoked': '管理员撤销',
  'system.user_created': '创建用户',
  'system.user_password_reset': '重置密码',
  'system.api_key_created': '创建 API Key',
  'system.api_key_revoked': '撤销 API Key',
  'system.setting_changed': '系统设置变更',
  // RBAC
  'rbac.member_added': '新增成员',
  'rbac.member_removed': '移除成员',
  'rbac.member_role_changed': '成员角色变更',
  'rbac.member_left': '成员退出',
  'rbac.access_denied': '越权拒绝',
  'rbac.invitation_sent': '发送邀请',
  'rbac.invitation_accepted': '接受邀请',
  'rbac.invitation_declined': '拒绝邀请',
  'rbac.invitation_revoked': '撤销邀请',
  'rbac.invitation_expired': '邀请过期',
  // 知识库与文档
  'kb.created': '新增知识库',
  'kb.updated': '知识库更新',
  'kb.deleted': '删除知识库',
  'kb.duplicated': '知识库复制',
  'kb.clone_started': '知识库克隆开始',
  'kb.clone_completed': '知识库克隆完成',
  'kb.clone_failed': '知识库克隆失败',
  'kb.share_added': '知识库共享',
  'kb.share_permission_changed': '共享权限变更',
  'kb.share_removed': '取消共享',
  'knowledge.created': '文档入库',
  'knowledge.updated': '文档更新',
  'knowledge.deleted': '文档删除',
  'knowledge.batch_deleted': '批量删除文档',
  'knowledge.reparse_started': '文档重解析',
  'knowledge.parse_canceled': '解析取消',
  'knowledge.move_started': '文档移动开始',
  'knowledge.move_completed': '文档移动完成',
  'knowledge.move_failed': '文档移动失败',
  'wiki.content_changed': 'Wiki 内容变更',
  'tag.created': '新增标签',
  'tag.updated': '标签更新',
  'tag.deleted': '标签删除',
  'faq.import_started': 'FAQ 导入开始',
  'faq.import_completed': 'FAQ 导入完成',
  'faq.import_failed': 'FAQ 导入失败',
  // 检索与连接
  'retrieval.access_denied': '越权检索',
  'retrieval.guard_warning': '检索权限告警',
  'vector_store.created': '新增向量库',
  'vector_store.updated': '向量库更新',
  'vector_store.deleted': '删除向量库',
  'opensearch.index_created': '创建检索索引',
  'opensearch.index_deleted': '删除检索索引',
  'opensearch.reindex_executed': '重建检索索引',
  'im.connection.down': '企微连接中断',
  'im.connection.recovery': '企微连接恢复',
  // 数据源与记忆
  'datasource.created': '新增数据源',
  'datasource.updated': '数据源更新',
  'datasource.deleted': '删除数据源',
  'datasource.sync_started': '数据源同步开始',
  'datasource.sync_completed': '数据源同步完成',
  'datasource.sync_failed': '数据源同步失败',
  'datasource.paused': '数据源暂停',
  'datasource.resumed': '数据源恢复',
  'memory.subjects_listed': '查看记忆列表',
  'memory.subject_inspected': '查看记忆详情',
  'memory.item_confirmed': '确认记忆',
  'memory.item_rejected': '拒绝记忆',
  'memory.subject_cleared': '清空记忆',
  'memory.subject_settings_updated': '记忆设置更新',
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
  return actionLabels[value] ?? '其他操作'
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
  return row.client_ip || pickDetailText(rowDetails(row), ['client_ip', 'ip', 'remote_ip']) || '—'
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

  // 截图中的「新增 AI 会话」只有一行会话ID。
  if (row.action === 'chat.session_created' || row.action === 'session.created') {
    const sessionID = row.session_id || pickDetailText(details, ['session_id']) || row.target_id || '—'
    return [
      { label: '', value: '新增 AI 会话' },
      { label: '会话ID：', value: sessionID },
    ]
  }

  // 截图中的「新增 AI 问答」：问题ID / 用户提问内容 / 所属知识库ID。
  if (row.action === 'chat.asked') {
    const questionID = row.request_id || pickDetailText(details, ['request_id', 'question_id']) || ''
    const question = pickDetailText(details, ['question', 'query', 'prompt']) || ''
    const rawIDs = details.knowledge_base_ids
    const kbIDs: string[] = Array.isArray(rawIDs)
      ? rawIDs.map((v) => String(v))
      : pickDetailText(details, ['knowledge_base_id', 'kb_id'])
        ? [pickDetailText(details, ['knowledge_base_id', 'kb_id'])]
        : []
    const kbID = kbIDs[0] || ''
    return [
      { label: '', value: '新增 AI 问答' },
      { label: '问题ID：', value: questionID || '—' },
      { label: '用户提问内容：', value: oneLine(question) || '—' },
      { label: '所属知识库ID：', value: kbID || '—' },
    ]
  }

  // 其余事件：从 details 中提取可读字段，避免展示英文 action 或原始 JSON。
  const detailFields: Array<{ keys: string[]; label: string }> = [
    { keys: ['title', 'name', 'kb_name'], label: '名称：' },
    { keys: ['question', 'query', 'prompt'], label: '用户提问内容：' },
    { keys: ['answer_preview', 'answer', 'reply'], label: '回答内容：' },
    { keys: ['event'], label: '事件：' },
    { keys: ['detail', 'message', 'reason'], label: '详情：' },
    { keys: ['platform'], label: '平台：' },
    { keys: ['down_for'], label: '中断时长：' },
    { keys: ['task_id'], label: '任务ID：' },
    { keys: ['trigger'], label: '触发方式：' },
    { keys: ['processing_status', 'status'], label: '状态：' },
    { keys: ['file_type'], label: '文件类型：' },
    { keys: ['source_type'], label: '来源：' },
    { keys: ['client_ip', 'ip'], label: 'IP：' },
  ]
  const lines: OperationLine[] = [{ label: '', value: label }]
  for (const field of detailFields) {
    const value = pickDetailText(details, field.keys)
    if (value) lines.push({ label: field.label, value: oneLine(value, 80) })
  }
  if (row.target_id && lines.length < 4) {
    const rawType = row.target_type || '对象'
    const typeLabel = targetTypeLabels[rawType] || targetTypeLabels[rawType.toLowerCase()] || rawType
    lines.push({ label: '对象：', value: `${typeLabel} / ${row.target_id}` })
  }
  const outcome = outcomeLabels[row.outcome] || row.outcome || '未知'
  if (row.outcome === 'denied' || row.outcome === 'failed' || lines.length === 1) {
    lines.push({ label: '结果：', value: outcome })
  }
  return lines
}

const actionOptions = [
  { label: '全部类型', value: '' },
  { label: 'AI 问答', value: 'chat.asked' },
  { label: 'AI 会话', value: 'chat.session_created' },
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

function toBoundaryRFC3339(raw: string, endOfDay: boolean): string | undefined {
  const s = (raw || '').trim()
  if (!s) return undefined
  if (/^\d{4}-\d{2}-\d{2}$/.test(s)) {
    const [y, m, d] = s.split('-').map(Number)
    const dt = endOfDay
      ? new Date(y, m - 1, d, 23, 59, 59, 999)
      : new Date(y, m - 1, d, 0, 0, 0, 0)
    return dt.toISOString()
  }
  const parsed = parseDateSafe(s)
  return parsed ? parsed.toISOString() : s
}

function currentQuery(): AuditQuery {
  return {
    keyword: keyword.value || undefined,
    actor: actor.value || undefined,
    ip: ip.value || undefined,
    action: action.value || undefined,
    from: toBoundaryRFC3339(from.value, false),
    to: toBoundaryRFC3339(to.value, true),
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

function formatTime(value?: string) {
  return formatDateTimeUtil(value)
}

function openDetail(row: AuditRow) {
  detail.value = row
  detailVisible.value = true
}

const detailText = computed(() => (detail.value ? JSON.stringify(detail.value, null, 2) : ''))

async function loadApprovalRequests() {
  approvalLoading.value = true
  try {
    approvalRequests.value = await listApprovalRequests()
  } catch (e: any) {
    await MessagePlugin.error(e?.message || '加载审批工单失败')
  } finally {
    approvalLoading.value = false
  }
}

async function openApprovalModal() {
  approvalVisible.value = true
  await loadApprovalRequests()
}

async function submitApprovalRequest() {
  approvalLoading.value = true
  try {
    await createApprovalRequest({
      operation: 'audit.export',
      target_ref: 'all-tenants',
      reason: approvalReason.value.trim(),
    })
    approvalReason.value = ''
    await MessagePlugin.success('已发起双人复核申请，请通知两位系统管理员登录确认')
    await loadApprovalRequests()
  } catch (e: any) {
    await MessagePlugin.error(e?.message || '发起申请失败')
  } finally {
    approvalLoading.value = false
  }
}

async function onApproveRequest(id: string) {
  approvalLoading.value = true
  try {
    await approveApprovalRequest(id)
    await MessagePlugin.success('已记录您的复核意见')
    await loadApprovalRequests()
  } catch (e: any) {
    await MessagePlugin.error(e?.message || '复核失败')
  } finally {
    approvalLoading.value = false
  }
}

async function onRejectRequest(id: string) {
  approvalLoading.value = true
  try {
    await rejectApprovalRequest(id)
    await MessagePlugin.success('已驳回该工单')
    await loadApprovalRequests()
  } catch (e: any) {
    await MessagePlugin.error(e?.message || '驳回失败')
  } finally {
    approvalLoading.value = false
  }
}

async function doExportWithRequest(requestId: string) {
  exporting.value = true
  try {
    const approval = await claimApprovalToken(requestId)
    const blob = await exportAuditConsole(currentQuery(), approval.approval_id)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `audit-export-${Date.now()}.csv`
    a.click()
    URL.revokeObjectURL(url)
    await MessagePlugin.success('审计导出已生成，带电子签名与水印')
    await loadApprovalRequests()
  } catch (e: any) {
    await MessagePlugin.error(e?.message || '导出失败')
  } finally {
    exporting.value = false
  }
}

onMounted(async () => {
  const auditID = typeof route.query.audit_id === 'string' ? route.query.audit_id.trim() : ''
  if (auditID) {
    keyword.value = auditID
  }
  void loadUsers()
  await load(true)
})
</script>

<style scoped>
.audit-console { flex: 1; min-height: 0; height: 100%; overflow-y: auto; box-sizing: border-box; padding: 20px; }
.audit-header { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; margin-bottom: 14px; }
.audit-heading h2 { margin: 0 0 4px; font-size: 20px; }
.audit-desc { margin: 0; color: var(--td-text-color-secondary); font-size: 13px; line-height: 1.5; }
.audit-actions { display: flex; align-items: center; gap: 8px; flex-shrink: 0; }
.audit-filters { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 14px; }
.audit-filters > :deep(.t-input),
.audit-filters > :deep(.t-select) { width: 180px; }
.audit-filters > :deep(.t-date-picker) { width: 165px; min-width: 150px; flex-shrink: 0; }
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
.approval-panel { display: flex; flex-direction: column; gap: 12px; }
.approval-create { display: flex; gap: 8px; align-items: center; }
.approval-list { display: flex; flex-direction: column; gap: 10px; max-height: 50vh; overflow: auto; }
.approval-card { border: 1px solid var(--td-component-border); border-radius: 6px; padding: 10px 12px; display: flex; flex-direction: column; gap: 6px; }
.approval-card__head { display: flex; justify-content: space-between; align-items: center; }
.approval-card__meta { display: flex; flex-wrap: wrap; gap: 12px; font-size: 12px; color: var(--td-text-color-secondary); }
.approval-card__reason { font-size: 12px; color: var(--td-text-color-primary); }
.approval-card__ops { display: flex; gap: 8px; margin-top: 4px; }
</style>
