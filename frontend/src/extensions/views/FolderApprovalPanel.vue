<template>
  <div class="folder-approval-panel">
    <!-- 上半区：待审核录入 / 删除队列 -->
    <div class="panel-card">
      <div class="panel-card__header">
        <div>
          <h3 class="panel-card__title">文件夹上传 / 删除审核队列</h3>
          <span class="panel-card__desc">
            受控文件夹下非负责人上传的新文档处于「审核中」且不参与 AI 检索；删除申请在审核通过前不会删除原文档。
          </span>
        </div>
        <t-tag v-if="pendingCount > 0" theme="danger" variant="light">
          待处理 {{ pendingCount }} 项
        </t-tag>
        <t-tag v-else theme="success" variant="light">暂无待审工单</t-tag>
      </div>

      <div class="toolbar">
        <t-select v-model="statusFilter" style="width: 140px" @change="loadApprovals">
          <t-option value="pending" label="待审核" />
          <t-option value="approved" label="已通过" />
          <t-option value="rejected" label="已驳回" />
          <t-option value="all" label="全部状态" />
        </t-select>
        <t-select v-model="actionFilter" style="width: 160px" @change="loadApprovals">
          <t-option value="all" label="全部操作类型" />
          <t-option value="upload" label="上传录入申请" />
          <t-option value="delete" label="删除文档申请" />
        </t-select>
        <t-button size="small" :loading="loadingApprovals" @click="loadApprovals">刷新队列</t-button>
        <template v-if="reviewablePendingApprovals.length > 0">
          <t-button
            size="small"
            variant="outline"
            @click="toggleSelectAllReviewable"
          >
            {{ isAllReviewableSelected ? '取消全选' : `全选可审 (${reviewablePendingApprovals.length})` }}
          </t-button>
          <t-button
            size="small"
            theme="success"
            :disabled="selectedApprovalIds.length === 0"
            @click="openBatchDecisionModal('approve')"
          >
            批量通过{{ selectedApprovalIds.length > 0 ? ` (${selectedApprovalIds.length})` : '' }}
          </t-button>
          <t-button
            size="small"
            theme="danger"
            variant="outline"
            :disabled="selectedApprovalIds.length === 0"
            @click="openBatchDecisionModal('reject')"
          >
            批量驳回{{ selectedApprovalIds.length > 0 ? ` (${selectedApprovalIds.length})` : '' }}
          </t-button>
        </template>
      </div>

      <t-table
        row-key="id"
        :data="approvals"
        :columns="approvalColumns"
        :selected-row-keys="selectedApprovalIds"
        :loading="loadingApprovals"
        hover
        stripe
        size="small"
        empty="当前筛选条件下暂无文件夹审核申请"
        @select-change="onApprovalSelectChange"
      >
        <template #action_type="{ row }">
          <t-tag :theme="row.action_type === 'delete' ? 'danger' : 'primary'" variant="light" size="small">
            {{ row.action_type === 'delete' ? '删除申请' : '上传录入' }}
          </t-tag>
        </template>

        <template #doc_title="{ row }">
          <t-link
            v-if="!(row.action_type === 'delete' && row.status === 'approved') && !(row.action_type === 'upload' && row.status === 'rejected')"
            theme="primary"
            @click="emitPreview(row)"
          >
            {{ row.doc_title || row.knowledge_id }}
          </t-link>
          <span v-else class="muted-text">{{ row.doc_title || row.knowledge_id }}</span>
        </template>

        <template #location="{ row }">
          <div class="location-cell">
            <span class="kb-name">{{ row.kb_name || row.kb_id }}</span>
            <span class="folder-badge">{{ row.folder_path ? `/${row.folder_path}` : '/（根目录）' }}</span>
          </div>
        </template>

        <template #reviewers="{ row }">
          <div class="tag-list">
            <t-tag v-for="(name, idx) in (row.reviewer_names || [])" :key="idx" size="small" variant="outline">
              {{ name }}
            </t-tag>
          </div>
        </template>

        <template #status="{ row }">
          <t-tag
            :theme="row.status === 'approved' ? 'success' : row.status === 'rejected' ? 'danger' : 'warning'"
            variant="light"
            size="small"
          >
            {{ row.status === 'approved' ? '已通过' : row.status === 'rejected' ? '已驳回' : '待审核' }}
          </t-tag>
          <div v-if="row.status !== 'pending' && row.reviewer_name" class="review-meta">
            {{ row.reviewer_name }}<span v-if="row.review_comment">：{{ row.review_comment }}</span>
          </div>
        </template>

        <template #created_at="{ row }">
          <span>{{ formatTime(row.created_at) }}</span>
        </template>

        <template #op="{ row }">
          <div class="op-actions">
            <t-button
              v-if="!(row.action_type === 'delete' && row.status === 'approved') && !(row.action_type === 'upload' && row.status === 'rejected')"
              size="small"
              variant="text"
              @click="emitPreview(row)"
            >
              预览
            </t-button>
            <template v-if="row.status === 'pending'">
              <t-tooltip
                v-if="!row.can_review"
                :content="`仅限文件夹负责人（${(row.reviewer_names || []).join('、')}）或系统管理员审核`"
              >
                <span class="muted-text">无审核权</span>
              </t-tooltip>
              <template v-else>
                <t-button size="small" variant="text" theme="success" @click="openDecisionModal(row, 'approve')">
                  {{ row.action_type === 'delete' ? '同意删除' : '同意录入' }}
                </t-button>
                <t-button size="small" variant="text" theme="danger" @click="openDecisionModal(row, 'reject')">
                  驳回
                </t-button>
              </template>
            </template>
          </div>
        </template>
      </t-table>
    </div>

    <!-- 下半区：文件夹负责人配置 -->
    <div class="panel-card">
      <div class="panel-card__header">
        <div>
          <h3 class="panel-card__title">知识库文件夹管理员与可编辑权限配置</h3>
          <span class="panel-card__desc">
            同部门成员内精细分权：①「文件夹管理员」免审管理并负责审核；②「授权可编辑成员」即使仅是普通访客也可上传/删除本目录（需管理员审核生效）；③其余成员仅可查看。子目录自动继承父目录规则。
          </span>
        </div>
      </div>

      <div class="config-form">
        <t-select
          v-model="formKbId"
          placeholder="选择知识库"
          filterable
          style="width: 200px"
          @change="onFormKbChange"
        >
          <t-option v-for="kb in kbs" :key="kb.id" :value="kb.id" :label="kb.name" />
        </t-select>

        <t-select
          v-model="formFolderPath"
          placeholder="选择文件夹（留空为整库根目录）"
          filterable
          creatable
          clearable
          style="width: 220px"
          :disabled="!formKbId"
          :loading="loadingFolders"
        >
          <t-option value="" label="根目录（整个知识库及子文件夹）" />
          <t-option v-for="fp in folderOptions" :key="fp" :value="fp" :label="`/${fp}`" />
        </t-select>

        <t-select
          v-model="formManagerIds"
          placeholder="文件夹管理员（管理+审核，免审）"
          multiple
          filterable
          clearable
          style="min-width: 240px; flex: 1"
        >
          <t-option v-for="u in users" :key="u.userid" :value="u.userid" :label="`${u.name} (${u.userid})`" />
        </t-select>

        <t-select
          v-model="formEditorIds"
          placeholder="授权可编辑成员（普通成员可传/删，需审核）"
          multiple
          filterable
          clearable
          style="min-width: 250px; flex: 1"
        >
          <t-option v-for="u in users" :key="u.userid" :value="u.userid" :label="`${u.name} (${u.userid})`" />
        </t-select>

        <div class="config-switches">
          <t-checkbox v-model="formRequireUpload">上传需审核</t-checkbox>
          <t-checkbox v-model="formRequireDelete">删除需审核</t-checkbox>
        </div>

        <t-button theme="primary" size="small" :loading="savingRule" :disabled="!formKbId || (formManagerIds.length === 0 && formEditorIds.length === 0)" @click="handleSaveRule">
          保存规则
        </t-button>
      </div>

      <t-table
        row-key="key"
        :data="managerRows"
        :columns="managerColumns"
        :loading="loadingRules"
        hover
        stripe
        size="small"
        empty="尚未配置任何文件夹权限规则"
      >
        <template #folder_path="{ row }">
          <span class="folder-badge">{{ row.folder_path ? `/${row.folder_path}` : '根目录（整库继承）' }}</span>
        </template>
        <template #managers="{ row }">
          <div class="tag-list">
            <t-tag v-for="(name, idx) in (row.manager_names || [])" :key="idx" size="small" theme="success" variant="light">
              {{ name }}
            </t-tag>
            <span v-if="!row.manager_names?.length" class="muted-text">系统管理员兜底</span>
          </div>
        </template>
        <template #editors="{ row }">
          <div class="tag-list">
            <t-tag v-for="(name, idx) in (row.editor_names || [])" :key="idx" size="small" theme="primary" variant="light">
              {{ name }}
            </t-tag>
            <span v-if="!row.editor_names?.length" class="muted-text">未额外授权普通成员</span>
          </div>
        </template>
        <template #gates="{ row }">
          <t-space size="small">
            <t-tag :theme="row.require_upload_review ? 'success' : 'default'" variant="light" size="small">
              上传{{ row.require_upload_review ? '需审' : '免审' }}
            </t-tag>
            <t-tag :theme="row.require_delete_review ? 'danger' : 'default'" variant="light" size="small">
              删除{{ row.require_delete_review ? '需审' : '免审' }}
            </t-tag>
          </t-space>
        </template>
        <template #op="{ row }">
          <t-space size="small">
            <t-button size="small" variant="text" theme="primary" @click="editRule(row)">编辑</t-button>
            <t-popconfirm content="确定取消该文件夹的负责人审核管控吗？" @confirm="handleDeleteRule(row)">
              <t-button size="small" variant="text" theme="danger">移除</t-button>
            </t-popconfirm>
          </t-space>
        </template>
      </t-table>
    </div>

    <!-- 审批确认弹窗 -->
    <t-dialog
      v-model:visible="decisionVisible"
      :header="decisionTitle"
      :confirm-btn="{
        content: decisionType === 'approve' ? '确认通过' : '确认驳回',
        theme: decisionType === 'approve' ? 'primary' : 'danger',
        loading: deciding,
      }"
      @confirm="confirmDecision"
    >
      <div v-if="decisionTarget" class="decision-summary">
        <p><strong>目标文档：</strong>{{ decisionTarget.doc_title }}</p>
        <p><strong>所属位置：</strong>{{ decisionTarget.kb_name || decisionTarget.kb_id }} / {{ decisionTarget.folder_path || '根目录' }}</p>
        <p><strong>操作后果：</strong>{{ decisionConsequence }}</p>
        <p v-if="decisionTarget.is_admin_proxy" class="admin-proxy-tip">
          当前以系统管理员身份代审（指定负责人：{{ (decisionTarget.reviewer_names || []).join('、') }}）。
        </p>
      </div>
      <t-textarea
        v-model="decisionComment"
        :rows="3"
        :placeholder="decisionType === 'reject' ? '建议填写驳回原因（可选）' : '填写审核意见（可选）'"
      />
    </t-dialog>

    <!-- 批量审批确认弹窗 -->
    <t-dialog
      v-model:visible="batchDecisionVisible"
      :header="batchDecisionType === 'approve' ? `确认批量通过（共 ${selectedApprovalItems.length} 项）` : `确认批量驳回（共 ${selectedApprovalItems.length} 项）`"
      :confirm-btn="{
        content: batchDecisionType === 'approve' ? '确认批量通过' : '确认批量驳回',
        theme: batchDecisionType === 'approve' ? 'primary' : 'danger',
        loading: batchDeciding,
      }"
      @confirm="confirmBatchDecision"
    >
      <div class="decision-summary">
        <p>
          <strong>待处理范围：</strong>
          共 {{ selectedApprovalItems.length }} 项（上传录入 {{ selectedUploadCount }} 项，删除申请 {{ selectedDeleteCount }} 项）
        </p>
        <p>
          <strong>操作后果：</strong>
          <template v-if="batchDecisionType === 'approve'">
            上传录入将立即生效并加入 AI 检索；删除申请将立即彻底删除原文档（不可撤销）。
          </template>
          <template v-else>
            上传录入将被自动清理不入库；删除申请将被取消并继续保留原文档。
          </template>
        </p>
        <p v-if="batchDecisionType === 'approve' && selectedDeleteCount > 0" class="admin-proxy-tip">
          注意：本次勾选包含 {{ selectedDeleteCount }} 项删除申请，批量通过后这些原文档将被永久删除！
        </p>
      </div>
      <t-textarea
        v-model="batchDecisionComment"
        :rows="3"
        :placeholder="batchDecisionType === 'reject' ? '统一填写批量驳回原因（可选）' : '统一填写批量审核意见（可选）'"
      />
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { listKnowledgeFolders, type KnowledgeFolderNode } from '@/api/knowledge-base'
import {
  batchDecideDocApprovals,
  decideDocApproval,
  deleteFolderManager,
  listDocApprovals,
  listFolderManagers,
  saveFolderManager,
  type DocChangeApproval,
  type FolderManagerRule,
} from '@/extensions/api/doc-governance'

