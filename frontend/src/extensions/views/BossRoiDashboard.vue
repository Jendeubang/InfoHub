<template>
  <div class="roi-board">
    <div class="roi-toolbar">
      <t-radio-group v-model="days" variant="default-filled" size="small" @change="loadROI">
        <t-radio-button :value="7">近 7 天</t-radio-button>
        <t-radio-button :value="30">近 30 天</t-radio-button>
        <t-radio-button :value="90">近 90 天</t-radio-button>
      </t-radio-group>
      <t-button size="small" variant="outline" :loading="loading" @click="loadROI">刷新经营数据</t-button>
      <span v-if="data" class="roi-time">口径说明：自助工时按每次问答节省 6 分钟折算 · 更新于 {{ fmtTime(data.generated_at) }}</span>
    </div>

    <div v-if="data" class="roi-kpis">
      <div class="kpi-card">
        <div class="kpi-label">自助问答与节省工时（近 {{ data.kpi.days }} 天）</div>
        <div class="kpi-main">{{ data.kpi.total_questions }} <span class="unit">次</span></div>
        <div class="kpi-sub">
          活跃员工 {{ data.kpi.active_users }} 人 · 约节省 <strong>{{ data.kpi.estimated_saved_hours }} 小时</strong>人工答疑
        </div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label">自助解决率 / 盲区闭环率</div>
        <div class="kpi-main ok">{{ fmtPct(data.kpi.self_service_rate) }}</div>
        <div class="kpi-sub">
          <template v-if="data.kpi.feedback_total > 0">
            盲区闭环 {{ data.kpi.feedback_resolved }}/{{ data.kpi.feedback_total }}（{{ fmtPct(data.kpi.gap_closure_rate) }}）
          </template>
          <template v-else>
            暂无待闭环负反馈盲区
          </template>
        </div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label">知识资产健康度</div>
        <div class="kpi-main">{{ data.kpi.retrievable_docs }} <span class="unit">/ {{ data.kpi.total_docs }} 篇生效</span></div>
        <div class="kpi-sub">
          已退出检索 <strong class="danger">{{ data.kpi.blocked_expired_docs }}</strong> · 临期 {{ data.kpi.expiring_30d_docs }} · 同步乐享 {{ data.kpi.lexiang_synced_docs }}
        </div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label">最新上线验收准确率</div>
        <div class="kpi-main" :class="data.kpi.has_eval_run ? 'ok' : 'muted'">
          {{ data.kpi.has_eval_run ? fmtPct(data.kpi.latest_eval_pass_rate) : '待评测' }}
        </div>
        <div class="kpi-sub">
          {{ data.kpi.has_eval_run ? `文档召回率 ${fmtPct(data.kpi.latest_eval_recall_rate)}` : '前往「准确率评测与验收中心」跑批' }}
        </div>
      </div>
    </div>

    <!-- 各部门活跃度与月度 Token 预算预警 -->
    <div class="panel">
      <div class="panel-head">
        <span>各部门活跃度与月度 Token 预算预警</span>
        <span class="sub-hint">本月累计消耗 {{ formatNum(data?.kpi.monthly_tokens ?? data?.kpi.total_tokens ?? 0) }} Tokens · 估算成本 ¥ {{ Number(data?.kpi.monthly_cost_cny ?? data?.kpi.total_cost_cny ?? 0).toFixed(4) }}</span>
      </div>
      <t-table
        row-key="dept_id"
        :data="data?.dept_stats || []"
        :columns="deptColumns"
        :loading="loading"
        size="small"
        hover
        stripe
        empty="暂无同步的企微部门数据"
      >
        <template #monthly_tokens="{ row }">{{ formatNum(row.monthly_tokens) }}</template>
        <template #monthly_token_limit="{ row }">
          {{ row.monthly_token_limit > 0 ? formatNum(row.monthly_token_limit) : '不限' }}
        </template>
        <template #usage="{ row }">
          <t-tag v-if="row.budget_status === 'unlimited'" size="small" variant="light" theme="default">未设上限</t-tag>
          <div v-else class="usage-cell">
            <t-progress
              :percentage="Math.min(row.usage_percent, 100)"
              :status="row.budget_status === 'exceeded' ? 'error' : (row.budget_status === 'warn' ? 'warning' : 'success')"
              size="small"
              style="width: 110px"
            />
            <t-tag
              size="small"
              variant="light"
              :theme="row.budget_status === 'exceeded' ? 'danger' : (row.budget_status === 'warn' ? 'warning' : 'success')"
            >
              {{ budgetLabel(row.budget_status) }}
            </t-tag>
          </div>
        </template>
        <template #op="{ row }">
          <t-link theme="primary" @click="openBudgetDialog(row)">设置预算</t-link>
        </template>
      </t-table>
    </div>

    <!-- 底部双栏待办：知识盲区 + 临期/已退出检索文档 -->
    <div class="bottom-grid">
      <div class="panel">
        <div class="panel-head">
          <span>待处理知识盲区（员工点踩 / 纠偏）</span>
          <t-button size="small" variant="text" theme="primary" @click="goToFeedbackGaps">去处理</t-button>
        </div>
        <div v-if="!data?.recent_gaps?.length" class="empty-tip">当前无待处理知识盲区，运行良好。</div>
        <div v-else class="list-rows">
          <div v-for="g in data.recent_gaps" :key="g.id" class="list-item list-item--action">
            <div class="item-body">
              <div class="item-title">{{ g.query_text }}</div>
              <div class="item-meta">{{ g.user_name || '员工' }} · {{ fmtTime(g.created_at) }}</div>
            </div>
            <t-button size="small" variant="outline" theme="primary" @click="goToFeedbackGaps">去处理</t-button>
          </div>
        </div>
      </div>

      <div class="panel">
        <div class="panel-head">
          <span>文档治理待办（已自动退出检索 / 30 天内临期）</span>
          <div class="head-actions">
            <span v-if="data?.kpi.unowned_docs" class="sub-hint">未指定知识 Owner：{{ data.kpi.unowned_docs }} 篇</span>
            <t-button size="small" variant="text" theme="primary" @click="goToDocGovernance">去处理</t-button>
          </div>
        </div>
        <div v-if="!data?.doc_alerts?.length" class="empty-tip">所有已纳管受控文档均在有效期内。</div>
        <div v-else class="list-rows">
          <div v-for="d in data.doc_alerts" :key="d.knowledge_id" class="list-item list-item--action">
            <div class="item-body">
              <div class="item-head">
                <span class="item-title">{{ d.title || d.doc_no }}</span>
                <t-tag size="small" variant="light" :theme="d.alert_type === 'expired' ? 'danger' : 'warning'">
                  {{ d.alert_label }}
                </t-tag>
              </div>
              <div class="item-meta">
                知识 Owner：{{ d.owner_name || '未指派（请去文档治理指派责任人）' }}
                <span v-if="d.effective_to"> · 失效日 {{ d.effective_to }}</span>
              </div>
            </div>
            <t-button size="small" variant="outline" theme="primary" @click="goToDocGovernance">去处理</t-button>
          </div>
        </div>
      </div>
    </div>

    <!-- 部门月度预算弹窗 -->
    <t-dialog
      v-model:visible="budgetVisible"
      :header="`设置部门月度预算 · ${budgetForm.deptName}`"
      :confirm-btn="{ content: '保存预算', loading: savingBudget }"
      @confirm="handleSaveBudget"
    >
      <t-form :data="budgetForm" label-width="140px">
        <t-form-item label="月度 Token 上限" help="设为 0 表示不限制；达到 80% 橙灯预警，达到 100% 红灯告警">
          <t-input-number v-model="budgetForm.monthly_token_limit" :min="0" :step="100000" style="width: 240px" />
        </t-form-item>
        <t-form-item label="月度费用上限 (¥)" help="设为 0 表示不限制">
          <t-input-number v-model="budgetForm.monthly_cost_limit_cny" :min="0" :step="10" :decimal-places="2" style="width: 240px" />
        </t-form-item>
      </t-form>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  getROIOverview,
  upsertDeptBudget,
  type DeptBudgetStat,
  type ROIOverviewResponse,
} from '@/extensions/api/observability'

