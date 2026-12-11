<template>
  <div class="qa-gap-panel">
    <div class="stat-grid">
      <div class="stat-card">
        <div class="stat-label">累计反馈数</div>
        <div class="stat-value">{{ summary.total_count }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">问答满意度</div>
        <div class="stat-value">{{ summary.satisfaction_rate.toFixed(1) }}%</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">待补齐知识盲区</div>
        <div class="stat-value warn">{{ summary.open_gap_count }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">已一键沉淀 FAQ</div>
        <div class="stat-value ok">{{ summary.resolved_faq_count }}</div>
      </div>
    </div>

    <section class="panel">
      <div class="toolbar">
        <div class="filters">
          <t-select v-model="ratingFilter" size="small" style="width: 110px" @change="load">
            <t-option value="down" label="仅看点踩" />
            <t-option value="all" label="全部评价" />
            <t-option value="up" label="仅看点赞" />
          </t-select>
          <t-select v-model="statusFilter" size="small" style="width: 130px" @change="load">
            <t-option value="all" label="全部状态" />
            <t-option value="open" label="待处理盲区" />
            <t-option value="resolved_faq" label="已沉淀 FAQ" />
            <t-option value="ignored" label="已忽略" />
          </t-select>
          <t-select v-model="categoryFilter" size="small" style="width: 150px" @change="load">
            <t-option value="all" label="全部分类" />
            <t-option v-for="opt in FEEDBACK_REASON_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
          </t-select>
        </div>
        <t-button size="small" variant="outline" :loading="loading" @click="load">刷新台账</t-button>
      </div>

      <t-table
        row-key="id"
        :data="items"
        :columns="columns"
        size="small"
        hover
        stripe
        :loading="loading"
        empty="暂无反馈记录，员工在 Web 端点击点踩或在企微回复「纠偏：...」后将自动汇总于此"
      >
        <template #channel="{ row }">
          <t-tag size="small" variant="light" :theme="row.channel === 'wecom' ? 'primary' : 'default'">
            {{ row.channel === 'wecom' ? '企业微信' : row.channel === 'openapi' ? 'OpenAPI' : 'Web 端' }}
          </t-tag>
        </template>
        <template #reason_category="{ row }">
          <span>{{ reasonLabel(row.reason_category) }}</span>
        </template>
        <template #status="{ row }">
          <t-tag
            size="small"
            variant="light"
            :theme="row.status === 'resolved_faq' ? 'success' : row.status === 'open' ? 'warning' : 'default'"
          >
            {{ row.status === 'resolved_faq' ? '已沉淀 FAQ' : row.status === 'open' ? '待补齐' : '已忽略' }}
          </t-tag>
        </template>
        <template #created_at="{ row }">
          {{ formatDateTime(row.created_at) }}
        </template>
        <template #op="{ row }">
          <t-space size="small">
            <t-button
              v-if="row.rating === 'down' && row.status !== 'resolved_faq'"
              size="small"
              variant="text"
              theme="primary"
              @click="openResolveModal(row)"
            >
              沉淀 FAQ
            </t-button>
            <t-button
              v-if="row.status === 'open'"
              size="small"
              variant="text"
              theme="default"
              @click="toggleStatus(row, 'ignored')"
            >
              忽略
            </t-button>
            <t-button
              v-else-if="row.status === 'ignored' && row.rating === 'down'"
              size="small"
              variant="text"
              theme="warning"
              @click="toggleStatus(row, 'open')"
            >
              重开
            </t-button>
          </t-space>
        </template>
      </t-table>
    </section>

    <t-dialog
      v-model:visible="resolveVisible"
      header="一键沉淀为标准知识库 FAQ"
      width="620px"
      :confirm-btn="{ content: '确认写入知识库', loading: resolving }"
      cancel-btn="取消"
      @confirm="submitResolveFaq"
    >
      <div class="resolve-form">
        <div class="field">
          <label>目标知识库</label>
          <t-select v-model="resolveForm.target_kb_id" placeholder="请选择要写入 FAQ 的目标知识库">
            <t-option v-for="kb in kbOptions" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
        </div>
        <div class="field">
          <label>FAQ 文档标题（选填，默认按标准问题生成）</label>
          <t-input v-model="resolveForm.title" placeholder="例如：FAQ-ABS原材料烘料温度工艺要求" />
        </div>
        <div class="field">
          <label>标准问题</label>
          <t-textarea v-model="resolveForm.question" :autosize="{ minRows: 2, maxRows: 4 }" />
        </div>
        <div class="field">
          <label>标准答案（核实后的正确口径）</label>
          <t-textarea
            v-model="resolveForm.answer"
            :autosize="{ minRows: 4, maxRows: 8 }"
            placeholder="请输入经业务负责人确认的标准答案，系统将自动转为 Markdown 文档入库并向量化..."
          />
        </div>
      </div>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { listKnowledgeBases } from '@/api/knowledge-base'
import {
  FEEDBACK_REASON_OPTIONS,
  listQaFeedbackGaps,
  resolveQaGapToFaq,
  updateQaGapStatus,
  type QaFeedbackRecord,
  type QaFeedbackSummary,
} from '@/extensions/api/qa-feedback'
import { formatDateTime } from '@/utils'

const loading = ref(false)
const ratingFilter = ref('down')
const statusFilter = ref('all')
const categoryFilter = ref('all')
const items = ref<QaFeedbackRecord[]>([])
const summary = ref<QaFeedbackSummary>({
  total_count: 0,
  up_count: 0,
  down_count: 0,
  satisfaction_rate: 0,
  open_gap_count: 0,
  resolved_faq_count: 0,
})

const kbOptions = ref<{ id: string; name: string }[]>([])
const resolveVisible = ref(false)
const resolving = ref(false)
const activeRecord = ref<QaFeedbackRecord | null>(null)
const resolveForm = reactive({
  target_kb_id: '',
  title: '',
  question: '',
  answer: '',
})

const columns = [
  { colKey: 'channel', title: '渠道', width: 92 },
  { colKey: 'user_name', title: '反馈人', width: 100, ellipsis: true },
  { colKey: 'query_text', title: '用户提问', width: 200, ellipsis: true },
  { colKey: 'reason_category', title: '问题分类', width: 130 },
  { colKey: 'comment', title: '员工纠偏说明', ellipsis: true },
  { colKey: 'status', title: '闭环状态', width: 100 },
  { colKey: 'created_at', title: '提交时间', width: 155 },
  { colKey: 'op', title: '操作', width: 135 },
]

const reasonLabel = (val?: string) => {
  const found = FEEDBACK_REASON_OPTIONS.find(o => o.value === val)
  return found ? found.label : val || '—'
}

const load = async () => {
  loading.value = true
  try {
    const data = await listQaFeedbackGaps({
      rating: ratingFilter.value,
      status: statusFilter.value,
      category: categoryFilter.value,
      limit: 80,
    })
    summary.value = data.summary
    items.value = Array.isArray(data.items) ? data.items : []
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载问答反馈台账失败')
  } finally {
    loading.value = false
  }
}

const loadKBs = async () => {
  try {
    const res: any = await listKnowledgeBases()
    const list = Array.isArray(res?.data) ? res.data : Array.isArray(res) ? res : []
    kbOptions.value = list.map((kb: any) => ({ id: kb.id, name: kb.name }))
  } catch {
    kbOptions.value = []
  }
}

const openResolveModal = (row: QaFeedbackRecord) => {
  activeRecord.value = row
  resolveForm.target_kb_id = row.knowledge_base_id || kbOptions.value[0]?.id || ''
  resolveForm.title = ''
  resolveForm.question = row.query_text || ''
  resolveForm.answer = row.comment || ''
  resolveVisible.value = true
}

const submitResolveFaq = async () => {
  if (!activeRecord.value) return
  if (!resolveForm.target_kb_id || !resolveForm.question.trim() || !resolveForm.answer.trim()) {
    MessagePlugin.warning('请选择目标知识库并填写标准问题与标准答案')
    return
  }
  resolving.value = true
  try {
    const res = await resolveQaGapToFaq(activeRecord.value.id, {
      target_kb_id: resolveForm.target_kb_id,
      title: resolveForm.title.trim(),
      question: resolveForm.question.trim(),
      answer: resolveForm.answer.trim(),
    })
    resolveVisible.value = false
    MessagePlugin.success(`已沉淀 FAQ 文档「${res.file_name}」并入库解析`)
    await load()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '沉淀 FAQ 失败')
  } finally {
    resolving.value = false
  }
}

const toggleStatus = async (row: QaFeedbackRecord, status: 'open' | 'ignored') => {
  try {
    await updateQaGapStatus(row.id, status)
    MessagePlugin.success(status === 'ignored' ? '已忽略该反馈' : '已重新打开该盲区')
    await load()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '更新状态失败')
  }
}

onMounted(() => {
  load()
  loadKBs()
})
</script>

<style scoped lang="less">
.qa-gap-panel {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.stat-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(160px, 1fr));
  gap: 12px;
}

.stat-card {
  border: 1px solid var(--td-component-stroke);
  border-radius: 8px;
  padding: 14px 16px;
  background: var(--td-bg-color-container);
}

.stat-label {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.stat-value {
  margin-top: 6px;
  font-size: 22px;
  font-weight: 600;
  color: var(--td-text-color-primary);
}

.stat-value.warn {
  color: #e37318;
}

.stat-value.ok {
  color: #07c05f;
}

.panel {
  border: 1px solid var(--td-component-stroke);
  border-radius: 8px;
  padding: 14px;
  background: var(--td-bg-color-container);
}

.toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 12px;
  gap: 8px;
}

.filters {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.resolve-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.resolve-form .field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.resolve-form label {
  font-size: 13px;
  font-weight: 500;
  color: var(--td-text-color-primary);
}
</style>
