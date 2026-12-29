<template>
  <div class="eval-center">
    <t-alert theme="info" class="eval-intro">
      支持 <strong>真实混合向量检索（本地向量模型如 bge-small-zh-v1.5 + 关键词）</strong> 与 <strong>离线快速词法评测</strong> 双模式（均零外部 LLM 费用）：不仅检验精确制度匹配，还能直接量化同义词/口语化提问的语义召回率、MRR 排序质量、关键证据命中率与拒答防幻觉能力，并支持回归对比与导出《上线验收报告》。
    </t-alert>

    <!-- 顶部题库操作栏 -->
    <div class="eval-toolbar">
      <t-select
        v-model="selectedSuiteId"
        :loading="loadingSuites"
        placeholder="选择金标准评测题库"
        style="width: 260px"
        @change="onSuiteChange"
      >
        <t-option
          v-for="s in suites"
          :key="s.id"
          :value="s.id"
          :label="`${s.name}（${s.cases.length} 题）`"
        />
      </t-select>

      <t-select v-model="evalMode" style="width: 235px">
        <t-option value="hybrid" label="真实混合向量检索（语义 + 关键词）" />
        <t-option value="lexical" label="离线快速词法评测（字面匹配）" />
      </t-select>

      <t-input
        v-model="runTagLabel"
        placeholder="本次版本标签（如：v0.1.7-上线验收）"
        style="width: 210px"
      />

      <t-button theme="primary" :loading="running" :disabled="!selectedSuiteId" @click="handleRun">
        一键跑批评测
      </t-button>
      <t-button variant="outline" :loading="generating" @click="handleAutoGenerate">
        从知识库自动生成题库
      </t-button>
      <t-button variant="outline" @click="openEditor(null)">新建 / 导入题库</t-button>
      <t-button v-if="currentSuite" variant="text" theme="primary" @click="openEditor(currentSuite)">编辑题库</t-button>
      <t-button v-if="activeRun" variant="outline" theme="success" @click="exportAcceptanceReport">
        导出验收报告 (.md)
      </t-button>
    </div>

    <!-- 定时自动回归策略卡片 -->
    <div v-if="selectedSuiteId" class="schedule-card">
      <div class="schedule-head">
        <div class="schedule-title">
          <span>定时自动回归策略</span>
          <t-tag
            size="small"
            variant="light"
            :theme="scheduleStatusTheme(currentSchedule?.last_status)"
          >
            {{ scheduleStatusLabel(currentSchedule?.last_status) }}
          </t-tag>
          <span v-if="currentSchedule?.last_run_at" class="muted">
            上次：{{ fmtTime(currentSchedule.last_run_at) }}
          </span>
          <span v-if="currentSchedule?.enabled && currentSchedule?.next_run_at" class="muted">
            下次：{{ fmtTime(currentSchedule.next_run_at) }}
          </span>
        </div>
        <div class="schedule-actions">
          <t-button size="small" variant="outline" :loading="savingSchedule" @click="handleSaveSchedule">
            保存策略
          </t-button>
          <t-button
            v-if="currentSchedule"
            size="small"
            theme="primary"
            variant="outline"
            :loading="triggeringSchedule"
            @click="handleTriggerSchedule"
          >
            立即演练一次
          </t-button>
        </div>
      </div>
      <div class="schedule-row">
        <label class="sched-field">
          <span>启用定时回归</span>
          <t-switch v-model="schedForm.enabled" size="small" />
        </label>
        <label class="sched-field">
          <span>回归周期</span>
          <t-select v-model="schedForm.interval_hours" size="small" style="width: 120px">
            <t-option :value="24" label="每 24 小时" />
            <t-option :value="72" label="每 3 天" />
            <t-option :value="168" label="每周" />
          </t-select>
        </label>
        <label class="sched-field">
          <span>模式</span>
          <t-select v-model="schedForm.mode" size="small" style="width: 140px">
            <t-option value="hybrid" label="混合向量检索" />
            <t-option value="lexical" label="离线快速词法" />
          </t-select>
        </label>
        <label class="sched-field">
          <span>通过率红线(%)</span>
          <t-input-number v-model="schedForm.min_pass_pct" size="small" :min="0" :max="100" :step="5" style="width: 110px" />
        </label>
        <label class="sched-field">
          <span>退化企微告警</span>
          <t-switch v-model="schedForm.notify_on_regression" size="small" />
        </label>
      </div>
      <div v-if="currentSchedule?.last_summary" class="sched-summary">
        最近摘要：{{ currentSchedule.last_summary }}
      </div>
    </div>

    <!-- 最新评测成绩与回归对比 -->
    <template v-if="activeRun">
      <t-alert
        v-if="activeRun.delta?.regression_detected"
        theme="error"
        :message="`检测到指标回退（对比基线「${activeRun.delta.baseline_label}」）：通过率 ${fmtDelta(activeRun.delta.pass_rate_delta)}，召回率 ${fmtDelta(activeRun.delta.recall_delta)}，建议核查近期文档变更或分段策略。`"
      />
      <t-alert
        v-else-if="activeRun.delta"
        theme="success"
        :message="`回归通过（对比基线「${activeRun.delta.baseline_label}」）：通过率 ${fmtDelta(activeRun.delta.pass_rate_delta)}，召回率 ${fmtDelta(activeRun.delta.recall_delta)}，无准确率回退。`"
      />

      <div class="kpi-grid">
        <div class="kpi-box">
          <div class="kpi-label">综合通过率</div>
          <div class="kpi-val" :class="rateClass(activeRun.pass_rate)">{{ fmtPct(activeRun.pass_rate) }}</div>
          <div class="kpi-sub">{{ activeRun.passed_cases }} / {{ activeRun.total_cases }} 题通过</div>
        </div>
        <div class="kpi-box">
          <div class="kpi-label">文档召回率 (Recall@5)</div>
          <div class="kpi-val" :class="rateClass(activeRun.recall_rate)">{{ fmtPct(activeRun.recall_rate) }}</div>
          <div class="kpi-sub">期望证据文档进入 Top-5</div>
        </div>
        <div class="kpi-box">
          <div class="kpi-label">排序质量 (MRR)</div>
          <div class="kpi-val">{{ Number(activeRun.mrr || 0).toFixed(3) }}</div>
          <div class="kpi-sub">越接近 1.0 首位命中越准</div>
        </div>
        <div class="kpi-box">
          <div class="kpi-label">关键证据命中率</div>
          <div class="kpi-val" :class="rateClass(activeRun.citation_hit_rate)">{{ fmtPct(activeRun.citation_hit_rate) }}</div>
          <div class="kpi-sub">标准答案要点在召回片段覆盖率</div>
        </div>
        <div class="kpi-box">
          <div class="kpi-label">无答案拒答准确率</div>
          <div class="kpi-val" :class="rateClass(activeRun.refusal_accuracy)">{{ fmtPct(activeRun.refusal_accuracy) }}</div>
          <div class="kpi-sub">平均耗时 {{ activeRun.avg_latency_ms }} ms/题</div>
        </div>
      </div>

      <!-- 逐题验收明细 -->
      <div class="block">
        <div class="block-head">
          <span class="head-with-tag">
            逐题评测明细 · {{ activeRun.tag_label }}
            <t-tag size="small" variant="light" :theme="activeRun.mode === 'hybrid' ? 'success' : 'default'">
              {{ evalModeLabel(activeRun.mode) }}
            </t-tag>
          </span>
          <span class="muted">评测时间：{{ fmtTime(activeRun.created_at) }}</span>
        </div>
        <t-table
          row-key="case_id"
          :data="activeRun.results || []"
          :columns="resultColumns"
          size="small"
          hover
          stripe
        >
          <template #type="{ row }">
            <t-tag size="small" variant="light" :theme="row.expect_refusal ? 'warning' : 'primary'">
              {{ row.expect_refusal ? '拒答校验' : '正向召回' }}
            </t-tag>
          </template>
          <template #passed="{ row }">
            <t-tag size="small" variant="light" :theme="row.passed ? 'success' : 'danger'">
              {{ row.passed ? '通过' : '未通过' }}
            </t-tag>
          </template>
          <template #evidence="{ row }">
            <div v-if="row.matched_docs?.length || row.top_score" class="doc-tags">
              <t-tag v-if="row.top_score" size="small" variant="light" :theme="row.passed ? 'success' : 'warning'">
                Top1 相关分 {{ Number(row.top_score).toFixed(3) }}
              </t-tag>
              <t-tag v-for="d in (row.matched_docs || []).slice(0, 3)" :key="d" size="small" variant="outline">{{ d }}</t-tag>
            </div>
            <div v-if="row.top_snippet" class="snippet">{{ row.top_snippet }}</div>
            <div v-if="row.failure_reason" class="fail-reason">{{ row.failure_reason }}</div>
            <div v-if="row.blocked_expired_hits" class="expired-note">
              已自动拦截 {{ row.blocked_expired_hits }} 条已过期/非生效文档命中
            </div>
          </template>
        </t-table>
      </div>
    </template>

    <div v-else class="empty-box">
      暂无评测记录。点击上方 <strong>「从知识库自动生成题库」</strong>，再点 <strong>「一键跑批评测」</strong>，3 秒生成首份量化验收成绩单！
    </div>

    <!-- 历史回归趋势列表 -->
    <div v-if="runs.length > 0" class="block">
      <div class="block-head">
        <span>历史版本回归记录（点击切换查看明细）</span>
      </div>
      <t-table
        row-key="id"
        :data="runs"
        :columns="runColumns"
        size="small"
        hover
        stripe
      >
        <template #mode="{ row }">
          <t-tag size="small" variant="light" :theme="row.mode === 'hybrid' ? 'success' : 'default'">
            {{ row.mode === 'hybrid' ? '混合向量' : '离线词法' }}
          </t-tag>
        </template>
        <template #pass_rate="{ row }">{{ fmtPct(row.pass_rate) }}</template>
        <template #recall_rate="{ row }">{{ fmtPct(row.recall_rate) }}</template>
        <template #citation_hit_rate="{ row }">{{ fmtPct(row.citation_hit_rate) }}</template>
        <template #refusal_accuracy="{ row }">{{ fmtPct(row.refusal_accuracy) }}</template>
        <template #delta="{ row }">
          <t-tag v-if="!row.delta" size="small" variant="light" theme="default">基线</t-tag>
          <t-tag v-else-if="row.delta.regression_detected" size="small" variant="light" theme="danger">
            回退 {{ fmtDelta(row.delta.pass_rate_delta) }}
          </t-tag>
          <t-tag v-else size="small" variant="light" theme="success">
            稳定 {{ fmtDelta(row.delta.pass_rate_delta) }}
          </t-tag>
        </template>
        <template #created_at="{ row }">{{ fmtTime(row.created_at) }}</template>
        <template #op="{ row }">
          <t-link theme="primary" @click="selectRun(row.id)">查看明细</t-link>
        </template>
      </t-table>
    </div>

    <!-- 新建/编辑/批量导入题库弹窗 -->
    <t-dialog
      v-model:visible="editorVisible"
      :header="editorForm.id ? '编辑金标准题库' : '新建 / 批量导入金标准题库'"
      width="720px"
      :confirm-btn="{ content: '保存题库', loading: savingSuite }"
      @confirm="handleSaveSuite"
    >
      <t-form :data="editorForm" label-width="100px">
        <t-form-item label="题库名称" required>
          <t-input v-model="editorForm.name" placeholder="例如：制造业售后排障验收题库" />
        </t-form-item>
        <t-form-item label="说明">
          <t-input v-model="editorForm.description" placeholder="说明适用部门或验收目标" />
        </t-form-item>
        <t-form-item label="批量导入题目" help="每行一题，用英文 | 或 Tab（直接从 Excel 复制）分隔：问题 | 期望文档名 | 期望关键词(逗号分隔) | 是否拒答(0或1)">
          <t-textarea
            v-model="editorCasesText"
            :autosize="{ minRows: 8, maxRows: 14 }"
            placeholder="2026差旅报销住宿上限是多少？ | 差旅报销制度 | 600,120 | 0&#10;火星基地股权激励怎么分？ | | | 1"
          />
        </t-form-item>
      </t-form>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  autoGenerateEvalSuite,
  getEvalRun,
  listEvalRuns,
  listEvalSchedules,
  listEvalSuites,
  runEvalSuite,
  saveEvalSuite,
  triggerEvalSchedule,
  upsertEvalSchedule,
  type EvalCase,
  type EvalMode,
  type EvalRegressionSchedule,
  type EvalRun,
  type EvalSuite,
} from '@/extensions/api/observability'

