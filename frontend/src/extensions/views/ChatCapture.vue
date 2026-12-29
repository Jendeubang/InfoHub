<template>
  <div class="chat-capture-page">
    <header class="page-header">
      <div>
        <h2>群聊知识沉淀</h2>
        <p>自动沉淀白名单企微群的文字与语音转写内容，支持「总结纪要 / 逐条沉淀 / 双模式」及按群密级路由。</p>
        <div class="feature-meta">
          <t-tooltip content="标为「内部敏感 / 核心机密」的群聊总结强制走内网本地模型，原始对话不出内网。">
            <span class="feature-meta-item is-highlight"><i class="meta-dot" />涉密群本地 AI</span>
          </t-tooltip>
          <span class="meta-sep" aria-hidden="true">·</span>
          <t-tooltip content="群内语音消息自动经内网本地语音识别转写为文字，并与文字消息一并归档可检索。">
            <span class="feature-meta-item">语音自动转写</span>
          </t-tooltip>
          <span class="meta-sep" aria-hidden="true">·</span>
          <t-tooltip content="开启「总结纪要 + 免审核自动沉淀」后，自动维护日报/周报/月报三级唯一归档，增量覆盖无碎片。">
            <span class="feature-meta-item">日/周/月报自动合并</span>
          </t-tooltip>
        </div>
      </div>
      <t-button theme="default" @click="refreshAll">刷新数据</t-button>
    </header>

    <t-tabs v-model="activeTab">
      <t-tab-panel value="archives" label="日/周/月自动归档">
        <t-card title="群聊分层幂等归档（日报 / 周报 / 月报）" class="panel">
          <div class="review-bar">
            <t-select
              v-model="archiveGroupFilter"
              class="filter-wide"
              placeholder="按群筛选"
              clearable
              @change="loadArchives"
            >
              <t-option
                v-for="g in groupConfigs"
                :key="g.chat_id"
                :value="g.chat_id"
                :label="g.group_name || g.chat_id"
              />
            </t-select>
            <t-select
              v-model="archivePeriodFilter"
              class="filter"
              placeholder="周期筛选"
              clearable
              @change="loadArchives"
            >
              <t-option value="" label="全部周期" />
              <t-option value="daily" label="群聊日报" />
              <t-option value="weekly" label="群聊周报" />
              <t-option value="monthly" label="群聊月报" />
            </t-select>
            <t-button
              theme="primary"
              variant="outline"
              :disabled="!archiveGroupFilter"
              :loading="rollingUp"
              @click="triggerRollupByChatId(archiveGroupFilter)"
            >
              立即刷新该群日/周/月归档
            </t-button>
          </div>

          <t-table
            :data="archives"
            :columns="archiveColumns"
            row-key="id"
            :loading="loadingArchives"
            empty="暂无自动归档记录。请在「群沉淀策略配置」中将群设为「总结纪要 + 免审核自动沉淀」并触发采集。"
          >
            <template #period_type="{ row }">
              <t-tag :theme="periodTheme(row.period_type)" variant="light">
                {{ periodLabel(row.period_type) }}
              </t-tag>
            </template>
            <template #period_key="{ row }">
              <span>{{ formatPeriodKey(row.period_type, row.period_key) }}</span>
            </template>
            <template #group_name="{ row }">
              <span>{{ formatGroupDisplay(row.group_name, row.chat_id) }}</span>
            </template>
            <template #target_kb_id="{ row }">
              <span>{{ kbNameMap.get(row.target_kb_id) || row.target_kb_id }}</span>
            </template>
            <template #source_count="{ row }">
              <span>{{ row.source_count }} 条</span>
            </template>
            <template #parse_status="{ row }">
              <t-tooltip v-if="row.parse_error" :content="row.parse_error">
                <t-tag :theme="parseStatusTheme(row.parse_status)" variant="light">
                  {{ parseStatusLabel(row.parse_status) }}
                </t-tag>
              </t-tooltip>
              <t-tag v-else :theme="parseStatusTheme(row.parse_status)" variant="light">
                {{ parseStatusLabel(row.parse_status) }}
              </t-tag>
            </template>
            <template #updated_at="{ row }">
              <span>{{ formatTime(row.updated_at) }}</span>
            </template>
            <template #op="{ row }">
              <t-space size="small">
                <t-link theme="primary" @click="openArchivePreview(row)">查看归档</t-link>
                <t-link
                  v-if="row.knowledge_id && row.parse_status === 'failed'"
                  theme="danger"
                  @click="retryArchiveParse(row)"
                >
                  重新解析
                </t-link>
              </t-space>
            </template>
          </t-table>
        </t-card>
      </t-tab-panel>

      <t-tab-panel value="candidates" label="候选采集与审核">
        <t-card title="手动触发采集" class="panel">
          <t-form layout="inline" :data="importForm" @submit="submitImport">
            <t-form-item label="目标群">
              <t-select
                v-model="importForm.group_id"
                creatable
                filterable
                placeholder="选择已配置群或输入群 ID"
                style="width: 220px"
                @change="onImportGroupChange"
              >
                <t-option
                  v-for="g in groupConfigs"
                  :key="g.chat_id"
                  :value="g.chat_id"
                  :label="g.group_name ? `${g.group_name} (${g.chat_id})` : g.chat_id"
                />
              </t-select>
            </t-form-item>
            <t-form-item label="目标知识库">
              <t-select
                v-model="importForm.kb_id"
                clearable
                filterable
                placeholder="默认使用群策略目标库"
                style="width: 210px"
              >
                <t-option v-for="kb in kbList" :key="kb.id" :value="kb.id" :label="kb.name" />
              </t-select>
            </t-form-item>
            <t-form-item label="沉淀模式">
              <t-select v-model="importForm.capture_mode" clearable placeholder="跟随群策略" style="width: 150px">
                <t-option value="summary" label="总结纪要" />
                <t-option value="per_message" label="逐条沉淀" />
                <t-option value="both" label="双模式（逐条+总结）" />
              </t-select>
            </t-form-item>
            <t-form-item label="回溯（小时）">
              <t-input-number v-model="importForm.hours" :min="1" :max="168" theme="normal" style="width: 100px" />
            </t-form-item>
            <t-form-item>
              <t-button theme="primary" type="submit" :loading="importing">采集候选</t-button>
            </t-form-item>
          </t-form>
        </t-card>

        <t-card title="候选审核列表" class="panel">
          <div class="review-bar">
            <t-select
              v-model="statusFilter"
              class="filter"
              placeholder="状态筛选"
              clearable
              @change="loadCandidates"
            >
              <t-option value="" label="全部状态" />
              <t-option value="pending" label="待审核" />
              <t-option value="approved" label="已通过" />
              <t-option value="rejected" label="已驳回" />
              <t-option value="blocked" label="已拦截" />
            </t-select>
            <t-select
              v-model="groupFilter"
              class="filter-wide"
              placeholder="按群筛选"
              clearable
              @change="loadCandidates"
            >
              <t-option
                v-for="g in groupConfigs"
                :key="g.chat_id"
                :value="g.chat_id"
                :label="g.group_name || g.chat_id"
              />
            </t-select>
            <t-input v-model="reason" class="reason" placeholder="审核备注 / 驳回原因（可选）" />
            <t-button theme="success" :disabled="!selected.length" :loading="reviewing" @click="review('approve')">
              通过并入库（{{ selected.length }}）
            </t-button>
            <t-button theme="danger" variant="outline" :disabled="!selected.length" :loading="reviewing" @click="review('reject')">
              驳回
            </t-button>
          </div>

          <t-table
            :data="candidates"
            :columns="candidateColumns"
            row-key="id"
            :selected-row-keys="selected"
            :loading="loadingCandidates"
            @select-change="onSelectChange"
          >
            <template #record_kind="{ row }">
              <t-tag :theme="row.record_kind === 'summary' ? 'primary' : 'default'" variant="light">
                {{ row.record_kind === 'summary' ? '总结纪要' : (row.msg_type === 'voice' ? '语音逐条' : '文字逐条') }}
              </t-tag>
            </template>
            <template #target_kb_id="{ row }">
              <span>{{ kbNameMap.get(row.target_kb_id) || row.target_kb_id || '—' }}</span>
            </template>
            <template #content="{ row }">
              <div class="content-cell">
                <span class="content-text">{{ row.content || (row.asr_text ? '（语音消息）' : '—') }}</span>
                <span v-if="row.asr_text" class="asr">语音转写：{{ row.asr_text }}</span>
                <span v-if="row.reason" class="reason-hint">备注：{{ row.reason }}</span>
              </div>
            </template>
            <template #status="{ row }">
              <t-tag :theme="statusTheme(row.status)" variant="light">{{ statusLabel(row.status) }}</t-tag>
            </template>
            <template #created_at="{ row }">
              <span>{{ formatTime(row.created_at) }}</span>
            </template>
          </t-table>
        </t-card>
      </t-tab-panel>

      <t-tab-panel value="groups" label="群沉淀策略配置">
        <t-card title="已配置群聊策略" class="panel">
          <template #actions>
            <t-button theme="primary" @click="openGroupModal()">新增群策略</t-button>
          </template>
          <t-table
            :data="groupConfigs"
            :columns="groupColumns"
            row-key="chat_id"
            :loading="loadingGroups"
          >
            <template #target_kb_id="{ row }">
              <span>{{ kbNameMap.get(row.target_kb_id) || row.target_kb_id }}</span>
            </template>
            <template #capture_mode="{ row }">
              <t-tag theme="primary" variant="light">{{ captureModeLabel(row.capture_mode) }}</t-tag>
            </template>
            <template #publish_mode="{ row }">
              <t-tag :theme="row.publish_mode === 'auto_publish' ? 'success' : 'warning'" variant="light">
                {{ row.publish_mode === 'auto_publish' ? '自动入库' : '人工审核' }}
              </t-tag>
            </template>
            <template #sensitivity_level="{ row }">
              <t-tooltip :content="getSensitivityMeta(row.sensitivity_level).description">
                <t-tag :theme="sensitivityTheme(row.sensitivity_level)" variant="light">
                  {{ sensitivityLabel(row.sensitivity_level) }}
                </t-tag>
              </t-tooltip>
            </template>
            <template #enabled="{ row }">
              <t-tag :theme="row.enabled ? 'success' : 'default'" variant="light">
                {{ row.enabled ? '已启用' : '已停用' }}
              </t-tag>
            </template>
            <template #auto_save="{ row }">
              <t-space size="4px">
                <t-tag v-if="row.auto_save_images" theme="success" variant="light">图片</t-tag>
                <t-tag v-if="row.auto_save_files" theme="success" variant="light">文件</t-tag>
                <t-tag v-if="!row.auto_save_images && !row.auto_save_files" theme="default" variant="light">未开启</t-tag>
              </t-space>
            </template>
            <template #op="{ row }">
              <t-space size="small">
                <t-link theme="primary" @click="openGroupModal(row)">编辑</t-link>
                <t-link theme="success" @click="triggerRollup(row)">刷新日/周/月归档</t-link>
                <t-link theme="default" @click="triggerSummarize(row)">单次总结</t-link>
                <t-link theme="danger" @click="removeGroup(row)">删除</t-link>
              </t-space>
            </template>
          </t-table>
        </t-card>
      </t-tab-panel>
    </t-tabs>

    <t-dialog
      v-model:visible="groupModalVisible"
      :header="editingGroup ? '编辑群沉淀策略' : '新增群沉淀策略'"
      top="5vh"
      width="640px"
      :confirm-btn="{ content: '保存策略', loading: savingGroup }"
      @confirm="saveGroup"
    >
      <div class="group-form-scroll">
      <t-form :data="groupForm" label-width="110px">
        <t-form-item label="企微群 ID" required>
          <t-input v-model="groupForm.chat_id" :disabled="editingGroup" placeholder="例如 wrXXXXXXXX" />
        </t-form-item>
        <t-form-item label="群名称">
          <t-input v-model="groupForm.group_name" placeholder="便于管理台识别的群名称" />
        </t-form-item>
        <t-form-item label="目标知识库" required>
          <t-select v-model="groupForm.target_kb_id" filterable placeholder="选择沉淀入库的知识库">
            <t-option v-for="kb in kbList" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
        </t-form-item>
        <t-form-item label="沉淀模式">
          <t-select v-model="groupForm.capture_mode">
            <t-option value="summary" label="总结纪要（按窗口汇总为结构化文档）" />
            <t-option value="per_message" label="逐条沉淀（高价值消息与语音逐条入库）" />
            <t-option value="both" label="双模式（同时保留逐条记录与窗口总结）" />
          </t-select>
        </t-form-item>
        <t-form-item label="发布方式">
          <t-select v-model="groupForm.publish_mode">
            <t-option value="auto_publish" label="免审核自动沉淀（自动维护日/周/月唯一归档，推荐）" />
            <t-option value="manual_review" label="人工审核后入库" />
          </t-select>
        </t-form-item>
        <t-alert
          v-if="groupForm.publish_mode === 'auto_publish' && (groupForm.capture_mode === 'summary' || groupForm.capture_mode === 'both')"
          theme="success"
          class="modal-tip"
        >
          已激活零审核日/周/月分层归档：同日新消息自动覆盖更新当天日报，同步刷新本周周报与本月月报，知识库无重复碎片。
        </t-alert>
        <t-form-item label="数据密级" :help="getSensitivityMeta(groupForm.sensitivity_level).description">
          <t-select v-model="groupForm.sensitivity_level">
            <t-option
              v-for="lv in SENSITIVITY_LEVELS"
              :key="lv.value"
              :value="lv.value"
              :label="lv.label"
            />
          </t-select>
        </t-form-item>
        <t-form-item label="汇总窗口(分)">
          <t-input-number v-model="groupForm.summary_window_minutes" :min="15" :max="10080" theme="normal" />
        </t-form-item>
        <t-form-item label="启用自动轮询">
          <t-switch v-model="groupForm.enabled" />
        </t-form-item>
        <t-form-item label="自动转存图片" help="群里新发的业务图片/截图自动保存到目标知识库「群聊图片/群名」文件夹（原图 + OCR 文字，可预览可检索）">
          <t-switch v-model="groupForm.auto_save_images" />
        </t-form-item>
        <t-form-item v-if="groupForm.auto_save_images" label="表情包过滤(KB)" help="小于该大小或宽高均小于 160px 的图片视为表情包不保存；0 表示只按尺寸过滤">
          <t-input-number v-model="groupForm.min_image_kb" :min="0" :max="2048" theme="normal" />
        </t-form-item>
        <t-form-item label="自动转存文件" help="群里发送的 Word/PDF/Excel/PPT/Markdown 等文档自动入库到「群聊文件/群名」文件夹，重复内容自动去重">
          <t-switch v-model="groupForm.auto_save_files" />
        </t-form-item>
      </t-form>
      </div>
    </t-dialog>

    <t-dialog
      v-model:visible="previewVisible"
      :header="previewTitle"
      top="6vh"
      width="720px"
      :footer="false"
    >
      <pre class="archive-preview">{{ previewContent }}</pre>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { formatDateTime } from '@/utils'
