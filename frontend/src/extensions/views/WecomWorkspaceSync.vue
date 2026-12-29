<template>
  <div class="wecom-sync-page">
    <header class="page-header">
      <div>
        <h2>会议与微盘同步（企微会议 / 腾讯会议 / 微盘）</h2>
        <p>自动增量同步企业微信会议纪要、独立版腾讯会议（商业版/企业版）云录制与智能纪要，以及企微微盘文档至指定知识库。</p>
        <div class="feature-meta">
          <t-tooltip content="重复拉取同一场会议纪要或未修改的微盘文件时自动跳过，避免知识库出现重复文档。">
            <span class="feature-meta-item is-highlight"><i class="meta-dot" />增量自动去重</span>
          </t-tooltip>
          <span class="meta-sep" aria-hidden="true">·</span>
          <t-tooltip content="同步入库时自动打标数据密级与归口部门，严格受部门权限与访问守卫保护。">
            <span class="feature-meta-item">密级与部门归口</span>
          </t-tooltip>
          <span class="meta-sep" aria-hidden="true">·</span>
          <t-tooltip content="标记为敏感/机密的同步文档永久锁定内网本地推理与向量化，不外发公网大模型。">
            <span class="feature-meta-item">敏感内容本地推理</span>
          </t-tooltip>
        </div>
      </div>
      <t-space>
        <t-button theme="default" @click="refreshAll">刷新</t-button>
        <t-button theme="primary" @click="openModal()">新建同步策略</t-button>
      </t-space>
    </header>

    <t-tabs v-model="activeTab">
      <t-tab-panel value="configs" label="同步策略配置">
        <t-card class="panel">
          <t-table :data="configs" :columns="configColumns" row-key="id" :loading="loadingConfigs">
            <template #source_type="{ row }">
              <t-tag :theme="sourceTypeTheme(row.source_type)" variant="light">
                {{ sourceTypeLabel(row.source_type) }}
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
              <t-tag :theme="sourceTypeTheme(row.source_type)" variant="light">
                {{ sourceTypeLabel(row.source_type) }}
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

      <t-tab-panel value="wemeet" label="腾讯会议凭证（商业版/企业版）">
        <t-card class="panel" :loading="loadingWemeet">
          <div class="wemeet-cred-header">
            <div>
              <h3>腾讯会议 REST API 直连凭证</h3>
              <p class="sub-text">
                支持独立版腾讯会议 App（商业版 / 企业版）云录制、AI 智能纪要与发言转写全文自动沉淀。
                请在腾讯会议管理后台「高级 → REST API / 自建应用」获取以下参数，SecretKey 将经 AES-256-GCM 加密落盘存储。
              </p>
            </div>
            <t-tag :theme="wemeetView?.configured ? 'success' : 'warning'" variant="light">
              {{
                wemeetView?.configured
                  ? wemeetView.source === 'env'
                    ? '已就绪（环境变量）'
                    : '已就绪（已加密保存）'
                  : '尚未配置'
              }}
            </t-tag>
          </div>

          <t-form :data="wemeetForm" label-width="150px" class="wemeet-form">
            <t-form-item label="企业 ID (AppId)" required>
              <t-input v-model="wemeetForm.app_id" placeholder="腾讯会议管理后台获取的企业 AppId" />
            </t-form-item>
            <t-form-item label="应用 ID (SdkId)">
              <t-input v-model="wemeetForm.sdk_id" placeholder="自建应用 SdkId（有则必填，无则留空）" />
            </t-form-item>
            <t-form-item label="SecretId (X-TC-Key)" required>
              <t-input v-model="wemeetForm.secret_id" placeholder="REST API 的 SecretId" />
            </t-form-item>
            <t-form-item label="SecretKey" :required="!wemeetView?.has_secret_key">
              <t-input
                v-model="wemeetForm.secret_key"
                type="password"
                :placeholder="wemeetView?.has_secret_key ? '已加密保存（留空则保持原密钥不变）' : '请输入 REST API SecretKey'"
              />
            </t-form-item>
            <t-form-item
              label="默认操作者 ID"
              help="用于查询云录制列表与智能纪要权限（一般填写管理员的腾讯会议 userid）"
            >
              <t-input v-model="wemeetForm.operator_id" placeholder="例如：admin 或企业成员 userid" />
            </t-form-item>
            <t-form-item label="操作者 ID 类型">
              <t-radio-group v-model="wemeetForm.operator_id_type">
                <t-radio :value="1">企业用户 userid (1)</t-radio>
                <t-radio :value="2">OpenID (2)</t-radio>
              </t-radio-group>
            </t-form-item>
            <t-form-item label="API 网关地址">
              <t-input v-model="wemeetForm.api_base" placeholder="https://api.meeting.qq.com" />
            </t-form-item>

            <t-divider align="left">事件订阅 Webhook（可选，开启后散会生成纪要秒级自动入库）</t-divider>
            <t-form-item label="Webhook 回调地址">
              <div class="webhook-url-row">
                <t-input :value="wemeetWebhookUrl" readonly />
                <t-button variant="outline" size="small" @click="copyWebhookUrl">复制</t-button>
              </div>
            </t-form-item>
            <t-form-item label="Webhook Token">
              <t-input v-model="wemeetForm.webhook_token" placeholder="腾讯会议后台事件订阅里配置的 Token（可选）" />
            </t-form-item>
            <t-form-item label="EncodingAESKey">
              <t-input
                v-model="wemeetForm.webhook_aes_key"
                type="password"
                :placeholder="wemeetView?.has_webhook_aes_key ? '已加密保存（留空保持不变）' : '43 位回调加解密密钥（可选）'"
              />
            </t-form-item>

            <t-form-item>
              <t-space>
                <t-button theme="primary" :loading="savingWemeet" @click="saveWemeet">保存加密凭证</t-button>
                <t-button variant="outline" :loading="testingWemeet" @click="testWemeet">测试连通性</t-button>
              </t-space>
            </t-form-item>
          </t-form>

          <t-alert
            v-if="wemeetTestMsg"
            :theme="wemeetTestOk ? 'success' : 'error'"
            :message="wemeetTestMsg"
            class="wemeet-test-alert"
          />
        </t-card>
      </t-tab-panel>
    </t-tabs>

    <t-dialog
      v-model:visible="modalVisible"
      :header="editingId ? '编辑同步策略' : '新建同步策略'"
      :confirm-btn="{ content: '保存策略', loading: saving }"
      @confirm="saveConfig"
    >
      <t-alert
        v-if="form.source_type === 'wemeet' && !wemeetView?.configured"
        theme="warning"
        class="dialog-warn"
      >
        尚未配置腾讯会议商业版/企业版凭证，保存后请先前往
        <t-link theme="primary" @click="jumpToWemeetTab">「腾讯会议凭证」</t-link>
        填入 AppId / SecretId / SecretKey 并测试连通性。
      </t-alert>

      <t-form :data="form" label-width="120px">
        <t-form-item label="策略名称" required>
          <t-input v-model="form.name" placeholder="例如：腾讯会议研发周例会沉淀" />
        </t-form-item>
        <t-form-item label="同步来源" required>
          <t-select v-model="form.source_type">
            <t-option value="wemeet" label="腾讯会议（商业版/企业版）云录制与智能纪要" />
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
        <t-form-item v-if="form.source_type === 'meeting' || form.source_type === 'wemeet'" label="回溯窗口(时)">
          <t-input-number v-model="form.lookback_hours" :min="1" :max="720" theme="normal" />
        </t-form-item>
        <t-form-item
          v-if="form.source_type === 'wemeet'"
          label="指定操作者 ID"
          help="可选：填指定主持人 userid 仅同步其名下会议；留空按默认凭证范围同步"
        >
          <t-input v-model="form.space_id" placeholder="留空使用默认操作者 / 企业范围" />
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
  getWemeetCredential,
  listWecomSyncConfigs,
  listWecomSyncItems,
  reparseKnowledgeDoc,
  saveWemeetCredential,
  testWemeetCredential,
  triggerWecomSync,
  upsertWecomSyncConfig,
  type WemeetCredentialView,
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

