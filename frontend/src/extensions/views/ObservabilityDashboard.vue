<template>
  <div class="observability-page">
    <div class="section-header">
      <h2>{{ t('menu.observability') }}</h2>
      <span class="section-desc">问答链路、模型用量、成本与员工反馈盲区治理</span>
      <t-button v-if="activeTab === 'overview'" size="small" variant="outline" :loading="loading" @click="load">刷新</t-button>
    </div>

    <t-tabs v-model="activeTab" style="margin-bottom: 16px">
      <t-tab-panel value="roi" label="老板 ROI 经营看板" />
      <t-tab-panel value="data_ingest" label="数据接入与同步看板" />
      <t-tab-panel value="eval" label="准确率评测与验收中心" />
      <t-tab-panel value="overview" label="链路与成本监控" />
      <t-tab-panel value="ops_health" label="运维与数据库健康" />
      <t-tab-panel value="feedback_gaps" label="问答反馈与知识盲区" />
      <t-tab-panel value="semantic" label="业务语义与口径" />
      <t-tab-panel value="experiences" label="决策经验库" />
    </t-tabs>

    <BossRoiDashboard v-if="activeTab === 'roi'" @go-tab="handleGoTab" />
    <DataIngestDashboard v-else-if="activeTab === 'data_ingest'" />
    <EvalCenterPanel v-else-if="activeTab === 'eval'" />
    <OpsHealthPanel v-else-if="activeTab === 'ops_health'" @inspect-trace="openDetailById" />
    <QaFeedbackGapPanel v-else-if="activeTab === 'feedback_gaps'" />
    <SemanticCatalogPanel v-else-if="activeTab === 'semantic'" />
    <DecisionExperiencePanel v-else-if="activeTab === 'experiences'" />

    <template v-else>
    <div class="stat-grid">
      <div class="stat-card">
        <div class="stat-label">请求数</div>
        <div class="stat-value">{{ summary?.traces ?? 0 }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">输入 token</div>
        <div class="stat-value">{{ formatNumber(summary?.prompt_tokens) }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">输出 token</div>
        <div class="stat-value">{{ formatNumber(summary?.completion_tokens) }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">估算成本</div>
        <div class="stat-value">¥ {{ formatCost(summary?.estimated_cost_cny) }}</div>
      </div>
    </div>

    <div class="panel-grid">
      <section class="panel">
        <h3>按模型统计</h3>
        <t-table
          row-key="name"
          :data="modelRows"
          :columns="modelColumns"
          size="small"
          hover
          stripe
          :loading="loading"
          empty="暂无模型用量数据"
        />
      </section>
      <section class="panel">
        <h3>按知识库统计</h3>
        <t-table
          row-key="name"
          :data="kbRows"
          :columns="kbColumns"
          size="small"
          hover
          stripe
          :loading="loading"
          empty="暂无知识库用量数据"
        />
      </section>
    </div>

    <section class="panel traces-panel">
      <div class="panel-title-row">
        <h3>最近问答链路</h3>
        <t-select v-model="limit" style="width: 110px" size="small">
          <t-option :value="20" label="最近 20 条" />
          <t-option :value="50" label="最近 50 条" />
          <t-option :value="100" label="最近 100 条" />
        </t-select>
      </div>
      <t-table
        row-key="id"
        :data="traces"
        :columns="traceColumns"
        size="small"
        hover
        stripe
        :loading="loading"
        empty="暂无问答链路数据"
      >
        <template #id="{ row }">
          <t-tooltip content="点击查看提问与回复内容">
            <t-link theme="primary" @click="showDetail(row)">{{ row.id }}</t-link>
          </t-tooltip>
        </template>
        <template #query="{ row }">
          <t-link v-if="extractQueryPreview(row)" theme="default" hover="color" @click="showDetail(row)">
            {{ extractQueryPreview(row) }}
          </t-link>
          <span v-else class="muted-text">—</span>
        </template>
        <template #status="{ row }">
          <t-tag :theme="row.status === 'failed' ? 'danger' : row.status === 'completed' ? 'success' : 'warning'" variant="light">
            {{ row.status }}
          </t-tag>
        </template>
        <template #op="{ row }">
          <t-button size="small" variant="text" theme="primary" @click="showDetail(row)">查看详情</t-button>
        </template>
      </t-table>
    </section>
    </template>

    <t-drawer v-model:visible="detailVisible" :header="`问答链路详情 · ${selectedTrace?.id || ''}`" size="760px" :footer="false">
      <div v-if="selectedTrace" class="trace-detail">
        <div class="detail-meta-grid">
          <div><strong>提问用户：</strong>{{ formatTraceUser }}</div>
          <div><strong>来源渠道：</strong>{{ traceDetail?.channel || '-' }}</div>
          <div><strong>识别意图：</strong>{{ traceDetail?.intent || '-' }}</div>
          <div><strong>耗时：</strong>{{ selectedTrace.duration_ms || 0 }} ms</div>
          <div><strong>Token / 成本：</strong>{{ selectedTrace.prompt_tokens }} / {{ selectedTrace.completion_tokens }}（¥ {{ formatCost(selectedTrace.cost_cny) }}）</div>
          <div><strong>会话 ID：</strong>{{ selectedTrace.session_id || '-' }}</div>
          <div class="meta-span-2"><strong>涉及知识库：</strong>{{ formatTraceKBs }}</div>
          <div class="meta-span-2"><strong>调用模型：</strong>{{ formatTraceModels }}</div>
        </div>

        <t-tabs v-model="detailTab">
          <t-tab-panel value="qa" label="发了什么 / AI 回复">
            <div v-if="detailLoading" class="detail-loading">
              <t-loading text="正在加载真实问答内容..." />
            </div>
            <div v-else class="qa-section">
              <div class="qa-card">
                <div class="qa-card-title">用户发送内容</div>
                <pre class="qa-content">{{ displayUserQuery || '（未记录到原始提问文本）' }}</pre>
                <div v-if="traceDetail?.rewrite_query && traceDetail.rewrite_query !== displayUserQuery" class="qa-sub">
                  检索改写词：{{ traceDetail.rewrite_query }}
                </div>
              </div>
              <div class="qa-card">
                <div class="qa-card-title">AI 回复内容</div>
                <pre v-if="traceDetail?.assistant_answer" class="qa-content">{{ traceDetail.assistant_answer }}</pre>
                <div v-else class="qa-empty">
                  {{ selectedTrace.prompt_tokens === 0 && selectedTrace.completion_tokens === 0
                    ? '本次请求为纯知识检索或未进入模型生成阶段，无 AI 回复正文。'
                    : '该轮次未持久化助手回复正文，可切换至「完整处理链路」查看各阶段详情。' }}
                </div>
              </div>
            </div>
          </t-tab-panel>
          <t-tab-panel value="events" :label="`完整处理链路 (${eventRows.length})`">
            <t-table
              row-key="index"
              :data="eventRows"
              :columns="eventColumns"
              size="small"
              hover
              stripe
            />
          </t-tab-panel>
        </t-tabs>
      </div>
    </t-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { formatDateTime as formatDateTimeSafe } from '@/utils'
import { useAssistantPageContext } from '@/composables/useAssistantPageContext'
import QaFeedbackGapPanel from '@/extensions/components/QaFeedbackGapPanel.vue'
import BossRoiDashboard from '@/extensions/views/BossRoiDashboard.vue'
import EvalCenterPanel from '@/extensions/views/EvalCenterPanel.vue'

const OpsHealthPanel = defineAsyncComponent(() => import('@/extensions/views/OpsHealthPanel.vue'))
const DataIngestDashboard = defineAsyncComponent(() => import('@/extensions/views/DataIngestDashboard.vue'))
const SemanticCatalogPanel = defineAsyncComponent(() => import('@/extensions/views/SemanticCatalogPanel.vue'))
const DecisionExperiencePanel = defineAsyncComponent(() => import('@/extensions/views/DecisionExperiencePanel.vue'))
import {
  getObservabilitySummary,
  getObservabilityTraceDetail,
  listObservabilityTraces,
} from '@/extensions/api/observability'
import type {
  ObservabilitySummary,
  ObservabilityTrace,
  ObservabilityTraceDetail,
  TraceEvent,
} from '@/extensions/api/observability'

const { t } = useI18n()
const activeTab = ref('roi')
const handleGoTab = (tab: string) => {
  activeTab.value = tab
}
const loading = ref(false)
const summary = ref<ObservabilitySummary | null>(null)
const traces = ref<ObservabilityTrace[]>([])
const limit = ref(50)
const detailVisible = ref(false)
const detailLoading = ref(false)
const detailTab = ref('qa')
const selectedTrace = ref<ObservabilityTrace | null>(null)
const traceDetail = ref<ObservabilityTraceDetail | null>(null)

const formatNumber = (value?: number) => (value ?? 0).toLocaleString('zh-CN')
const formatCost = (value?: number) => (value ?? 0).toFixed(4)
const formatDateTime = (value?: string) => formatDateTimeSafe(value)

const modelRows = computed(() => {
  const names = summary.value?.model_names || {}
  return Object.entries(summary.value?.by_model || {}).map(([id, stat]) => ({
    name: names[id] || id,
    rawId: id,
    ...stat,
  }))
})
const kbRows = computed(() => {
  const names = summary.value?.kb_names || {}
  return Object.entries(summary.value?.by_kb || {}).map(([id, stat]) => ({
    name: names[id] || id,
    rawId: id,
    ...stat,
  }))
})

const modelColumns = [
  { colKey: 'name', title: '模型', ellipsis: true },
  { colKey: 'traces', title: '请求数', width: 90 },
  { colKey: 'prompt_tokens', title: '输入 token', width: 110 },
  { colKey: 'completion_tokens', title: '输出 token', width: 110 },
  { colKey: 'cost_cny', title: '成本', width: 90, cell: (_h: any, { row }: any) => `¥ ${formatCost(row.cost_cny)}` },
]
const kbColumns = [
  { colKey: 'name', title: '知识库', ellipsis: true },
  { colKey: 'traces', title: '请求数', width: 90 },
  { colKey: 'prompt_tokens', title: '输入 token', width: 110 },
  { colKey: 'completion_tokens', title: '输出 token', width: 110 },
  { colKey: 'cost_cny', title: '成本', width: 90, cell: (_h: any, { row }: any) => `¥ ${formatCost(row.cost_cny)}` },
]
const traceColumns = [
  { colKey: 'id', title: 'Trace ID', width: 250, ellipsis: true },
  { colKey: 'query', title: '提问内容', minWidth: 200, ellipsis: true },
  { colKey: 'status', title: '状态', width: 96 },
  { colKey: 'duration_ms', title: '耗时(ms)', width: 95 },
  { colKey: 'prompt_tokens', title: '输入', width: 75 },
  { colKey: 'completion_tokens', title: '输出', width: 75 },
  { colKey: 'error_count', title: '错误', width: 65 },
  { colKey: 'started_at', title: '开始时间', width: 175, ellipsis: true, cell: (_h: any, { row }: any) => formatDateTime(row.started_at) },
  { colKey: 'op', title: '操作', width: 90, fixed: 'right' as const },
]
const eventColumns = [
  { colKey: 'index', title: '#', width: 60 },
  { colKey: 'time', title: '时间', width: 180, ellipsis: true },
  { colKey: 'stage', title: '阶段', width: 140 },
  { colKey: 'action', title: '动作', width: 160 },
  { colKey: 'fields', title: '字段', ellipsis: true },
]

const eventRows = computed(() =>
  (selectedTrace.value?.events || []).map((event: TraceEvent, index: number) => ({
    index: index + 1,
    time: formatDateTime(event.time),
    stage: event.stage,
    action: event.action,
    fields: Object.entries(event.fields || {})
      .map(([key, value]) => `${key}=${String(value)}`)
      .join(' · '),
  }))
)

const load = async () => {
  loading.value = true
  try {
    const [s, list] = await Promise.all([
      getObservabilitySummary(),
      listObservabilityTraces(limit.value),
    ])
    summary.value = s
    traces.value = Array.isArray(list) ? list : []
  } catch (error: any) {
    MessagePlugin.error(error?.message || '加载系统监控失败')
  } finally {
    loading.value = false
  }
}

function extractQueryPreview(trace?: ObservabilityTrace | null): string {
  if (!trace?.events) return ''
  for (const ev of trace.events) {
    const qp = ev.fields?.query_preview
    if (typeof qp === 'string' && qp.trim()) return qp.trim()
  }
  for (const ev of trace.events) {
    const rq = ev.fields?.rewrite_query
    if (typeof rq === 'string' && rq.trim()) return rq.trim()
  }
  return ''
}

const displayUserQuery = computed(() =>
  traceDetail.value?.user_query || extractQueryPreview(selectedTrace.value)
)

const formatTraceUser = computed(() => {
  const name = traceDetail.value?.user_name
  const uid = selectedTrace.value?.user_id
  if (name && uid) return `${name} (${uid})`
  return name || uid || '-'
})

const formatTraceKBs = computed(() => {
  const ids = selectedTrace.value?.kb_ids || []
  if (ids.length === 0) return '-'
  const map = { ...(summary.value?.kb_names || {}), ...(traceDetail.value?.kb_names || {}) }
  return ids.map(id => map[id] || id).join('、')
})

const formatTraceModels = computed(() => {
  const ids = selectedTrace.value?.models || []
  if (ids.length === 0) return '-'
  const map = { ...(summary.value?.model_names || {}), ...(traceDetail.value?.model_names || {}) }
  const uniq = Array.from(new Set(ids.map(id => map[id] || id)))
  return uniq.join('、')
})

const showDetail = async (row: ObservabilityTrace) => {
  selectedTrace.value = row
  traceDetail.value = null
  detailTab.value = 'qa'
  detailVisible.value = true
  detailLoading.value = true
  try {
    const detail = await getObservabilityTraceDetail(row.id)
    traceDetail.value = detail
    if (detail?.trace) {
      selectedTrace.value = detail.trace
    }
  } catch (error: any) {
    MessagePlugin.warning(error?.message || '未能加载关联问答原文，仅展示链路事件')
  } finally {
    detailLoading.value = false
  }
}

const openDetailById = async (traceId: string) => {
  const existing = traces.value.find((t) => t.id === traceId)
  if (existing) {
    await showDetail(existing)
    return
  }
  selectedTrace.value = null
  traceDetail.value = null
  detailTab.value = 'qa'
  detailVisible.value = true
  detailLoading.value = true
  try {
    const detail = await getObservabilityTraceDetail(traceId)
    traceDetail.value = detail
    if (detail?.trace) {
      selectedTrace.value = detail.trace
    }
  } catch (error: any) {
    MessagePlugin.warning(error?.message || '未能加载该 Trace 详情')
  } finally {
    detailLoading.value = false
  }
}

watch(limit, () => load())
onMounted(load)

useAssistantPageContext(() => ({
  page: 'observability',
  section: detailVisible.value ? 'trace_detail' : activeTab.value,
  ...(detailVisible.value && selectedTrace.value?.session_id
    ? { chatSessionId: selectedTrace.value.session_id }
    : {}),
}))
</script>

<style scoped>
.observability-page { flex: 1; min-height: 0; height: 100%; overflow-y: auto; box-sizing: border-box; padding: 24px; }
.section-header { display: flex; align-items: center; gap: 16px; margin-bottom: 20px; }
.section-header h2 { margin: 0; font-size: 20px; }
.section-desc { flex: 1; color: var(--td-text-color-secondary); font-size: 13px; }
.stat-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 16px; margin-bottom: 20px; }
.stat-card { padding: 18px; border: 1px solid var(--td-component-border); border-radius: 8px; background: var(--td-bg-color-container); }
.stat-label { color: var(--td-text-color-secondary); font-size: 13px; }
.stat-value { margin-top: 8px; font-size: 24px; font-weight: 600; }
.panel-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px; margin-bottom: 20px; }
.panel { padding: 18px; border: 1px solid var(--td-component-border); border-radius: 8px; background: var(--td-bg-color-container); }
.panel h3, .panel-title-row h3 { margin: 0 0 14px; font-size: 16px; }
.panel-title-row { display: flex; justify-content: space-between; align-items: center; margin-bottom: 14px; }
.panel-title-row h3 { margin: 0; }
.traces-panel { margin-top: 4px; }
.trace-detail { max-height: calc(100vh - 96px); overflow-y: auto; padding-right: 4px; }
.muted-text { color: var(--td-text-color-placeholder); }
.detail-meta-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px 16px; margin-bottom: 16px; padding: 12px 14px; border-radius: 6px; background: var(--td-bg-color-container-hover); font-size: 13px; color: var(--td-text-color-secondary); }
.meta-span-2 { grid-column: span 2; }
.detail-loading { display: flex; justify-content: center; padding: 48px 0; }
.qa-section { display: flex; flex-direction: column; gap: 14px; padding-top: 12px; }
.qa-card { border: 1px solid var(--td-component-border); border-radius: 8px; padding: 14px 16px; background: var(--td-bg-color-container); }
.qa-card-title { font-size: 13px; font-weight: 600; color: var(--td-text-color-primary); margin-bottom: 8px; }
.qa-content { margin: 0; white-space: pre-wrap; word-break: break-word; font-family: inherit; font-size: 13px; line-height: 1.65; color: var(--td-text-color-primary); max-height: 360px; overflow: auto; }
.qa-sub { margin-top: 8px; padding-top: 8px; border-top: 1px dashed var(--td-component-border); font-size: 12px; color: var(--td-text-color-secondary); }
.qa-empty { font-size: 13px; color: var(--td-text-color-placeholder); }
</style>
