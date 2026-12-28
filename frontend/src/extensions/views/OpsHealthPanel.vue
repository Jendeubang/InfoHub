<template>
  <div class="ops-health-panel">
    <div class="ops-toolbar">
      <span class="ops-tip">聚合问答链路 SLA（P50/P95/P99）、PostgreSQL 慢查询与表容量、HTTPS 证书有效期与备份演练状态</span>
      <div class="ops-toolbar-right">
        <t-select v-model="days" size="small" style="width: 110px" @change="load">
          <t-option :value="1" label="近 24 小时" />
          <t-option :value="7" label="近 7 天" />
          <t-option :value="30" label="近 30 天" />
        </t-select>
        <t-button size="small" variant="outline" :loading="loading" @click="load">刷新巡检</t-button>
      </div>
    </div>

    <t-alert
      v-if="overview?.tls?.status === 'critical'"
      theme="error"
      :message="`紧急：HTTPS 证书（${overview.tls.subject || overview.tls.target}）仅剩 ${overview.tls.days_left} 天到期（${fmtDate(overview.tls.not_after)}），请立即续签！`"
    />
    <t-alert
      v-else-if="overview?.tls?.status === 'warning'"
      theme="warning"
      :message="`提醒：HTTPS 证书（${overview.tls.subject || overview.tls.target}）将在 ${overview.tls.days_left} 天后到期（${fmtDate(overview.tls.not_after)}），请提前安排续签。`"
    />

    <!-- 顶部 4 张核心健康卡片 -->
    <div class="ops-kpi-grid">
      <div class="ops-card">
        <div class="ops-card-label">问答链路 SLA（近 {{ days }} 天）</div>
        <div class="ops-card-value">P95 {{ overview?.trace_sla.p95_ms ?? 0 }} ms</div>
        <div class="ops-card-sub">
          P50 {{ overview?.trace_sla.p50_ms ?? 0 }}ms · P99 {{ overview?.trace_sla.p99_ms ?? 0 }}ms · 报错率 {{ fmtPct(overview?.trace_sla.error_rate) }}
          （{{ overview?.trace_sla.error_traces ?? 0 }}/{{ overview?.trace_sla.total_traces ?? 0 }}）
        </div>
      </div>

      <div class="ops-card">
        <div class="ops-card-label">数据库健康（{{ overview?.database.driver || '-' }}）</div>
        <div class="ops-card-value">{{ fmtBytes(overview?.database.db_size_bytes) }}</div>
        <div v-if="overview?.database.driver === 'postgres'" class="ops-card-sub">
          连接 {{ overview.database.active_connections }}/{{ overview.database.max_connections }}（活跃，总占 {{ overview.database.connection_usage_pct.toFixed(1) }}%）· 缓存命中 {{ fmtPct(overview.database.cache_hit_ratio) }}
        </div>
        <div v-else class="ops-card-sub">当前为 SQLite 模式，连接池与慢查询统计仅 PostgreSQL 可用</div>
      </div>

      <div class="ops-card">
        <div class="ops-card-label">HTTPS 证书有效期</div>
        <div class="ops-card-value ops-val-inline">
          <span>{{ tlsHeadline }}</span>
          <t-tag size="small" variant="light" :theme="tlsTheme">{{ tlsStatusLabel }}</t-tag>
        </div>
        <div class="ops-card-sub">
          <template v-if="overview?.tls.target">
            {{ overview.tls.target }} · 到期 {{ fmtDate(overview.tls.not_after) }}
          </template>
          <template v-else>
            配置环境变量 INFOHUB_TLS_CHECK_ADDR 开启自动巡检
          </template>
        </div>
      </div>

      <div class="ops-card">
        <div class="ops-card-label">治理与定时回归状态</div>
        <div class="ops-card-value ops-val-inline">
          <span>失败文档 {{ overview?.governance.failed_docs_count ?? 0 }}</span>
          <t-tag
            size="small"
            variant="light"
            :theme="(overview?.governance.regressed_eval_schedules ?? 0) > 0 ? 'danger' : 'success'"
          >
            {{ (overview?.governance.regressed_eval_schedules ?? 0) > 0 ? `${overview?.governance.regressed_eval_schedules} 策略退化` : '回归正常' }}
          </t-tag>
        </div>
        <div class="ops-card-sub">
          已启用定时回归 {{ overview?.governance.active_eval_schedules ?? 0 }} 套
          <template v-if="overview?.governance.has_eval_run">
            · 最新通过率 {{ fmtPct(overview.governance.latest_eval_pass_rate) }}
          </template>
          <template v-if="(overview?.governance.total_docs_count ?? 0) > 0">
            · 纯图片文档占比 {{ ocrImageRatioText }}
          </template>
        </div>
        <div v-if="ocrImageRatioPct > 30" class="ops-ocr-tip">
          提示：纯图片 OCR 文档占比较高，建议优先补充原版 .md/.docx/.pptx 文件以提升检索准确率
        </div>
      </div>
    </div>

    <!-- 中部双表 -->
    <div class="ops-grid-2">
      <section class="ops-section">
        <div class="ops-section-head">Top 10 最慢问答链路（点击 Trace ID 查看详情）</div>
        <t-table
          row-key="id"
          :data="overview?.trace_sla.slow_traces || []"
          :columns="slowTraceColumns"
          size="small"
          hover
          stripe
          empty="暂无链路数据"
        >
          <template #id="{ row }">
            <t-link theme="primary" @click="emit('inspect-trace', row.id)">
              {{ row.id.slice(0, 12) }}…
            </t-link>
          </template>
          <template #duration_ms="{ row }">{{ row.duration_ms }} ms</template>
          <template #status="{ row }">
            <t-tag size="small" variant="light" :theme="row.error_count > 0 || row.status === 'failed' ? 'danger' : 'success'">
              {{ row.error_count > 0 || row.status === 'failed' ? '异常' : '正常' }}
            </t-tag>
          </template>
          <template #started_at="{ row }">{{ fmtTime(row.started_at) }}</template>
        </t-table>
      </section>

      <section class="ops-section">
        <div class="ops-section-head">核心业务表容量与行数分布</div>
        <t-table
          row-key="table_name"
          :data="overview?.database.table_stats || []"
          :columns="tableStatColumns"
          size="small"
          hover
          stripe
          empty="暂无统计"
        >
          <template #row_count="{ row }">{{ Number(row.row_count || 0).toLocaleString('zh-CN') }}</template>
          <template #total_bytes="{ row }">{{ row.total_bytes > 0 ? fmtBytes(row.total_bytes) : '-' }}</template>
        </t-table>
      </section>
    </div>

    <!-- 底部：慢查询 + 备份演练 -->
    <div class="ops-grid-2">
      <section class="ops-section">
        <div class="ops-section-head">当前活跃慢查询（执行超过 3 秒）</div>
        <t-table
          row-key="pid"
          :data="overview?.database.slow_queries || []"
          :columns="slowQueryColumns"
          size="small"
          stripe
          empty="当前无慢查询，数据库响应良好"
        >
          <template #duration_sec="{ row }">{{ row.duration_sec.toFixed(2) }} s</template>
        </t-table>
      </section>

      <section class="ops-section">
        <div class="ops-section-head">
          <span>定时备份与恢复演练巡检</span>
          <t-tag size="small" variant="light" :theme="backupTheme">{{ backupStatusLabel }}</t-tag>
        </div>
        <div class="backup-meta">
          <div v-if="overview?.backup.snapshot_name">最近快照：<code>{{ overview.backup.snapshot_name }}</code>（距今 {{ overview.backup.age_hours }} 小时，附件 {{ overview.backup.data_files_count }} 个）</div>
          <div v-if="overview?.backup.message" class="ops-muted">{{ overview.backup.message }}</div>
          <div class="drill-cmd">
            <span>隔离恢复演练命令：</span>
            <code>{{ overview?.backup.drill_command || './scripts/restore_all.sh --drill-only' }}</code>
          </div>
        </div>
      </section>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { getOpsHealthOverview, type OpsHealthOverview } from '@/extensions/api/observability'