// 腾讯会议商业版/企业版凭证状态
const wemeetView = ref<WemeetCredentialView | null>(null)
const loadingWemeet = ref(false)
const savingWemeet = ref(false)
const testingWemeet = ref(false)
const wemeetTestMsg = ref('')
const wemeetTestOk = ref(false)

const wemeetForm = reactive({
  app_id: '',
  sdk_id: '',
  secret_id: '',
  secret_key: '',
  operator_id: '',
  operator_id_type: 1,
  api_base: 'https://api.meeting.qq.com',
  webhook_token: '',
  webhook_aes_key: '',
})

const wemeetWebhookUrl = computed(() => {
  if (typeof window === 'undefined') return '/api/v1/ext/wecom-workspace/wemeet/webhook'
  return `${window.location.origin}/api/v1/ext/wecom-workspace/wemeet/webhook`
})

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
  source_type: 'wemeet',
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

function sourceTypeLabel(st: WecomSourceType | string) {
  if (st === 'wemeet') return '腾讯会议'
  if (st === 'meeting') return '企微会议'
  return '企微微盘'
}

function sourceTypeTheme(st: WecomSourceType | string): 'primary' | 'warning' | 'success' {
  if (st === 'wemeet') return 'warning'
  if (st === 'meeting') return 'primary'
  return 'success'
}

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

async function loadWemeet() {
  loadingWemeet.value = true
  try {
    const v = await getWemeetCredential()
    wemeetView.value = v
    wemeetForm.app_id = v.app_id || ''
    wemeetForm.sdk_id = v.sdk_id || ''
    wemeetForm.secret_id = v.secret_id || ''
    wemeetForm.secret_key = ''
    wemeetForm.operator_id = v.operator_id || ''
    wemeetForm.operator_id_type = v.operator_id_type || 1
    wemeetForm.api_base = v.api_base || 'https://api.meeting.qq.com'
    wemeetForm.webhook_token = v.webhook_token || ''
    wemeetForm.webhook_aes_key = ''
  } catch {
    wemeetView.value = null
  } finally {
    loadingWemeet.value = false
  }
}

