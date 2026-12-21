<template>
  <div class="hybrid-routing">
    <div class="section-header">
      <h2>{{ t('menu.hybridRouting') }}</h2>
      <span class="section-desc">「部门授权」管谁能看；「数据密级」管能不能发给云端大模型——标注「仅限本地AI」的资料绝不出企业内网。</span>
    </div>

    <t-alert
      :theme="cloudEffective ? 'warning' : 'success'"
      :message="cloudEffective
        ? '当前云端大模型已开启：仅「公开」「内部普通」资料可使用云端 AI，所有「内部敏感」「核心机密」资料永久锁定内网本地模型。'
        : (cloudEnvUnlocked
          ? '服务器云端通道已允许，但下方应用开关处于关闭状态——当前全部问答均仅走内网本地模型。'
          : '服务器处于纯本地安全模式（HYBRID_CLOUD_EGRESS_ENABLED 未开启）——当前全部问答强制仅走内网本地模型，绝不出内网。')"
    />

    <t-tabs v-model="activeTab" style="margin-top: 16px">
      <t-tab-panel value="audit" label="全链路零出网自检">
        <EgressAuditPanel :active="activeTab === 'audit'" />
      </t-tab-panel>

      <t-tab-panel value="policy" label="混合路由策略与本地模型池">
        <t-form :data="form" label-width="180px" style="max-width: 720px; margin-top: 12px">
          <t-form-item label="允许非敏感数据走云 API">
            <t-switch v-model="form.cloud_enabled" :disabled="!isSystemAdmin || !cloudEnvUnlocked" />
            <span class="hint">需同时满足环境变量 HYBRID_CLOUD_EGRESS_ENABLED=true 才真正生效</span>
          </t-form-item>

          <t-form-item label="允许走云最高敏感级别">
            <t-select v-model="form.cloud_allowed_max_level" :disabled="!isSystemAdmin" style="width: 300px">
              <t-option v-for="lv in CLOUD_ELIGIBLE_LEVELS" :key="lv.value" :value="lv.value" :label="lv.label" />
            </t-select>
            <span class="hint">{{ getSensitivityMeta(form.cloud_allowed_max_level).description }}</span>
          </t-form-item>

          <t-form-item label="本地对话模型 (LLM)">
            <t-select v-model="form.local_chat_model_id" clearable :disabled="!isSystemAdmin" placeholder="仅可选 source=local 模型" style="width: 360px">
              <t-option v-for="m in localModels('KnowledgeQA')" :key="m.id" :value="m.id" :label="`${m.name} (${m.id.slice(0, 8)})`" />
            </t-select>
          </t-form-item>

          <t-form-item label="本地重排模型 (Rerank)">
            <t-select v-model="form.local_rerank_model_id" clearable :disabled="!isSystemAdmin" placeholder="仅可选 source=local 模型" style="width: 360px">
              <t-option v-for="m in localModels('Rerank')" :key="m.id" :value="m.id" :label="`${m.name} (${m.id.slice(0, 8)})`" />
            </t-select>
          </t-form-item>

          <t-form-item label="本地多模态模型 (VLM)">
            <t-select v-model="form.local_vlm_model_id" clearable :disabled="!isSystemAdmin" placeholder="仅可选 source=local 模型" style="width: 360px">
              <t-option v-for="m in localModels('VLLM')" :key="m.id" :value="m.id" :label="`${m.name} (${m.id.slice(0, 8)})`" />
            </t-select>
          </t-form-item>

          <t-form-item label="本地语音转写模型 (ASR)">
            <t-select v-model="form.local_asr_model_id" clearable :disabled="!isSystemAdmin" placeholder="仅可选 source=local 模型" style="width: 360px">
              <t-option v-for="m in localModels('ASR')" :key="m.id" :value="m.id" :label="`${m.name} (${m.id.slice(0, 8)})`" />
            </t-select>
          </t-form-item>

          <t-form-item label="云端白名单域名">
            <t-input v-model="form.cloud_whitelist_domains" :disabled="!isSystemAdmin" placeholder="例如：dashscope.aliyuncs.com（逗号分隔）" />
          </t-form-item>

          <t-form-item v-if="isSystemAdmin">
            <t-button theme="primary" :loading="saving" @click="saveConfig">保存路由策略</t-button>
            <t-button theme="default" style="margin-left: 8px" :loading="loading" @click="loadAll">刷新</t-button>
          </t-form-item>
        </t-form>
      </t-tab-panel>

      <t-tab-panel value="kb" label="知识库敏感级别">
        <div class="hint" style="margin: 10px 0">
          未单独设置密级的知识库默认按最高保护「核心机密 · 仅限本地AI」处理；知识库密级不能低于其所属部门基线，且升级为「内部敏感 / 核心机密」前须先绑定本地向量模型（如 bge-m3），防止文档在向量化阶段出域。
        </div>
        <t-table row-key="id" :data="kbTableRows" :columns="kbColumns" :loading="loading" size="small" stripe hover>
          <template #embedding="{ row }">
            <t-tag v-if="row.embeddingModelName" :theme="row.embeddingIsLocal ? 'success' : 'warning'" variant="light">
              {{ row.embeddingIsLocal ? '本地' : '云端' }} · {{ row.embeddingModelName }}
            </t-tag>
            <span v-else class="hint">未绑定</span>
          </template>
          <template #level="{ row }">
            <t-tooltip :content="getSensitivityMeta(row.level).description">
              <t-tag :theme="getSensitivityMeta(row.level).theme" variant="light">
                {{ getSensitivityMeta(row.level).label }}
              </t-tag>
            </t-tooltip>
          </template>
          <template #op="{ row }">
            <div class="inline-op">
              <t-select
                v-model="row.draftLevel"
                size="small"
                style="width: 220px"
                :disabled="!isSystemAdmin"
              >
                <t-option v-for="lv in SENSITIVITY_LEVELS" :key="lv.value" :value="lv.value" :label="lv.label" />
              </t-select>
              <t-button v-if="isSystemAdmin" size="small" theme="primary" variant="outline" @click="saveKB(row)">保存</t-button>
            </div>
          </template>
        </t-table>
      </t-tab-panel>

      <t-tab-panel value="dept" label="部门敏感基线">
        <div class="hint" style="margin: 10px 0">
          给财务、人事、法务、质量等高敏部门设为「内部敏感」或「核心机密」后，该部门相关知识库与成员问答会自动强制仅用本地 AI。
        </div>
        <t-table row-key="id" :data="deptTableRows" :columns="deptColumns" :loading="loading" size="small" stripe hover>
          <template #level="{ row }">
            <t-tooltip :content="getSensitivityMeta(row.level).description">
              <t-tag :theme="getSensitivityMeta(row.level).theme" variant="light">
                {{ getSensitivityMeta(row.level).label }}
              </t-tag>
            </t-tooltip>
          </template>
          <template #op="{ row }">
            <div class="inline-op">
              <t-select
                v-model="row.draftLevel"
                size="small"
                style="width: 220px"
                :disabled="!isSystemAdmin"
              >
                <t-option v-for="lv in SENSITIVITY_LEVELS" :key="lv.value" :value="lv.value" :label="lv.label" />
              </t-select>
              <t-button v-if="isSystemAdmin" size="small" theme="primary" variant="outline" @click="saveDept(row)">保存</t-button>
            </div>
          </template>
        </t-table>
      </t-tab-panel>
    </t-tabs>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { useAuthStore } from '@/stores/auth'
