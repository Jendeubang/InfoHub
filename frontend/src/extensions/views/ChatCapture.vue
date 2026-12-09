<template>
  <div class="chat-capture-page">
    <header class="page-header">
      <div>
        <h2>群聊知识沉淀</h2>
        <p>自动沉淀白名单企微群的文字与语音转写内容，支持「总结纪要 / 逐条沉淀 / 双模式」及按群密级路由。</p>
      </div>
      <t-button theme="default" @click="refreshAll">刷新数据</t-button>
    </header>

    <t-alert theme="info" class="compliance-alert">
      敏感群（SENSITIVE / RESTRICTED）总结自动强制走本地 LLM；语音消息经本地 Whisper ASR 转写后与文字一并沉淀，未审核候选不会自动公开（除非显式开启自动入库）。
    </t-alert>

    <t-tabs v-model="activeTab">
      <t-tab-panel value="candidates" label="候选采集与审核">
        <t-card title="手动触发采集" class="panel">
          <t-form layout="inline" :data="importForm" @submit="submitImport">
            <t-form-item label="目标群">
              <t-select
                v-model="importForm.group_id"
                creatable
                filterable
                placeholder="选择已配置群或输入群 ID"
                style="width: 220px"
                @change="onImportGroupChange"
              >
                <t-option
                  v-for="g in groupConfigs"
                  :key="g.chat_id"
                  :value="g.chat_id"
                  :label="g.group_name ? `${g.group_name} (${g.chat_id})` : g.chat_id"
                />
              </t-select>
            </t-form-item>
            <t-form-item label="目标知识库">
              <t-select
                v-model="importForm.kb_id"
                clearable
                filterable
                placeholder="默认使用群策略目标库"
                style="width: 210px"
              >
                <t-option v-for="kb in kbList" :key="kb.id" :value="kb.id" :label="kb.name" />
              </t-select>
            </t-form-item>
            <t-form-item label="沉淀模式">
              <t-select v-model="importForm.capture_mode" clearable placeholder="跟随群策略" style="width: 150px">
                <t-option value="summary" label="总结纪要" />
                <t-option value="per_message" label="逐条沉淀" />
                <t-option value="both" label="双模式（逐条+总结）" />
              </t-select>
            </t-form-item>
            <t-form-item label="回溯（小时）">
              <t-input-number v-model="importForm.hours" :min="1" :max="168" theme="normal" style="width: 100px" />
            </t-form-item>
            <t-form-item>
              <t-button theme="primary" type="submit" :loading="importing">采集候选</t-button>
            </t-form-item>
          </t-form>
        </t-card>

        <t-card title="候选审核列表" class="panel">
          <div class="review-bar">
            <t-select
              v-model="statusFilter"
              class="filter"
              placeholder="状态筛选"
              clearable
              @change="loadCandidates"
            >
              <t-option value="" label="全部状态" />
              <t-option value="pending" label="待审核" />
              <t-option value="approved" label="已通过" />
              <t-option value="rejected" label="已驳回" />
              <t-option value="blocked" label="已拦截" />
            </t-select>
            <t-select
              v-model="groupFilter"
              class="filter-wide"
              placeholder="按群筛选"
              clearable
              @change="loadCandidates"
            >
              <t-option
                v-for="g in groupConfigs"
                :key="g.chat_id"
                :value="g.chat_id"
                :label="g.group_name || g.chat_id"
              />
            </t-select>
            <t-input v-model="reason" class="reason" placeholder="审核备注 / 驳回原因（可选）" />
            <t-button theme="success" :disabled="!selected.length" :loading="reviewing" @click="review('approve')">
              通过并入库（{{ selected.length }}）
            </t-button>
            <t-button theme="danger" variant="outline" :disabled="!selected.length" :loading="reviewing" @click="review('reject')">
              驳回
            </t-button>
          </div>

          <t-table
            :data="candidates"
            :columns="candidateColumns"
            row-key="id"
            :selected-row-keys="selected"
            :loading="loadingCandidates"
            @select-change="onSelectChange"
          >
            <template #record_kind="{ row }">
              <t-tag :theme="row.record_kind === 'summary' ? 'primary' : 'default'" variant="light">
                {{ row.record_kind === 'summary' ? '总结纪要' : (row.msg_type === 'voice' ? '语音逐条' : '文字逐条') }}
              </t-tag>
            </template>
            <template #target_kb_id="{ row }">
              <span>{{ kbNameMap.get(row.target_kb_id) || row.target_kb_id || '—' }}</span>
            </template>
            <template #content="{ row }">
              <div class="content-cell">
                <span class="content-text">{{ row.content || (row.asr_text ? '（语音消息）' : '—') }}</span>
                <span v-if="row.asr_text" class="asr">语音转写：{{ row.asr_text }}</span>
                <span v-if="row.reason" class="reason-hint">备注：{{ row.reason }}</span>
              </div>
            </template>
            <template #status="{ row }">
              <t-tag :theme="statusTheme(row.status)" variant="light">{{ statusLabel(row.status) }}</t-tag>
            </template>
          </t-table>
        </t-card>
      </t-tab-panel>

      <t-tab-panel value="groups" label="群沉淀策略配置">
        <t-card title="已配置群聊策略" class="panel">
          <template #actions>
            <t-button theme="primary" @click="openGroupModal()">新增群策略</t-button>
          </template>
          <t-table
            :data="groupConfigs"
            :columns="groupColumns"
            row-key="chat_id"
            :loading="loadingGroups"
          >
            <template #target_kb_id="{ row }">
              <span>{{ kbNameMap.get(row.target_kb_id) || row.target_kb_id }}</span>
            </template>
            <template #capture_mode="{ row }">
              <t-tag theme="primary" variant="light">{{ captureModeLabel(row.capture_mode) }}</t-tag>
            </template>
            <template #publish_mode="{ row }">
              <t-tag :theme="row.publish_mode === 'auto_publish' ? 'success' : 'warning'" variant="light">
                {{ row.publish_mode === 'auto_publish' ? '自动入库' : '人工审核' }}
              </t-tag>
            </template>
            <template #sensitivity_level="{ row }">
              <t-tag :theme="sensitivityTheme(row.sensitivity_level)" variant="light">
                {{ sensitivityLabel(row.sensitivity_level) }}
              </t-tag>
            </template>
            <template #enabled="{ row }">
              <t-tag :theme="row.enabled ? 'success' : 'default'" variant="light">
                {{ row.enabled ? '已启用' : '已停用' }}
              </t-tag>
            </template>
            <template #op="{ row }">
              <t-space size="small">
                <t-link theme="primary" @click="openGroupModal(row)">编辑</t-link>
                <t-link theme="success" @click="triggerSummarize(row)">立即生成总结</t-link>
                <t-link theme="danger" @click="removeGroup(row)">删除</t-link>
              </t-space>
            </template>
          </t-table>
        </t-card>
      </t-tab-panel>
    </t-tabs>

    <t-dialog
      v-model:visible="groupModalVisible"
      :header="editingGroup ? '编辑群沉淀策略' : '新增群沉淀策略'"
      :confirm-btn="{ content: '保存策略', loading: savingGroup }"
      @confirm="saveGroup"
    >
      <t-form :data="groupForm" label-width="110px">
        <t-form-item label="企微群 ID" required>
          <t-input v-model="groupForm.chat_id" :disabled="editingGroup" placeholder="例如 wrXXXXXXXX" />
        </t-form-item>
        <t-form-item label="群名称">
          <t-input v-model="groupForm.group_name" placeholder="便于管理台识别的群名称" />
        </t-form-item>
        <t-form-item label="目标知识库" required>
          <t-select v-model="groupForm.target_kb_id" filterable placeholder="选择沉淀入库的知识库">
            <t-option v-for="kb in kbList" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
        </t-form-item>
        <t-form-item label="沉淀模式">
          <t-select v-model="groupForm.capture_mode">
            <t-option value="summary" label="总结纪要（按窗口汇总为结构化文档）" />
            <t-option value="per_message" label="逐条沉淀（高价值消息与语音逐条入库）" />
            <t-option value="both" label="双模式（同时保留逐条记录与窗口总结）" />
          </t-select>
        </t-form-item>
        <t-form-item label="发布方式">
          <t-select v-model="groupForm.publish_mode">
            <t-option value="manual_review" label="人工审核后入库（推荐）" />
            <t-option value="auto_publish" label="自动过滤水聊后直接入库" />
          </t-select>
        </t-form-item>
        <t-form-item label="内容密级">
          <t-select v-model="groupForm.sensitivity_level">
            <t-option
              v-for="lv in SENSITIVITY_LEVELS"
              :key="lv.value"
              :value="lv.value"
              :label="`${lv.label} (${lv.value})`"
            />
          </t-select>
        </t-form-item>
        <t-form-item label="汇总窗口(分)">
          <t-input-number v-model="groupForm.summary_window_minutes" :min="15" :max="10080" theme="normal" />
        </t-form-item>
        <t-form-item label="启用自动轮询">
          <t-switch v-model="groupForm.enabled" />
        </t-form-item>
      </t-form>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { SENSITIVITY_LEVELS, getSensitivityMeta, type SensitivityLevel } from '@/config/sensitivityLevel'
