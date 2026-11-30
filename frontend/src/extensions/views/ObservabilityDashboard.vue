<template>
  <div class="observability-page">
    <div class="section-header">
      <h2>{{ t('menu.observability') }}</h2>
      <span class="section-desc">问答链路、模型用量与成本概览</span>
      <t-button size="small" variant="outline" :loading="loading" @click="load">刷新</t-button>
    </div>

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
        <template #status="{ row }">
          <t-tag :theme="row.status === 'failed' ? 'danger' : row.status === 'completed' ? 'success' : 'warning'" variant="light">
            {{ row.status }}
          </t-tag>
        </template>
        <template #op="{ row }">
          <t-button size="small" variant="text" theme="primary" @click="showDetail(row)">查看链路</t-button>
        </template>
      </t-table>
    </section>

    <t-drawer v-model:visible="detailVisible" header="链路明细" size="620px">
      <div v-if="selectedTrace" class="trace-detail">
        <div class="detail-meta">
          <div><strong>会话：</strong>{{ selectedTrace.session_id }}</div>
          <div><strong>用户：</strong>{{ selectedTrace.user_id || '-' }}</div>
          <div><strong>模型：</strong>{{ (selectedTrace.models || []).join(', ') || '-' }}</div>
          <div><strong>耗时：</strong>{{ selectedTrace.duration_ms || 0 }} ms</div>
          <div><strong>Token：</strong>{{ selectedTrace.prompt_tokens }}/{{ selectedTrace.completion_tokens }}</div>
        </div>
        <t-table
          row-key="index"
          :data="eventRows"
          :columns="eventColumns"
          size="small"
          hover
          stripe
        />
      </div>
    </t-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { getObservabilitySummary, listObservabilityTraces } from '@/extensions/api/observability'
import type {
  ObservabilitySummary,
  ObservabilityTrace,
  TraceEvent,
} from '@/extensions/api/observability'

const { t } = useI18n()
const loading = ref(false)
const summary = ref<ObservabilitySummary | null>(null)
const traces = ref<ObservabilityTrace[]>([])
const limit = ref(50)
const detailVisible = ref(false)
const selectedTrace = ref<ObservabilityTrace | null>(null)

const formatNumber = (value?: number) => (value ?? 0).toLocaleString('zh-CN')
const formatCost = (value?: number) => (value ?? 0).toFixed(4)
const formatDateTime = (value?: string) => {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

const modelRows = computed(() =>
  Object.entries(summary.value?.by_model || {}).map(([name, stat]) => ({ name, ...stat }))
)
const kbRows = computed(() =>
  Object.entries(summary.value?.by_kb || {}).map(([name, stat]) => ({ name, ...stat }))
)

const modelColumns = [
  { colKey: 'name', title: '模型', ellipsis: true },
  { colKey: 'traces', title: '请求数', width: 90 },
  { colKey: 'prompt_tokens', title: '输入 token', width: 110 },
  { colKey: 'completion_tokens', title: '输出 token', width: 110 },
  { colKey: 'cost_cny', title: '成本', width: 90, cell: (_h: any, { row }: any) => `¥ ${formatCost(row.cost_cny)}` },
]
const kbColumns = [
  { colKey: 'name', title: '知识库 ID', ellipsis: true },
  { colKey: 'traces', title: '请求数', width: 90 },
  { colKey: 'prompt_tokens', title: '输入 token', width: 110 },
  { colKey: 'completion_tokens', title: '输出 token', width: 110 },
  { colKey: 'cost_cny', title: '成本', width: 90, cell: (_h: any, { row }: any) => `¥ ${formatCost(row.cost_cny)}` },
]
const traceColumns = [
  { colKey: 'id', title: 'Trace ID', ellipsis: true },
  { colKey: 'status', title: '状态', width: 100 },
  { colKey: 'duration_ms', title: '耗时(ms)', width: 100 },
  { colKey: 'prompt_tokens', title: '输入', width: 80 },
  { colKey: 'completion_tokens', title: '输出', width: 80 },
  { colKey: 'error_count', title: '错误', width: 70 },
  { colKey: 'started_at', title: '开始时间', width: 190, ellipsis: true, cell: (_h: any, { row }: any) => formatDateTime(row.started_at) },
  { colKey: 'op', title: '操作', width: 100 },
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

const showDetail = (row: ObservabilityTrace) => {
  selectedTrace.value = row
  detailVisible.value = true
}

watch(limit, () => load())
onMounted(load)
</script>

<style scoped>
.observability-page { padding: 24px; }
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
.detail-meta { margin-bottom: 16px; line-height: 1.8; font-size: 13px; color: var(--td-text-color-secondary); }
</style>
