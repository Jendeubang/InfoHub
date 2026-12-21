<template>
  <div class="page-acl-panel">
    <t-alert
      theme="info"
      message="为不同角色（普通成员 / 部门协作者 / 空间管理员）配置可见的中台页面菜单与路由访问权限；系统管理员始终拥有全部管理页面防止误锁。修改保存后，对应角色刷新页面即刻生效。"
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
        保存权限配置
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
const pages = ref<PageDefinition[]>([])
const defaults = ref<Record<string, string[]>>({})
const policies = reactive<Record<string, string[]>>({
  viewer: [],
  contributor: [],
  admin: [],
})

const columns = [
  { colKey: 'page', title: '功能页面', minWidth: 280 },
  { colKey: 'viewer', title: '普通成员 (Viewer)', width: 155, align: 'center' as const },
  { colKey: 'contributor', title: '部门协作者 (Contributor)', width: 175, align: 'center' as const },
  { colKey: 'admin', title: '空间管理员 (Admin)', width: 165, align: 'center' as const },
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

async function handleSave() {
  saving.value = true
  try {
    await savePageACLPolicies({
      viewer: policies.viewer,
      contributor: policies.contributor,
      admin: policies.admin,
    })
    await menuStore.loadPageACL(true)
    MessagePlugin.success('角色页面权限配置已保存并立即生效')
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
