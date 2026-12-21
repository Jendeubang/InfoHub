<template>
  <div class="page-acl-panel">
    <!-- 全公司统一模块开关（含所有者与管理员） -->
    <div class="global-modules-card">
      <div class="global-modules-card__header">
        <div>
          <div class="global-modules-card__title">全公司统一模块开关（含所有者侧边栏）</div>
          <div class="global-modules-card__desc">
            关闭暂时用不上的功能模块后，全员（含所有者与管理员）左侧边栏立即隐藏，需要时随时重新打开即可恢复。「文档治理」与「系统设置」默认锁定开启以防误锁。
          </div>
        </div>
        <t-space size="small" break-line>
          <t-button size="small" variant="outline" @click="applyCoreGlobalPreset">
            精简模式（仅留核心 5 项）
          </t-button>
          <t-button size="small" variant="outline" @click="enableAllGlobalModules">
            全部开启
          </t-button>
          <t-button theme="primary" size="small" :loading="savingGlobal" @click="handleSaveGlobal">
            保存模块开关
          </t-button>
        </t-space>
      </div>

      <div class="global-modules-grid">
        <div
          v-for="p in pages"
          :key="p.key"
          class="module-toggle-item"
          :class="{
            'is-off': !isGlobalEnabled(p.key),
            'is-locked': isGlobalLocked(p.key),
          }"
        >
          <div class="module-toggle-item__info">
            <div class="module-toggle-item__name">
              <span>{{ p.label }}</span>
              <t-tag v-if="isGlobalLocked(p.key)" size="small" theme="primary" variant="light">
                防误锁必留
              </t-tag>
            </div>
            <div class="module-toggle-item__desc">{{ p.desc }}</div>
          </div>
          <t-switch
            size="small"
            :value="isGlobalEnabled(p.key)"
            :disabled="isGlobalLocked(p.key)"
            @change="(val: boolean) => toggleGlobalModule(p.key, val)"
          />
        </div>
      </div>
    </div>

    <t-alert
      theme="info"
      message="下方可进一步按角色（访客 / 编辑 / 管理员）细分每个已启用模块的访问权限；若上方全公司开关已关闭某模块，则全员均不显示。"
      style="margin-bottom: 14px"
    />

    <div class="toolbar">
      <t-space size="small" break-line>
        <t-button size="small" variant="outline" @click="applyMinimalEmployeePreset">
          套用「极简员工端」（员工仅看对话/知识库/产物）
        </t-button>
        <t-button size="small" variant="outline" @click="restoreDefaults">
          恢复系统默认矩阵
        </t-button>
        <t-button size="small" :loading="loading" @click="loadPolicies">刷新</t-button>
      </t-space>
      <t-button theme="primary" size="small" :loading="saving" @click="handleSave">
        保存全部配置
      </t-button>
    </div>

    <t-table
      row-key="key"
      :data="pages"
      :columns="columns"
      :loading="loading"
      bordered
      hover
      stripe
      size="small"
    >
      <template #page="{ row }">
        <div class="page-cell">
          <div class="page-cell__top">
            <span class="page-cell__name">{{ row.label }}</span>
            <t-tag size="small" variant="light" :theme="groupTheme(row.group)">
              {{ groupLabel(row.group) }}
            </t-tag>
            <t-tag v-if="!isGlobalEnabled(row.key)" size="small" theme="default" variant="light">
              全局已隐藏
            </t-tag>
          </div>
          <div class="page-cell__desc">{{ row.desc }}</div>
        </div>
      </template>

      <template #viewer="{ row }">
        <div class="check-cell">
          <t-checkbox
            :checked="hasPage('viewer', row.key)"
            @change="(val: boolean) => togglePage('viewer', row.key, val)"
          />
        </div>
      </template>

      <template #contributor="{ row }">
        <div class="check-cell">
          <t-checkbox
            :checked="hasPage('contributor', row.key)"
            @change="(val: boolean) => togglePage('contributor', row.key, val)"
          />
        </div>
      </template>

      <template #admin="{ row }">
        <div class="check-cell">
          <t-tooltip
            v-if="isAdminLocked(row.key)"
            content="为避免管理员把自己锁在后台之外，此基础管理页面默认保持开启"
          >
            <t-checkbox :checked="true" disabled />
          </t-tooltip>
          <t-checkbox
            v-else
            :checked="hasPage('admin', row.key)"
            @change="(val: boolean) => togglePage('admin', row.key, val)"
          />
        </div>
      </template>
    </t-table>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref, watch } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import {
  getPageACLPolicies,
  savePageACLPolicies,
  type PageDefinition,
} from '@/extensions/api/page-acl'
import { useMenuStore } from '@/stores/menu'