import { useAssistantPageContext } from '@/composables/useAssistantPageContext'
import { SENSITIVITY_LEVELS, getSensitivityMeta, type SensitivityLevel } from '@/config/sensitivityLevel'
import { listKBs, type KBItem } from '@/extensions/api/doc-governance'
import { reparseKnowledgeDoc } from '@/extensions/api/wecomWorkspace'
import {
  deleteGroupConfig,
  importChat,
  listCandidates,
  listGroupConfigs,
  listPeriodArchives,
  reviewCandidates,
  summarizeGroup,
  triggerGroupRollup,
  upsertGroupConfig,
  type CaptureMode,
  type ChatCandidate,
  type GroupCaptureConfig,
  type PeriodArchive,
  type PeriodType,
  type PublishMode,
  type ReviewDecision,
} from '@/extensions/api/chatCapture'

const activeTab = ref('archives')

useAssistantPageContext(() => ({
  page: 'chat_capture',
  section: activeTab.value,
}))
const kbList = ref<KBItem[]>([])
const groupConfigs = ref<GroupCaptureConfig[]>([])
const candidates = ref<ChatCandidate[]>([])
const archives = ref<PeriodArchive[]>([])
const archiveGroupFilter = ref('')
const archivePeriodFilter = ref<PeriodType | ''>('')
const loadingArchives = ref(false)
const rollingUp = ref(false)
const previewVisible = ref(false)
const previewTitle = ref('')
const previewContent = ref('')