const suites = ref<EvalSuite[]>([])
const schedules = ref<EvalRegressionSchedule[]>([])
const selectedSuiteId = ref('')
const evalMode = ref<EvalMode>('hybrid')
const loadingSuites = ref(false)
const generating = ref(false)
const running = ref(false)
const savingSchedule = ref(false)
const triggeringSchedule = ref(false)
const runTagLabel = ref('')
const runs = ref<EvalRun[]>([])
const activeRun = ref<EvalRun | null>(null)
const schedForm = reactive<{
  enabled: boolean
  mode: EvalMode
  interval_hours: number
  min_pass_pct: number
  notify_on_regression: boolean
}>({
  enabled: false,
  mode: 'hybrid',
  interval_hours: 168,
  min_pass_pct: 80,
  notify_on_regression: true,
})

const currentSchedule = computed(() =>
  schedules.value.find((s) => s.suite_id === selectedSuiteId.value) || null,
)

const editorVisible = ref(false)
const savingSuite = ref(false)
const editorForm = reactive({ id: '', name: '', description: '' })
const editorCasesText = ref('')

const currentSuite = computed(() => suites.value.find((s) => s.id === selectedSuiteId.value) || null)

const resultColumns = [
  { colKey: 'case_id', title: '编号', width: 70 },
  { colKey: 'type', title: '类型', width: 95 },
  { colKey: 'question', title: '评测问题', width: 250 },
  { colKey: 'passed', title: '结论', width: 85 },
  { colKey: 'evidence', title: '实际召回文档 / 证据片段 / 拦截说明', minWidth: 320 },
]

