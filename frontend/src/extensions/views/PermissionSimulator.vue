<template>
  <div class="perm-sim">
    <t-alert theme="info" class="sim-intro">
      以只读沙盘方式实时模拟任意员工在「Web / 企微私聊」「WorkBuddy 员工 MCP」「群聊 @机器人（防串密）」三种视角下的真实知识库权限与检索拦截结果，不改动任何线上数据。
    </t-alert>

    <!-- 控制栏 -->
    <div class="sim-toolbar">
      <t-select
        v-model="selectedSubjectKey"
        filterable
        :loading="loadingSubjects"
        placeholder="选择企微员工或本地账号"
        style="width: 280px"
        @change="handleRun"
      >
        <t-option
          v-for="item in subjects"
          :key="subjectKey(item)"
          :value="subjectKey(item)"
          :label="subjectOptionLabel(item)"
        >
          <div class="subject-opt">
            <span class="subject-opt-name">{{ item.name }}</span>
            <span class="subject-opt-meta">
              <t-tag v-if="item.status === 'disabled'" theme="danger" size="small" variant="light">已离职/停用</t-tag>
              <t-tag v-else-if="item.departments.length" theme="primary" size="small" variant="light">
                {{ item.departments.join(' / ') }}
              </t-tag>
              <t-tag v-else theme="default" size="small" variant="light">
                {{ item.source === 'wecom' ? '企微成员' : '本地账号' }}
              </t-tag>
              <t-tag v-if="item.mcp_provisioned" :theme="item.mcp_enabled ? 'success' : 'warning'" size="small" variant="outline">
                MCP
              </t-tag>
            </span>
          </div>
        </t-option>
      </t-select>

      <t-radio-group v-model="scenario" variant="default-filled" @change="handleRun">
        <t-radio-button value="dm_web">Web / 企微私聊</t-radio-button>
        <t-radio-button value="workbuddy_mcp">WorkBuddy 员工 MCP</t-radio-button>
        <t-radio-button value="group_bot">群聊 @机器人（防串密）</t-radio-button>
      </t-radio-group>

      <t-input
        v-model="queryText"
        clearable
        placeholder="输入测试关键词（如：报价、薪资、制度）"
        style="width: 260px"
        @enter="handleRun"
      />

      <t-button theme="primary" :loading="running" :disabled="!selectedSubjectKey" @click="handleRun">
        立即透视
      </t-button>
      <t-button variant="outline" :loading="loadingSubjects" @click="loadSubjects">
        刷新人员
      </t-button>
    </div>

    <!-- 场景提示与 MCP 状态 -->
    <t-alert v-if="scenario === 'group_bot'" theme="warning" class="sim-banner">
      群聊防串密降级已启用：在企微群中 @机器人 时，无论提问者是高管还是管理员，系统一律仅放行「全员公开且非涉密 (PUBLIC / INTERNAL)」知识库；部门限定、白名单与涉密/机密库均自动拦截并引导转私聊查询。
    </t-alert>

    <div v-if="result && scenario === 'workbuddy_mcp'" class="mcp-card">
      <div class="mcp-card-head">
        <span class="mcp-card-title">WorkBuddy 专属 MCP 绑定状态</span>
        <t-tag
          :theme="result.mcp.status === 'bound_active' ? 'success' : (result.mcp.status === 'bound_disabled' ? 'danger' : 'warning')"
          variant="light"
          size="small"
        >
          {{ mcpStatusLabel(result.mcp.status) }}
        </t-tag>
        <span v-if="result.mcp.endpoint_name" class="mcp-meta">端点：{{ result.mcp.endpoint_name }}</span>
        <span v-if="result.mcp.token_hint" class="mcp-meta">凭证前缀：{{ result.mcp.token_hint }}</span>
        <span v-if="result.mcp.tools?.length" class="mcp-meta">开放工具：{{ result.mcp.tools.length }} 个只读检索工具</span>
      </div>
      <div class="mcp-card-note">{{ result.mcp.note }}</div>
    </div>

    <!-- 空状态 / 加载中 -->
    <div v-if="running && !result" class="sim-empty">
      <t-loading text="正在按生产权限漏斗模拟计算..." />
    </div>
    <div v-else-if="!result" class="sim-empty">
      请选择一名员工并点击「立即透视」，即可验证其知识库权限矩阵与检索拦截效果。
    </div>

    <template v-else>
      <!-- 顶部汇总指标 -->
      <div class="sim-stats">
        <div class="stat-card">
          <div class="stat-label">模拟主体</div>
          <div class="stat-value stat-subject">
            <span>{{ result.subject.name }}</span>
            <t-tag :theme="result.subject.status === 'active' ? 'success' : 'danger'" size="small" variant="light">
              {{ result.subject.status === 'active' ? '在职有效' : '已离职/停用' }}
            </t-tag>
          </div>
          <div class="stat-sub">
            {{ result.subject.departments.length ? result.subject.departments.join('、') : '未分配企微部门' }}
          </div>
        </div>
        <div class="stat-card stat-ok">
          <div class="stat-label">允许访问知识库</div>
          <div class="stat-num">{{ result.summary.allowed_kbs }} <span class="stat-total">/ {{ result.summary.total_kbs }}</span></div>
          <div class="stat-sub">当前视角下实际放行的库数量</div>
        </div>
        <div class="stat-card stat-deny">
          <div class="stat-label">已拦截知识库</div>
          <div class="stat-num">{{ result.summary.denied_kbs }}</div>
          <div class="stat-sub">部门/白名单/离职/群聊降级拦截</div>
        </div>
        <div class="stat-card stat-search">
          <div class="stat-label">关键词检索对照</div>
          <div class="stat-num" v-if="result.query">
            <span class="num-ok">{{ result.summary.allowed_hit_docs }} 命中</span>
            <span class="num-sep">/</span>
            <span class="num-deny">{{ result.summary.blocked_hit_docs }} 拦截</span>
          </div>
          <div class="stat-num stat-idle" v-else>未输入关键词</div>
          <div class="stat-sub">{{ result.query ? `测试词：「${result.query}」` : '输入关键词可对比放行与越权拦截' }}</div>
        </div>
      </div>

      <!-- 关键词检索左右对照区 -->
      <div v-if="result.query" class="hits-grid">
        <t-card class="hits-card hits-allowed" :title="`该员工真实可见命中（${result.allowed_hits.length}）`" size="small">
          <div v-if="result.allowed_hits.length === 0" class="hits-empty">
            无可见命中文档（该员工在当前视角下搜不到包含「{{ result.query }}」的有效文档）。
          </div>
          <div v-else class="hit-list">
            <div v-for="hit in result.allowed_hits" :key="hit.knowledge_id" class="hit-item">
              <div class="hit-head">
                <span class="hit-title">{{ hit.title }}</span>
                <t-tag size="small" variant="light" theme="success">{{ hit.kb_name }}</t-tag>
                <t-tag size="small" variant="outline" :theme="sensitivityTheme(hit.sensitivity_level)">
                  {{ hit.sensitivity_level }}
                </t-tag>
              </div>
              <div v-if="hit.snippet" class="hit-snippet">{{ hit.snippet }}</div>
            </div>
          </div>
        </t-card>

        <t-card class="hits-card hits-blocked" :title="`系统自动拦截的越权 / 过期命中（${result.blocked_hits.length}）`" size="small">
          <div v-if="result.blocked_hits.length === 0" class="hits-empty">
            未触发越权或过期文档拦截。
          </div>
          <div v-else class="hit-list">
            <div v-for="hit in result.blocked_hits" :key="hit.knowledge_id" class="hit-item hit-item-blocked">
              <div class="hit-head">
                <span class="hit-title">{{ hit.title }}</span>
                <t-tag size="small" variant="light" :theme="hit.block_type === 'lifecycle' ? 'warning' : 'danger'">
                  {{ hit.block_type === 'lifecycle' ? '生命周期拦截' : '权限拦截' }}
                </t-tag>
                <t-tag size="small" variant="outline" theme="default">{{ hit.kb_name }}</t-tag>
                <t-tag size="small" variant="outline" :theme="sensitivityTheme(hit.sensitivity_level)">
                  {{ hit.sensitivity_level }}
                </t-tag>
              </div>
              <div class="hit-reason">{{ hit.block_reason }}</div>
            </div>
          </div>
        </t-card>
      </div>

      <!-- 知识库权限矩阵 -->
      <div class="matrix-section">
        <div class="matrix-title">知识库权限矩阵（共 {{ result.kb_decisions.length }} 个知识库）</div>
        <t-table
          row-key="kb_id"
          :data="result.kb_decisions"
          :columns="matrixColumns"
          size="small"
          hover
          stripe
        >
          <template #visibility="{ row }">
            <t-tag size="small" variant="light" :theme="visibilityTheme(row.visibility)">
              {{ visibilityLabel(row.visibility) }}
            </t-tag>
          </template>
          <template #sensitivity_level="{ row }">
            <t-tag size="small" variant="light" :theme="sensitivityTheme(row.sensitivity_level)">
              {{ sensitivityLabel(row.sensitivity_level) }}
            </t-tag>
          </template>
          <template #docs="{ row }">
            <span>{{ row.published_docs }} 生效</span>
            <span v-if="row.blocked_lifecycle_docs > 0" class="blocked-doc-count">
              / {{ row.blocked_lifecycle_docs }} 非生效
            </span>
          </template>
          <template #decision="{ row }">
            <t-tag v-if="row.allowed && row.warning" size="small" theme="warning" variant="light">告警放行</t-tag>
            <t-tag v-else-if="row.allowed" size="small" theme="success" variant="light">允许访问</t-tag>
            <t-tag v-else size="small" theme="danger" variant="light">已拦截</t-tag>
          </template>
        </t-table>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  listPermissionPreviewSubjects,
  runPermissionPreview,
  type PermissionPreviewResult,
  type PermissionPreviewScenario,
  type PreviewSubjectItem,
} from '@/extensions/api/doc-governance'