const props = defineProps<{ active: boolean }>()

const menuStore = useMenuStore()
const loading = ref(false)
const saving = ref(false)
const savingGlobal = ref(false)
const pages = ref<PageDefinition[]>([])
const defaults = ref<Record<string, string[]>>({})
const globalModules = ref<string[]>([])
const lockedGlobalPages = ref<string[]>(['doc-governance', 'settings'])
const policies = reactive<Record<string, string[]>>({
  viewer: [],
  contributor: [],
  admin: [],
})

const columns = [
  { colKey: 'page', title: '功能页面', minWidth: 280 },
  { colKey: 'viewer', title: '访客 (Viewer)', width: 155, align: 'center' as const },
  { colKey: 'contributor', title: '编辑 (Contributor)', width: 175, align: 'center' as const },
  { colKey: 'admin', title: '管理员 (Admin)', width: 165, align: 'center' as const },
]

function groupLabel(g: string) {
  if (g === 'workspace') return '工作台'
  if (g === 'governance') return '治理与协同'
  return '系统与合规'
}

function groupTheme(g: string): 'primary' | 'success' | 'warning' {
  if (g === 'workspace') return 'primary'
  if (g === 'governance') return 'success'
  return 'warning'
}

function isAdminLocked(pageKey: string) {
  return pageKey === 'doc-governance' || pageKey === 'settings'
}

function isGlobalLocked(pageKey: string) {
  return lockedGlobalPages.value.includes(pageKey)
}

function isGlobalEnabled(pageKey: string) {
  if (isGlobalLocked(pageKey)) return true
  return globalModules.value.includes(pageKey)
}

function toggleGlobalModule(pageKey: string, checked: boolean) {
  if (isGlobalLocked(pageKey)) return
  const cur = new Set(globalModules.value)
  if (checked) cur.add(pageKey)
  else cur.delete(pageKey)
  for (const locked of lockedGlobalPages.value) cur.add(locked)
  globalModules.value = Array.from(cur)
}

function applyCoreGlobalPreset() {
  globalModules.value = ['creatChat', 'knowledge-bases', 'artifacts', 'doc-governance', 'settings']
  MessagePlugin.info('已切换预览「精简模式」（仅留对话/知识库/产物/文档治理/设置），点击「保存模块开关」立即生效')
}

function enableAllGlobalModules() {
  globalModules.value = pages.value.map((p) => p.key)
  MessagePlugin.info('已预览全部开启，点击「保存模块开关」立即生效')
}

function hasPage(role: string, pageKey: string) {
  return Array.isArray(policies[role]) && policies[role].includes(pageKey)
}

function togglePage(role: string, pageKey: string, checked: boolean) {
  const cur = new Set(policies[role] || [])
  if (checked) cur.add(pageKey)
  else cur.delete(pageKey)
  policies[role] = Array.from(cur)
}

function applyMinimalEmployeePreset() {
  policies.viewer = ['creatChat', 'knowledge-bases', 'artifacts', 'settings']
  policies.contributor = ['creatChat', 'knowledge-bases', 'artifacts', 'doc-governance', 'settings']
  MessagePlugin.info('已预览套用「极简员工端」配置，请点击「保存权限配置」使其生效')
}

