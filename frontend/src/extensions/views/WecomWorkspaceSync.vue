<template>
  <div class="wecom-sync-page">
    <header class="page-header">
      <div>
        <h2>企微办公空间同步（会议纪要 / 微盘）</h2>
        <p>通过容器化 wecom-cli Sidecar 自动增量同步企微会议纪要、转写原文与微盘受控文档至指定部门知识库。</p>
      </div>
      <t-space>
        <t-button theme="default" @click="refreshAll">刷新</t-button>
        <t-button theme="primary" @click="openModal()">新建同步策略</t-button>
      </t-space>
    </header>

    <t-alert theme="info" class="banner">
      所有拉取内容按外部主键 + 内容哈希自动幂等去重；入库时强制写入内容密级与归口部门，确保敏感数据仅走本地推理且严格受部门权限守卫保护。
    </t-alert>

    <t-tabs v-model="activeTab">
      <t-tab-panel value="configs" label="同步策略配置">
        <t-card class="panel">
          <t-table :data="configs" :columns="configColumns" row-key="id" :loading="loadingConfigs">
            <template #source_type="{ row }">
              <t-tag :theme="row.source_type === 'meeting' ? 'primary' : 'success'" variant="light">
                {{ row.source_type === 'meeting' ? '会议纪要' : '微盘目录' }}
              </t-tag>
            </template>
            <template #target_kb_id="{ row }">
              <span>{{ kbNameMap.get(row.target_kb_id) || row.target_kb_id }}</span>
            </template>
            <template #sensitivity_level="{ row }">
              <t-tooltip :content="getSensitivityMeta(row.sensitivity_level).description">
                <t-tag :theme="getSensitivityMeta(row.sensitivity_level).theme" variant="light">
                  {{ getSensitivityMeta(row.sensitivity_level).label }}
                </t-tag>
              </t-tooltip>
            </template>
            <template #enabled="{ row }">
              <t-tag :theme="row.enabled ? 'success' : 'default'" variant="light">
                {{ row.enabled ? '已启用' : '已停用' }}
              </t-tag>
            </template>
            <template #last_sync="{ row }">
              <div class="sync-status-cell">
                <span>{{ row.last_sync_status || '尚未同步' }}</span>
                <span v-if="row.last_sync_at" class="sub-text">{{ formatDateTime(row.last_sync_at) }}</span>
                <span v-if="row.last_sync_message" class="sub-text">{{ row.last_sync_message }}</span>
              </div>
            </template>
            <template #op="{ row }">
              <t-space size="small">
                <t-link theme="primary" @click="runSync(row)">立即同步</t-link>
                <t-link theme="default" @click="openModal(row)">编辑</t-link>
                <t-link theme="danger" @click="removeConfig(row)">删除</t-link>
              </t-space>
            </template>
          </t-table>
        </t-card>
      </t-tab-panel>

      <t-tab-panel value="items" label="同步台账记录">
        <t-card class="panel">
          <t-table :data="items" :columns="itemColumns" row-key="id" :loading="loadingItems">
            <template #source_type="{ row }">
              <t-tag :theme="row.source_type === 'meeting' ? 'primary' : 'success'" variant="light">
                {{ row.source_type === 'meeting' ? '会议纪要' : '微盘文件' }}
              </t-tag>
            </template>
            <template #target_kb_id="{ row }">
              <span>{{ kbNameMap.get(row.target_kb_id) || row.target_kb_id }}</span>
            </template>
            <template #status="{ row }">
              <t-tag :theme="row.status === 'synced' ? 'success' : 'danger'" variant="light">
                {{ row.status === 'synced' ? '已入库' : '失败' }}
              </t-tag>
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
            <template #synced_at="{ row }">
              <span>{{ formatDateTime(row.synced_at) }}</span>
            </template>
            <template #item_op="{ row }">
              <t-link
                v-if="row.knowledge_id && row.parse_status === 'failed'"
                theme="primary"
                @click="retryParse(row)"
              >
                重新解析
              </t-link>
              <span v-else class="sub-text">-</span>
            </template>
          </t-table>
        </t-card>
      </t-tab-panel>
    </t-tabs>

    <t-dialog
      v-model:visible="modalVisible"
      :header="editingId ? '编辑同步策略' : '新建同步策略'"
      :confirm-btn="{ content: '保存策略', loading: saving }"
      @confirm="saveConfig"
    >
      <t-form :data="form" label-width="115px">
        <t-form-item label="策略名称" required>
          <t-input v-model="form.name" placeholder="例如：研发周例会纪要同步" />
        </t-form-item>
        <t-form-item label="同步来源" required>
          <t-select v-model="form.source_type">
            <t-option value="meeting" label="企微会议纪要与转写原文" />
            <t-option value="wedrive" label="企微微盘指定空间/目录" />
          </t-select>
        </t-form-item>
        <t-form-item label="目标知识库" required>
          <t-select v-model="form.target_kb_id" filterable placeholder="选择入库目标知识库">
            <t-option v-for="kb in kbList" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
        </t-form-item>
        <t-form-item label="数据密级" :help="getSensitivityMeta(form.sensitivity_level).description">
          <t-select v-model="form.sensitivity_level">
            <t-option
              v-for="lv in SENSITIVITY_LEVELS"
              :key="lv.value"
              :value="lv.value"
              :label="lv.label"
            />
          </t-select>
        </t-form-item>
        <t-form-item v-if="form.source_type === 'meeting'" label="回溯窗口(时)">
          <t-input-number v-model="form.lookback_hours" :min="1" :max="720" theme="normal" />
        </t-form-item>
        <t-form-item v-if="form.source_type === 'wedrive'" label="微盘空间 ID">
          <t-input v-model="form.space_id" placeholder="企微微盘 space_id（留空同步默认空间）" />
        </t-form-item>
        <t-form-item v-if="form.source_type === 'wedrive'" label="微盘目录 ID">
          <t-input v-model="form.folder_id" placeholder="微盘 folder_id（留空同步根目录）" />
        </t-form-item>
        <t-form-item label="轮询周期(分)">
          <t-input-number v-model="form.sync_interval_minutes" :min="5" :max="1440" theme="normal" />
        </t-form-item>
        <t-form-item label="启用定时同步">
          <t-switch v-model="form.enabled" />
        </t-form-item>
      </t-form>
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
import {
  deleteWecomSyncConfig,
  listWecomSyncConfigs,
  listWecomSyncItems,
  reparseKnowledgeDoc,
  triggerWecomSync,
  upsertWecomSyncConfig,
  type WecomSourceType,
  type WecomSyncConfig,
  type WecomSyncItem,
} from '@/extensions/api/wecomWorkspace'