const props = defineProps<{
  active: boolean
  kbs: Array<{ id: string; name: string }>
  users: Array<{ userid: string; name: string; status: string }>
}>()

const emit = defineEmits<{
  'pending-count-change': [count: number]
  preview: [row: { knowledge_id: string; knowledge_base_id: string; title: string; doc_no: string; status: string }]
  decided: []
}>()

const statusFilter = ref<'pending' | 'approved' | 'rejected' | 'all'>('pending')
const actionFilter = ref<'all' | 'upload' | 'delete'>('all')
const loadingApprovals = ref(false)
const approvals = ref<DocChangeApproval[]>([])
const pendingCount = ref(0)
const selectedApprovalIds = ref<string[]>([])

const reviewablePendingApprovals = computed(() =>
  approvals.value.filter((item) => item.status === 'pending' && item.can_review),
)

const selectedApprovalItems = computed(() => {
  const idSet = new Set(selectedApprovalIds.value)
  return reviewablePendingApprovals.value.filter((item) => idSet.has(item.id))
})

const selectedUploadCount = computed(() =>
  selectedApprovalItems.value.filter((item) => item.action_type !== 'delete').length,
)

const selectedDeleteCount = computed(() =>
  selectedApprovalItems.value.filter((item) => item.action_type === 'delete').length,
)