function restoreDefaults() {
  for (const role of ['viewer', 'contributor', 'admin']) {
    policies[role] = [...(defaults.value[role] || [])]
  }
  MessagePlugin.info('已恢复默认矩阵，请点击「保存权限配置」保存')
}

async function loadPolicies() {
  loading.value = true
  try {
    const res = await getPageACLPolicies()
    const data = res?.data
    if (data) {
      pages.value = data.pages || []
      defaults.value = data.defaults || {}
      lockedGlobalPages.value = data.locked_global_pages?.length
        ? data.locked_global_pages
        : ['doc-governance', 'settings']
      globalModules.value = data.global_modules?.length
        ? [...data.global_modules]
        : pages.value.map((p) => p.key)
      for (const role of ['viewer', 'contributor', 'admin']) {
        policies[role] = [...(data.policies?.[role] || data.defaults?.[role] || [])]
      }
    }
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载角色页面权限失败')
  } finally {
    loading.value = false
  }
}

async function handleSaveGlobal() {
  savingGlobal.value = true
  try {
    await savePageACLPolicies(undefined, globalModules.value)
    await menuStore.loadPageACL(true)
    MessagePlugin.success('全公司模块开关已保存，侧边栏已即时更新')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存模块开关失败')
  } finally {
    savingGlobal.value = false
  }
}

async function handleSave() {
  saving.value = true
  try {
    await savePageACLPolicies(
      {
        viewer: policies.viewer,
        contributor: policies.contributor,
        admin: policies.admin,
      },
      globalModules.value,
    )
    await menuStore.loadPageACL(true)
    MessagePlugin.success('全公司模块开关与角色页面权限已全部保存并立即生效')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '保存页面权限失败')
  } finally {
    saving.value = false
  }
}

watch(
  () => props.active,
  (isActive) => {
    if (isActive && pages.value.length === 0) {
      void loadPolicies()
    }
  },
)

onMounted(() => {
  if (props.active) {
    void loadPolicies()
  }
})
</script>

<style scoped lang="less">
.page-acl-panel {
  padding-top: 8px;
}

.global-modules-card {
  border: 1px solid var(--td-component-border);
  border-radius: 8px;
  padding: 14px 16px;
  margin-bottom: 14px;
  background: var(--td-bg-color-container);
}

.global-modules-card__header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  flex-wrap: wrap;
  gap: 10px;
  margin-bottom: 12px;
}

.global-modules-card__title {
  font-size: 14px;
  font-weight: 600;
  color: var(--td-text-color-primary);
  margin-bottom: 4px;
}

.global-modules-card__desc {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.global-modules-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(230px, 1fr));
  gap: 8px;
}

.module-toggle-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 9px 11px;
  border-radius: 6px;
  border: 1px solid var(--td-component-border);
  background: var(--td-bg-color-page);
  transition: opacity 0.15s ease, border-color 0.15s ease;
}

.module-toggle-item.is-off {
  opacity: 0.58;
  border-style: dashed;
}

.module-toggle-item.is-locked {
  border-color: color-mix(in srgb, var(--td-brand-color) 35%, transparent);
}

.module-toggle-item__info {
  min-width: 0;
  flex: 1;
}

.module-toggle-item__name {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 500;
  color: var(--td-text-color-primary);
}

.module-toggle-item__desc {
  font-size: 11px;
  color: var(--td-text-color-secondary);
  margin-top: 2px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.toolbar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin-bottom: 14px;
}

.page-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.page-cell__top {
  display: flex;
  align-items: center;
  gap: 8px;
}

.page-cell__name {
  font-weight: 500;
  font-size: 13px;
}

.page-cell__desc {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.check-cell {
  display: flex;
  justify-content: center;
  align-items: center;
}
</style>