import { listKBs, type KBItem } from '@/extensions/api/doc-governance'
import {
  deleteGroupConfig,
  importChat,
  listCandidates,
  listGroupConfigs,
  reviewCandidates,
  summarizeGroup,
  upsertGroupConfig,
  type CaptureMode,
  type ChatCandidate,
  type GroupCaptureConfig,
  type PublishMode,
  type ReviewDecision,
} from '@/extensions/api/chatCapture'

const activeTab = ref('candidates')
const kbList = ref<KBItem[]>([])
const groupConfigs = ref<GroupCaptureConfig[]>([])
const candidates = ref<ChatCandidate[]>([])

const importForm = reactive<{
  group_id: string
  kb_id: string
  capture_mode: CaptureMode | ''
  hours: number
}>({
  group_id: '',
  kb_id: '',
  capture_mode: '',
  hours: 24,
})

const statusFilter = ref('')
const groupFilter = ref('')
const reason = ref('')
const selected = ref<string[]>([])
const loadingCandidates = ref(false)
const loadingGroups = ref(false)
const importing = ref(false)
const reviewing = ref(false)

const groupModalVisible = ref(false)
const editingGroup = ref(false)
const savingGroup = ref(false)
const groupForm = reactive<{
  chat_id: string
  group_name: string
  target_kb_id: string
  capture_mode: CaptureMode
  publish_mode: PublishMode
  sensitivity_level: SensitivityLevel
  summary_window_minutes: number
  enabled: boolean
}>({
  chat_id: '',
  group_name: '',
  target_kb_id: '',
  capture_mode: 'summary',
  publish_mode: 'manual_review',
  sensitivity_level: 'SENSITIVE',
  summary_window_minutes: 120,
  enabled: true,
})