import { useAssistantPageContext } from '@/composables/useAssistantPageContext'
import {
  CLOUD_ELIGIBLE_LEVELS,
  SENSITIVITY_LEVELS,
  getSensitivityMeta,
  type SensitivityLevel,
} from '@/config/sensitivityLevel'
import {
  getHybridConfig,
  listHybridLevels,
  setDeptSensitivity,
  setKBSensitivity,
  updateHybridConfig,
  type HybridModelSummary,
} from '@/extensions/api/hybrid-routing'
import { listDepartments, listKBs } from '@/extensions/api/doc-governance'
import EgressAuditPanel from './EgressAuditPanel.vue'

const { t } = useI18n()
const authStore = useAuthStore()
const isSystemAdmin = computed(() => authStore.isSystemAdmin)

const activeTab = ref('audit')
const loading = ref(false)
const saving = ref(false)
const cloudEnvUnlocked = ref(false)
const cloudEffective = ref(false)
const models = ref<HybridModelSummary[]>([])

const form = reactive({
  cloud_enabled: false,
  cloud_allowed_max_level: 'INTERNAL' as 'PUBLIC' | 'INTERNAL',
  local_chat_model_id: '',
  local_rerank_model_id: '',
  local_vlm_model_id: '',
  local_asr_model_id: '',
  cloud_whitelist_domains: '',
})

interface KBTableRow {
  id: string
  name: string
  level: SensitivityLevel
  draftLevel: SensitivityLevel
  embeddingModelId: string
  embeddingModelName: string
  embeddingIsLocal: boolean
}

interface DeptTableRow {
  id: number
  name: string
  level: SensitivityLevel
  draftLevel: SensitivityLevel
}

const kbTableRows = ref<KBTableRow[]>([])
const deptTableRows = ref<DeptTableRow[]>([])

const kbColumns = [
  { colKey: 'name', title: '知识库名称', width: 200 },
  { colKey: 'embedding', title: '当前向量模型', width: 240 },
  { colKey: 'level', title: '当前数据密级', width: 205 },
  { colKey: 'op', title: '调整密级' },
]