const activeTab = ref('configs')
const kbList = ref<KBItem[]>([])
const configs = ref<WecomSyncConfig[]>([])
const items = ref<WecomSyncItem[]>([])
const loadingConfigs = ref(false)
const loadingItems = ref(false)
const modalVisible = ref(false)
const saving = ref(false)
const editingId = ref('')

const form = reactive<{
  name: string
  source_type: WecomSourceType
  target_kb_id: string
  sensitivity_level: SensitivityLevel
  space_id: string
  folder_id: string
  lookback_hours: number
  sync_interval_minutes: number
  enabled: boolean
}>({
  name: '',
  source_type: 'meeting',
  target_kb_id: '',
  sensitivity_level: 'SENSITIVE',
  space_id: '',
  folder_id: '',
  lookback_hours: 72,
  sync_interval_minutes: 60,
  enabled: true,
})

const kbNameMap = computed(() => {
  const m = new Map<string, string>()
  kbList.value.forEach((kb) => m.set(kb.id, kb.name))
  return m
})

const configColumns = computed(() => [
  { colKey: 'name', title: '策略名称', width: 170, ellipsis: true },
  { colKey: 'source_type', title: '来源', width: 105, cell: 'source_type' },
  { colKey: 'target_kb_id', title: '目标知识库', width: 170, ellipsis: true, cell: 'target_kb_id' },
  { colKey: 'sensitivity_level', title: '数据密级', width: 175, cell: 'sensitivity_level' },
  { colKey: 'sync_interval_minutes', title: '周期(分)', width: 90 },
  { colKey: 'enabled', title: '状态', width: 90, cell: 'enabled' },
  { colKey: 'last_sync', title: '最近同步结果', cell: 'last_sync' },
  { colKey: 'op', title: '操作', width: 185, cell: 'op' },
])

const itemColumns = computed(() => [
  { colKey: 'source_type', title: '来源', width: 100, cell: 'source_type' },
  { colKey: 'title', title: '文档标题', ellipsis: true },
  { colKey: 'external_id', title: '外部主键', width: 165, ellipsis: true },
  { colKey: 'target_kb_id', title: '目标知识库', width: 155, ellipsis: true, cell: 'target_kb_id' },
  { colKey: 'status', title: '同步状态', width: 90, cell: 'status' },
  { colKey: 'parse_status', title: '解析状态', width: 100, cell: 'parse_status' },
  { colKey: 'synced_at', title: '同步时间', width: 170, cell: 'synced_at' },
  { colKey: 'item_op', title: '操作', width: 90, cell: 'item_op' },
])

