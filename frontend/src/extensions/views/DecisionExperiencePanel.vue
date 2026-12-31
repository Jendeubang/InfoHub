<template>
  <div class="exp-panel">
    <!-- 顶部统计卡 -->
    <div class="stat-grid">
      <div class="stat-card">
        <div class="stat-label">累计沉淀经验</div>
        <div class="stat-value">{{ stats.total_count }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">有限排产经验</div>
        <div class="stat-value warn">{{ stats.finite_capacity_count }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">按订单需求排产</div>
        <div class="stat-value primary">{{ stats.order_driven_count }}</div>
      </div>
      <div class="stat-card">
        <div class="stat-label">成功方案 / 踩坑反例</div>
        <div class="stat-value">
          <span class="ok">{{ stats.success_count }}</span>
          <span class="sep">/</span>
          <span class="bad">{{ stats.pitfall_count }}</span>
        </div>
      </div>
    </div>

    <section class="panel">
      <div class="toolbar">
        <div class="filters">
          <t-select v-model="filters.scheduling_mode" size="small" style="width: 190px" clearable placeholder="全部排产/业务模式" @change="load">
            <t-option v-for="opt in DOMAIN_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
          </t-select>
          <t-select v-model="filters.outcome" size="small" style="width: 130px" clearable placeholder="成功/踩坑" @change="load">
            <t-option value="success" label="成功经验" />
            <t-option value="pitfall" label="踩坑反例" />
          </t-select>
          <t-input
            v-model="filters.keyword"
            size="small"
            style="width: 210px"
            clearable
            placeholder="搜索标题/动作/复盘"
            @enter="load"
            @clear="load"
          />
        </div>
        <div class="actions">
          <t-button size="small" variant="outline" @click="recallVisible = true">模拟双轨召回</t-button>
          <t-button size="small" theme="primary" @click="openRecordModal">录入经验卡</t-button>
        </div>
      </div>

      <t-table
        row-key="id"
        :data="items"
        :columns="columns"
        size="small"
        hover
        stripe
        :loading="loading"
        empty="暂无决策经验记录，可点击「录入经验卡」或通过 SCM 排产 OpenAPI / MCP 工具沉淀"
      >
        <template #scheduling_mode="{ row }">
          <t-tag size="small" variant="light" :theme="modeTheme(row.scheduling_mode)">
            {{ DOMAIN_LABEL_MAP[row.scheduling_mode] || row.scheduling_mode }}
          </t-tag>
        </template>
        <template #scenario_type="{ row }">
          <span>{{ SCENARIO_LABEL_MAP[row.scenario_type] || row.scenario_type }}</span>
        </template>
        <template #outcome="{ row }">
          <t-tag size="small" variant="light" :theme="row.outcome === 'success' ? 'success' : 'danger'">
            {{ row.outcome === 'success' ? '成功经验' : '踩坑反例' }}
          </t-tag>
        </template>
        <template #impact="{ row }">
          <span class="impact-text">{{ formatImpact(row.impact_metrics) }}</span>
        </template>
        <template #status="{ row }">
          <t-tag size="small" variant="light" :theme="row.status === 'published' ? 'success' : 'default'">
            {{ row.status === 'published' ? '生效中' : '已归档' }}
          </t-tag>
        </template>
        <template #op="{ row }">
          <t-link
            :theme="row.status === 'published' ? 'default' : 'primary'"
            @click="toggleStatus(row)"
          >
            {{ row.status === 'published' ? '归档' : '恢复' }}
          </t-link>
        </template>
      </t-table>
    </section>

    <!-- 录入经验卡弹窗 -->
    <t-dialog
      v-model:visible="recordVisible"
      header="录入人工确认决策经验卡"
      width="620px"
      :confirm-btn="{ content: '保存并生效', loading: saving }"
      @confirm="handleRecord"
    >
      <t-form :data="form" label-width="115px">
        <t-form-item label="经验标题" required>
          <t-input v-model="form.title" placeholder="如：注塑A线超载合并同色批次降低换模损耗" />
        </t-form-item>
        <t-form-item label="排产/业务模式" required>
          <t-select v-model="form.scheduling_mode">
            <t-option v-for="opt in DOMAIN_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
          </t-select>
        </t-form-item>
        <t-form-item label="细分场景">
          <t-select v-model="form.scenario_type">
            <t-option v-for="opt in SCENARIO_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
          </t-select>
        </t-form-item>
        <t-form-item label="经验结论" required>
          <t-radio-group v-model="form.outcome">
            <t-radio value="success">成功经验（可复用）</t-radio>
            <t-radio value="pitfall">踩坑反例（需规避）</t-radio>
          </t-radio-group>
        </t-form-item>
        <t-form-item label="异常与约束上下文">
          <t-textarea v-model="form.context_summary" :autosize="{ minRows: 2, maxRows: 4 }" placeholder="如：瓶颈2号机负载118%，客户A交期紧" />
        </t-form-item>
        <t-form-item label="实际采纳动作">
          <t-textarea v-model="form.action_taken" :autosize="{ minRows: 2, maxRows: 4 }" placeholder="如：合并同色号批次并加班4小时" />
        </t-form-item>
        <t-form-item label="复盘要点 / 规则">
          <t-textarea v-model="form.lesson_learned" :autosize="{ minRows: 2, maxRows: 4 }" placeholder="如：减少换模2次，交付零延期" />
        </t-form-item>
        <t-form-item label="标签">
          <t-input v-model="form.tagsText" placeholder="逗号分隔，如：瓶颈超载,换模优化" />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 双轨正反经验召回模拟器 -->
    <t-dialog v-model:visible="recallVisible" header="模拟排产 / 决策双轨正反经验召回" width="680px" :footer="false">
      <div class="recall-bar">
        <t-input v-model="recallForm.query" placeholder="输入异常描述，如：瓶颈机台超载怎么办 / 急单插单缺料" style="flex: 1" @enter="runRecall" />
        <t-select v-model="recallForm.scheduling_mode" style="width: 190px" clearable placeholder="限定排产模式">
          <t-option v-for="opt in DOMAIN_OPTIONS" :key="opt.value" :value="opt.value" :label="opt.label" />
        </t-select>
        <t-button theme="primary" :loading="recalling" @click="runRecall">双轨召回</t-button>
      </div>
      <pre v-if="recallResult" class="recall-pre">{{ recallResult.prompt_summary }}</pre>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  DOMAIN_LABEL_MAP,
  DOMAIN_OPTIONS,
  SCENARIO_LABEL_MAP,
  SCENARIO_OPTIONS,
  listDecisionExperiences,
  recallDecisionExperiences,
  recordDecisionExperience,
  updateDecisionExperienceStatus,
  type DecisionExperience,
  type ExperienceStats,
  type RecallResponse,
  type SemanticDomain,
} from '@/extensions/api/semantic-experience'

const loading = ref(false)
const items = ref<DecisionExperience[]>([])
const stats = ref<ExperienceStats>({
  total_count: 0,
  published_count: 0,
  finite_capacity_count: 0,
  order_driven_count: 0,
  cockpit_count: 0,
  success_count: 0,
  pitfall_count: 0,
})

const filters = reactive({
  scheduling_mode: '',
  outcome: '',
  keyword: '',
})

const recordVisible = ref(false)
const saving = ref(false)
const form = reactive({
  title: '',
  scheduling_mode: 'finite_capacity' as SemanticDomain,
  scenario_type: 'bottleneck_overload',
  outcome: 'success' as 'success' | 'pitfall',
  context_summary: '',
  action_taken: '',
  lesson_learned: '',
  tagsText: '',
})

const recallVisible = ref(false)
const recalling = ref(false)
const recallForm = reactive({ query: '瓶颈机台超载', scheduling_mode: 'finite_capacity' })
const recallResult = ref<RecallResponse | null>(null)

const columns = [
  { colKey: 'title', title: '经验标题', minWidth: 220, ellipsis: true },
  { colKey: 'scheduling_mode', title: '排产/业务模式', width: 115 },
  { colKey: 'scenario_type', title: '细分场景', width: 120 },
  { colKey: 'outcome', title: '正反结论', width: 95 },
  { colKey: 'lesson_learned', title: '复盘要点 / 避坑规则', minWidth: 240, ellipsis: true },
  { colKey: 'impact', title: '影响指标', width: 150, ellipsis: true },
  { colKey: 'status', title: '状态', width: 85 },
  { colKey: 'op', title: '操作', width: 70, fixed: 'right' as const },
]

function modeTheme(mode: string) {
  if (mode === 'finite_capacity') return 'warning'
  if (mode === 'order_driven') return 'primary'
  if (mode === 'cockpit') return 'success'
  return 'default'
}

function formatImpact(metrics?: Record<string, any>) {
  if (!metrics || !Object.keys(metrics).length) return '-'
  return Object.entries(metrics)
    .map(([k, v]) => `${k}:${v}`)
    .join(' · ')
}

async function load() {
  loading.value = true
  try {
    const res = await listDecisionExperiences({
      scheduling_mode: filters.scheduling_mode || undefined,
      outcome: filters.outcome || undefined,
      keyword: filters.keyword || undefined,
    })
    stats.value = res.stats
    items.value = res.items
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载决策经验库失败')
  } finally {
    loading.value = false
  }
}

function openRecordModal() {
  form.title = ''
  form.scheduling_mode = 'finite_capacity'
  form.scenario_type = 'bottleneck_overload'
  form.outcome = 'success'
  form.context_summary = ''
  form.action_taken = ''
  form.lesson_learned = ''
  form.tagsText = ''
  recordVisible.value = true
}

async function handleRecord() {
  if (!form.title.trim()) {
    MessagePlugin.warning('请填写经验标题')
    return
  }
  saving.value = true
  try {
    await recordDecisionExperience({
      title: form.title.trim(),
      scheduling_mode: form.scheduling_mode,
      scenario_type: form.scenario_type,
      outcome: form.outcome,
      context_summary: form.context_summary.trim(),
      action_taken: form.action_taken.trim(),
      lesson_learned: form.lesson_learned.trim(),
      tags: form.tagsText.split(/[,，]/).map((s) => s.trim()).filter(Boolean),
    })
    recordVisible.value = false
    MessagePlugin.success('已沉淀至决策经验循环库')
    await load()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '录入失败')
  } finally {
    saving.value = false
  }
}