const importForm = reactive<{
  group_id: string
  kb_id: string
  capture_mode: CaptureMode | ''
  hours: number
}>({
  group_id: '',
  kb_id: '',
  capture_mode: '',
  hours: 24,
})

const statusFilter = ref('')
const groupFilter = ref('')
const reason = ref('')
const selected = ref<string[]>([])
const loadingCandidates = ref(false)
const loadingGroups = ref(false)
const importing = ref(false)
const reviewing = ref(false)

const groupModalVisible = ref(false)
const editingGroup = ref(false)
const savingGroup = ref(false)
const groupForm = reactive<{
  chat_id: string
  group_name: string
  target_kb_id: string
  capture_mode: CaptureMode
  publish_mode: PublishMode
  sensitivity_level: SensitivityLevel
  summary_window_minutes: number
  auto_save_images: boolean
  auto_save_files: boolean
  min_image_kb: number
  enabled: boolean
}>({
  chat_id: '',
  group_name: '',
  target_kb_id: '',
  capture_mode: 'summary',
  publish_mode: 'manual_review',
  sensitivity_level: 'SENSITIVE',
  summary_window_minutes: 120,
  auto_save_images: false,
  auto_save_files: false,
  min_image_kb: 15,
  enabled: true,
})

const kbNameMap = computed(() => {
  const m = new Map<string, string>()
  kbList.value.forEach((kb) => m.set(kb.id, kb.name))
  return m
})

