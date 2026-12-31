<template>
  <div class="semantic-panel">
    <!-- Query 改写与口径约束实时测试 -->
    <section class="panel test-card">
      <div class="panel-head">
        <span>Query 改写与口径约束实时联调</span>
        <span class="sub-hint">模拟驾驶舱 / SCM 排产 Agent 调用 /api/open/v1/semantic/context</span>
      </div>
      <div class="test-bar">
        <t-input
          v-model="testQuery"
          placeholder="输入模糊提问，如：10月毛利为什么拖累？ / 瓶颈机台超载怎么办？ / 急单插单欠料怎么排？"
          style="flex: 1"
          @enter="runPreview"
        />
        <t-select v-model="testDomain" style="width: 220px" clearable placeholder="自动识别业务域">
          <t-option v-for="opt in DOMAIN_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
        </t-select>
        <t-button theme="primary" :loading="previewing" @click="runPreview">测试改写与匹配</t-button>
      </div>
      <div v-if="previewResult" class="preview-box">
        <div class="preview-meta">
          <t-tag size="small" theme="primary" variant="light">
            识别域：{{ DOMAIN_LABEL_MAP[previewResult.domain] || previewResult.domain }}
          </t-tag>
          <t-tag v-if="previewResult.answer_template" size="small" theme="success" variant="light">
            套用模板：{{ previewResult.answer_template.name }}
          </t-tag>
          <span v-if="previewResult.expanded_terms.length" class="expanded-hint">
            同义词扩展：{{ previewResult.expanded_terms.join(' / ') }}
          </span>
        </div>
        <pre class="constraint-pre">{{ previewResult.constraint_prompt }}</pre>
      </div>
    </section>

    <!-- 业务指标口径字典 -->
    <section class="panel">
      <div class="panel-head">
        <span>业务指标口径字典（经营决策 / 有限排产 / 按订单需求排产）</span>
        <div class="head-actions">
          <t-select v-model="domainFilter" size="small" style="width: 180px" clearable placeholder="全部业务域" @change="loadAll">
            <t-option v-for="opt in DOMAIN_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
          </t-select>
          <t-button size="small" theme="primary" @click="openMetricModal(null)">新增指标口径</t-button>
        </div>
      </div>
      <t-table row-key="id" :data="metrics" :columns="metricColumns" size="small" hover stripe :loading="loading">
        <template #domain="{ row }">
          <t-tag size="small" variant="light" :theme="domainTheme(row.domain)">
            {{ DOMAIN_LABEL_MAP[row.domain] || row.domain }}
          </t-tag>
        </template>
        <template #aliases="{ row }">
          <t-space size="small" break-line>
            <t-tag v-for="a in row.aliases || []" :key="a" size="small" variant="outline">{{ a }}</t-tag>
          </t-space>
        </template>
        <template #source="{ row }">
          <t-tag size="small" variant="light" :theme="row.is_builtin ? 'default' : 'success'">
            {{ row.is_builtin ? '内置默认' : `自定义 v${row.version}` }}
          </t-tag>
        </template>
        <template #op="{ row }">
          <t-space size="small">
            <t-link theme="primary" @click="openMetricModal(row)">{{ row.is_builtin ? '覆盖' : '编辑' }}</t-link>
            <t-popconfirm v-if="!row.is_builtin" content="删除后若存在同名内置指标将自动恢复默认，确认删除？" @confirm="removeMetric(row.id)">
              <t-link theme="danger">删除</t-link>
            </t-popconfirm>
          </t-space>
        </template>
      </t-table>
    </section>

    <!-- 标准回答模板 -->
    <section class="panel">
      <div class="panel-head">
        <span>标准回答与推演模板（约束下游 Agent 输出结构）</span>
      </div>
      <div class="tpl-grid">
        <div v-for="tpl in templates" :key="tpl.id" class="tpl-card">
          <div class="tpl-head">
            <strong>{{ tpl.name }}</strong>
            <t-tag size="small" variant="light" :theme="domainTheme(tpl.domain)">
              {{ DOMAIN_LABEL_MAP[tpl.domain] || tpl.domain }}
            </t-tag>
          </div>
          <div class="tpl-sections">{{ (tpl.sections || []).join(' → ') }}</div>
          <div class="tpl-spec">{{ tpl.prompt_spec }}</div>
          <div v-if="tpl.forbidden_rules" class="tpl-forbid">禁忌：{{ tpl.forbidden_rules }}</div>
        </div>
      </div>
    </section>

    <!-- 高频决策问题清单 -->
    <section class="panel">
      <div class="panel-head">
        <span>高频决策问题清单</span>
        <t-button size="small" variant="outline" theme="primary" @click="openHqModal">新增高频问题</t-button>
      </div>
      <t-table row-key="id" :data="hotQuestions" :columns="hqColumns" size="small" hover stripe>
        <template #domain="{ row }">
          <t-tag size="small" variant="light" :theme="domainTheme(row.domain)">
            {{ DOMAIN_LABEL_MAP[row.domain] || row.domain }}
          </t-tag>
        </template>
        <template #op="{ row }">
          <t-space size="small">
            <t-link theme="primary" @click="fillTest(row)">试跑</t-link>
            <t-popconfirm v-if="!row.is_builtin" content="确认删除该高频问题？" @confirm="removeHq(row.id)">
              <t-link theme="danger">删除</t-link>
            </t-popconfirm>
          </t-space>
        </template>
      </t-table>
    </section>

    <!-- 新增/覆盖指标弹窗 -->
    <t-dialog
      v-model:visible="metricVisible"
      :header="metricForm.is_builtin ? `覆盖内置口径 · ${metricForm.display_name}` : (metricForm.id ? '编辑指标口径' : '新增指标口径')"
      width="620px"
      :confirm-btn="{ content: '保存口径', loading: savingMetric }"
      @confirm="saveMetric"
    >
      <t-form :data="metricForm" label-width="110px">
        <t-form-item label="指标编码" required>
          <t-input v-model="metricForm.metric_key" :disabled="!!metricForm.is_builtin" placeholder="如 gross_margin" />
        </t-form-item>
        <t-form-item label="显示名称" required>
          <t-input v-model="metricForm.display_name" placeholder="如 毛利率" />
        </t-form-item>
        <t-form-item label="所属业务域">
          <t-select v-model="metricForm.domain">
            <t-option v-for="opt in DOMAIN_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
          </t-select>
        </t-form-item>
        <t-form-item label="俗称/别名">
          <t-input v-model="metricForm.aliasesText" placeholder="逗号分隔，如：毛利,综合毛利,利润率" />
        </t-form-item>
        <t-form-item label="标准计算公式" required>
          <t-textarea v-model="metricForm.formula" :autosize="{ minRows: 2, maxRows: 4 }" />
        </t-form-item>
        <t-form-item label="允许下钻维度">
          <t-input v-model="metricForm.dimensionsText" placeholder="逗号分隔，如：客户,工厂,产线,月份" />
        </t-form-item>
        <t-form-item label="数仓表/视图提示">
          <t-input v-model="metricForm.table_hint" placeholder="如 dm_sales_profit_monthly" />
        </t-form-item>
        <t-form-item label="口径易错红线">
          <t-textarea v-model="metricForm.caveats" :autosize="{ minRows: 2, maxRows: 4 }" placeholder="如：拖累金额为负值标红，严禁漏算制造费用" />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 新增高频问题弹窗 -->
    <t-dialog
      v-model:visible="hqVisible"
      header="新增高频决策问题"
      width="560px"
      :confirm-btn="{ content: '保存', loading: savingHq }"
      @confirm="saveHq"
    >
      <t-form :data="hqForm" label-width="100px">
        <t-form-item label="业务域">
          <t-select v-model="hqForm.domain">
            <t-option v-for="opt in DOMAIN_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
          </t-select>
        </t-form-item>
        <t-form-item label="标准问句" required>
          <t-input v-model="hqForm.question" placeholder="如：上周注塑A线换模损耗为什么上升？" />
        </t-form-item>
        <t-form-item label="规范意图说明">
          <t-textarea v-model="hqForm.canonical_intent" :autosize="{ minRows: 2, maxRows: 4 }" />
        </t-form-item>
        <t-form-item label="关联指标编码">
          <t-input v-model="hqForm.metricKeysText" placeholder="逗号分隔，如：bottleneck_load_rate,equipment_oee" />
        </t-form-item>
      </t-form>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  DOMAIN_LABEL_MAP,
  DOMAIN_OPTIONS,
  deleteSemanticHotQuestion,
  deleteSemanticMetric,
  listSemanticHotQuestions,
  listSemanticMetrics,
  listSemanticTemplates,
  previewSemanticContext,
  upsertSemanticHotQuestion,
  upsertSemanticMetric,
  type RewriteContextResponse,
  type SemanticAnswerTemplate,
  type SemanticDomain,
  type SemanticHotQuestion,
  type SemanticMetricDef,
} from '@/extensions/api/semantic-experience'