const runColumns = [
  { colKey: 'tag_label', title: '版本标签', width: 155 },
  { colKey: 'mode', title: '评测模式', width: 95 },
  { colKey: 'suite_name', title: '题库', width: 170, ellipsis: true },
  { colKey: 'pass_rate', title: '通过率', width: 80 },
  { colKey: 'recall_rate', title: '召回率', width: 80 },
  { colKey: 'citation_hit_rate', title: '证据命中', width: 85 },
  { colKey: 'refusal_accuracy', title: '拒答准确', width: 85 },
  { colKey: 'delta', title: '回归对比', width: 110 },
  { colKey: 'created_at', title: '时间', width: 150 },
  { colKey: 'op', title: '操作', width: 80, fixed: 'right' as const },
]

function evalModeLabel(mode?: EvalMode | string) {
  return mode === 'hybrid' ? '真实混合向量检索（语义 + 关键词）' : '离线快速词法评测'
}

function fmtPct(v?: number) {
  return `${(Number(v || 0) * 100).toFixed(1)}%`
}

function fmtDelta(v?: number) {
  const n = Number(v || 0)
  const p = (n * 100).toFixed(1)
  return n >= 0 ? `+${p}%` : `${p}%`
}

function rateClass(v: number) {
  if (v >= 0.85) return 'val-good'
  if (v >= 0.65) return 'val-warn'
  return 'val-bad'
}