const candidateColumns = computed(() => [
  { colKey: 'row-select', type: 'multiple', width: 48 },
  { colKey: 'record_kind', title: '沉淀形式', width: 110, cell: 'record_kind' },
  { colKey: 'group_id', title: '群 ID', width: 140, ellipsis: true },
  { colKey: 'target_kb_id', title: '目标知识库', width: 160, ellipsis: true, cell: 'target_kb_id' },
  { colKey: 'sender', title: '发言人', width: 120, ellipsis: true },
  { colKey: 'content', title: '内容 / 语音转写', cell: 'content' },
  { colKey: 'status', title: '状态', width: 96, cell: 'status' },
  { colKey: 'created_at', title: '采集时间', width: 175, cell: 'created_at' },
])

const archiveColumns = computed(() => [
  { colKey: 'period_type', title: '归档层级', width: 96, cell: 'period_type' },
  { colKey: 'period_key', title: '时间周期', width: 220, cell: 'period_key' },
  { colKey: 'group_name', title: '群名称', width: 165, ellipsis: true, cell: 'group_name' },
  { colKey: 'target_kb_id', title: '目标知识库', width: 155, ellipsis: true, cell: 'target_kb_id' },
  { colKey: 'source_count', title: '覆盖消息', width: 90, cell: 'source_count' },
  { colKey: 'parse_status', title: '解析状态', width: 100, cell: 'parse_status' },
  { colKey: 'updated_at', title: '最后更新', width: 165, cell: 'updated_at' },
  { colKey: 'op', title: '操作', width: 145, cell: 'op', fixed: 'right' as const },
])