const isAllReviewableSelected = computed(
  () =>
    reviewablePendingApprovals.value.length > 0 &&
    selectedApprovalItems.value.length === reviewablePendingApprovals.value.length,
)

function onApprovalSelectChange(keys: Array<string | number>) {
  const allowed = new Set(reviewablePendingApprovals.value.map((r) => r.id))
  selectedApprovalIds.value = keys.map((k) => String(k)).filter((id) => allowed.has(id))
}

function toggleSelectAllReviewable() {
  if (isAllReviewableSelected.value) {
    selectedApprovalIds.value = []
  } else {
    selectedApprovalIds.value = reviewablePendingApprovals.value.map((r) => r.id)
  }
}

const approvalColumns = [
  {
    colKey: 'row-select',
    type: 'multiple' as const,
    width: 46,
    checkProps: ({ row }: { row: DocChangeApproval }) => ({
      disabled: row.status !== 'pending' || !row.can_review,
    }),
  },
  { colKey: 'action_type', title: '申请类型', width: 95 },
  { colKey: 'doc_title', title: '文档名称', minWidth: 180, ellipsis: true },
  { colKey: 'location', title: '知识库 / 文件夹', minWidth: 190 },
  { colKey: 'requester_name', title: '申请人', width: 110, ellipsis: true },
  { colKey: 'reviewers', title: '指定负责人', width: 150 },
  { colKey: 'status', title: '审核状态', width: 150 },
  { colKey: 'created_at', title: '申请时间', width: 145 },
  { colKey: 'op', title: '操作', width: 180, fixed: 'right' as const },
]