function fmtTime(iso: string) {
  if (!iso) return ''
  try {
    return new Date(iso).toLocaleString('zh-CN', { hour12: false })
  } catch {
    return iso
  }
}

function scheduleStatusTheme(status?: string) {
  if (status === 'passed') return 'success'
  if (status === 'regressed' || status === 'error') return 'danger'
  return 'default'
}

function scheduleStatusLabel(status?: string) {
  switch (status) {
    case 'passed': return '上次通过'
    case 'regressed': return '检测到退化'
    case 'error': return '执行异常'
    default: return '尚未定时执行'
  }
}

function syncScheduleForm() {
  const s = currentSchedule.value
  if (s) {
    schedForm.enabled = s.enabled
    schedForm.mode = s.mode === 'lexical' ? 'lexical' : 'hybrid'
    schedForm.interval_hours = s.interval_hours || 168
    schedForm.min_pass_pct = Math.round((s.min_pass_rate ?? 0.8) * 100)
    schedForm.notify_on_regression = s.notify_on_regression !== false
  } else {
    schedForm.enabled = false
    schedForm.mode = evalMode.value
    schedForm.interval_hours = 168
    schedForm.min_pass_pct = 80
    schedForm.notify_on_regression = true
  }
}

async function loadSchedules() {
  try {
    schedules.value = await listEvalSchedules()
  } catch {
    schedules.value = []
  }
  syncScheduleForm()
}