const emit = defineEmits<{
  (e: 'inspect-trace', traceId: string): void
}>()

const days = ref(7)
const loading = ref(false)
const overview = ref<OpsHealthOverview | null>(null)

const slowTraceColumns = [
  { colKey: 'id', title: 'Trace ID', width: 135 },
  { colKey: 'duration_ms', title: '耗时', width: 95 },
  { colKey: 'status', title: '状态', width: 70 },
  { colKey: 'started_at', title: '时间', minWidth: 135 },
]

const tableStatColumns = [
  { colKey: 'label', title: '业务表', width: 145 },
  { colKey: 'table_name', title: '表名', minWidth: 150, ellipsis: true },
  { colKey: 'row_count', title: '行数', width: 95 },
  { colKey: 'total_bytes', title: '占用', width: 90 },
]

const slowQueryColumns = [
  { colKey: 'pid', title: 'PID', width: 80 },
  { colKey: 'duration_sec', title: '耗时', width: 85 },
  { colKey: 'query', title: 'SQL 摘要', minWidth: 220, ellipsis: true },
]

const tlsHeadline = computed(() => {
  const t = overview.value?.tls
  if (!t || t.status === 'unconfigured') return '未配置'
  if (t.status === 'error') return '探测异常'
  return `剩余 ${t.days_left} 天`
})