const deptColumns = [
  { colKey: 'id', title: '部门 ID', width: 110 },
  { colKey: 'name', title: '部门名称', width: 220 },
  { colKey: 'level', title: '当前最低密级', width: 210 },
  { colKey: 'op', title: '调整最低密级' },
]

function localModels(modelType: string) {
  return models.value.filter(m => m.is_local && m.type === modelType)
}

async function loadAll() {
  loading.value = true
  try {
    const [cfgRes, levelsRes, kbRes, deptRes] = await Promise.all([
      getHybridConfig(),
      listHybridLevels(),
      listKBs().catch(() => ({ data: [] })),
      listDepartments().catch(() => ({ data: [] })),
    ])
    if (cfgRes?.config) {
      form.cloud_enabled = Boolean(cfgRes.config.cloud_enabled)
      form.cloud_allowed_max_level = cfgRes.config.cloud_allowed_max_level || 'INTERNAL'
      form.local_chat_model_id = cfgRes.config.local_chat_model_id || ''
      form.local_rerank_model_id = cfgRes.config.local_rerank_model_id || ''
      form.local_vlm_model_id = cfgRes.config.local_vlm_model_id || ''
      form.local_asr_model_id = cfgRes.config.local_asr_model_id || ''
      form.cloud_whitelist_domains = cfgRes.config.cloud_whitelist_domains || ''
    }
    cloudEnvUnlocked.value = Boolean(cfgRes?.cloud_env_unlocked)
    cloudEffective.value = Boolean(cfgRes?.cloud_effective)
    models.value = cfgRes?.models || []

    const modelMap = new Map<string, HybridModelSummary>()
    models.value.forEach(m => modelMap.set(m.id, m))

    const kbLevelMap = new Map<string, SensitivityLevel>()
    ;(levelsRes?.knowledge_bases || []).forEach(r => kbLevelMap.set(r.kb_id, r.level))
    const kbEmbMap = levelsRes?.kb_embeddings || {}
    kbTableRows.value = (kbRes.data || []).map(kb => {
      const lv = kbLevelMap.get(kb.id) || 'RESTRICTED'
      const embId = kbEmbMap[kb.id] || ''
      const embModel = embId ? modelMap.get(embId) : undefined
      return {
        id: kb.id,
        name: kb.name,
        level: lv,
        draftLevel: lv,
        embeddingModelId: embId,
        embeddingModelName: embModel?.name || embId,
        embeddingIsLocal: Boolean(embModel?.is_local),
      }
    })

    const deptLevelMap = new Map<number, SensitivityLevel>()
    ;(levelsRes?.departments || []).forEach(r => deptLevelMap.set(r.dept_id, r.level))
    deptTableRows.value = (deptRes.data || []).map(d => {
      const lv = deptLevelMap.get(d.id) || 'INTERNAL'
      return { id: d.id, name: d.name, level: lv, draftLevel: lv }
    })
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载混合部署配置失败')
  } finally {
    loading.value = false
  }
}

async function saveConfig() {
  saving.value = true
  try {
    await updateHybridConfig({ ...form })
    MessagePlugin.success('混合路由策略已保存')
    await loadAll()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存失败')
  } finally {
    saving.value = false
  }
}

async function saveKB(row: KBTableRow) {
  const requiresLocal = row.draftLevel === 'SENSITIVE' || row.draftLevel === 'RESTRICTED'
  if (requiresLocal && row.embeddingModelId && !row.embeddingIsLocal) {
    MessagePlugin.warning(
      `知识库「${row.name}」当前绑定云端向量模型「${row.embeddingModelName}」，升级为内部敏感/核心机密前请先在知识库设置中改用本地向量模型（如 bge-m3）`,
    )
    return
  }
  try {
    await setKBSensitivity(row.id, row.draftLevel)
    row.level = row.draftLevel
    MessagePlugin.success(`已更新知识库「${row.name}」敏感级别`)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '更新失败')
  }
}

async function saveDept(row: DeptTableRow) {
  try {
    await setDeptSensitivity(row.id, row.draftLevel)
    row.level = row.draftLevel
    MessagePlugin.success(`已更新部门「${row.name}」基线级别`)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '更新失败')
  }
}

onMounted(loadAll)

useAssistantPageContext(() => ({
  page: 'hybrid_routing',
  section: activeTab.value,
}))
</script>

<style scoped>
.hybrid-routing { flex: 1; min-height: 0; height: 100%; overflow-y: auto; box-sizing: border-box; padding: 20px 24px; }
.section-header { margin-bottom: 14px; }
.section-header h2 { margin: 0 0 4px; font-size: 20px; }
.section-desc { color: var(--td-text-color-secondary); font-size: 13px; }
.hint { margin-left: 10px; color: var(--td-text-color-secondary); font-size: 12px; }
.inline-op { display: flex; align-items: center; gap: 8px; }
</style>