const loading = ref(false)
const domainFilter = ref<string>('')
const metrics = ref<SemanticMetricDef[]>([])
const templates = ref<SemanticAnswerTemplate[]>([])
const hotQuestions = ref<SemanticHotQuestion[]>([])

const testQuery = ref('10月毛利为什么拖累业绩不达标？')
const testDomain = ref<string>('')
const previewing = ref(false)
const previewResult = ref<RewriteContextResponse | null>(null)

const metricVisible = ref(false)
const savingMetric = ref(false)
const metricForm = reactive({
  id: '',
  is_builtin: false,
  metric_key: '',
  display_name: '',
  domain: 'cockpit' as SemanticDomain,
  aliasesText: '',
  formula: '',
  dimensionsText: '',
  table_hint: '',
  caveats: '',
})

const hqVisible = ref(false)
const savingHq = ref(false)
const hqForm = reactive({
  domain: 'cockpit' as SemanticDomain,
  question: '',
  canonical_intent: '',
  metricKeysText: '',
})

const metricColumns = [
  { colKey: 'display_name', title: '指标名称', width: 150 },
  { colKey: 'domain', title: '业务域', width: 105 },
  { colKey: 'formula', title: '标准计算公式', minWidth: 220 },
  { colKey: 'aliases', title: '俗称 / 别名', width: 200 },
  { colKey: 'caveats', title: '口径红线 / 提醒', minWidth: 200, ellipsis: true },
  { colKey: 'source', title: '来源', width: 95 },
  { colKey: 'op', title: '操作', width: 105, fixed: 'right' as const },
]