const props = defineProps<{
  active: boolean
}>()

const subjects = ref<PreviewSubjectItem[]>([])
const loadingSubjects = ref(false)
const selectedSubjectKey = ref('')
const scenario = ref<PermissionPreviewScenario>('dm_web')
const queryText = ref('')
const running = ref(false)
const result = ref<PermissionPreviewResult | null>(null)
const loadedOnce = ref(false)

const matrixColumns = [
  { colKey: 'kb_name', title: '知识库', width: 170, ellipsis: true },
  { colKey: 'visibility', title: '可见性', width: 105 },
  { colKey: 'sensitivity_level', title: '数据密级', width: 120 },
  { colKey: 'authorized_targets', title: '授权范围', width: 170, ellipsis: true },
  { colKey: 'docs', title: '文档状态', width: 130 },
  { colKey: 'decision', title: '判定结果', width: 95 },
  { colKey: 'reason', title: '判定依据', minWidth: 240, ellipsis: true },
]

function subjectKey(item: PreviewSubjectItem): string {
  return item.wecom_userid ? `wecom:${item.wecom_userid}` : `local:${item.local_user_id || ''}`
}

function subjectOptionLabel(item: PreviewSubjectItem): string {
  const dept = item.departments.length ? `（${item.departments.join('/')}）` : ''
  const off = item.status === 'disabled' ? ' [已离职]' : ''
  return `${item.name}${dept}${off}`
}

