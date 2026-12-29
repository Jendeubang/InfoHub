<template>
  <div class="egress-audit">
    <t-alert v-if="loadError" theme="error" :message="`全链路零出网自检加载失败：${loadError}`" style="margin-bottom: 4px" />
    <div class="audit-hero" :class="`hero-${audit ? audit.overall_status : (loadError ? 'fail' : 'loading')}`">
      <div class="hero-main">
        <div class="hero-badge">
          <t-tag
            :theme="audit ? statusTheme(audit.overall_status) : (loadError ? 'danger' : 'default')"
            variant="dark"
            size="medium"
          >
            {{ audit ? overallLabel(audit.overall_status) : (loadError ? '自检失败（未完成核验）' : '正在执行自检...') }}
          </t-tag>
          <span v-if="audit" class="hero-time">巡检时间：{{ formatTime(audit.checked_at) }}</span>
        </div>
        <div class="hero-title">
          {{ audit ? overallHeadline(audit.overall_status) : (loadError ? '无法获取合规巡检结果，请勿视为合规通过，请重试或检查后端日志' : '正在逐项核验 8 个 AI 与生态同步链路...') }}
        </div>
        <div class="hero-sub">
          覆盖云端出网总闸、对话 LLM、文档向量化 Embedding、重排 Rerank、语音/视觉 ASR/VLM、外部 MCP 工具、乐享同步涉密闸门与群聊防串密 8 个环节。
        </div>
      </div>
      <div class="hero-right">
        <div class="score-box" v-if="audit">
          <div class="score-num">{{ audit.score }}</div>
          <div class="score-label">内网合规分</div>
        </div>
        <div class="hero-actions">
          <t-button theme="primary" :loading="loading" @click="loadAudit">重新全链路巡检</t-button>
          <t-button variant="outline" :disabled="!audit" @click="exportReport">导出合规证明报告</t-button>
        </div>
      </div>
    </div>

    <div v-if="audit" class="audit-kpis">
      <div class="kpi-card">
        <div class="kpi-label">巡检环节总数</div>
        <div class="kpi-num">{{ audit.summary.total }}</div>
      </div>
      <div class="kpi-card kpi-pass">
        <div class="kpi-label">绿灯通过</div>
        <div class="kpi-num">{{ audit.summary.pass }}</div>
      </div>
      <div class="kpi-card kpi-warn">
        <div class="kpi-label">混合/关注提示</div>
        <div class="kpi-num">{{ audit.summary.warn }}</div>
      </div>
      <div class="kpi-card kpi-fail">
        <div class="kpi-label">高危出网风险</div>
        <div class="kpi-num">{{ audit.summary.fail }}</div>
      </div>
    </div>

    <!-- 8 环节巡检清单 -->
    <div class="section-block">
      <div class="block-title">一、AI 全链路出网合规巡检明细</div>
      <t-table
        row-key="key"
        :data="audit?.items || []"
        :columns="auditColumns"
        :loading="loading"
        size="small"
        hover
        stripe
      >
        <template #status="{ row }">
          <t-tag :theme="statusTheme(row.status)" variant="light" size="small">
            {{ statusLabel(row.status) }}
          </t-tag>
        </template>
        <template #detail="{ row }">
          <div class="cell-detail">{{ row.detail }}</div>
          <div v-if="row.affected_items?.length" class="cell-affected">
            涉及项：{{ row.affected_items.join('；') }}
          </div>
          <div v-if="row.remediation" class="cell-remediation">
            {{ formatRemediation(row.remediation) }}
          </div>
        </template>
      </t-table>
    </div>

    <!-- 知识库向量化明细 -->
    <div class="section-block">
      <div class="block-title">
        二、知识库向量化（Embedding）内网核验（共 {{ audit?.kb_embedding_audit?.length || 0 }} 个知识库）
      </div>
      <t-table
        row-key="kb_id"
        :data="audit?.kb_embedding_audit || []"
        :columns="kbEmbColumns"
        :loading="loading"
        size="small"
        hover
        stripe
      >
        <template #sensitivity_level="{ row }">
          <t-tag :theme="sensitivityTheme(row.sensitivity_level)" variant="light" size="small">
            {{ sensitivityLabel(row.sensitivity_level) }}
          </t-tag>
        </template>
        <template #embedding="{ row }">
          <div class="emb-cell">
            <span>{{ row.embedding_name }}</span>
            <t-tag v-if="row.is_local" theme="success" variant="outline" size="small">本地</t-tag>
            <t-tag v-else-if="row.intranet_endpoint" theme="primary" variant="outline" size="small">内网服务</t-tag>
            <t-tag v-else-if="row.embedding_model_id" theme="warning" variant="outline" size="small">公网 API</t-tag>
          </div>
          <div v-if="row.embedding_endpoint" class="emb-host">{{ row.embedding_endpoint }}</div>
        </template>
        <template #compliant="{ row }">
          <t-tag :theme="row.compliant ? 'success' : 'danger'" variant="light" size="small">
            {{ row.compliant ? '合规' : '存在出网风险' }}
          </t-tag>
        </template>
      </t-table>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { getEgressAudit, type EgressAuditResult } from '@/extensions/api/hybrid-routing'