const router = useRouter()
const emit = defineEmits<{
  (e: 'go-tab', tab: string): void
}>()

const days = ref(30)
const loading = ref(false)
const data = ref<ROIOverviewResponse | null>(null)

const budgetVisible = ref(false)
const savingBudget = ref(false)
const budgetForm = reactive({
  dept_id: 0,
  deptName: '',
  monthly_token_limit: 0,
  monthly_cost_limit_cny: 0,
})

const deptColumns = [
  { colKey: 'dept_name', title: '企微部门', width: 170 },
  { colKey: 'member_count', title: '在职人数', width: 95 },
  { colKey: 'active_askers', title: '活跃人数', width: 95 },
  { colKey: 'questions', title: '本月问答', width: 95 },
  { colKey: 'monthly_tokens', title: '本月 Token', width: 120 },
  { colKey: 'monthly_token_limit', title: '月度上限', width: 120 },
  { colKey: 'usage', title: '预算状态', minWidth: 210 },
  { colKey: 'op', title: '操作', width: 95, fixed: 'right' as const },
]

function fmtPct(v?: number) {
  return `${(Number(v || 0) * 100).toFixed(1)}%`
}

function formatNum(v: number) {
  return Number(v || 0).toLocaleString('zh-CN')
}

function fmtTime(iso: string) {
  if (!iso) return ''
  try {
    return new Date(iso).toLocaleString('zh-CN', { hour12: false })
  } catch {
    return iso
  }
}