const groupColumns = computed(() => [
  { colKey: 'chat_id', title: '群 ID', width: 160, ellipsis: true },
  { colKey: 'group_name', title: '群名称', width: 150, ellipsis: true },
  { colKey: 'target_kb_id', title: '目标知识库', width: 170, ellipsis: true, cell: 'target_kb_id' },
  { colKey: 'capture_mode', title: '沉淀模式', width: 110, cell: 'capture_mode' },
  { colKey: 'publish_mode', title: '发布方式', width: 110, cell: 'publish_mode' },
  { colKey: 'sensitivity_level', title: '数据密级', width: 175, cell: 'sensitivity_level' },
  { colKey: 'summary_window_minutes', title: '窗口(分)', width: 85 },
  { colKey: 'enabled', title: '状态', width: 85, cell: 'enabled' },
  { colKey: 'auto_save', title: '自动转存', width: 120, cell: 'auto_save' },
  { colKey: 'op', title: '操作', width: 260, cell: 'op', fixed: 'right' as const },
])

function onSelectChange(value: string[]) {
  selected.value = value
}

function onImportGroupChange(chatId: string) {
  const matched = groupConfigs.value.find((g) => g.chat_id === chatId)
  if (matched) {
    importForm.kb_id = matched.target_kb_id
    importForm.capture_mode = matched.capture_mode
  }
}

function captureModeLabel(mode: string) {
  const map: Record<string, string> = {
    summary: '总结纪要',
    per_message: '逐条沉淀',
    both: '双模式',
  }
  return map[mode] || mode
}

