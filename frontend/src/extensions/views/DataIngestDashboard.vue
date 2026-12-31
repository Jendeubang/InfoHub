<template>
  <div class="data-ingest-panel">
    <div class="panel-toolbar">
      <div class="toolbar-desc">
        统一管理 ERP / MES / CRM 等外部业务系统的数据接入：支持 OpenAPI 批量推送、只读 SQL / HTTP API 定时增量同步、失败流水一键重放。
      </div>
      <div class="toolbar-actions">
        <t-button size="small" variant="outline" @click="specVisible = true">OpenAPI 快速对接</t-button>
        <t-button size="small" theme="primary" @click="openCreateDrawer">新建连接器</t-button>
        <t-button size="small" variant="outline" :loading="loading" @click="loadAll">刷新</t-button>
      </div>
    </div>

    <div class="stat-grid">
      <div class="stat-card">
        <div class="stat-label">已启用连接器</div>
        <div class="stat-value">
          {{ overview?.enabled_connectors ?? 0 }}
          <span class="stat-sub">/ {{ overview?.total_connectors ?? 0 }}</span>
        </div>
      </div>
      <div class="stat-card">
        <div class="stat-label">近 7 天入湖总量</div>
        <div class="stat-value">{{ overview?.ingest_7d?.total ?? 0 }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">入湖成功率</div>
        <div class="stat-value">{{ formatRate(overview?.ingest_7d?.success_rate) }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">待重放失败记录</div>
        <div class="stat-value" :class="{ 'is-danger': (overview?.ingest_7d?.replayable ?? 0) > 0 }">
          {{ overview?.ingest_7d?.replayable ?? 0 }}
        </div>
      </div>
    </div>

    <t-tabs v-model="subTab" style="margin-top: 8px">
      <t-tab-panel value="connectors" label="业务数据源连接器" />
      <t-tab-panel value="logs" label="外部接入流水与重放" />
      <t-tab-panel value="runs" label="定时同步批次记录" />
    </t-tabs>

    <!-- 连接器列表 -->
    <section v-if="subTab === 'connectors'" class="card-section">
      <t-table
        row-key="id"
        :data="connectors"
        :columns="connectorColumns"
        size="small"
        hover
        stripe
        :loading="loading"
        empty="暂无业务数据源连接器，点击右上角「新建连接器」接入只读数据库或 HTTP API"
      >
        <template #connector_type="{ row }">
          <t-tag variant="light" :theme="row.connector_type === 'http_api' ? 'primary' : 'default'">
            {{ typeLabel(row.connector_type) }}
          </t-tag>
        </template>
        <template #target_kb_id="{ row }">
          {{ kbName(row.target_kb_id) }}
        </template>
        <template #enabled="{ row }">
          <t-switch :value="row.enabled" size="small" @change="(v: any) => toggleEnabled(row, Boolean(v))" />
        </template>
        <template #last_run_status="{ row }">
          <t-tag
            v-if="row.last_run_status"
            variant="light"
            :theme="statusTheme(row.last_run_status)"
          >
            {{ statusLabel(row.last_run_status) }}
          </t-tag>
          <span v-else class="muted-text">未执行</span>
        </template>
        <template #op="{ row }">
          <t-space size="small">
            <t-button size="small" variant="text" theme="primary" :loading="runningId === row.id" @click="triggerRun(row)">
              立即同步
            </t-button>
            <t-button size="small" variant="text" @click="openEditDrawer(row)">编辑</t-button>
            <t-popconfirm content="确认删除该连接器？已入湖文档不会被删除。" @confirm="removeConnector(row)">
              <t-button size="small" variant="text" theme="danger">删除</t-button>
            </t-popconfirm>
          </t-space>
        </template>
      </t-table>
    </section>

    <!-- 接入流水与重放 -->
    <section v-else-if="subTab === 'logs'" class="card-section">
      <div class="filter-bar">
        <t-input v-model="logFilter.source_system" size="small" clearable placeholder="来源系统（如 erp）" style="width: 160px" />
        <t-input v-model="logFilter.external_id" size="small" clearable placeholder="外部主键关键词" style="width: 180px" />
        <t-select v-model="logFilter.status" size="small" clearable placeholder="状态" style="width: 120px">
          <t-option value="success" label="成功" />
          <t-option value="failed" label="失败" />
        </t-select>
        <t-select v-model="logFilter.trigger_type" size="small" clearable placeholder="触发方式" style="width: 150px">
          <t-option value="openapi_push" label="OpenAPI 单条" />
          <t-option value="openapi_batch" label="OpenAPI 批量" />
          <t-option value="connector_scheduled" label="定时同步" />
          <t-option value="connector_manual" label="手动同步" />
          <t-option value="replay" label="失败重放" />
        </t-select>
        <t-button size="small" theme="primary" variant="outline" @click="loadLogs">查询</t-button>
      </div>
      <t-table
        row-key="id"
        :data="ingestLogs"
        :columns="logColumns"
        size="small"
        hover
        stripe
        :loading="logsLoading"
        empty="暂无接入流水记录"
      >
        <template #title="{ row }">
          <a
            v-if="safeHref(row.source_url)"
            :href="safeHref(row.source_url)"
            target="_blank"
            rel="noopener noreferrer"
            class="source-link"
          >
            {{ row.title || row.external_id || '-' }}
          </a>
          <span v-else>{{ row.title || row.external_id || '-' }}</span>
        </template>
        <template #trigger_type="{ row }">
          {{ triggerLabel(row.trigger_type) }}
        </template>
        <template #action="{ row }">
          <t-tag variant="light" :theme="row.status === 'failed' ? 'danger' : row.action === 'unchanged' ? 'default' : 'success'">
            {{ actionLabel(row.action) }}
          </t-tag>
        </template>
        <template #error_message="{ row }">
          <span v-if="row.error_message" class="error-text" :title="row.error_message">
            {{ row.error_code ? `[${row.error_code}] ` : '' }}{{ row.error_message }}
          </span>
          <span v-else class="muted-text">-</span>
        </template>
        <template #op="{ row }">
          <t-button
            v-if="row.status === 'failed' && row.has_snapshot"
            size="small"
            variant="text"
            theme="primary"
            :loading="replayingId === row.id"
            @click="handleReplay(row)"
          >
            一键重放
          </t-button>
          <span v-else class="muted-text">-</span>
        </template>
      </t-table>
    </section>

    <!-- 定时同步批次 -->
    <section v-else class="card-section">
      <t-table
        row-key="id"
        :data="runs"
        :columns="runColumns"
        size="small"
        hover
        stripe
        :loading="runsLoading"
        empty="暂无同步批次记录"
      >
        <template #trigger_type="{ row }">
          {{ triggerLabel(row.trigger_type) }}
        </template>
        <template #status="{ row }">
          <t-tag variant="light" :theme="statusTheme(row.status)">
            {{ statusLabel(row.status) }}
          </t-tag>
        </template>
        <template #stats="{ row }">
          <span>
            拉取 {{ row.fetched_count }} / 新建 {{ row.created_count }} / 更新 {{ row.updated_count }} / 无变更 {{ row.unchanged_count }} / 失败 {{ row.failed_count }}
          </span>
        </template>
      </t-table>
    </section>

    <!-- 新建/编辑连接器抽屉 -->
    <t-drawer
      v-model:visible="drawerVisible"
      :header="editingId ? '编辑业务数据源连接器' : '新建业务数据源连接器'"
      size="680px"
      :footer="true"
    >
      <t-form label-align="top" class="connector-form">
        <div class="form-row-2">
          <t-form-item label="连接器名称" required>
            <t-input v-model="form.name" placeholder="例如：ERP 采购订单视图同步" />
          </t-form-item>
          <t-form-item label="来源系统标识" required>
            <t-input v-model="form.source_system" placeholder="例如：kingdee / mes / crm" />
          </t-form-item>
        </div>

        <div class="form-row-3">
          <t-form-item label="连接器类型" required>
            <t-select v-model="form.connector_type">
              <t-option value="http_api" label="REST HTTP API" />
              <t-option value="sql_postgres" label="PostgreSQL（只读）" />
              <t-option value="sql_mysql" label="MySQL（只读）" />
            </t-select>
          </t-form-item>
          <t-form-item label="目标知识库" required>
            <t-select v-model="form.target_kb_id" filterable placeholder="选择入湖知识库">
              <t-option v-for="kb in kbList" :key="kb.id" :value="kb.id" :label="kb.name" />
            </t-select>
          </t-form-item>
          <t-form-item label="默认数据密级">
            <t-select v-model="form.sensitivity_level">
              <t-option value="PUBLIC" label="公开" />
              <t-option value="INTERNAL" label="内部普通" />
              <t-option value="SENSITIVE" label="内部敏感" />
              <t-option value="RESTRICTED" label="核心机密" />
            </t-select>
          </t-form-item>
        </div>

        <!-- SQL 配置 -->
        <template v-if="form.connector_type !== 'http_api'">
          <div class="form-row-3">
            <t-form-item label="数据库主机 (Host)" required>
              <t-input v-model="form.config.host" placeholder="db.example.com" />
            </t-form-item>
            <t-form-item label="端口">
              <t-input-number v-model="form.config.port" :min="1" :max="65535" style="width: 100%" />
            </t-form-item>
            <t-form-item label="数据库名" required>
              <t-input v-model="form.config.database" placeholder="erp_readonly" />
            </t-form-item>
          </div>
          <div class="form-row-2">
            <t-form-item label="只读账号" required>
              <t-input v-model="form.config.username" placeholder="infohub_ro" />
            </t-form-item>
            <t-form-item :label="editingHasSecret ? '数据库密码（留空保持原密码）' : '数据库密码'">
              <t-input v-model="form.secret" type="password" placeholder="加密存储，接口绝不回传明文" />
            </t-form-item>
          </div>
          <t-form-item label="只读查询 SQL（支持 {{cursor}} 参数化增量占位符）" required>
            <t-textarea
              v-model="form.config.sql_query"
              :autosize="{ minRows: 3, maxRows: 8 }"
              placeholder="SELECT id, title, owner, status, updated_at FROM v_orders WHERE updated_at > {{cursor}} ORDER BY updated_at ASC LIMIT 200"
            />
          </t-form-item>
        </template>

        <!-- HTTP API 配置 -->
        <template v-else>
          <div class="form-row-3">
            <t-form-item label="接口地址 (URL)" style="grid-column: span 2" required>
              <t-input v-model="form.config.endpoint_url" placeholder="https://api.example.com/v1/orders" />
            </t-form-item>
            <t-form-item label="请求方法">
              <t-select v-model="form.config.http_method">
                <t-option value="GET" label="GET" />
                <t-option value="POST" label="POST" />
              </t-select>
            </t-form-item>
          </div>
          <div class="form-row-2">
            <t-form-item label="鉴权方式">
              <t-select v-model="form.config.auth_type">
                <t-option value="none" label="无鉴权" />
                <t-option value="bearer" label="Bearer Token" />
                <t-option value="api_key_header" label="自定义 API Key 请求头" />
                <t-option value="basic" label="Basic Auth" />
              </t-select>
            </t-form-item>
            <t-form-item
              v-if="form.config.auth_type !== 'none'"
              :label="editingHasSecret ? 'Token / 密钥（留空保持原值）' : 'Token / 密钥'"
            >
              <t-input v-model="form.secret" type="password" placeholder="AES-256-GCM 加密存储" />
            </t-form-item>
          </div>
          <div v-if="form.config.auth_type === 'api_key_header'" class="form-row-2">
            <t-form-item label="API Key 请求头名称">
              <t-input v-model="form.config.auth_header" placeholder="X-API-Key" />
            </t-form-item>
          </div>
          <div v-if="form.config.auth_type === 'basic'" class="form-row-2">
            <t-form-item label="用户名">
              <t-input v-model="form.config.username" placeholder="basic user" />
            </t-form-item>
          </div>
          <div class="form-row-2">
            <t-form-item label="响应数组路径 (items_path)">
              <t-input v-model="form.config.items_path" placeholder="data.items（根数组可留空）" />
            </t-form-item>
            <t-form-item label="增量查询参数名 (cursor_param)">
              <t-input v-model="form.config.cursor_param" placeholder="updated_since" />
            </t-form-item>
          </div>
          <t-form-item v-if="form.config.http_method === 'POST'" label="POST JSON 请求体（支持 {{cursor}}）">
            <t-textarea v-model="form.config.request_body" :autosize="{ minRows: 2, maxRows: 5 }" placeholder='{"updated_since": "{{cursor}}"}' />
          </t-form-item>
        </template>

        <t-divider>字段映射与增量调度</t-divider>
        <div class="form-row-2">
          <t-form-item label="外部主键字段">
            <t-input v-model="form.config.external_id_field" placeholder="id / bill_no" />
          </t-form-item>
          <t-form-item label="增量游标字段">
            <t-input v-model="form.config.cursor_field" placeholder="updated_at" />
          </t-form-item>
        </div>
        <div class="form-row-2">
          <t-form-item label="标题模板">
            <t-input v-model="form.config.title_template" placeholder="{{bill_no}} - {{title}}" />
          </t-form-item>
          <t-form-item label="原系统跳转链接模板">
            <t-input v-model="form.config.source_url_template" placeholder="https://erp.example.com/bill/{{id}}" />
          </t-form-item>
        </div>
        <t-form-item label="正文 Markdown 模板（留空自动生成全字段表格）">
          <t-textarea
            v-model="form.config.content_template"
            :autosize="{ minRows: 2, maxRows: 6 }"
            placeholder="## {{title}}&#10;- 单号：{{bill_no}}&#10;- 状态：{{status}}"
          />
        </t-form-item>
        <div class="form-row-3">
          <t-form-item label="同步间隔（分钟）">
            <t-input-number v-model="form.sync_interval_minutes" :min="5" :max="1440" style="width: 100%" />
          </t-form-item>
          <t-form-item label="单次上限条数">
            <t-input-number v-model="form.config.max_rows" :min="1" :max="500" style="width: 100%" />
          </t-form-item>
          <t-form-item label="启用定时调度">
            <t-switch v-model="form.enabled" />
          </t-form-item>
        </div>

        <div v-if="testResult" class="test-preview">
          <div class="test-preview-header">
            测试通过：拉取 {{ testResult.sample_count }} 条样本（识别字段：{{ testResult.fields.join('、') || '无' }}）
          </div>
          <div v-for="(item, idx) in testResult.previews" :key="idx" class="preview-card">
            <div class="preview-title">
              <strong>{{ item.title }}</strong>
              <span class="muted-text">（外部主键：{{ item.external_id }}）</span>
            </div>
            <pre class="preview-content">{{ item.content }}</pre>
          </div>
        </div>
      </t-form>

      <template #footer>
        <div class="drawer-footer">
          <t-button variant="outline" :loading="testing" @click="handleTest">测试连接并预览 3 条</t-button>
          <div class="drawer-footer-right">
            <t-button variant="outline" @click="drawerVisible = false">取消</t-button>
            <t-button theme="primary" :loading="saving" @click="handleSave">保存连接器</t-button>
          </div>
        </div>
      </template>
    </t-drawer>

    <!-- OpenAPI 快速对接抽屉 -->
    <t-drawer v-model:visible="specVisible" header="OpenAPI 批量接入与状态回查" size="640px" :footer="false">
      <div class="spec-guide">
        <p class="spec-note">所有业务系统统一通过 <code>X-API-Key</code> 调用（可在「设置 → 平台 API Key」创建最小权限 Key）。</p>
        <div class="spec-item">
          <div class="spec-title">1. OpenAPI 3.0.3 规范文档（公开）</div>
          <pre class="code-box">GET {{ origin }}/api/open/v1/spec</pre>
        </div>
        <div class="spec-item">
          <div class="spec-title">2. 批量幂等入湖（单次最多 100 条）</div>
          <pre class="code-box">{{ batchCurlExample }}</pre>
        </div>
        <div class="spec-item">
          <div class="spec-title">3. 回查文档解析与入湖状态</div>
          <pre class="code-box">curl -H "X-API-Key: &lt;YOUR_KEY&gt;" "{{ origin }}/api/open/v1/documents/by-external/PO-2026-001/status"</pre>
        </div>
      </div>
    </t-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { formatDateTime } from '@/utils'
import { listKnowledgeBases } from '@/api/knowledge-base'
import {
  createBizConnector,
  deleteBizConnector,
  getBizSyncOverview,
  listBizConnectors,
  listBizSyncRuns,
  listIngestLogs,
  replayIngestLog,
  runBizConnector,
  testBizConnector,
  updateBizConnector,
} from '@/extensions/api/biz-sync'
import type {
  BizConnectorInput,
  BizConnectorView,
  BizSyncOverview,
  BizSyncRun,
  BizTestResult,
  OpenAPIIngestLog,
} from '@/extensions/api/biz-sync'

const origin = typeof window !== 'undefined' ? window.location.origin : 'https://www.xzfjs.com:8443'

const loading = ref(false)
const logsLoading = ref(false)
const runsLoading = ref(false)
const saving = ref(false)
const testing = ref(false)
const runningId = ref('')
const replayingId = ref('')
const subTab = ref('connectors')

const overview = ref<BizSyncOverview | null>(null)
const connectors = ref<BizConnectorView[]>([])
const ingestLogs = ref<OpenAPIIngestLog[]>([])
const runs = ref<BizSyncRun[]>([])
const kbList = ref<Array<{ id: string; name: string }>>([])

const drawerVisible = ref(false)
const specVisible = ref(false)
const editingId = ref('')
const editingHasSecret = ref(false)
const testResult = ref<BizTestResult | null>(null)

const logFilter = reactive({
  source_system: '',
  external_id: '',
  status: '',
  trigger_type: '',
})

const createEmptyForm = (): BizConnectorInput => ({
  name: '',
  source_system: '',
  connector_type: 'http_api',
  target_kb_id: '',
  sensitivity_level: 'INTERNAL',
  sync_interval_minutes: 60,
  enabled: true,
  secret: '',
  config: {
    http_method: 'GET',
    auth_type: 'bearer',
    port: 5432,
    max_rows: 200,
  },
})

const form = reactive<BizConnectorInput>(createEmptyForm())

const batchCurlExample = computed(() =>
  `curl -X POST "${origin}/api/open/v1/documents/batch" \\
  -H "X-API-Key: <YOUR_KEY>" \\
  -H "Content-Type: application/json" \\
  -d '{
    "kb_id": "<KB_ID>",
    "source_system": "erp",
    "items": [
      {
        "external_id": "PO-2026-001",
        "source_url": "https://erp.example.com/po/PO-2026-001",
        "title": "采购订单 PO-2026-001",
        "content": "供应商 A，交货期 2026-12-31，状态已确认"
      }
    ]
  }'`
)

const connectorColumns = [
  { colKey: 'name', title: '连接器名称', minWidth: 160, ellipsis: true },
  { colKey: 'source_system', title: '来源系统', width: 100 },
  { colKey: 'connector_type', title: '类型', width: 135 },
  { colKey: 'target_kb_id', title: '目标知识库', minWidth: 140, ellipsis: true },
  { colKey: 'sync_interval_minutes', title: '周期(分)', width: 85 },
  { colKey: 'last_cursor', title: '增量游标', width: 155, ellipsis: true },
  { colKey: 'last_run_status', title: '最近状态', width: 95 },
  { colKey: 'last_run_at', title: '最近运行', width: 165, cell: (_h: any, { row }: any) => row.last_run_at ? formatDateTime(row.last_run_at) : '-' },
  { colKey: 'enabled', title: '启用', width: 72 },
  { colKey: 'op', title: '操作', width: 185, fixed: 'right' as const },
]

const logColumns = [
  { colKey: 'created_at', title: '时间', width: 165, cell: (_h: any, { row }: any) => formatDateTime(row.created_at) },
  { colKey: 'source_system', title: '来源', width: 90 },
  { colKey: 'external_id', title: '外部主键', width: 140, ellipsis: true },
  { colKey: 'title', title: '文档标题', minWidth: 180, ellipsis: true },
  { colKey: 'trigger_type', title: '触发方式', width: 115 },
  { colKey: 'action', title: '动作', width: 90 },
  { colKey: 'duration_ms', title: '耗时(ms)', width: 85 },
  { colKey: 'error_message', title: '错误信息', minWidth: 180, ellipsis: true },
  { colKey: 'op', title: '操作', width: 95, fixed: 'right' as const },
]

const runColumns = [
  { colKey: 'started_at', title: '开始时间', width: 165, cell: (_h: any, { row }: any) => formatDateTime(row.started_at) },
  { colKey: 'connector_name', title: '连接器', minWidth: 150, ellipsis: true },
  { colKey: 'trigger_type', title: '触发方式', width: 105 },
  { colKey: 'status', title: '状态', width: 90 },
  { colKey: 'stats', title: '处理统计', minWidth: 260 },
  { colKey: 'cursor_after', title: '推进游标', width: 160, ellipsis: true },
  { colKey: 'duration_ms', title: '耗时(ms)', width: 85 },
  { colKey: 'error_message', title: '说明', minWidth: 180, ellipsis: true },
]

const formatRate = (rate?: number) => {
  if (rate === undefined || rate === null) return '0.0%'
  return `${(rate * 100).toFixed(1)}%`
}

const kbName = (id: string) => kbList.value.find((k) => k.id === id)?.name || id || '-'

const safeHref = (raw?: string): string => {
  if (!raw) return ''
  const trimmed = raw.trim()
  if (/^https?:\/\//i.test(trimmed)) return trimmed
  return ''
}

const typeLabel = (t: string) =>
  t === 'sql_postgres' ? 'PostgreSQL' : t === 'sql_mysql' ? 'MySQL' : 'HTTP API'

const statusLabel = (s: string) =>
  s === 'success' ? '成功' : s === 'partial' ? '部分失败' : s === 'failed' ? '失败' : s

const statusTheme = (s: string) =>
  s === 'success' ? 'success' : s === 'partial' ? 'warning' : s === 'failed' ? 'danger' : 'default'

const triggerLabel = (t: string) => {
  const map: Record<string, string> = {
    openapi_push: 'OpenAPI 单条',
    openapi_batch: 'OpenAPI 批量',
    connector_scheduled: '定时同步',
    connector_manual: '手动同步',
    replay: '失败重放',
  }
  return map[t] || t || '-'
}

const actionLabel = (a: string) => {
  const map: Record<string, string> = {
    created: '新建',
    updated: '更新',
    unchanged: '无变更',
    deleted: '已删除',
    failed: '失败',
  }
  return map[a] || a || '-'
}

const loadKBs = async () => {
  try {
    const res: any = await listKnowledgeBases()
    const list = Array.isArray(res?.data) ? res.data : Array.isArray(res) ? res : []
    kbList.value = list.map((k: any) => ({ id: k.id, name: k.name || k.id }))
  } catch {
    kbList.value = []
  }
}

const loadLogs = async () => {
  logsLoading.value = true
  try {
    ingestLogs.value = await listIngestLogs({ ...logFilter, limit: 80 })
  } catch (err: any) {
    MessagePlugin.error(err?.message || '加载接入流水失败')
  } finally {
    logsLoading.value = false
  }
}

const loadRuns = async () => {
  runsLoading.value = true
  try {
    runs.value = await listBizSyncRuns(undefined, 50)
  } catch (err: any) {
    MessagePlugin.error(err?.message || '加载同步批次失败')
  } finally {
    runsLoading.value = false
  }
}

const loadAll = async () => {
  loading.value = true
  try {
    const [ov, conns] = await Promise.all([
      getBizSyncOverview(),
      listBizConnectors(),
      loadKBs(),
      loadLogs(),
      loadRuns(),
    ])
    overview.value = ov || null
    connectors.value = conns
  } catch (err: any) {
    MessagePlugin.error(err?.message || '加载数据接入看板失败')
  } finally {
    loading.value = false
  }
}

const openCreateDrawer = () => {
  editingId.value = ''
  editingHasSecret.value = false
  testResult.value = null
  Object.assign(form, createEmptyForm())
  drawerVisible.value = true
}

const openEditDrawer = (row: BizConnectorView) => {
  editingId.value = row.id
  editingHasSecret.value = row.has_secret
  testResult.value = null
  Object.assign(form, {
    id: row.id,
    name: row.name,
    source_system: row.source_system,
    connector_type: row.connector_type,
    target_kb_id: row.target_kb_id,
    sensitivity_level: row.sensitivity_level || 'INTERNAL',
    sync_interval_minutes: row.sync_interval_minutes || 60,
    enabled: row.enabled,
    secret: '',
    config: { ...(row.config || {}) },
  })
  drawerVisible.value = true
}

const handleTest = async () => {
  testing.value = true
  testResult.value = null
  try {
    const res = await testBizConnector({ ...form, id: editingId.value || undefined })
    testResult.value = res
    MessagePlugin.success(`测试成功，已预览 ${res.sample_count} 条样本`)
  } catch (err: any) {
    MessagePlugin.error(err?.response?.data?.error?.message || err?.message || '连接测试失败')
  } finally {
    testing.value = false
  }
}

const handleSave = async () => {
  saving.value = true
  try {
    const payload: BizConnectorInput = { ...form }
    if (editingId.value) {
      await updateBizConnector(editingId.value, payload)
      MessagePlugin.success('连接器已更新')
    } else {
      await createBizConnector(payload)
      MessagePlugin.success('连接器已创建')
    }
    drawerVisible.value = false
    await loadAll()
  } catch (err: any) {
    MessagePlugin.error(err?.response?.data?.error?.message || err?.message || '保存连接器失败')
  } finally {
    saving.value = false
  }
}

const toggleEnabled = async (row: BizConnectorView, enabled: boolean) => {
  try {
    await updateBizConnector(row.id, {
      id: row.id,
      name: row.name,
      source_system: row.source_system,
      connector_type: row.connector_type,
      target_kb_id: row.target_kb_id,
      sensitivity_level: row.sensitivity_level,
      sync_interval_minutes: row.sync_interval_minutes,
      enabled,
      config: row.config,
    })
    MessagePlugin.success(enabled ? '已启用定时同步' : '已暂停定时同步')
    await loadAll()
  } catch (err: any) {
    MessagePlugin.error(err?.message || '更新状态失败')
  }
}

const removeConnector = async (row: BizConnectorView) => {
  try {
    await deleteBizConnector(row.id)
    MessagePlugin.success('连接器已删除')
    await loadAll()
  } catch (err: any) {
    MessagePlugin.error(err?.message || '删除失败')
  }
}

const triggerRun = async (row: BizConnectorView) => {
  runningId.value = row.id
  try {
    const run = await runBizConnector(row.id)
    MessagePlugin.success(`同步完成：新建 ${run.created_count}、更新 ${run.updated_count}、无变更 ${run.unchanged_count}、失败 ${run.failed_count}`)
    await loadAll()
  } catch (err: any) {
    MessagePlugin.error(err?.response?.data?.error?.message || err?.message || '同步失败')
  } finally {
    runningId.value = ''
  }
}

const handleReplay = async (row: OpenAPIIngestLog) => {
  replayingId.value = row.id
  try {
    const res = await replayIngestLog(row.id)
    if (res?.success) {
      MessagePlugin.success('重放成功，文档已入湖')
    } else {
      MessagePlugin.error(res?.error?.message || '重放失败')
    }
    await loadAll()
  } catch (err: any) {
    MessagePlugin.error(err?.response?.data?.error?.message || err?.message || '重放失败')
  } finally {
    replayingId.value = ''
  }
}

onMounted(loadAll)
</script>

<style scoped>
.data-ingest-panel { display: flex; flex-direction: column; gap: 16px; }
.panel-toolbar { display: flex; justify-content: space-between; align-items: center; gap: 16px; flex-wrap: wrap; }
.toolbar-desc { color: var(--td-text-color-secondary); font-size: 13px; flex: 1; min-width: 280px; }
.toolbar-actions { display: flex; gap: 8px; }
.stat-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; }
.stat-card { padding: 16px 18px; border: 1px solid var(--td-component-border); border-radius: 8px; background: var(--td-bg-color-container); }
.stat-label { color: var(--td-text-color-secondary); font-size: 13px; }
.stat-value { margin-top: 6px; font-size: 24px; font-weight: 600; }
.stat-value.is-danger { color: var(--td-error-color); }
.stat-sub { font-size: 14px; font-weight: 400; color: var(--td-text-color-placeholder); }
.card-section { padding: 16px; border: 1px solid var(--td-component-border); border-radius: 8px; background: var(--td-bg-color-container); }
.filter-bar { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; margin-bottom: 12px; }
.source-link { color: var(--td-brand-color); text-decoration: none; }
.source-link:hover { text-decoration: underline; }
.muted-text { color: var(--td-text-color-placeholder); }
.error-text { color: var(--td-error-color); font-size: 12px; }
.connector-form .form-row-2 { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
.connector-form .form-row-3 { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; }
.drawer-footer { display: flex; justify-content: space-between; align-items: center; width: 100%; }
.drawer-footer-right { display: flex; gap: 8px; }
.test-preview { margin-top: 14px; padding: 12px; border: 1px solid var(--td-success-color-focus); border-radius: 8px; background: var(--td-bg-color-secondarycontainer); }
.test-preview-header { font-size: 13px; font-weight: 600; margin-bottom: 8px; color: var(--td-success-color); }
.preview-card { padding: 8px 10px; border-radius: 6px; background: var(--td-bg-color-container); margin-top: 8px; }
.preview-title { font-size: 13px; margin-bottom: 4px; }
.preview-content { margin: 0; white-space: pre-wrap; word-break: break-word; font-size: 12px; max-height: 160px; overflow: auto; }
.spec-guide { display: flex; flex-direction: column; gap: 14px; }
.spec-note { margin: 0; font-size: 13px; color: var(--td-text-color-secondary); }
.spec-title { font-size: 13px; font-weight: 600; margin-bottom: 6px; }
.code-box { margin: 0; padding: 12px; border-radius: 6px; background: var(--td-bg-color-secondarycontainer); font-size: 12px; overflow-x: auto; white-space: pre; }
</style>