const tlsTheme = computed(() => {
  const s = overview.value?.tls.status
  if (s === 'ok') return 'success'
  if (s === 'warning') return 'warning'
  if (s === 'critical' || s === 'error') return 'danger'
  return 'default'
})

const tlsStatusLabel = computed(() => {
  switch (overview.value?.tls.status) {
    case 'ok': return '健康'
    case 'warning': return '临期提醒'
    case 'critical': return '紧急续签'
    case 'error': return '异常'
    default: return '待配置'
  }
})

const backupTheme = computed(() => {
  const s = overview.value?.backup.status
  if (s === 'ok') return 'success'
  if (s === 'stale' || s === 'error') return 'danger'
  return 'default'
})

const backupStatusLabel = computed(() => {
  switch (overview.value?.backup.status) {
    case 'ok': return '正常'
    case 'stale': return '已超期'
    case 'error': return '异常'
    default: return '宿主机托管'
  }
})

const ocrImageRatioPct = computed(() => {
  const total = overview.value?.governance.total_docs_count ?? 0
  const images = overview.value?.governance.ocr_image_docs_count ?? 0
  if (total <= 0) return 0
  return (images / total) * 100
})

const ocrImageRatioText = computed(() => {
  const total = overview.value?.governance.total_docs_count ?? 0
  const images = overview.value?.governance.ocr_image_docs_count ?? 0
  return `${ocrImageRatioPct.value.toFixed(1)}%（${images}/${total}）`
})

function fmtPct(v?: number) {
  return `${((v ?? 0) * 100).toFixed(1)}%`
}

function fmtBytes(b?: number) {
  const n = Number(b || 0)
  if (n <= 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

function fmtDate(iso?: string | null) {
  if (!iso) return '-'
  try {
    return new Date(iso).toLocaleDateString('zh-CN')
  } catch {
    return iso
  }
}

function fmtTime(iso?: string) {
  if (!iso) return '-'
  try {
    return new Date(iso).toLocaleString('zh-CN', { hour12: false })
  } catch {
    return iso
  }
}

async function load() {
  loading.value = true
  try {
    overview.value = await getOpsHealthOverview(days.value)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载运维与数据库健康状态失败')
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<style scoped lang="less">
.ops-health-panel {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.ops-toolbar {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
}

.ops-tip {
  font-size: 13px;
  color: var(--td-text-color-secondary);
}

.ops-toolbar-right {
  display: inline-flex;
  gap: 8px;
  align-items: center;
}

.ops-kpi-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
}

.ops-card {
  padding: 16px;
  border-radius: 8px;
  border: 1px solid var(--td-component-border);
  background: var(--td-bg-color-container);
}

.ops-card-label {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.ops-card-value {
  margin: 6px 0;
  font-size: 21px;
  font-weight: 700;
}

.ops-val-inline {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.ops-card-sub {
  font-size: 12px;
  color: var(--td-text-color-secondary);
  line-height: 1.45;
}

.ops-ocr-tip {
  margin-top: 4px;
  font-size: 11px;
  color: #e37318;
  line-height: 1.4;
}

.ops-grid-2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 16px;
}

.ops-section {
  padding: 16px;
  border-radius: 8px;
  border: 1px solid var(--td-component-border);
  background: var(--td-bg-color-container);
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
}

.ops-section-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: 14px;
  font-weight: 600;
}

.backup-meta {
  display: flex;
  flex-direction: column;
  gap: 8px;
  font-size: 13px;
  line-height: 1.6;
}

.ops-muted {
  color: var(--td-text-color-secondary);
  font-size: 12px;
}

.drill-cmd {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 12px;
  border-radius: 6px;
  background: var(--td-bg-color-container-hover);
  font-size: 12px;
}

.drill-cmd code {
  word-break: break-all;
}

@media (max-width: 1180px) {
  .ops-kpi-grid,
  .ops-grid-2 {
    grid-template-columns: 1fr;
  }
}
</style>