function statusLabel(status: string) {
  const map: Record<string, string> = {
    pending: '待审核',
    approved: '已通过',
    rejected: '已驳回',
    blocked: '已拦截',
  }
  return map[status] || status
}

function statusTheme(status: string) {
  const map: Record<string, string> = {
    pending: 'warning',
    approved: 'success',
    rejected: 'default',
    blocked: 'danger',
  }
  return map[status] || 'default'
}

function sensitivityLabel(level: string) {
  return getSensitivityMeta(level).label
}

function sensitivityTheme(level: string) {
  return getSensitivityMeta(level).theme
}

function periodLabel(periodType: string) {
  const map: Record<string, string> = {
    daily: '群聊日报',
    weekly: '群聊周报',
    monthly: '群聊月报',
  }
  return map[periodType] || periodType
}

function periodTheme(periodType: string) {
  const map: Record<string, string> = {
    daily: 'primary',
    weekly: 'success',
    monthly: 'warning',
  }
  return map[periodType] || 'default'
}

function formatPeriodKey(periodType: string, periodKey?: string) {
  const key = (periodKey || '').trim()
  if (!key) return '-'
  if (periodType === 'daily') {
    const m = key.match(/^(\d{4})-(\d{2})-(\d{2})$/)
    if (m) return `${m[1]}年${Number(m[2])}月${Number(m[3])}日`
  }
  if (periodType === 'monthly') {
    const m = key.match(/^(\d{4})-(\d{2})$/)
    if (m) return `${m[1]}年${Number(m[2])}月`
  }
  if (periodType === 'weekly') {
    const m = key.match(/^(\d{4})-W(\d{2})$/i)
    if (m) {
      const year = Number(m[1])
      const week = Number(m[2])
      // 按 ISO 8601 推算该周周一至周日：每年 1 月 4 日恒在第 1 周内
      const jan4 = new Date(Date.UTC(year, 0, 4))
      const dow = jan4.getUTCDay() || 7
      const mon = new Date(Date.UTC(year, 0, 4 - (dow - 1) + (week - 1) * 7))
      const sun = new Date(mon.getTime() + 6 * 86400 * 1000)
      const fmt = (d: Date) =>
        `${String(d.getUTCMonth() + 1).padStart(2, '0')}.${String(d.getUTCDate()).padStart(2, '0')}`
      return `${year}年第${String(week).padStart(2, '0')}周 (${fmt(mon)}~${fmt(sun)})`
    }
  }
  return key
}

function formatTime(raw?: string) {
  return formatDateTime(raw)
}

function parseStatusLabel(status?: string) {
  const map: Record<string, string> = {
    completed: '已解析',
    processing: '解析中',
    pending: '排队中',
    failed: '解析失败',
    deleted: '文档已删',
  }
  return (status && map[status]) || (status || '-')
}

function parseStatusTheme(status?: string) {
  const map: Record<string, string> = {
    completed: 'success',
    processing: 'primary',
    pending: 'warning',
    failed: 'danger',
    deleted: 'default',
  }
  return (status && map[status]) || 'default'
}

async function retryArchiveParse(row: PeriodArchive) {
  if (!row.knowledge_id) return
  try {
    await reparseKnowledgeDoc(row.knowledge_id)
    MessagePlugin.success(`已重新提交「${formatPeriodKey(row.period_type, row.period_key)}」归档解析任务`)
    await loadArchives()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '触发重新解析失败')
  }
}

function formatGroupDisplay(groupName?: string, chatId?: string) {
  const name = (groupName || '').trim()
  if (name) return name
  const id = (chatId || '').trim()
  if (!id) return '未命名企微群'
  return `未命名企微群（${id.length > 10 ? id.slice(0, 10) + '…' : id}）`
}

function openArchivePreview(row: PeriodArchive) {
  previewTitle.value = `${periodLabel(row.period_type)} · ${formatGroupDisplay(row.group_name, row.chat_id)}（${formatPeriodKey(row.period_type, row.period_key)}）`
  previewContent.value = row.summary_markdown || '（无正文内容）'
  previewVisible.value = true
}