async function handleSaveSchedule() {
  if (!selectedSuiteId.value) return
  savingSchedule.value = true
  try {
    const saved = await upsertEvalSchedule({
      suite_id: selectedSuiteId.value,
      enabled: schedForm.enabled,
      mode: schedForm.mode,
      interval_hours: schedForm.interval_hours,
      min_pass_rate: Math.max(0, Math.min(1, schedForm.min_pass_pct / 100)),
      notify_on_regression: schedForm.notify_on_regression,
    })
    const idx = schedules.value.findIndex((x) => x.suite_id === saved.suite_id)
    if (idx >= 0) schedules.value[idx] = saved
    else schedules.value.unshift(saved)
    syncScheduleForm()
    MessagePlugin.success(saved.enabled ? '已保存并启用定时回归策略' : '已保存策略（当前未启用自动触发）')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存定时回归策略失败')
  } finally {
    savingSchedule.value = false
  }
}

async function handleTriggerSchedule() {
  if (!currentSchedule.value) return
  triggeringSchedule.value = true
  try {
    const result = await triggerEvalSchedule(currentSchedule.value.id)
    if (result?.run) activeRun.value = result.run
    await loadSchedules()
    runs.value = await listEvalRuns(selectedSuiteId.value)
    if (result?.regressed) {
      MessagePlugin.warning('演练完成：检测到指标退化或低于红线，请核查失败明细')
    } else {
      MessagePlugin.success('演练完成：回归指标稳定通过')
    }
  } catch (e: any) {
    MessagePlugin.error(e?.message || '立即演练失败')
  } finally {
    triggeringSchedule.value = false
  }
}

async function loadSuites() {
  loadingSuites.value = true
  try {
    suites.value = await listEvalSuites()
    if (!selectedSuiteId.value && suites.value.length > 0) {
      selectedSuiteId.value = suites.value[0].id
    }
    await Promise.all([loadRuns(), loadSchedules()])
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载评测题库失败')
  } finally {
    loadingSuites.value = false
  }
}

async function loadRuns() {
  try {
    runs.value = await listEvalRuns(selectedSuiteId.value || undefined)
    if (runs.value.length > 0) {
      activeRun.value = await getEvalRun(runs.value[0].id)
    } else {
      activeRun.value = null
    }
  } catch {
    runs.value = []
  }
}