function mcpStatusLabel(status: string): string {
  switch (status) {
    case 'bound_active':
      return '已启用专属 MCP'
    case 'bound_disabled':
      return '已停用 / 拦截'
    default:
      return '尚未领取'
  }
}

function visibilityLabel(v: string): string {
  if (v === 'public') return '全员公开'
  if (v === 'whitelist') return '白名单'
  return '部门限定'
}

function visibilityTheme(v: string) {
  if (v === 'public') return 'success'
  if (v === 'whitelist') return 'warning'
  return 'primary'
}

function sensitivityLabel(lv: string): string {
  switch (lv) {
    case 'PUBLIC':
      return 'S0 公开'
    case 'INTERNAL':
      return 'S1 内部'
    case 'SENSITIVE':
      return 'S2 敏感'
    case 'RESTRICTED':
      return 'S3 机密'
    default:
      return lv || 'S1 内部'
  }
}

function sensitivityTheme(lv: string) {
  if (lv === 'RESTRICTED') return 'danger'
  if (lv === 'SENSITIVE') return 'warning'
  if (lv === 'PUBLIC') return 'success'
  return 'primary'
}

async function loadSubjects() {
  loadingSubjects.value = true
  try {
    const res = await listPermissionPreviewSubjects()
    const list = Array.isArray((res as any)?.data) ? (res as any).data : (Array.isArray(res) ? res : [])
    subjects.value = list
    if (!selectedSubjectKey.value && list.length > 0) {
      selectedSubjectKey.value = subjectKey(list[0])
      await handleRun()
    }
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载企微员工列表失败')
  } finally {
    loadingSubjects.value = false
  }
}