const kbNameMap = computed(() => {
  const m = new Map<string, string>()
  kbList.value.forEach((kb) => m.set(kb.id, kb.name))
  return m
})

const candidateColumns = computed(() => [
  { colKey: 'row-select', type: 'multiple', width: 48 },
  { colKey: 'record_kind', title: '沉淀形式', width: 110, cell: 'record_kind' },
  { colKey: 'group_id', title: '群 ID', width: 140, ellipsis: true },
  { colKey: 'target_kb_id', title: '目标知识库', width: 160, ellipsis: true, cell: 'target_kb_id' },
  { colKey: 'sender', title: '发言人', width: 120, ellipsis: true },
  { colKey: 'content', title: '内容 / 语音转写', cell: 'content' },
  { colKey: 'status', title: '状态', width: 96, cell: 'status' },
  { colKey: 'created_at', title: '采集时间', width: 175 },
])

const groupColumns = computed(() => [
  { colKey: 'chat_id', title: '群 ID', width: 170, ellipsis: true },
  { colKey: 'group_name', title: '群名称', width: 160, ellipsis: true },
  { colKey: 'target_kb_id', title: '目标知识库', width: 180, ellipsis: true, cell: 'target_kb_id' },
  { colKey: 'capture_mode', title: '沉淀模式', width: 120, cell: 'capture_mode' },
  { colKey: 'publish_mode', title: '发布方式', width: 110, cell: 'publish_mode' },
  { colKey: 'sensitivity_level', title: '密级', width: 100, cell: 'sensitivity_level' },
  { colKey: 'summary_window_minutes', title: '窗口(分)', width: 90 },
  { colKey: 'enabled', title: '状态', width: 90, cell: 'enabled' },
  { colKey: 'op', title: '操作', width: 190, cell: 'op' },
])