async function toggleStatus(row: DecisionExperience) {
  const next = row.status === 'published' ? 'archived' : 'published'
  try {
    await updateDecisionExperienceStatus(row.id, next)
    MessagePlugin.success(next === 'archived' ? '已归档' : '已恢复生效')
    await load()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '更新状态失败')
  }
}

async function runRecall() {
  recalling.value = true
  try {
    recallResult.value = await recallDecisionExperiences({
      query: recallForm.query.trim(),
      scheduling_mode: recallForm.scheduling_mode || undefined,
    })
  } catch (e: any) {
    MessagePlugin.error(e?.message || '召回测试失败')
  } finally {
    recalling.value = false
  }
}

onMounted(load)
</script>

<style scoped lang="less">
.exp-panel { display: flex; flex-direction: column; gap: 14px; }
.stat-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 12px; }
.stat-card {
  padding: 14px 16px;
  border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}
.stat-label { font-size: 12px; color: #666; }
.stat-value { font-size: 24px; font-weight: 700; margin-top: 6px; }
.stat-value.warn { color: #e37318; }
.stat-value.primary { color: #0b57d0; }
.ok { color: #07c05f; }
.bad { color: #d54941; }
.sep { margin: 0 6px; color: #bbb; font-weight: 400; }
.panel {
  padding: 14px 16px;
  border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}
.toolbar { display: flex; justify-content: space-between; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 12px; }
.filters, .actions { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.impact-text { font-size: 12px; color: #555; }
.recall-bar { display: flex; gap: 8px; margin-bottom: 12px; }
.recall-pre {
  margin: 0;
  padding: 12px;
  border-radius: 6px;
  background: #f8fafc;
  border: 1px solid #e5e7eb;
  white-space: pre-wrap;
  word-break: break-word;
  font-size: 12px;
  line-height: 1.6;
}
</style>