const props = defineProps<{
  active: boolean
}>()

const loading = ref(false)
const loadError = ref('')
const audit = ref<EgressAuditResult | null>(null)
const loadedOnce = ref(false)

const auditColumns = [
  { colKey: 'category', title: '链路环节', width: 110 },
  { colKey: 'name', title: '检测项目', width: 200 },
  { colKey: 'status', title: '巡检状态', width: 100 },
  { colKey: 'summary', title: '结论摘要', width: 260, ellipsis: true },
  { colKey: 'detail', title: '实测证据与整改建议', minWidth: 320 },
]

const kbEmbColumns = [
  { colKey: 'kb_name', title: '知识库', width: 180, ellipsis: true },
  { colKey: 'sensitivity_level', title: '数据密级', width: 120 },
  { colKey: 'embedding', title: '绑定向量模型', width: 260 },
  { colKey: 'compliant', title: '合规状态', width: 120 },
  { colKey: 'reason', title: '核验说明', minWidth: 260 },
]

function statusTheme(status: string) {
  if (status === 'pass') return 'success'
  if (status === 'fail') return 'danger'
  return 'warning'
}

function statusLabel(status: string) {
  if (status === 'pass') return '绿灯通过'
  if (status === 'fail') return '高危拦截'
  return '关注提示'
}

function overallLabel(status?: string) {
  if (status === 'pass') return '全链路零出网合规'
  if (status === 'fail') return '存在出网风险项'
  return '混合合规（含提示项）'
}

function overallHeadline(status?: string) {
  if (status === 'pass') return '全部 8 项 AI 推理、向量化与生态同步链路均已通过内网合规核验'
  if (status === 'fail') return '检测到涉密知识库存在云端出网风险，请按下方红色项立即整改'
  return '涉密数据已锁定内网，存在混合模式或建议优化项，可逐条确认'
}

function sensitivityLabel(lv: string) {
  switch (lv) {
    case 'PUBLIC': return 'S0 公开'
    case 'INTERNAL': return 'S1 内部'
    case 'SENSITIVE': return 'S2 敏感'
    case 'RESTRICTED': return 'S3 机密'
    default: return lv || 'S3 机密'
  }
}

function sensitivityTheme(lv: string) {
  if (lv === 'RESTRICTED') return 'danger'
  if (lv === 'SENSITIVE') return 'warning'
  if (lv === 'PUBLIC') return 'success'
  return 'primary'
}

function formatRemediation(text: string) {
  const t = String(text || '').trim()
  if (!t) return ''
  return /^建议[：:\s]/.test(t) || t.startsWith('建议') ? t : `建议：${t}`
}

function formatTime(iso: string) {
  if (!iso) return ''
  try {
    return new Date(iso).toLocaleString('zh-CN', { hour12: false })
  } catch {
    return iso
  }
}

async function loadAudit() {
  loading.value = true
  loadError.value = ''
  try {
    audit.value = await getEgressAudit()
  } catch (e: any) {
    audit.value = null
    loadError.value = e?.message || '全链路零出网自检失败'
    MessagePlugin.error(loadError.value)
  } finally {
    loading.value = false
  }
}