const loadingRules = ref(false)
const savingRule = ref(false)
const rules = ref<FolderManagerRule[]>([])
const formKbId = ref('')
const formFolderPath = ref('')
const formManagerIds = ref<string[]>([])
const formEditorIds = ref<string[]>([])
const formRequireUpload = ref(true)
const formRequireDelete = ref(true)
const folderOptions = ref<string[]>([])
const loadingFolders = ref(false)

const managerRows = computed(() =>
  rules.value.map((r) => ({
    ...r,
    key: `${r.kb_id}::${r.folder_path}`,
    kb_display: r.kb_name || props.kbs.find((k) => k.id === r.kb_id)?.name || r.kb_id,
  })),
)

const managerColumns = [
  { colKey: 'kb_display', title: '所属知识库', width: 170, ellipsis: true },
  { colKey: 'folder_path', title: '受控文件夹路径', minWidth: 160 },
  { colKey: 'managers', title: '文件夹管理员（免审+审核）', minWidth: 165 },
  { colKey: 'editors', title: '授权可编辑成员（需审核）', minWidth: 165 },
  { colKey: 'gates', title: '审核范围', width: 165 },
  { colKey: 'op', title: '操作', width: 115, fixed: 'right' as const },
]

function flattenFolders(nodes: KnowledgeFolderNode[] | undefined, acc: string[] = []): string[] {
  if (!Array.isArray(nodes)) return acc
  for (const n of nodes) {
    if (n.path) acc.push(n.path)
    if (Array.isArray(n.children) && n.children.length > 0) {
      flattenFolders(n.children, acc)
    }
  }
  return acc
}