function onSelectChange(value: string[]) {
  selected.value = value
}

function onImportGroupChange(chatId: string) {
  const matched = groupConfigs.value.find((g) => g.chat_id === chatId)
  if (matched) {
    importForm.kb_id = matched.target_kb_id
    importForm.capture_mode = matched.capture_mode
  }
}

function captureModeLabel(mode: string) {
  const map: Record<string, string> = {
    summary: '总结纪要',
    per_message: '逐条沉淀',
    both: '双模式',
  }
  return map[mode] || mode
}

function statusLabel(status: string) {
  const map: Record<string, string> = {
    pending: '待审核',
    approved: '已通过',
    rejected: '已驳回',
    blocked: '已拦截',
  }
  return map[status] || status
}

function statusTheme(status: string) {
  const map: Record<string, string> = {
    pending: 'warning',
    approved: 'success',
    rejected: 'default',
    blocked: 'danger',
  }
  return map[status] || 'default'
}

function sensitivityLabel(level: string) {
  return getSensitivityMeta(level).label
}

function sensitivityTheme(level: string) {
  return getSensitivityMeta(level).theme
}

async function loadKBs() {
  try {
    const res = await listKBs()
    kbList.value = Array.isArray(res?.data) ? res.data : []
  } catch {
    kbList.value = []
  }
}

async function loadGroups() {
  loadingGroups.value = true
  try {
    groupConfigs.value = await listGroupConfigs()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '加载群策略失败')
  } finally {
    loadingGroups.value = false
  }
}

async function loadCandidates() {
  loadingCandidates.value = true
  try {
    const result = await listCandidates({
      status: statusFilter.value || undefined,
      group_id: groupFilter.value || undefined,
    })
    candidates.value = result.candidates
    selected.value = []
  } catch (error) {
    MessagePlugin.error((error as Error).message || '候选加载失败')
  } finally {
    loadingCandidates.value = false
  }
}

async function refreshAll() {
  await Promise.all([loadKBs(), loadGroups(), loadCandidates()])
}

async function submitImport() {
  if (!importForm.group_id.trim()) {
    MessagePlugin.warning('请选择或填写目标群 ID')
    return
  }
  importing.value = true
  try {
    const result = await importChat({
      group_id: importForm.group_id,
      hours: importForm.hours,
      kb_id: importForm.kb_id || undefined,
      capture_mode: importForm.capture_mode || undefined,
    })
    const count = result?.imported ?? result?.accepted ?? 0
    MessagePlugin.success(`已采集 ${count} 条有效候选（水聊已自动过滤）`)
    await loadCandidates()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '采集失败')
  } finally {
    importing.value = false
  }
}