async function loadKBs() {
  try {
    const res = await listKBs()
    kbList.value = Array.isArray(res?.data) ? res.data : []
  } catch {
    kbList.value = []
  }
}

async function loadConfigs() {
  loadingConfigs.value = true
  try {
    configs.value = await listWecomSyncConfigs()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载同步策略失败')
  } finally {
    loadingConfigs.value = false
  }
}

async function loadItems() {
  loadingItems.value = true
  try {
    items.value = await listWecomSyncItems()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载同步台账失败')
  } finally {
    loadingItems.value = false
  }
}

async function refreshAll() {
  await Promise.all([loadKBs(), loadConfigs(), loadItems()])
}

function openModal(row?: WecomSyncConfig) {
  if (row) {
    editingId.value = row.id
    form.name = row.name
    form.source_type = row.source_type
    form.target_kb_id = row.target_kb_id
    form.sensitivity_level = row.sensitivity_level || 'SENSITIVE'
    form.space_id = row.space_id || ''
    form.folder_id = row.folder_id || ''
    form.lookback_hours = row.lookback_hours || 72
    form.sync_interval_minutes = row.sync_interval_minutes || 60
    form.enabled = Boolean(row.enabled)
  } else {
    editingId.value = ''
    form.name = ''
    form.source_type = 'meeting'
    form.target_kb_id = kbList.value[0]?.id || ''
    form.sensitivity_level = 'SENSITIVE'
    form.space_id = ''
    form.folder_id = ''
    form.lookback_hours = 72
    form.sync_interval_minutes = 60
    form.enabled = true
  }
  modalVisible.value = true
}

async function saveConfig() {
  if (!form.name.trim() || !form.target_kb_id.trim()) {
    MessagePlugin.warning('请填写策略名称并选择目标知识库')
    return
  }
  saving.value = true
  try {
    await upsertWecomSyncConfig({
      id: editingId.value || undefined,
      name: form.name.trim(),
      source_type: form.source_type,
      target_kb_id: form.target_kb_id.trim(),
      sensitivity_level: form.sensitivity_level,
      space_id: form.space_id.trim(),
      folder_id: form.folder_id.trim(),
      lookback_hours: form.lookback_hours,
      sync_interval_minutes: form.sync_interval_minutes,
      enabled: form.enabled,
    })
    MessagePlugin.success('同步策略已保存')
    modalVisible.value = false
    await loadConfigs()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存失败')
  } finally {
    saving.value = false
  }
}

async function runSync(row: WecomSyncConfig) {
  try {
    const res = await triggerWecomSync(row.id)
    MessagePlugin.success(`同步完成：新增 ${res.created}，更新 ${res.updated}，跳过 ${res.skipped}，失败 ${res.failed}`)
    await Promise.all([loadConfigs(), loadItems()])
  } catch (e: any) {
    MessagePlugin.error(e?.message || '触发同步失败')
  }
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

async function retryParse(row: WecomSyncItem) {
  if (!row.knowledge_id) return
  try {
    await reparseKnowledgeDoc(row.knowledge_id)
    MessagePlugin.success(`已重新提交「${row.title}」解析任务`)
    await loadItems()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '触发重新解析失败')
  }
}

async function removeConfig(row: WecomSyncConfig) {
  try {
    await deleteWecomSyncConfig(row.id)
    MessagePlugin.success('已删除同步策略')
    await loadConfigs()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '删除失败')
  }
}

onMounted(refreshAll)

useAssistantPageContext(() => ({
  page: 'wecom_workspace',
  section: activeTab.value,
}))
</script>

<style scoped>
.wecom-sync-page { flex: 1; min-height: 0; height: 100%; overflow-y: auto; box-sizing: border-box; padding: 20px 24px; }
.page-header { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; }
.page-header h2 { margin: 0; font-size: 22px; }
.page-header p { margin: 6px 0 0; color: var(--td-text-color-secondary); }
.banner { margin: 16px 0; }
.panel { margin-bottom: 16px; }
.sync-status-cell { display: flex; flex-direction: column; gap: 2px; }
.sub-text { color: var(--td-text-color-secondary); font-size: 12px; }
</style>