async function onFormKbChange() {
  formFolderPath.value = ''
  folderOptions.value = []
  if (!formKbId.value) return
  loadingFolders.value = true
  try {
    const res: any = await listKnowledgeFolders(formKbId.value)
    const tree = res?.data || res
    folderOptions.value = flattenFolders(tree?.folders || [])
  } catch {
    folderOptions.value = []
  } finally {
    loadingFolders.value = false
  }
}

async function loadApprovals() {
  loadingApprovals.value = true
  try {
    const res = await listDocApprovals({
      status: statusFilter.value,
      action_type: actionFilter.value,
    })
    approvals.value = res.data?.items || []
    pendingCount.value = Number(res.data?.pending_count || 0)
    const validPending = new Set(
      approvals.value.filter((r) => r.status === 'pending' && r.can_review).map((r) => r.id),
    )
    selectedApprovalIds.value = selectedApprovalIds.value.filter((id) => validPending.has(id))
    emit('pending-count-change', pendingCount.value)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载文件夹审核队列失败')
  } finally {
    loadingApprovals.value = false
  }
}

async function loadRules() {
  loadingRules.value = true
  try {
    const res = await listFolderManagers()
    rules.value = res.data || []
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载文件夹负责人配置失败')
  } finally {
    loadingRules.value = false
  }
}

async function handleSaveRule() {
  if (!formKbId.value || (formManagerIds.value.length === 0 && formEditorIds.value.length === 0)) return
  savingRule.value = true
  try {
    await saveFolderManager({
      kb_id: formKbId.value,
      folder_path: formFolderPath.value || '',
      manager_ids: formManagerIds.value,
      editor_ids: formEditorIds.value,
      require_upload_review: formRequireUpload.value,
      require_delete_review: formRequireDelete.value,
    })
    MessagePlugin.success('已保存文件夹管理员与可编辑成员权限规则')
    await loadRules()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存失败')
  } finally {
    savingRule.value = false
  }
}

async function editRule(row: FolderManagerRule) {
  formKbId.value = row.kb_id
  await onFormKbChange()
  formFolderPath.value = row.folder_path || ''
  formManagerIds.value = [...(row.manager_ids || [])]
  formEditorIds.value = [...(row.editor_ids || [])]
  formRequireUpload.value = row.require_upload_review
  formRequireDelete.value = row.require_delete_review
}

async function handleDeleteRule(row: FolderManagerRule) {
  try {
    await deleteFolderManager(row.kb_id, row.folder_path || '')
    MessagePlugin.success('已取消该文件夹负责人管控')
    await loadRules()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '移除失败')
  }
}

// 审批确认弹窗
const decisionVisible = ref(false)
const deciding = ref(false)
const decisionTarget = ref<DocChangeApproval | null>(null)
const decisionType = ref<'approve' | 'reject'>('approve')
const decisionComment = ref('')

const decisionTitle = computed(() => {
  if (!decisionTarget.value) return '确认审核'
  const action = decisionTarget.value.action_type === 'delete' ? '删除申请' : '上传录入申请'
  return decisionType.value === 'approve' ? `同意${action}` : `驳回${action}`
})

const decisionConsequence = computed(() => {
  if (!decisionTarget.value) return ''
  if (decisionTarget.value.action_type === 'upload') {
    return decisionType.value === 'approve'
      ? '通过后文档将立即生效、加入 AI 知识库检索并同步下游渠道。'
      : '驳回后该未审核文档将被自动清理，不会录入知识库。'
  }
  return decisionType.value === 'approve'
    ? '通过后系统将立即彻底删除该文档及其分块与向量数据（不可撤销）。'
    : '驳回后将取消此次删除申请，原文档继续正常保留。'
})