async function onSuiteChange() {
  syncScheduleForm()
  await loadRuns()
}

async function selectRun(id: string) {
  try {
    activeRun.value = await getEvalRun(id)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载评测明细失败')
  }
}

async function handleAutoGenerate() {
  generating.value = true
  try {
    const created = await autoGenerateEvalSuite()
    MessagePlugin.success(`已自动生成「${created.name}」（共 ${created.cases.length} 题）`)
    await loadSuites()
    selectedSuiteId.value = created.id
    await loadRuns()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '自动生成题库失败')
  } finally {
    generating.value = false
  }
}

async function handleRun() {
  if (!selectedSuiteId.value) return
  running.value = true
  try {
    const res = await runEvalSuite(selectedSuiteId.value, runTagLabel.value.trim(), evalMode.value)
    activeRun.value = res
    runTagLabel.value = ''
    runs.value = await listEvalRuns(selectedSuiteId.value)
    MessagePlugin.success(`评测完成（${evalModeLabel(res.mode)}）：综合通过率 ${fmtPct(res.pass_rate)}，召回率 ${fmtPct(res.recall_rate)}`)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '执行评测失败')
  } finally {
    running.value = false
  }
}

function openEditor(suite: EvalSuite | null) {
  editorForm.id = suite?.id || ''
  editorForm.name = suite?.name || ''
  editorForm.description = suite?.description || ''
  if (suite?.cases?.length) {
    editorCasesText.value = suite.cases
      .map((c) => `${c.question} | ${c.expected_doc || ''} | ${(c.expected_keywords || []).join(',')} | ${c.expect_refusal ? '1' : '0'}`)
      .join('\n')
  } else {
    editorCasesText.value = ''
  }
  editorVisible.value = true
}

function parseCasesText(raw: string): EvalCase[] {
  const lines = raw.split(/\r?\n/).map((l) => l.trim()).filter(Boolean)
  const out: EvalCase[] = []
  lines.forEach((line, idx) => {
    const parts = line.includes('|') ? line.split('|') : line.split('\t')
    const q = (parts[0] || '').trim()
    if (!q) return
    const doc = (parts[1] || '').trim()
    const kws = (parts[2] || '')
      .split(/[,，]/)
      .map((s) => s.trim())
      .filter(Boolean)
    const refusal = ['1', 'true', '是', '拒答'].includes((parts[3] || '').trim().toLowerCase())
    out.push({
      id: `Q${String(idx + 1).padStart(2, '0')}`,
      question: q,
      expected_doc: doc,
      expected_keywords: kws,
      expect_refusal: refusal,
      category: refusal ? '拒答防幻觉' : '正向召回',
    })
  })
  return out
}

async function handleSaveSuite() {
  if (!editorForm.name.trim()) {
    MessagePlugin.warning('请填写题库名称')
    return
  }
  const cases = parseCasesText(editorCasesText.value)
  if (cases.length === 0) {
    MessagePlugin.warning('请至少输入 1 道评测题目')
    return
  }
  savingSuite.value = true
  try {
    const saved = await saveEvalSuite({
      id: editorForm.id || undefined,
      name: editorForm.name.trim(),
      description: editorForm.description.trim(),
      cases,
    })
    editorVisible.value = false
    MessagePlugin.success(`已保存题库「${saved.name}」（${saved.cases.length} 题）`)
    await loadSuites()
    selectedSuiteId.value = saved.id
    await loadRuns()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存题库失败')
  } finally {
    savingSuite.value = false
  }
}