async function loadArchives() {
  loadingArchives.value = true
  try {
    archives.value = await listPeriodArchives({
      chat_id: archiveGroupFilter.value || undefined,
      period_type: archivePeriodFilter.value || undefined,
      limit: 100,
    })
  } catch (error) {
    MessagePlugin.error((error as Error).message || '加载自动归档失败')
  } finally {
    loadingArchives.value = false
  }
}

async function loadKBs() {
  try {
    const res = await listKBs()
    kbList.value = Array.isArray(res?.data) ? res.data : []
  } catch {
    kbList.value = []
  }
}

async function loadGroups() {
  loadingGroups.value = true
  try {
    groupConfigs.value = await listGroupConfigs()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '加载群策略失败')
  } finally {
    loadingGroups.value = false
  }
}

async function loadCandidates() {
  loadingCandidates.value = true
  try {
    const result = await listCandidates({
      status: statusFilter.value || undefined,
      group_id: groupFilter.value || undefined,
    })
    candidates.value = result.candidates
    selected.value = []
  } catch (error) {
    MessagePlugin.error((error as Error).message || '候选加载失败')
  } finally {
    loadingCandidates.value = false
  }
}

async function refreshAll() {
  await Promise.all([loadKBs(), loadGroups(), loadCandidates(), loadArchives()])
}

async function submitImport() {
  if (!importForm.group_id.trim()) {
    MessagePlugin.warning('请选择或填写目标群 ID')
    return
  }
  importing.value = true
  try {
    const result = await importChat({
      group_id: importForm.group_id,
      hours: importForm.hours,
      kb_id: importForm.kb_id || undefined,
      capture_mode: importForm.capture_mode || undefined,
    })
    const count = result?.imported ?? result?.accepted ?? 0
    MessagePlugin.success(`采集完成，更新 ${count} 项沉淀记录（水聊已自动过滤）`)
    await Promise.all([loadCandidates(), loadArchives()])
  } catch (error) {
    MessagePlugin.error((error as Error).message || '采集失败')
  } finally {
    importing.value = false
  }
}

async function review(decision: ReviewDecision) {
  reviewing.value = true
  try {
    await reviewCandidates({
      candidate_ids: selected.value,
      decision,
      reason: reason.value,
    })
    MessagePlugin.success(decision === 'approve' ? '审核通过并已发布到目标知识库' : '已驳回选中候选')
    reason.value = ''
    await loadCandidates()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '审核失败')
  } finally {
    reviewing.value = false
  }
}

function openGroupModal(row?: GroupCaptureConfig) {
  if (row) {
    editingGroup.value = true
    groupForm.chat_id = row.chat_id
    groupForm.group_name = row.group_name || ''
    groupForm.target_kb_id = row.target_kb_id
    groupForm.capture_mode = row.capture_mode || 'summary'
    groupForm.publish_mode = row.publish_mode || 'manual_review'
    groupForm.sensitivity_level = row.sensitivity_level || 'SENSITIVE'
    groupForm.summary_window_minutes = row.summary_window_minutes || 120
    groupForm.auto_save_images = Boolean(row.auto_save_images)
    groupForm.auto_save_files = Boolean(row.auto_save_files)
    groupForm.min_image_kb = Math.round((row.min_image_bytes ?? 15360) / 1024)
    groupForm.enabled = Boolean(row.enabled)
  } else {
    editingGroup.value = false
    groupForm.chat_id = ''
    groupForm.group_name = ''
    groupForm.target_kb_id = kbList.value[0]?.id || ''
    groupForm.capture_mode = 'summary'
    groupForm.publish_mode = 'auto_publish'
    groupForm.sensitivity_level = 'SENSITIVE'
    groupForm.summary_window_minutes = 120
    groupForm.auto_save_images = false
    groupForm.auto_save_files = false
    groupForm.min_image_kb = 15
    groupForm.enabled = true
  }
  groupModalVisible.value = true
}

async function saveGroup() {
  if (!groupForm.chat_id.trim() || !groupForm.target_kb_id.trim()) {
    MessagePlugin.warning('请填写企微群 ID 并选择目标知识库')
    return
  }
  savingGroup.value = true
  try {
    await upsertGroupConfig({
      chat_id: groupForm.chat_id.trim(),
      group_name: groupForm.group_name.trim(),
      target_kb_id: groupForm.target_kb_id.trim(),
      capture_mode: groupForm.capture_mode,
      publish_mode: groupForm.publish_mode,
      sensitivity_level: groupForm.sensitivity_level,
      summary_window_minutes: groupForm.summary_window_minutes,
      auto_save_images: groupForm.auto_save_images,
      auto_save_files: groupForm.auto_save_files,
      min_image_bytes: Math.max(0, Math.round((groupForm.min_image_kb || 0) * 1024)),
      enabled: groupForm.enabled,
    })
    MessagePlugin.success('群沉淀策略已保存')
    groupModalVisible.value = false
    await loadGroups()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '保存失败')
  } finally {
    savingGroup.value = false
  }
}