async function handleRun() {
  if (!selectedSubjectKey.value) return
  const target = subjects.value.find((s) => subjectKey(s) === selectedSubjectKey.value)
  if (!target) return
  running.value = true
  try {
    const res = await runPermissionPreview({
      wecom_userid: target.wecom_userid || undefined,
      local_user_id: target.local_user_id || undefined,
      scenario: scenario.value,
      query: queryText.value.trim() || undefined,
      limit: 10,
    })
    const data = (res as any)?.data ?? res
    result.value = data || null
  } catch (e: any) {
    MessagePlugin.error(e?.message || '权限透视模拟失败')
  } finally {
    running.value = false
  }
}

watch(
  () => props.active,
  (isActive) => {
    if (isActive && !loadedOnce.value) {
      loadedOnce.value = true
      loadSubjects()
    }
  },
  { immediate: true },
)

onMounted(() => {
  if (props.active && !loadedOnce.value) {
    loadedOnce.value = true
    loadSubjects()
  }
})
</script>

<style scoped lang="less">
.perm-sim {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding-top: 8px;
}

.sim-intro,
.sim-banner {
  margin-bottom: 0;
}

.sim-toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
  align-items: center;
}

.subject-opt {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  width: 100%;
}

.subject-opt-meta {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.mcp-card {
  padding: 12px 14px;
  border-radius: 8px;
  background: var(--td-bg-color-secondarycontainer, #f5f7fa);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}

.mcp-card-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  margin-bottom: 4px;
}

.mcp-card-title {
  font-weight: 600;
  font-size: 13px;
}

.mcp-meta {
  font-size: 12px;
  color: var(--td-text-color-secondary, #666);
}

.mcp-card-note {
  font-size: 12px;
  color: var(--td-text-color-secondary, #555);
}

.sim-empty {
  padding: 40px 16px;
  text-align: center;
  color: var(--td-text-color-secondary, #888);
}

.sim-stats {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
}

.stat-card {
  padding: 14px 16px;
  border-radius: 8px;
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-component-stroke, #e7e7e7);
}

.stat-label {
  font-size: 12px;
  color: var(--td-text-color-secondary, #666);
  margin-bottom: 6px;
}

.stat-value {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 16px;
  font-weight: 600;
}

.stat-num {
  font-size: 22px;
  font-weight: 700;
  line-height: 1.2;
}

.stat-ok .stat-num,
.num-ok {
  color: #07c05f;
}

.stat-deny .stat-num,
.num-deny {
  color: #d54941;
}

.stat-total {
  font-size: 14px;
  font-weight: 400;
  color: var(--td-text-color-secondary, #888);
}

.num-sep {
  margin: 0 6px;
  color: #bbb;
  font-weight: 400;
}

.stat-idle {
  font-size: 15px;
  color: var(--td-text-color-secondary, #999);
}

.stat-sub {
  margin-top: 4px;
  font-size: 12px;
  color: var(--td-text-color-secondary, #888);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.hits-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.hits-empty {
  padding: 16px 4px;
  font-size: 13px;
  color: var(--td-text-color-secondary, #888);
}

.hit-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.hit-item {
  padding: 10px 12px;
  border-radius: 6px;
  background: var(--td-bg-color-secondarycontainer, #f7faf8);
  border-left: 3px solid #07c05f;
}

.hit-item-blocked {
  background: #fff8f7;
  border-left-color: #d54941;
}

.hit-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin-bottom: 4px;
}

.hit-title {
  font-weight: 600;
  font-size: 13px;
}

.hit-snippet {
  font-size: 12px;
  color: var(--td-text-color-secondary, #555);
  line-height: 1.5;
}

.hit-reason {
  font-size: 12px;
  color: #b5342d;
  line-height: 1.5;
}

.matrix-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.matrix-title {
  font-size: 14px;
  font-weight: 600;
}

.blocked-doc-count {
  color: #d54941;
  font-size: 12px;
}

@media (max-width: 1100px) {
  .sim-stats {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .hits-grid {
    grid-template-columns: 1fr;
  }
}
</style>
