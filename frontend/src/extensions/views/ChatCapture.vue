<template>
  <div class="chat-capture-page">
    <header class="page-header">
      <div>
        <h2>群聊沉淀</h2>
        <p>从白名单测试群导入文字与语音转写内容，人工审核后发布到专用知识库。</p>
      </div>
      <t-button theme="default" @click="loadCandidates">刷新候选</t-button>
    </header>

    <t-alert theme="warning" class="compliance-alert">
      CL-02 未签署前只允许非受控测试群；受控内容会被拦截，未审核候选不会发布。
    </t-alert>

    <t-card title="导入配置" class="panel">
      <t-form layout="inline" :data="importForm" @submit="submitImport">
        <t-form-item label="群 ID">
          <t-input v-model="importForm.group_id" placeholder="例如 qa-test-group" />
        </t-form-item>
        <t-form-item label="时间窗（小时）">
          <t-input-number v-model="importForm.hours" :min="1" :max="168" theme="normal" />
        </t-form-item>
        <t-form-item label="目标知识库">
          <t-tag theme="primary" variant="light">{{ kbName }} · {{ kbId }}</t-tag>
        </t-form-item>
        <t-form-item>
          <t-button theme="primary" type="submit" :loading="importing">导入候选</t-button>
        </t-form-item>
      </t-form>
    </t-card>

    <t-card title="候选审核" class="panel">
      <div class="review-bar">
        <t-select v-model="statusFilter" class="filter" placeholder="状态筛选" clearable>
          <t-option value="" label="全部" />
          <t-option value="pending" label="待审核" />
          <t-option value="approved" label="已通过" />
          <t-option value="rejected" label="已驳回" />
          <t-option value="blocked" label="已拦截" />
        </t-select>
        <t-input v-model="reviewer" class="reviewer" placeholder="审核人" />
        <t-input v-model="reason" class="reason" placeholder="驳回原因（可选）" />
        <t-button theme="success" :disabled="!selected.length" :loading="reviewing" @click="review('approve')">
          通过并发布
        </t-button>
        <t-button theme="danger" variant="outline" :disabled="!selected.length" :loading="reviewing" @click="review('reject')">
          驳回
        </t-button>
      </div>

      <t-table
        :data="candidates"
        :columns="columns"
        row-key="id"
        :selected-row-keys="selected"
        :loading="loading"
        @select-change="onSelectChange"
      >
        <template #content="{ row }">
          <div class="content-cell">
            <span>{{ row.content || row.text || (row.asr_text ? '语音消息' : '—') }}</span>
            <span v-if="row.asr_text" class="asr">转写：{{ row.asr_text }}</span>
          </div>
        </template>
        <template #status="{ row }">
          <t-tag :theme="statusTheme(row.status)" variant="light">{{ statusLabel(row.status) }}</t-tag>
        </template>
      </t-table>
    </t-card>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  CHAT_CAPTURE_KB_ID,
  CHAT_CAPTURE_KB_NAME,
  importChat,
  listCandidates,
  reviewCandidates,
  type ChatCandidate,
  type ReviewDecision,
} from '@/extensions/api/chatCapture'

const kbId = CHAT_CAPTURE_KB_ID
const kbName = CHAT_CAPTURE_KB_NAME
const importForm = reactive({ group_id: '', hours: 24 })
const statusFilter = ref('')
const reviewer = ref('')
const reason = ref('')
const candidates = ref<ChatCandidate[]>([])
const selected = ref<string[]>([])
const loading = ref(false)
const importing = ref(false)
const reviewing = ref(false)

const columns = computed(() => [
  { colKey: 'row-select', type: 'multiple', width: 48 },
  { colKey: 'msgid', title: 'msgid', width: 220, ellipsis: true },
  { colKey: 'group_id', title: '群', width: 140, ellipsis: true },
  { colKey: 'sender', title: '发言人', width: 120 },
  { colKey: 'msg_type', title: '类型', width: 90 },
  { colKey: 'content', title: '内容', cell: 'content' },
  { colKey: 'status', title: '状态', width: 100, cell: 'status' },
  { colKey: 'created_at', title: '采集时间', width: 180 },
])

function onSelectChange(value: string[]) {
  selected.value = value
}

function statusLabel(status: string) {
  const map: Record<string, string> = {
    pending: '待审核', approved: '已通过', rejected: '已驳回', blocked: '已拦截',
  }
  return map[status] || status
}

function statusTheme(status: string) {
  const map: Record<string, string> = {
    pending: 'warning', approved: 'success', rejected: 'default', blocked: 'danger',
  }
  return map[status] || 'default'
}

async function loadCandidates() {
  loading.value = true
  try {
    const result = await listCandidates({ status: statusFilter.value || undefined })
    candidates.value = result.candidates
    selected.value = []
  } catch (error) {
    MessagePlugin.error((error as Error).message || '候选加载失败')
  } finally {
    loading.value = false
  }
}

async function submitImport() {
  if (!importForm.group_id.trim()) {
    MessagePlugin.warning('请填写群 ID')
    return
  }
  importing.value = true
  try {
    const result: any = await importChat({ group_id: importForm.group_id, hours: importForm.hours })
    const count = result?.imported ?? result?.accepted ?? 0
    MessagePlugin.success(`已导入 ${count} 条候选`)
    await loadCandidates()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '导入失败')
  } finally {
    importing.value = false
  }
}

async function review(decision: ReviewDecision) {
  if (!reviewer.value.trim()) {
    MessagePlugin.warning('请填写审核人')
    return
  }
  reviewing.value = true
  try {
    await reviewCandidates({
      candidate_ids: selected.value,
      decision,
      reviewer: reviewer.value,
      reason: reason.value,
    })
    MessagePlugin.success(decision === 'approve' ? '已发布到群聊沉淀知识库' : '已驳回候选')
    await loadCandidates()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '审核失败')
  } finally {
    reviewing.value = false
  }
}

onMounted(loadCandidates)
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
.reviewer { width: 130px; }
.reason { width: 220px; }
.content-cell { display: flex; flex-direction: column; gap: 4px; max-width: 420px; }
.asr { color: var(--td-text-color-secondary); font-size: 12px; }
</style>