const hqColumns = [
  { colKey: 'domain', title: '业务域', width: 105 },
  { colKey: 'question', title: '标准高频问题', minWidth: 240 },
  { colKey: 'canonical_intent', title: '解析意图说明', minWidth: 260, ellipsis: true },
  { colKey: 'op', title: '操作', width: 100, fixed: 'right' as const },
]

function domainTheme(domain: string) {
  if (domain === 'finite_capacity') return 'warning'
  if (domain === 'order_driven') return 'primary'
  if (domain === 'cockpit') return 'success'
  return 'default'
}

function splitTags(raw: string): string[] {
  return raw
    .split(/[,，]/)
    .map((s) => s.trim())
    .filter(Boolean)
}

async function loadAll() {
  loading.value = true
  try {
    const [m, t, h] = await Promise.all([
      listSemanticMetrics(domainFilter.value || undefined),
      listSemanticTemplates(domainFilter.value || undefined),
      listSemanticHotQuestions(domainFilter.value || undefined),
    ])
    metrics.value = m
    templates.value = t
    hotQuestions.value = h
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载业务语义与口径数据失败')
  } finally {
    loading.value = false
  }
}

async function runPreview() {
  if (!testQuery.value.trim()) {
    MessagePlugin.warning('请输入测试提问')
    return
  }
  previewing.value = true
  try {
    previewResult.value = await previewSemanticContext({
      query: testQuery.value.trim(),
      domain: testDomain.value || undefined,
    })
  } catch (e: any) {
    MessagePlugin.error(e?.message || '语义上下文解析失败')
  } finally {
    previewing.value = false
  }
}

function fillTest(row: SemanticHotQuestion) {
  testQuery.value = row.question
  testDomain.value = row.domain
  void runPreview()
}