async function review(decision: ReviewDecision) {
  reviewing.value = true
  try {
    await reviewCandidates({
      candidate_ids: selected.value,
      decision,
      reason: reason.value,
    })
    MessagePlugin.success(decision === 'approve' ? '审核通过并已发布到目标知识库' : '已驳回选中候选')
    reason.value = ''
    await loadCandidates()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '审核失败')
  } finally {
    reviewing.value = false
  }
}

function openGroupModal(row?: GroupCaptureConfig) {
  if (row) {
    editingGroup.value = true
    groupForm.chat_id = row.chat_id
    groupForm.group_name = row.group_name || ''
    groupForm.target_kb_id = row.target_kb_id
    groupForm.capture_mode = row.capture_mode || 'summary'
    groupForm.publish_mode = row.publish_mode || 'manual_review'
    groupForm.sensitivity_level = row.sensitivity_level || 'SENSITIVE'
    groupForm.summary_window_minutes = row.summary_window_minutes || 120
    groupForm.enabled = Boolean(row.enabled)
  } else {
    editingGroup.value = false
    groupForm.chat_id = ''
    groupForm.group_name = ''
    groupForm.target_kb_id = kbList.value[0]?.id || ''
    groupForm.capture_mode = 'summary'
    groupForm.publish_mode = 'manual_review'
    groupForm.sensitivity_level = 'SENSITIVE'
    groupForm.summary_window_minutes = 120
    groupForm.enabled = true
  }
  groupModalVisible.value = true
}

async function saveGroup() {
  if (!groupForm.chat_id.trim() || !groupForm.target_kb_id.trim()) {
    MessagePlugin.warning('请填写企微群 ID 并选择目标知识库')
    return
  }
  savingGroup.value = true
  try {
    await upsertGroupConfig({
      chat_id: groupForm.chat_id.trim(),
      group_name: groupForm.group_name.trim(),
      target_kb_id: groupForm.target_kb_id.trim(),
      capture_mode: groupForm.capture_mode,
      publish_mode: groupForm.publish_mode,
      sensitivity_level: groupForm.sensitivity_level,
      summary_window_minutes: groupForm.summary_window_minutes,
      enabled: groupForm.enabled,
    })
    MessagePlugin.success('群沉淀策略已保存')
    groupModalVisible.value = false
    await loadGroups()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '保存失败')
  } finally {
    savingGroup.value = false
  }
}

async function triggerSummarize(row: GroupCaptureConfig) {
  try {
    const res = await summarizeGroup(row.chat_id)
    if (res) {
      MessagePlugin.success(`已为群「${row.group_name || row.chat_id}」生成窗口总结`)
      activeTab.value = 'candidates'
      await loadCandidates()
    } else {
      MessagePlugin.info('当前时间窗内暂无新的有效文字或已转写语音消息')
    }
  } catch (error) {
    MessagePlugin.error((error as Error).message || '生成总结失败')
  }
}

async function removeGroup(row: GroupCaptureConfig) {
  try {
    await deleteGroupConfig(row.chat_id)
    MessagePlugin.success('已删除该群策略')
    await loadGroups()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '删除失败')
  }
}

onMounted(refreshAll)
</script>

<style scoped>
.chat-capture-page { padding: 20px 24px; }
.page-header { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; }
.page-header h2 { margin: 0; font-size: 22px; }
.page-header p { margin: 6px 0 0; color: var(--td-text-color-secondary); }
.compliance-alert { margin: 16px 0; }
.panel { margin-bottom: 16px; }
.review-bar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-bottom: 12px; }
.filter { width: 130px; }
.filter-wide { width: 170px; }
.reason { width: 220px; }
.content-cell { display: flex; flex-direction: column; gap: 4px; max-width: 460px; }
.content-text { white-space: pre-wrap; word-break: break-word; max-height: 160px; overflow-y: auto; }
.asr { color: var(--td-text-color-secondary); font-size: 12px; }
.reason-hint { color: var(--td-warning-color); font-size: 12px; }
</style>