function openDecisionModal(row: DocChangeApproval, type: 'approve' | 'reject') {
  decisionTarget.value = row
  decisionType.value = type
  decisionComment.value = ''
  decisionVisible.value = true
}

async function confirmDecision() {
  if (!decisionTarget.value) return
  deciding.value = true
  try {
    const res: any = await decideDocApproval(decisionTarget.value.id, {
      decision: decisionType.value,
      comment: decisionComment.value.trim(),
    })
    MessagePlugin.success(res?.message || '审核已处理')
    decisionVisible.value = false
    await loadApprovals()
    emit('decided')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '审核操作失败')
  } finally {
    deciding.value = false
  }
}

// 批量审批确认弹窗
const batchDecisionVisible = ref(false)
const batchDeciding = ref(false)
const batchDecisionType = ref<'approve' | 'reject'>('approve')
const batchDecisionComment = ref('')

function openBatchDecisionModal(type: 'approve' | 'reject') {
  if (selectedApprovalItems.value.length === 0) {
    MessagePlugin.warning('请先勾选至少一条待审核申请')
    return
  }
  batchDecisionType.value = type
  batchDecisionComment.value = ''
  batchDecisionVisible.value = true
}

async function confirmBatchDecision() {
  const ids = selectedApprovalItems.value.map((item) => item.id)
  if (ids.length === 0) return
  batchDeciding.value = true
  try {
    const res: any = await batchDecideDocApprovals({
      ids,
      decision: batchDecisionType.value,
      comment: batchDecisionComment.value.trim(),
    })
    MessagePlugin.success(res?.message || `已批量处理 ${ids.length} 项审核申请`)
    batchDecisionVisible.value = false
    selectedApprovalIds.value = []
    await loadApprovals()
    emit('decided')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '批量审核操作失败')
  } finally {
    batchDeciding.value = false
  }
}

function emitPreview(row: DocChangeApproval) {
  emit('preview', {
    knowledge_id: row.knowledge_id,
    knowledge_base_id: row.kb_id,
    title: row.doc_title,
    doc_no: row.action_type === 'upload' ? '待审录入' : '待审删除',
    status: row.action_type === 'upload' ? 'in_review' : 'published',
  })
}

function formatTime(val?: string) {
  if (!val) return '—'
  const d = new Date(val)
  if (Number.isNaN(d.getTime())) return val
  return d.toLocaleString('zh-CN', { hour12: false }).replace(/\//g, '-')
}

watch(
  () => props.active,
  (isActive) => {
    if (isActive) {
      void loadApprovals()
      void loadRules()
    }
  },
)

onMounted(() => {
  void loadApprovals()
  void loadRules()
})
</script>

<style scoped lang="less">
.folder-approval-panel {
  display: flex;
  flex-direction: column;
  gap: 18px;
  padding-top: 8px;
}

.panel-card {
  background: var(--td-bg-color-container);
  border: 1px solid var(--td-component-border);
  border-radius: 8px;
  padding: 16px;
}

.panel-card__header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 12px;
  margin-bottom: 14px;
}

.panel-card__title {
  margin: 0 0 4px;
  font-size: 15px;
  font-weight: 600;
}

.panel-card__desc {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
  margin-bottom: 12px;
}

.config-form {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
  margin-bottom: 14px;
  padding: 12px;
  background: var(--td-bg-color-secondarycontainer);
  border-radius: 6px;
}

.config-switches {
  display: inline-flex;
  gap: 12px;
  align-items: center;
}

.location-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.kb-name {
  font-weight: 500;
  font-size: 13px;
}

.folder-badge {
  display: inline-block;
  font-size: 12px;
  color: var(--td-text-color-secondary);
  font-family: monospace;
}

.tag-list {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.review-meta {
  font-size: 11px;
  color: var(--td-text-color-secondary);
  margin-top: 2px;
}

.op-actions {
  display: flex;
  align-items: center;
  gap: 4px;
}

.muted-text {
  color: var(--td-text-color-placeholder);
  font-size: 12px;
}

.decision-summary {
  margin-bottom: 12px;
  font-size: 13px;
  line-height: 1.6;
  p {
    margin: 4px 0;
  }
}

.admin-proxy-tip {
  color: var(--td-warning-color);
  font-size: 12px;
}
</style>