function openMetricModal(row: SemanticMetricDef | null) {
  metricForm.id = row?.id || ''
  metricForm.is_builtin = Boolean(row?.is_builtin)
  metricForm.metric_key = row?.metric_key || ''
  metricForm.display_name = row?.display_name || ''
  metricForm.domain = row?.domain || 'cockpit'
  metricForm.aliasesText = (row?.aliases || []).join(',')
  metricForm.formula = row?.formula || ''
  metricForm.dimensionsText = (row?.dimensions || []).join(',')
  metricForm.table_hint = row?.table_hint || ''
  metricForm.caveats = row?.caveats || ''
  metricVisible.value = true
}

async function saveMetric() {
  if (!metricForm.metric_key.trim() || !metricForm.display_name.trim()) {
    MessagePlugin.warning('请填写指标编码与显示名称')
    return
  }
  savingMetric.value = true
  try {
    await upsertSemanticMetric({
      metric_key: metricForm.metric_key.trim(),
      display_name: metricForm.display_name.trim(),
      domain: metricForm.domain,
      aliases: splitTags(metricForm.aliasesText),
      formula: metricForm.formula.trim(),
      dimensions: splitTags(metricForm.dimensionsText),
      table_hint: metricForm.table_hint.trim(),
      caveats: metricForm.caveats.trim(),
    })
    metricVisible.value = false
    MessagePlugin.success('已保存指标口径')
    await loadAll()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存指标口径失败')
  } finally {
    savingMetric.value = false
  }
}

async function removeMetric(id: string) {
  try {
    await deleteSemanticMetric(id)
    MessagePlugin.success('已删除自定义指标口径')
    await loadAll()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '删除失败')
  }
}

function openHqModal() {
  hqForm.domain = 'cockpit'
  hqForm.question = ''
  hqForm.canonical_intent = ''
  hqForm.metricKeysText = ''
  hqVisible.value = true
}

async function saveHq() {
  if (!hqForm.question.trim()) {
    MessagePlugin.warning('请填写标准问句')
    return
  }
  savingHq.value = true
  try {
    await upsertSemanticHotQuestion({
      domain: hqForm.domain,
      question: hqForm.question.trim(),
      canonical_intent: hqForm.canonical_intent.trim(),
      metric_keys: splitTags(hqForm.metricKeysText),
      enabled: true,
    })
    hqVisible.value = false
    MessagePlugin.success('已新增高频问题')
    await loadAll()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存失败')
  } finally {
    savingHq.value = false
  }
}

async function removeHq(id: string) {
  try {
    await deleteSemanticHotQuestion(id)
    MessagePlugin.success('已删除高频问题')
    await loadAll()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '删除失败')
  }
}

onMounted(loadAll)
</script>

<style scoped lang="less">
.semantic-panel { display: flex; flex-direction: column; gap: 14px; }
.panel {
  padding: 14px 16px;
  border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}
.panel-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  font-weight: 600;
  font-size: 14px;
  margin-bottom: 12px;
}
.head-actions { display: flex; align-items: center; gap: 8px; }
.sub-hint { font-size: 12px; font-weight: 400; color: #888; }
.test-bar { display: flex; gap: 8px; align-items: center; }
.preview-box { margin-top: 12px; padding: 10px 12px; border-radius: 6px; background: #f8fafc; border: 1px solid #e5e7eb; }
.preview-meta { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-bottom: 8px; }
.expanded-hint { font-size: 12px; color: #555; }
.constraint-pre {
  margin: 0;
  white-space: pre-wrap;
  word-break: break-word;
  font-size: 12px;
  line-height: 1.6;
  color: #1f2937;
}
.tpl-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); gap: 12px; }
.tpl-card { padding: 12px; border-radius: 6px; border: 1px solid #ececec; background: #fafafa; }
.tpl-head { display: flex; justify-content: space-between; align-items: center; margin-bottom: 6px; font-size: 13px; }
.tpl-sections { font-size: 12px; font-weight: 600; color: #0b57d0; margin-bottom: 6px; }
.tpl-spec { font-size: 12px; color: #444; line-height: 1.5; }
.tpl-forbid { margin-top: 6px; font-size: 12px; color: #c9353f; }
</style>