async function refreshAll() {
  await Promise.all([loadKBs(), loadConfigs(), loadItems(), loadWemeet()])
}

function jumpToWemeetTab() {
  modalVisible.value = false
  activeTab.value = 'wemeet'
}

async function copyWebhookUrl() {
  try {
    await navigator.clipboard.writeText(wemeetWebhookUrl.value)
    MessagePlugin.success('回调地址已复制')
  } catch {
    MessagePlugin.warning('复制失败，请手动选中复制')
  }
}

async function saveWemeet() {
  if (!wemeetForm.app_id.trim() || !wemeetForm.secret_id.trim()) {
    MessagePlugin.warning('请填写企业 AppId 和 SecretId')
    return
  }
  if (!wemeetView.value?.has_secret_key && !wemeetForm.secret_key.trim()) {
    MessagePlugin.warning('首次配置请填写 SecretKey')
    return
  }
  savingWemeet.value = true
  wemeetTestMsg.value = ''
  try {
    const v = await saveWemeetCredential({
      app_id: wemeetForm.app_id.trim(),
      sdk_id: wemeetForm.sdk_id.trim(),
      secret_id: wemeetForm.secret_id.trim(),
      secret_key: wemeetForm.secret_key.trim(),
      operator_id: wemeetForm.operator_id.trim(),
      operator_id_type: wemeetForm.operator_id_type,
      api_base: wemeetForm.api_base.trim(),
      webhook_token: wemeetForm.webhook_token.trim(),
      webhook_aes_key: wemeetForm.webhook_aes_key.trim(),
    })
    wemeetView.value = v
    wemeetForm.secret_key = ''
    wemeetForm.webhook_aes_key = ''
    MessagePlugin.success('腾讯会议凭证已加密保存')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存腾讯会议凭证失败')
  } finally {
    savingWemeet.value = false
  }
}

async function testWemeet() {
  testingWemeet.value = true
  wemeetTestMsg.value = ''
  try {
    const res = await testWemeetCredential({
      app_id: wemeetForm.app_id.trim(),
      sdk_id: wemeetForm.sdk_id.trim(),
      secret_id: wemeetForm.secret_id.trim(),
      secret_key: wemeetForm.secret_key.trim(),
      operator_id: wemeetForm.operator_id.trim(),
      operator_id_type: wemeetForm.operator_id_type,
      api_base: wemeetForm.api_base.trim(),
    })
    wemeetTestOk.value = Boolean(res.ok)
    wemeetTestMsg.value = res.message || '腾讯会议接口连通正常'
    MessagePlugin.success(wemeetTestMsg.value)
  } catch (e: any) {
    wemeetTestOk.value = false
    wemeetTestMsg.value = e?.message || '连通性测试失败，请检查 AppId / SecretId / SecretKey 与网络放行'
    MessagePlugin.error(wemeetTestMsg.value)
  } finally {
    testingWemeet.value = false
  }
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
    form.source_type = 'wemeet'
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
    const isWedrive = form.source_type === 'wedrive'
    await upsertWecomSyncConfig({
      id: editingId.value || undefined,
      name: form.name.trim(),
      source_type: form.source_type,
      target_kb_id: form.target_kb_id.trim(),
      sensitivity_level: form.sensitivity_level,
      space_id: form.source_type === 'meeting' ? '' : form.space_id.trim(),
      folder_id: isWedrive ? form.folder_id.trim() : '',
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
.feature-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 6px; font-size: 12px; line-height: 1.5; color: var(--td-text-color-placeholder); }
.feature-meta-item { display: inline-flex; align-items: center; gap: 5px; cursor: help; border-bottom: 1px dashed transparent; transition: color 0.15s ease, border-color 0.15s ease; }
.feature-meta-item:hover { color: var(--td-text-color-primary); border-bottom-color: var(--td-border-level-2-color); }
.feature-meta-item.is-highlight { color: var(--td-text-color-secondary); }
.meta-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--td-success-color); flex-shrink: 0; }
.meta-sep { color: var(--td-border-level-2-color); user-select: none; }
.panel { margin-bottom: 16px; }
.sync-status-cell { display: flex; flex-direction: column; gap: 2px; }
.sub-text { color: var(--td-text-color-secondary); font-size: 12px; }
.wemeet-cred-header { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; margin-bottom: 20px; }
.wemeet-cred-header h3 { margin: 0 0 6px; font-size: 16px; }
.wemeet-form { max-width: 720px; }
.webhook-url-row { display: flex; gap: 8px; width: 100%; align-items: center; }
.wemeet-test-alert { margin-top: 16px; max-width: 720px; }
.dialog-warn { margin-bottom: 14px; }
</style>