async function triggerRollupByChatId(chatId: string) {
  if (!chatId) return
  rollingUp.value = true
  try {
    const res = await triggerGroupRollup(chatId, 35)
    const updated = res.daily_updated + res.weekly_updated + res.monthly_updated
    if (updated > 0) {
      MessagePlugin.success(
        `已更新归档：日报 ${res.daily_updated} / 周报 ${res.weekly_updated} / 月报 ${res.monthly_updated}（跳过未变 ${res.skipped}）`,
      )
    } else {
      MessagePlugin.info(`归档已是最新（跳过未变化周期 ${res.skipped} 项）`)
    }
    activeTab.value = 'archives'
    await loadArchives()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '刷新日/周/月归档失败')
  } finally {
    rollingUp.value = false
  }
}

async function triggerRollup(row: GroupCaptureConfig) {
  await triggerRollupByChatId(row.chat_id)
}

async function triggerSummarize(row: GroupCaptureConfig) {
  try {
    const res = await summarizeGroup(row.chat_id)
    if (res) {
      MessagePlugin.success(`已为群「${formatGroupDisplay(row.group_name, row.chat_id)}」生成窗口总结`)
      activeTab.value = 'candidates'
      await loadCandidates()
    } else {
      MessagePlugin.info('当前时间窗内暂无新的有效文字或已转写语音消息')
    }
  } catch (error) {
    MessagePlugin.error((error as Error).message || '生成总结失败')
  }
}

async function removeGroup(row: GroupCaptureConfig) {
  try {
    await deleteGroupConfig(row.chat_id)
    MessagePlugin.success('已删除该群策略')
    await loadGroups()
  } catch (error) {
    MessagePlugin.error((error as Error).message || '删除失败')
  }
}

onMounted(refreshAll)
</script>

<style scoped>
.chat-capture-page { flex: 1; min-height: 0; height: 100%; overflow-y: auto; box-sizing: border-box; padding: 20px 24px; }
.page-header { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; }
.page-header h2 { margin: 0; font-size: 22px; }
.page-header p { margin: 6px 0 0; color: var(--td-text-color-secondary); }
.feature-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 6px; font-size: 12px; line-height: 1.5; color: var(--td-text-color-placeholder); }
.feature-meta-item { display: inline-flex; align-items: center; gap: 5px; cursor: help; border-bottom: 1px dashed transparent; transition: color 0.15s ease, border-color 0.15s ease; }
.feature-meta-item:hover { color: var(--td-text-color-primary); border-bottom-color: var(--td-border-level-2-color); }
.feature-meta-item.is-highlight { color: var(--td-text-color-secondary); }
.meta-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--td-success-color); flex-shrink: 0; }
.meta-sep { color: var(--td-border-level-2-color); user-select: none; }
.panel { margin-bottom: 16px; }
.review-bar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-bottom: 12px; }
.filter { width: 130px; }
.filter-wide { width: 170px; }
.reason { width: 220px; }
.content-cell { display: flex; flex-direction: column; gap: 4px; max-width: 460px; }
.content-text { white-space: pre-wrap; word-break: break-word; max-height: 160px; overflow-y: auto; }
.asr { color: var(--td-text-color-secondary); font-size: 12px; }
.reason-hint { color: var(--td-warning-color); font-size: 12px; }
.modal-tip { margin: 4px 0 12px; }
.group-form-scroll { max-height: 66vh; overflow-y: auto; padding-right: 8px; }
.archive-preview {
  white-space: pre-wrap;
  word-break: break-word;
  max-height: 65vh;
  overflow-y: auto;
  background: var(--td-bg-color-secondarycontainer);
  padding: 14px 16px;
  border-radius: 6px;
  font-size: 13px;
  line-height: 1.6;
  margin: 0;
}
</style>