function exportReport() {
  if (!audit.value) return
  const a = audit.value
  const lines: string[] = [
    '# 企业知识中台 — 全链路零出网合规自检报告',
    '',
    `- **巡检时间**：${formatTime(a.checked_at)}`,
    `- **总体结论**：${overallLabel(a.overall_status)}（合规评分：${a.score} / 100）`,
    `- **巡检统计**：共 ${a.summary.total} 项｜绿灯通过 ${a.summary.pass} 项｜关注提示 ${a.summary.warn} 项｜高危风险 ${a.summary.fail} 项`,
    `- **云端出网状态**：${a.cloud_effective ? '混合模式（仅非涉密走云）' : '纯内网锁定模式（零云端推理外发）'}`,
    '',
    '## 一、8 环节全链路核验结果',
    '',
    '| 链路环节 | 检测项目 | 状态 | 结论摘要 | 实测说明 |',
    '| :--- | :--- | :--- | :--- | :--- |',
  ]
  for (const it of a.items) {
    const extra = [it.detail, it.affected_items?.length ? `涉及：${it.affected_items.join('、')}` : '', it.remediation ? formatRemediation(it.remediation) : '']
      .filter(Boolean)
      .join('；')
      .replace(/\|/g, '/')
    lines.push(`| ${it.category} | ${it.name} | ${statusLabel(it.status)} | ${it.summary.replace(/\|/g, '/')} | ${extra} |`)
  }
  lines.push('', '## 二、知识库向量化（Embedding）合规明细', '', '| 知识库 | 数据密级 | 绑定向量模型 | 是否合规 | 说明 |', '| :--- | :--- | :--- | :--- | :--- |')
  for (const row of a.kb_embedding_audit || []) {
    lines.push(`| ${row.kb_name} | ${sensitivityLabel(row.sensitivity_level)} | ${row.embedding_name} (${row.is_local ? 'local' : (row.intranet_endpoint ? 'intranet' : 'remote')}) | ${row.compliant ? '合规' : '风险'} | ${row.reason} |`)
  }
  const blob = new Blob([lines.join('\n')], { type: 'text/markdown;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `InfoHub-全链路零出网合规自检报告-${new Date().toISOString().slice(0, 10)}.md`
  link.click()
  URL.revokeObjectURL(url)
  MessagePlugin.success('已导出全链路零出网合规自检报告')
}

watch(
  () => props.active,
  (val) => {
    if (val && !loadedOnce.value) {
      loadedOnce.value = true
      loadAudit()
    }
  },
  { immediate: true },
)

onMounted(() => {
  if (props.active && !loadedOnce.value) {
    loadedOnce.value = true
    loadAudit()
  }
})
</script>

<style scoped lang="less">
.egress-audit {
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding-top: 8px;
}

.audit-hero {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 20px;
  padding: 18px 20px;
  border-radius: 10px;
  border: 1px solid #d5eee0;
  background: linear-gradient(135deg, #f2fbf6 0%, #ffffff 100%);
}

.audit-hero.hero-warn {
  border-color: #f6dcb8;
  background: linear-gradient(135deg, #fffaf2 0%, #ffffff 100%);
}

.audit-hero.hero-fail {
  border-color: #f5c9c6;
  background: linear-gradient(135deg, #fff5f5 0%, #ffffff 100%);
}

.audit-hero.hero-loading {
  border-color: var(--td-component-border, #e5e7eb);
  background: var(--td-bg-color-container, #ffffff);
}

.hero-badge {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 8px;
}

.hero-time {
  font-size: 12px;
  color: var(--td-text-color-secondary, #666);
}

.hero-title {
  font-size: 17px;
  font-weight: 700;
  margin-bottom: 6px;
}

.hero-sub {
  font-size: 12px;
  color: var(--td-text-color-secondary, #666);
}

.hero-right {
  display: flex;
  align-items: center;
  gap: 18px;
  flex-shrink: 0;
}

.score-box {
  text-align: center;
  padding: 8px 16px;
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.85);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}

.score-num {
  font-size: 28px;
  font-weight: 800;
  line-height: 1.1;
  color: #07c05f;
}

.hero-warn .score-num {
  color: #e37318;
}

.hero-fail .score-num {
  color: #d54941;
}

.score-label {
  font-size: 11px;
  color: var(--td-text-color-secondary, #666);
}

.hero-actions {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.audit-kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
}

.kpi-card {
  padding: 12px 16px;
  border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}

.kpi-label {
  font-size: 12px;
  color: var(--td-text-color-secondary, #666);
}

.kpi-num {
  margin-top: 4px;
  font-size: 22px;
  font-weight: 700;
}

.kpi-pass .kpi-num { color: #07c05f; }
.kpi-warn .kpi-num { color: #e37318; }
.kpi-fail .kpi-num { color: #d54941; }

.section-block {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.block-title {
  font-size: 14px;
  font-weight: 600;
}

.cell-detail {
  font-size: 12px;
  line-height: 1.5;
}

.cell-affected {
  margin-top: 4px;
  font-size: 12px;
  color: #b5342d;
}

.cell-remediation {
  margin-top: 3px;
  font-size: 12px;
  color: var(--td-text-color-secondary, #666);
}

.emb-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.emb-host {
  font-size: 11px;
  color: var(--td-text-color-secondary, #888);
  margin-top: 2px;
}

@media (max-width: 1000px) {
  .audit-hero {
    flex-direction: column;
    align-items: flex-start;
  }
  .audit-kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