function exportAcceptanceReport() {
  const r = activeRun.value
  if (!r) return
  const lines = [
    '# 企业知识中台 — AI 准确率与回归上线验收报告',
    '',
    `- **评测题库**：${r.suite_name}`,
    `- **评测模式**：${evalModeLabel(r.mode)}`,
    `- **版本标签**：${r.tag_label}`,
    `- **评测时间**：${fmtTime(r.created_at)}`,
    `- **核心验收指标**：综合通过率 **${fmtPct(r.pass_rate)}**（${r.passed_cases}/${r.total_cases}）｜文档召回率 Recall@5 **${fmtPct(r.recall_rate)}**｜排序质量 MRR **${r.mrr.toFixed(3)}**｜关键证据命中率 **${fmtPct(r.citation_hit_rate)}**｜无答案拒答准确率 **${fmtPct(r.refusal_accuracy)}**｜平均检索耗时 **${r.avg_latency_ms} ms**`,
  ]
  if (r.delta) {
    lines.push(`- **回归对比（基线：${r.delta.baseline_label}）**：通过率 ${fmtDelta(r.delta.pass_rate_delta)}｜召回率 ${fmtDelta(r.delta.recall_delta)}｜是否发生回退：${r.delta.regression_detected ? '是（需排查）' : '否（验收通过）'}`)
  }
  lines.push('', '## 逐题验收明细', '', '| 编号 | 类型 | 问题 | 结论 | 命中文档 / 失败原因 |', '| :--- | :--- | :--- | :--- | :--- |')
  for (const c of r.results || []) {
    const detail = c.passed
      ? (c.expect_refusal ? '已正确拒答（零幻觉）' : `命中：${(c.matched_docs || []).join('、')}`)
      : (c.failure_reason || '未通过')
    lines.push(`| ${c.case_id} | ${c.expect_refusal ? '拒答校验' : '正向召回'} | ${c.question.replace(/\|/g, '/')} | ${c.passed ? '通过' : '未通过'} | ${detail.replace(/\|/g, '/')} |`)
  }
  const blob = new Blob([lines.join('\n')], { type: 'text/markdown;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `InfoHub-上线验收报告-${r.tag_label.replace(/[\\/:*?"<>|]/g, '-')}.md`
  a.click()
  URL.revokeObjectURL(url)
  MessagePlugin.success('已导出上线验收报告')
}

onMounted(loadSuites)
</script>

<style scoped lang="less">
.eval-center {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.eval-toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}

.schedule-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px 16px;
  border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}

.schedule-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
}

.schedule-title {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  font-weight: 600;
}

.schedule-actions {
  display: inline-flex;
  gap: 8px;
}

.schedule-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 16px;
}

.sched-field {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--td-text-color-secondary, #666);
}

.sched-summary {
  font-size: 12px;
  color: var(--td-text-color-secondary, #666);
  padding-top: 6px;
  border-top: 1px dashed var(--td-component-stroke, #e7e7e7);
}

.kpi-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 12px;
}

.kpi-box {
  padding: 14px 16px;
  border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}

.kpi-label { font-size: 12px; color: var(--td-text-color-secondary, #666); }
.kpi-val { font-size: 24px; font-weight: 700; margin: 4px 0; }
.kpi-sub { font-size: 11px; color: var(--td-text-color-secondary, #888); }
.val-good { color: #07c05f; }
.val-warn { color: #e37318; }
.val-bad { color: #d54941; }

.block {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.block-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: 14px;
  font-weight: 600;
}

.head-with-tag {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.muted { font-size: 12px; font-weight: 400; color: #888; }
.doc-tags { display: flex; flex-wrap: wrap; gap: 4px; margin-bottom: 4px; }
.snippet { font-size: 12px; color: #555; line-height: 1.45; }
.fail-reason { font-size: 12px; color: #d54941; margin-top: 2px; }
.expired-note { font-size: 11px; color: #e37318; margin-top: 2px; }
.empty-box { padding: 36px 16px; text-align: center; color: #666; background: #fafafa; border-radius: 8px; border: 1px dashed #ddd; }

@media (max-width: 1100px) {
  .kpi-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
}
</style>