function budgetLabel(s: string) {
  if (s === 'exceeded') return '已超额'
  if (s === 'warn') return '接近上限'
  return '正常'
}

async function loadROI() {
  loading.value = true
  try {
    data.value = await getROIOverview(days.value)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载老板 ROI 经营数据失败')
  } finally {
    loading.value = false
  }
}

function openBudgetDialog(row: DeptBudgetStat) {
  budgetForm.dept_id = row.dept_id
  budgetForm.deptName = row.dept_name
  budgetForm.monthly_token_limit = row.monthly_token_limit || 0
  budgetForm.monthly_cost_limit_cny = row.monthly_cost_limit_cny || 0
  budgetVisible.value = true
}

async function handleSaveBudget() {
  savingBudget.value = true
  try {
    await upsertDeptBudget({
      dept_id: budgetForm.dept_id,
      monthly_token_limit: budgetForm.monthly_token_limit,
      monthly_cost_limit_cny: budgetForm.monthly_cost_limit_cny,
    })
    budgetVisible.value = false
    MessagePlugin.success(`已保存「${budgetForm.deptName}」月度预算`)
    await loadROI()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存部门预算失败')
  } finally {
    savingBudget.value = false
  }
}

function goToFeedbackGaps() {
  emit('go-tab', 'feedback_gaps')
}

function goToDocGovernance() {
  void router.push('/platform/doc-governance')
}

onMounted(loadROI)
</script>

<style scoped lang="less">
.roi-board { display: flex; flex-direction: column; gap: 14px; }
.roi-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.roi-time { font-size: 12px; color: #888; margin-left: auto; }

.roi-kpis { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 12px; }
.kpi-card {
  padding: 14px 16px; border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}
.kpi-label { font-size: 12px; color: #666; }
.kpi-main { font-size: 24px; font-weight: 700; margin: 6px 0 4px; }
.kpi-main.ok { color: #07c05f; }
.kpi-main.muted { color: #999; font-size: 18px; }
.unit { font-size: 13px; font-weight: 400; color: #666; }
.kpi-sub { font-size: 12px; color: #666; }
.danger { color: #d54941; }

.panel {
  padding: 14px 16px; border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}
.panel-head { display: flex; justify-content: space-between; align-items: center; gap: 8px; font-weight: 600; font-size: 14px; margin-bottom: 10px; }
.head-actions { display: flex; align-items: center; gap: 8px; flex-shrink: 0; }
.sub-hint { font-size: 12px; font-weight: 400; color: #666; }
.usage-cell { display: flex; align-items: center; gap: 8px; }

.bottom-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
.empty-tip { padding: 18px 0; font-size: 13px; color: #888; text-align: center; }
.list-rows { display: flex; flex-direction: column; gap: 8px; }
.list-item { padding: 8px 10px; border-radius: 6px; background: #fafafa; border: 1px solid #f0f0f0; }
.list-item--action { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.item-body { min-width: 0; flex: 1; }
.item-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.item-title { font-size: 13px; font-weight: 500; }
.item-meta { font-size: 12px; color: #777; margin-top: 2px; }

@media (max-width: 1100px) {
  .roi-kpis { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .bottom-grid { grid-template-columns: 1fr; }
}
</style>
