<template>
  <div class="doc-governance">
    <div class="section-header">
      <h2>{{ t("docGovernance.title") }}</h2>
      <span class="section-desc">{{ t("docGovernance.desc") }}</span>
    </div>

    <t-tabs v-model="activeTab">
      <!-- T-26 文档台账 -->
      <t-tab-panel value="ledger" :label="t('docGovernance.ledger')">
        <div class="toolbar">
          <t-select v-model="kbFilter" placeholder="全部知识库" clearable filterable style="width: 190px" @change="loadLedger">
            <t-option v-for="kb in kbs" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
          <t-select v-model="statusFilter" :placeholder="t('docGovernance.status')" clearable style="width: 140px" @change="loadLedger">
            <t-option value="all" label="全部状态" />
            <t-option v-for="s in statuses" :key="s.value" :value="s.value" :label="s.label" />
          </t-select>
          <t-select v-model="expiringDays" :placeholder="t('docGovernance.expiring')" clearable style="width: 160px" @change="loadLedger">
            <t-option :value="7" :label="t('docGovernance.days7')" />
            <t-option :value="30" :label="t('docGovernance.days30')" />
            <t-option :value="90" :label="t('docGovernance.days90')" />
          </t-select>
          <t-button size="small" @click="loadLedger">{{ t("docGovernance.refresh") }}</t-button>
          <t-button
            size="small"
            theme="primary"
            variant="outline"
            :disabled="selectedLedgerRowKeys.length === 0"
            @click="openBatchOwnerModal"
          >
            批量指派 Owner{{ selectedLedgerRowKeys.length > 0 ? ` (${selectedLedgerRowKeys.length})` : '' }}
          </t-button>
          <t-button size="small" theme="primary" @click="openFolderOwnerModal">
            按文件夹指派 Owner
          </t-button>
        </div>
        <t-table
          row-key="knowledge_id"
          v-model:selected-row-keys="selectedLedgerRowKeys"
          :data="pagedLedger"
          :columns="ledgerColumns"
          :loading="loading"
          hover
          stripe
          size="small"
        >
          <template #doc_no="{ row }">
            <t-tooltip content="点击查看原文档内容">
              <t-link theme="primary" @click="openDocPreview(row)">{{ row.doc_no }}</t-link>
            </t-tooltip>
          </template>
          <template #title="{ row }">
            <t-link theme="default" hover="color" @click="openDocPreview(row)">
              {{ row.title || row.file_name || '—' }}
            </t-link>
          </template>
          <template #kb_location="{ row }">
            <span class="kb-location-text">
              {{ row.kb_name || '—' }}<template v-if="row.folder_path"> / {{ row.folder_path }}</template>
            </span>
          </template>
          <template #status="{ row }">
            <t-tag :theme="statusTheme(row.status)" variant="light">{{ statusLabel(row.status) }}</t-tag>
          </template>
          <template #retrieval_state="{ row }">
            <t-tag :theme="row.retrievable === false ? 'danger' : 'success'" variant="light" size="small">
              {{ row.retrieval_status_label || (row.retrievable === false ? '已自动退出检索' : '正常参与检索') }}
            </t-tag>
          </template>
          <template #owner="{ row }">
            <div class="owner-cell">
              <span>{{ row.owner_name || row.owner_dept_name || '未指派' }}</span>
              <t-link theme="primary" size="small" @click="openOwnerModal(row)">指派</t-link>
            </div>
          </template>
          <template #effective_from="{ row }">
            <span>{{ formatDateOnly(row.effective_from) }}</span>
          </template>
          <template #effective_to="{ row }">
            <span>{{ formatDateOnly(row.effective_to) }}</span>
          </template>
          <template #op="{ row }">
            <t-dropdown
              :options="getRowActionOptions(row)"
              trigger="click"
              :min-column-width="128"
              @click="(item: any) => onRowActionClick(row, item)"
            >
              <t-button size="small" variant="text" theme="primary">
                {{ t("docGovernance.chooseAction") }}
                <template #suffix><t-icon name="chevron-down" /></template>
              </t-button>
            </t-dropdown>
          </template>
        </t-table>
        <t-pagination
          v-model="page"
          v-model:page-size="pageSize"
          :total="ledger.length"
          :page-size-options="[5, 10, 20, 50, 100]"
          size="small"
          @page-size-change="page = 1"
        />
      </t-tab-panel>

      <!-- T-14 部门授权 -->
      <t-tab-panel value="auth" :label="t('docGovernance.auth')">
        <div class="toolbar">
          <t-select v-model="authKb" :placeholder="t('docGovernance.kbPlaceholder')" style="width: 260px" @change="loadVisibility">
            <t-option v-for="kb in kbs" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
          <t-select v-model="visibility" :placeholder="t('docGovernance.visibility')" style="width: 160px">
            <t-option value="public" :label="t('docGovernance.public')" />
            <t-option value="dept" :label="t('docGovernance.dept')" />
            <t-option value="whitelist" :label="t('docGovernance.whitelist')" />
          </t-select>
          <t-button theme="primary" size="small" :disabled="!authKb || visibilityLoadError" @click="saveVisibility">{{ t("docGovernance.save") }}</t-button>
          <t-button
            v-if="authStore.isSystemAdmin"
            variant="outline"
            size="small"
            :loading="syncingContacts"
            @click="handleSyncContacts"
          >
            <template #icon><t-icon name="refresh" /></template>
            {{ t("docGovernance.syncContacts") }}
          </t-button>
        </div>
        <div v-if="visibility === 'dept'" class="dept-tree-wrap">
          <div class="dept-hint">{{ t("docGovernance.deptHint") }}</div>
          <t-tree :data="deptTree" checkable :value="checkedDepts" @change="onDeptChange" />
        </div>
        <div v-if="visibility === 'whitelist'" class="whitelist-wrap">
          <div class="dept-hint">{{ t("docGovernance.whitelistHint") }}</div>
          <div class="toolbar">
            <t-select v-model="wlSubjectType" :placeholder="t('docGovernance.subjectType')" style="width: 120px" @change="wlSubjectId = ''">
              <t-option value="user" :label="t('docGovernance.user')" />
              <t-option value="dept" :label="t('docGovernance.dept')" />
            </t-select>
            <t-select v-model="wlSubjectId" :placeholder="t('docGovernance.selectSubject')" filterable style="width: 280px">
              <t-option
                v-for="o in filteredWhitelistOptions"
                :key="`${o.subject_type}:${o.subject_id}`"
                :value="o.subject_id"
                :label="o.label"
              />
            </t-select>
            <t-button size="small" :disabled="!wlSubjectId || !authKb" @click="addWhitelistEntry">{{ t("docGovernance.add") }}</t-button>
            <t-button size="small" theme="primary" :disabled="!authKb" @click="saveVisibility">{{ t("docGovernance.saveWhitelist") }}</t-button>
          </div>
          <t-table row-key="key" :data="whitelistRows" :columns="whitelistColumns" size="small" hover stripe>
            <template #op="{ row }">
              <t-button size="small" variant="text" theme="danger" @click="removeWhitelistEntry(row.key)">{{ t("docGovernance.remove") }}</t-button>
            </template>
          </t-table>
        </div>

        <!-- 分享链接/邮箱注册账号 ↔ 企业微信通讯录成员绑定 -->
        <div v-if="authStore.isSystemAdmin || authStore.hasRole('admin')" class="account-bind-wrap">
          <div class="account-bind-header">
            <div>
              <h3 style="margin: 0 0 4px; font-size: 15px">中台账号 ↔ 企业微信通讯录绑定</h3>
              <span class="dept-hint" style="margin: 0">
                通过分享链接或邮箱注册的账号（含测试账号），在此绑定到对应的企业微信成员后，立刻继承其部门知识库权限、文件夹管理员/可编辑权限及企微机器人产物。
              </span>
            </div>
            <t-button size="small" :loading="loadingBindings" @click="loadAccountBindingsData">刷新列表</t-button>
          </div>
          <t-table
            row-key="local_user_id"
            :data="accountBindings"
            :columns="accountBindColumns"
            :loading="loadingBindings"
            size="small"
            hover
            stripe
          >
            <template #tenant_role="{ row }">
              <t-tag size="small" variant="light" :theme="row.tenant_role === 'admin' || row.tenant_role === 'owner' ? 'primary' : row.tenant_role === 'contributor' ? 'success' : 'default'">
                {{ roleCnLabel(row.tenant_role) }}
              </t-tag>
            </template>
            <template #wecom_departments="{ row }">
              <span v-if="row.wecom_departments?.length">{{ row.wecom_departments.join('、') }}</span>
              <span v-else style="color: var(--td-text-color-placeholder)">未绑定企微部门</span>
            </template>
            <template #bind_select="{ row }">
              <div class="bind-action-row">
                <t-select
                  v-model="bindDraftMap[row.local_user_id]"
                  filterable
                  clearable
                  size="small"
                  placeholder="选择要绑定的企微通讯录成员"
                  style="width: 240px"
                >
                  <t-option
                    v-for="opt in wecomBindOptions"
                    :key="opt.userid"
                    :value="opt.userid"
                    :label="`${opt.name}${opt.departments?.length ? ` (${opt.departments.join('/')})` : ''} - ${opt.userid}`"
                  />
                </t-select>
                <t-button
                  size="small"
                  theme="primary"
                  variant="outline"
                  :loading="savingBindId === row.local_user_id"
                  @click="handleSaveAccountBinding(row)"
                >
                  保存绑定
                </t-button>
              </div>
            </template>
          </t-table>
        </div>
      </t-tab-panel>

      <!-- 文件夹审核与负责人 -->
      <t-tab-panel value="folder-approvals">
        <template #label>
          <span class="tab-label-badge">
            文件夹审核
            <t-badge v-if="pendingApprovalCount > 0" :count="pendingApprovalCount" size="small" />
          </span>
        </template>
        <FolderApprovalPanel
          :active="activeTab === 'folder-approvals'"
          :kbs="kbs"
          :users="users"
          @pending-count-change="pendingApprovalCount = $event"
          @preview="openApprovalPreview"
          @decided="loadLedger"
        />
      </t-tab-panel>

      <!-- 权限透视镜（三视角只读沙盘模拟） -->
      <t-tab-panel
        v-if="authStore.isSystemAdmin || authStore.hasRole('admin')"
        value="simulator"
        label="权限透视镜"
      >
        <PermissionSimulator :active="activeTab === 'simulator'" />
      </t-tab-panel>

      <!-- 角色页面权限矩阵 -->
      <t-tab-panel
        v-if="authStore.isSystemAdmin || authStore.hasRole('admin')"
        value="page-acl"
        label="页面权限配置"
      >
        <PageAclPanel :active="activeTab === 'page-acl'" />
      </t-tab-panel>
    </t-tabs>

      <!-- 审核发布 / 状态流转确认弹窗 -->
    <t-dialog
      v-model:visible="reviewModalVisible"
      :header="reviewModalTitle"
      width="500px"
      :confirm-btn="{ content: t('docGovernance.submit'), loading: submitting, disabled: !transitionForm.event }"
      @confirm="doTransition"
    >
      <div v-if="selected" class="review-modal-doc">
        <t-link theme="primary" @click="openDocPreview(selected)">
          <strong>{{ selected.doc_no }} {{ selected.doc_version }}</strong>
        </t-link>
        <span v-if="selected.title || selected.file_name" class="review-doc-title">{{ selected.title || selected.file_name }}</span>
        <t-tag :theme="statusTheme(selected.status)" variant="light" size="small">{{ statusLabel(selected.status) }}</t-tag>
      </div>
      <t-form :data="transitionForm" label-width="100px" style="margin-top: 14px">
        <t-form-item :label="t('docGovernance.action')">
          <t-select v-model="transitionForm.event" :placeholder="t('docGovernance.chooseAction')" style="width: 100%">
            <t-option v-for="e in allowedEvents" :key="e.value" :value="e.value" :label="e.label" />
          </t-select>
        </t-form-item>
        <t-form-item v-if="transitionForm.event === 'approve'" :label="t('docGovernance.effective')">
          <t-date-picker v-model="transitionForm.effective_from" value-type="YYYY-MM-DD" style="width: 100%" />
        </t-form-item>
        <t-form-item v-if="['reject', 'deactivate'].includes(transitionForm.event)" :label="t('docGovernance.reason')">
          <t-textarea v-model="transitionForm.reason" :rows="3" :placeholder="t('docGovernance.reasonRequired')" />
        </t-form-item>
      </t-form>
    </t-dialog>

      <!-- 原文档预览抽屉 -->
    <t-dialog
      v-model:visible="ownerModalVisible"
      header="指派文档知识 Owner（企微责任人）"
      :confirm-btn="{ content: '确认指派', loading: savingOwner }"
      @confirm="saveDocOwner"
    >
      <t-form label-width="100px">
        <t-form-item label="目标文档">
          <span>{{ ownerTarget?.title || ownerTarget?.file_name || ownerTarget?.doc_no }}</span>
        </t-form-item>
        <t-form-item label="知识 Owner">
          <t-select v-model="selectedOwnerUid" filterable clearable placeholder="选择企微员工为该文档责任人（留空即清除）" style="width: 300px">
            <t-option v-for="u in users" :key="u.userid" :value="u.userid" :label="`${u.name} (${u.userid})`" />
          </t-select>
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 批量指派知识 Owner 弹窗 -->
    <t-dialog
      v-model:visible="batchOwnerModalVisible"
      header="批量指派文档知识 Owner"
      :confirm-btn="{ content: '确认批量指派', loading: savingBatchOwner }"
      @confirm="saveBatchDocOwner"
    >
      <t-form label-width="100px">
        <t-form-item label="已选文档">
          <span>共选中 <strong>{{ selectedLedgerRowKeys.length }}</strong> 篇文档</span>
        </t-form-item>
        <t-form-item label="知识 Owner">
          <t-select v-model="batchOwnerUid" filterable clearable placeholder="选择企微员工（留空则批量清除 Owner）" style="width: 300px">
            <t-option v-for="u in users" :key="u.userid" :value="u.userid" :label="`${u.name} (${u.userid})`" />
          </t-select>
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 按文件夹级别指派知识 Owner 弹窗 -->
    <t-dialog
      v-model:visible="folderOwnerModalVisible"
      header="按文件夹级别指派知识 Owner"
      width="580px"
      :confirm-btn="{ content: '确认指派并保存默认规则', loading: savingFolderOwner }"
      @confirm="saveFolderDocOwner"
    >
      <t-alert
        theme="info"
        message="将同步更新该文件夹下所有现有文档的知识 Owner，并保存为默认规则（后续上传到此目录的新文档也会自动继承）。"
        style="margin-bottom: 12px"
      />
      <t-form label-width="110px">
        <t-form-item label="目标知识库">
          <t-select v-model="folderOwnerForm.kb_id" filterable placeholder="选择知识库" style="width: 100%" @change="onFolderOwnerKBChange">
            <t-option v-for="kb in kbs" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
        </t-form-item>
        <t-form-item label="目标文件夹">
          <t-select
            v-model="folderOwnerForm.folder_path"
            filterable
            creatable
            placeholder="留空代表整个知识库（根目录），或选择具体文件夹"
            style="width: 100%"
          >
            <t-option value="" label="整个知识库（根目录）" />
            <t-option v-for="fp in folderOwnerOptions" :key="fp" :value="fp" :label="`/${fp}`" />
          </t-select>
        </t-form-item>
        <t-form-item label="包含子文件夹">
          <t-switch v-model="folderOwnerForm.include_subfolders" />
          <span style="margin-left: 8px; font-size: 12px; color: var(--td-text-color-secondary)">
            开启后将覆盖所有下级子目录及后续新上传文档
          </span>
        </t-form-item>
        <t-form-item label="知识 Owner">
          <t-select v-model="folderOwnerForm.owner_wecom_userid" filterable clearable placeholder="选择企微员工（留空即清除该目录默认 Owner）" style="width: 100%">
            <t-option v-for="u in users" :key="u.userid" :value="u.userid" :label="`${u.name} (${u.userid})`" />
          </t-select>
        </t-form-item>
      </t-form>

      <div v-if="folderOwnerRules.length > 0" style="margin-top: 14px; border-top: 1px solid var(--td-component-border); padding-top: 10px">
        <div style="font-size: 12px; font-weight: 600; margin-bottom: 6px; color: var(--td-text-color-secondary)">
          已配置的文件夹默认 Owner 规则
        </div>
        <div v-for="rule in folderOwnerRules" :key="`${rule.kb_id}:${rule.folder_path}`" class="folder-owner-rule-item">
          <span>
            <strong>{{ rule.kb_name || rule.kb_id }}</strong>
            / {{ rule.folder_path ? rule.folder_path : '根目录' }}
            <t-tag v-if="rule.include_subfolders" size="small" variant="light" style="margin-left: 4px">含子目录</t-tag>
          </span>
          <t-tag theme="primary" size="small" variant="light">{{ rule.owner_name || rule.owner_wecom_userid }}</t-tag>
        </div>
      </div>
    </t-dialog>

    <t-drawer
      v-model:visible="previewVisible"
      size="820px"
      :closeBtn="true"
      :footer="false"
      destroy-on-close
      @close="closeDocPreview"
    >
      <template #header>
        <div class="preview-header">
          <div class="preview-header-main">
            <span class="preview-title">{{ previewDoc?.title || previewDoc?.file_name || previewDoc?.doc_no || '原文档预览' }}</span>
            <t-tag v-if="previewDoc" :theme="statusTheme(previewDoc.status)" size="small" variant="light">
              {{ statusLabel(previewDoc.status) }}
            </t-tag>
          </div>
          <t-space size="small">
            <t-radio-group v-model="previewMode" variant="default-filled" size="small" @change="onPreviewModeChange">
              <t-radio-button value="original" :disabled="!supportsDirectOriginal">原文件预览</t-radio-button>
              <t-radio-button value="chunks">解析文本 ({{ previewChunksTotal || previewChunks.length }})</t-radio-button>
            </t-radio-group>
            <t-button size="small" theme="primary" variant="outline" :loading="downloading" @click="downloadPreviewDoc">
              下载原文件
            </t-button>
          </t-space>
        </div>
      </template>

      <div v-if="previewDoc" class="preview-meta">
        <span><strong>文件编号：</strong>{{ previewDoc.doc_no }}</span>
        <span><strong>版本：</strong>{{ previewDoc.doc_version }}</span>
        <span v-if="previewFileType"><strong>格式：</strong>{{ previewFileType.toUpperCase() }}</span>
        <span v-if="previewKbName"><strong>所属知识库：</strong>{{ previewKbName }}</span>
      </div>

      <div v-if="previewLoading" class="preview-loading">
        <t-loading text="正在加载原文档内容..." />
      </div>

      <div v-else-if="previewError" class="preview-error">
        <t-alert theme="warning" :message="previewError" />
      </div>

      <div v-else class="preview-body preview-body--watermarked">
        <SecurityWatermark />
        <!-- 原文件预览模式 -->
        <template v-if="previewMode === 'original'">
          <div v-if="previewKind === 'image' && previewObjectUrl" class="preview-image-wrap">
            <img :src="previewObjectUrl" :alt="previewDoc?.title || '原图预览'" class="preview-image" />
          </div>
          <iframe
            v-else-if="previewKind === 'pdf' && previewObjectUrl"
            :src="previewObjectUrl"
            class="preview-pdf"
            title="PDF 原文预览"
          />
          <pre v-else-if="previewKind === 'text'" class="preview-text">{{ previewRawText }}</pre>
          <div v-else class="empty-hint">
            当前格式不支持浏览器直接渲染原件，已为你展示解析后的完整文本，或点击右上角「下载原文件」查看原件。
          </div>
        </template>

        <!-- 解析全文 / 分块模式 -->
        <template v-else>
          <div v-if="previewChunks.length === 0" class="empty-hint">暂无已解析文本内容（文档可能仍在解析中或仅含原件，可点击右上角下载原文件）。</div>
          <div v-else class="chunk-list">
            <div v-for="(ck, idx) in previewChunks" :key="ck.id || idx" class="chunk-card">
              <div class="chunk-index">片段 #{{ (ck.chunk_index ?? idx) + 1 }}</div>
              <pre class="chunk-content">{{ ck.content }}</pre>
            </div>
            <div v-if="previewHasMoreChunks" class="chunk-more">
              <t-button size="small" variant="outline" :loading="loadingMoreChunks" @click="loadMorePreviewChunks">
                加载更多片段
              </t-button>
            </div>
          </div>
        </template>
      </div>
    </t-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
const { t } = useI18n()
import { MessagePlugin } from 'tdesign-vue-next'
import PermissionSimulator from './PermissionSimulator.vue'
import FolderApprovalPanel from './FolderApprovalPanel.vue'
import PageAclPanel from './PageAclPanel.vue'
import SecurityWatermark from '@/components/SecurityWatermark.vue'
import { useAuthStore } from '@/stores/auth'
import { formatDateOnly } from '@/utils'
import { useAssistantPageContext } from '@/composables/useAssistantPageContext'
import {
  downKnowledgeDetails,
  getKnowledgeDetails,
  getKnowledgeDetailsCon,
  previewKnowledgeFile,
} from '@/api/knowledge-base'
import {
  listLedger, transition, assignDocOwner, batchAssignDocOwner, listFolderOwners, assignFolderDocOwner,
  listDepartments, listUsers, listKBs, getVisibility, setVisibility,
  listGrants, setGrants, listWhitelist, setWhitelist, syncWecomContacts, listAccountBindings, saveAccountBinding,
  type LifecycleRow, type FolderOwnerRule, type AccountBindingRow, type WecomBindOption,
} from '@/extensions/api/doc-governance'

const activeTab = ref('ledger')
const pendingApprovalCount = ref(0)
const ledger = ref<LifecycleRow[]>([])
const loading = ref(false)
const kbFilter = ref<string>('')
const statusFilter = ref<string>('')
const expiringDays = ref<number | undefined>(undefined)
const page = ref(1)
const selected = ref<LifecycleRow | null>(null)
const selectedLedgerRowKeys = ref<string[]>([])
const submitting = ref(false)

const pageSize = ref(20)
const pagedLedger = computed(() => {
  const start = (page.value - 1) * pageSize.value
  return ledger.value.slice(start, start + pageSize.value)
})

const statuses = computed(() => [
  { value: 'published', label: t('docGovernance.published') },
  { value: 'draft', label: t('docGovernance.draft') },
  { value: 'in_review', label: t('docGovernance.in_review') },
  { value: 'superseded', label: t('docGovernance.superseded') },
  { value: 'expired', label: t('docGovernance.expired') },
  { value: 'archived', label: t('docGovernance.archived') },
])

const ledgerColumns = computed(() => [
  { colKey: 'row-select', type: 'multiple' as const, width: 44 },
  { colKey: 'doc_no', title: t('docGovernance.docNo'), width: 155, ellipsis: true },
  { colKey: 'title', title: '文档名称', minWidth: 180, ellipsis: true },
  { colKey: 'kb_location', title: '所属知识库 / 目录', minWidth: 160, ellipsis: true },
  { colKey: 'doc_version', title: t('docGovernance.version'), width: 65 },
  { colKey: 'status', title: t('docGovernance.status'), width: 88 },
  { colKey: 'retrieval_state', title: '检索状态', width: 145 },
  { colKey: 'owner', title: '知识 Owner', width: 145 },
  { colKey: 'effective_from', title: t('docGovernance.effective'), width: 105 },
  { colKey: 'effective_to', title: t('docGovernance.expiry'), width: 105 },
  { colKey: 'op', title: t('docGovernance.op'), width: 85, fixed: 'right' as const },
])

const ownerModalVisible = ref(false)
const savingOwner = ref(false)
const ownerTarget = ref<LifecycleRow | null>(null)
const selectedOwnerUid = ref('')

const batchOwnerModalVisible = ref(false)
const savingBatchOwner = ref(false)
const batchOwnerUid = ref('')

const folderOwnerModalVisible = ref(false)
const savingFolderOwner = ref(false)
const folderOwnerOptions = ref<string[]>([])
const folderOwnerRules = ref<FolderOwnerRule[]>([])
const folderOwnerForm = ref({
  kb_id: '',
  folder_path: '',
  include_subfolders: true,
  owner_wecom_userid: '',
})

function openOwnerModal(row: LifecycleRow) {
  ownerTarget.value = row
  selectedOwnerUid.value = row.owner_wecom_userid || ''
  ownerModalVisible.value = true
}

function openBatchOwnerModal() {
  if (selectedLedgerRowKeys.value.length === 0) {
    MessagePlugin.warning('请先勾选需要指派 Owner 的文档')
    return
  }
  batchOwnerUid.value = ''
  batchOwnerModalVisible.value = true
}

async function saveBatchDocOwner() {
  if (selectedLedgerRowKeys.value.length === 0) return
  savingBatchOwner.value = true
  try {
    const matched = users.value.find((u) => u.userid === batchOwnerUid.value)
    const res = await batchAssignDocOwner({
      knowledge_ids: [...selectedLedgerRowKeys.value],
      owner_wecom_userid: batchOwnerUid.value || '',
      owner_name: matched?.name || batchOwnerUid.value || '',
    })
    batchOwnerModalVisible.value = false
    selectedLedgerRowKeys.value = []
    MessagePlugin.success(`已批量更新 ${res?.data?.updated ?? 0} 篇文档的知识 Owner`)
    await loadLedger()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '批量指派知识 Owner 失败')
  } finally {
    savingBatchOwner.value = false
  }
}

async function loadFolderOwnerOptions(kbId?: string) {
  try {
    const res = await listFolderOwners(kbId || undefined)
    folderOwnerOptions.value = res?.data?.folders || []
    folderOwnerRules.value = res?.data?.rules || []
  } catch {
    folderOwnerOptions.value = []
  }
}

async function openFolderOwnerModal() {
  const defaultKb = kbFilter.value || kbs.value[0]?.id || ''
  folderOwnerForm.value = {
    kb_id: defaultKb,
    folder_path: '',
    include_subfolders: true,
    owner_wecom_userid: '',
  }
  folderOwnerModalVisible.value = true
  await loadFolderOwnerOptions(defaultKb)
}

async function onFolderOwnerKBChange(kbId: string) {
  folderOwnerForm.value.folder_path = ''
  await loadFolderOwnerOptions(kbId)
}

async function saveFolderDocOwner() {
  if (!folderOwnerForm.value.kb_id) {
    MessagePlugin.warning('请先选择目标知识库')
    return
  }
  savingFolderOwner.value = true
  try {
    const matched = users.value.find((u) => u.userid === folderOwnerForm.value.owner_wecom_userid)
    const res = await assignFolderDocOwner({
      kb_id: folderOwnerForm.value.kb_id,
      folder_path: folderOwnerForm.value.folder_path || '',
      include_subfolders: folderOwnerForm.value.include_subfolders,
      owner_wecom_userid: folderOwnerForm.value.owner_wecom_userid || '',
      owner_name: matched?.name || folderOwnerForm.value.owner_wecom_userid || '',
    })
    const n = res?.data?.updated_docs ?? 0
    MessagePlugin.success(
      folderOwnerForm.value.owner_wecom_userid
        ? `已同步指派该目录下 ${n} 篇文档的 Owner，并保存为默认继承规则`
        : `已清除该目录默认 Owner 规则及 ${n} 篇文档的 Owner`,
    )
    await loadFolderOwnerOptions(folderOwnerForm.value.kb_id)
    await loadLedger()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '按文件夹指派 Owner 失败')
  } finally {
    savingFolderOwner.value = false
  }
}

async function saveDocOwner() {
  if (!ownerTarget.value) return
  savingOwner.value = true
  try {
    const matched = users.value.find((u) => u.userid === selectedOwnerUid.value)
    await assignDocOwner(ownerTarget.value.knowledge_id, {
      owner_wecom_userid: selectedOwnerUid.value || '',
      owner_name: matched?.name || selectedOwnerUid.value || '',
    })
    ownerModalVisible.value = false
    MessagePlugin.success('已更新文档知识 Owner')
    await loadLedger()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '更新知识 Owner 失败')
  } finally {
    savingOwner.value = false
  }
}

const reviewModalVisible = ref(false)
const transitionForm = ref({ event: '', effective_from: '', reason: '' })

function getAllowedEventsForStatus(s?: string) {
  const all = [
    { value: 'submit_review', label: t('docGovernance.submitReview') },
    { value: 'approve', label: t('docGovernance.approve') },
    { value: 'reject', label: t('docGovernance.reject') },
    { value: 'deactivate', label: t('docGovernance.deactivate') },
    { value: 'archive', label: t('docGovernance.archive') },
  ]
  if (s === 'draft') return all.filter(e => e.value === 'submit_review')
  if (s === 'in_review') return all.filter(e => ['approve', 'reject'].includes(e.value))
  if (s === 'published') return all.filter(e => ['deactivate'].includes(e.value))
  if (s === 'expired' || s === 'superseded') return all.filter(e => e.value === 'archive')
  return []
}

const allowedEvents = computed(() => getAllowedEventsForStatus(selected.value?.status))

const reviewModalTitle = computed(() => {
  const hit = allowedEvents.value.find(e => e.value === transitionForm.value.event)
  return hit ? `${t('docGovernance.review')} · ${hit.label}` : t('docGovernance.review')
})

function getRowActionOptions(row: LifecycleRow) {
  const events = getAllowedEventsForStatus(row.status)
  const opts: Array<{ content: string; value: string; theme?: 'default' | 'success' | 'warning' | 'error'; divider?: boolean }> = []
  events.forEach((e, idx) => {
    opts.push({
      content: e.label,
      value: `transition:${e.value}`,
      theme: e.value === 'reject' || e.value === 'deactivate' ? 'error' : 'default',
      divider: idx === events.length - 1,
    })
  })
  opts.push({ content: '查看原文档', value: 'preview' })
  opts.push({ content: '指派知识 Owner', value: 'owner' })
  return opts
}

function onRowActionClick(row: LifecycleRow, item: { value?: string }) {
  const val = String(item?.value || '')
  if (val === 'preview') {
    void openDocPreview(row)
    return
  }
  if (val === 'owner') {
    openOwnerModal(row)
    return
  }
  if (val.startsWith('transition:')) {
    const event = val.slice('transition:'.length)
    openReview(row, event)
  }
}

function statusLabel(s: string) {
  const hit = statuses.value.find(x => x.value === s)
  return hit ? hit.label : s
}

function statusTheme(s: string): 'success' | 'warning' | 'default' | 'danger' {
  if (s === 'published') return 'success'
  if (s === 'in_review') return 'warning'
  if (s === 'draft') return 'default'
  return 'danger'
}

async function loadLedger() {
  loading.value = true
  try {
    const res = await listLedger({
      status: statusFilter.value || undefined,
      kb_id: kbFilter.value || undefined,
      expiring_days: expiringDays.value,
    })
    ledger.value = res.data || []
    selectedLedgerRowKeys.value = []
    page.value = 1
  } catch (e: any) {
    MessagePlugin.error(e?.message || t('docGovernance.loadFailed'))
  } finally {
    loading.value = false
  }
}

function openReview(row: LifecycleRow, preselectEvent = '') {
  selected.value = row
  transitionForm.value = { event: preselectEvent, effective_from: '', reason: '' }
  reviewModalVisible.value = true
}

function openApprovalPreview(item: { knowledge_id: string; knowledge_base_id: string; title: string; doc_no: string; status: string }) {
  void openDocPreview({
    id: item.knowledge_id,
    knowledge_id: item.knowledge_id,
    knowledge_base_id: item.knowledge_base_id,
    tenant_id: 0,
    doc_no: item.doc_no,
    doc_version: '-',
    status: (item.status as any) || 'in_review',
    title: item.title,
  })
}

// 原文档预览抽屉状态与逻辑
const previewVisible = ref(false)
const previewLoading = ref(false)
const previewError = ref('')
const previewDoc = ref<LifecycleRow | null>(null)
const previewMode = ref<'original' | 'chunks'>('original')
const previewKind = ref<'image' | 'pdf' | 'text' | 'unsupported'>('unsupported')
const previewFileType = ref('')
const previewObjectUrl = ref('')
const previewRawText = ref('')
const previewChunks = ref<Array<{ id?: string; content: string; chunk_index?: number }>>([])
const previewChunksTotal = ref(0)
const previewChunkPage = ref(1)
const loadingMoreChunks = ref(false)
const downloading = ref(false)

const IMAGE_EXTS = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'svg'])
const TEXT_EXTS = new Set(['md', 'markdown', 'txt', 'csv', 'json', 'html', 'htm', 'xml', 'log', 'yaml', 'yml'])

const previewKbName = computed(() => {
  const kbId = previewDoc.value?.knowledge_base_id
  if (!kbId) return ''
  return kbs.value.find(k => k.id === kbId)?.name || kbId
})

const supportsDirectOriginal = computed(() => previewKind.value !== 'unsupported')
const previewHasMoreChunks = computed(() => previewChunks.value.length < previewChunksTotal.value)

function detectFileExt(row: LifecycleRow, detail?: any): string {
  const ft = String(detail?.file_type || row.file_type || '').trim().toLowerCase().replace(/^\./, '')
  if (ft) return ft
  const name = String(detail?.file_name || detail?.title || row.file_name || row.title || '').trim().toLowerCase()
  const idx = name.lastIndexOf('.')
  return idx >= 0 ? name.slice(idx + 1) : ''
}

function resolvePreviewKind(ext: string): 'image' | 'pdf' | 'text' | 'unsupported' {
  if (IMAGE_EXTS.has(ext)) return 'image'
  if (ext === 'pdf') return 'pdf'
  if (TEXT_EXTS.has(ext)) return 'text'
  return 'unsupported'
}

function revokePreviewUrl() {
  if (previewObjectUrl.value) {
    URL.revokeObjectURL(previewObjectUrl.value)
    previewObjectUrl.value = ''
  }
}

function closeDocPreview() {
  revokePreviewUrl()
  previewVisible.value = false
}

async function fetchPreviewChunks(knowledgeId: string, pageNum: number, append = false) {
  const res: any = await getKnowledgeDetailsCon(knowledgeId, pageNum)
  const list = Array.isArray(res?.data) ? res.data : (Array.isArray(res?.data?.chunks) ? res.data.chunks : [])
  const total = Number(res?.total ?? res?.data?.total ?? list.length)
  previewChunksTotal.value = Number.isFinite(total) ? total : list.length
  if (append) {
    previewChunks.value = [...previewChunks.value, ...list]
  } else {
    previewChunks.value = list
  }
  previewChunkPage.value = pageNum
}

async function loadOriginalContent(knowledgeId: string, kind: 'image' | 'pdf' | 'text') {
  revokePreviewUrl()
  const blob = await previewKnowledgeFile(knowledgeId)
  if (!(blob instanceof Blob) || blob.size === 0) {
    throw new Error('原文件为空或不可直接预览')
  }
  if (kind === 'text') {
    previewRawText.value = await blob.text()
    return
  }
  const typedBlob = kind === 'pdf' && blob.type !== 'application/pdf'
    ? new Blob([blob], { type: 'application/pdf' })
    : blob
  previewObjectUrl.value = URL.createObjectURL(typedBlob)
}

async function openDocPreview(row: LifecycleRow) {
  revokePreviewUrl()
  previewDoc.value = row
  previewError.value = ''
  previewRawText.value = ''
  previewChunks.value = []
  previewChunksTotal.value = 0
  previewChunkPage.value = 1
  previewVisible.value = true
  previewLoading.value = true

  try {
    let detail: any = null
    try {
      const detailRes: any = await getKnowledgeDetails(row.knowledge_id)
      detail = detailRes?.data || null
      if (detail) {
        previewDoc.value = {
          ...row,
          title: row.title || detail.title,
          file_name: row.file_name || detail.file_name,
          file_type: row.file_type || detail.file_type,
        }
      }
    } catch { /* 无额外详情时回退使用台账字段 */ }

    const ext = detectFileExt(row, detail)
    previewFileType.value = ext
    const kind = resolvePreviewKind(ext)
    previewKind.value = kind

    // 并行拉取解析分块计数，便于随时切换查看
    const chunksTask = fetchPreviewChunks(row.knowledge_id, 1, false).catch(() => {})

    if (kind !== 'unsupported') {
      previewMode.value = 'original'
      try {
        await loadOriginalContent(row.knowledge_id, kind)
      } catch {
        // 原文件预览不可用（如手工文档或对象存储未保留原件）时自动回退到解析全文
        previewKind.value = 'unsupported'
        previewMode.value = 'chunks'
      }
    } else {
      previewMode.value = 'chunks'
    }
    await chunksTask
  } catch (e: any) {
    previewError.value = e?.message || '加载原文档失败，请确认文档未被删除且具备访问权限'
  } finally {
    previewLoading.value = false
  }
}

async function onPreviewModeChange(val: string | number | boolean) {
  const mode = val === 'original' ? 'original' : 'chunks'
  if (!previewDoc.value) return
  if (mode === 'chunks' && previewChunks.value.length === 0) {
    previewLoading.value = true
    try {
      await fetchPreviewChunks(previewDoc.value.knowledge_id, 1, false)
    } catch (e: any) {
      MessagePlugin.error(e?.message || '加载解析文本失败')
    } finally {
      previewLoading.value = false
    }
  } else if (mode === 'original' && previewKind.value !== 'unsupported' && !previewObjectUrl.value && !previewRawText.value) {
    previewLoading.value = true
    try {
      await loadOriginalContent(previewDoc.value.knowledge_id, previewKind.value)
    } catch (e: any) {
      MessagePlugin.error(e?.message || '加载原文件失败')
    } finally {
      previewLoading.value = false
    }
  }
}

async function loadMorePreviewChunks() {
  if (!previewDoc.value || loadingMoreChunks.value) return
  loadingMoreChunks.value = true
  try {
    await fetchPreviewChunks(previewDoc.value.knowledge_id, previewChunkPage.value + 1, true)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载更多片段失败')
  } finally {
    loadingMoreChunks.value = false
  }
}

async function downloadPreviewDoc() {
  if (!previewDoc.value || downloading.value) return
  downloading.value = true
  try {
    const blob = await downKnowledgeDetails(previewDoc.value.knowledge_id)
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = previewDoc.value.file_name || previewDoc.value.title || `${previewDoc.value.doc_no}.${previewFileType.value || 'txt'}`
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    URL.revokeObjectURL(url)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '下载原文件失败')
  } finally {
    downloading.value = false
  }
}

onBeforeUnmount(revokePreviewUrl)

useAssistantPageContext(() => ({
  page: 'doc_governance',
  section: activeTab.value,
  ...(previewVisible.value && previewDoc.value
    ? {
        knowledgeId: previewDoc.value.knowledge_id,
        knowledgeTitle: previewDoc.value.title || previewDoc.value.file_name || previewDoc.value.doc_no,
        knowledgeBaseId: previewDoc.value.knowledge_base_id,
      }
    : {}),
}))

async function doTransition() {
  if (!selected.value) return
  submitting.value = true
  try {
    const payload: any = { event: transitionForm.value.event }
    if (transitionForm.value.effective_from) payload.effective_from = transitionForm.value.effective_from
    if (transitionForm.value.reason) payload.reason = transitionForm.value.reason
    await transition(selected.value.knowledge_id, payload)
    MessagePlugin.success(t('docGovernance.updated'))
    reviewModalVisible.value = false
    selected.value = null
    await loadLedger()
  } catch (e: any) {
    MessagePlugin.error(e?.message || t('docGovernance.failed'))
  } finally {
    submitting.value = false
  }
}

// T-14 部门授权
const authStore = useAuthStore()
const syncingContacts = ref(false)
const kbs = ref<Array<{ id: string; name: string }>>([])
const authKb = ref('')
const visibility = ref<'public' | 'dept' | 'whitelist'>('dept')
const depts = ref<Array<{ id: number; name: string; parentid: number; order: number }>>([])
const users = ref<Array<{ userid: string; name: string; status: string }>>([])
const checkedDepts = ref<number[]>([])

// whitelist 编辑器
interface WhitelistRow {
  key: string
  subject_type: 'user' | 'dept'
  subject_id: string
  label: string
}
const wlSubjectType = ref<'user' | 'dept'>('user')
const wlSubjectId = ref('')
const whitelistRows = ref<WhitelistRow[]>([])
const whitelistColumns = computed(() => [
  { colKey: 'subject_type', title: t('docGovernance.subjectType'), width: 100 },
  { colKey: 'label', title: t('docGovernance.subject') },
  { colKey: 'subject_id', title: 'ID', width: 220 },
  { colKey: 'op', title: t('docGovernance.op'), width: 80 },
])

const whitelistOptions = computed(() => [
  ...users.value.map(u => ({ subject_type: 'user' as const, subject_id: u.userid, label: t('docGovernance.member', { id: u.userid }) + ` (${u.name})` })),
  ...depts.value.map(d => ({ subject_type: 'dept' as const, subject_id: String(d.id), label: t('docGovernance.department', { name: d.name, id: d.id }) })),
])

const filteredWhitelistOptions = computed(() =>
  whitelistOptions.value.filter(o => o.subject_type === wlSubjectType.value),
)

const deptTree = computed(() => buildTree(depts.value))

function buildTree(rows: Array<{ id: number; name: string; parentid: number }>) {
  const map = new Map<number, any>()
  rows.forEach(r => map.set(r.id, { value: r.id, label: r.name, children: [] }))
  const roots: any[] = []
  rows.forEach(r => {
    const node = map.get(r.id)!
    const parent = map.get(r.parentid)
    if (parent && parent !== node) parent.children.push(node)
    else roots.push(node)
  })
  return roots
}

function onDeptChange(val: any) {
  checkedDepts.value = Array.isArray(val) ? val.map(Number) : []
}

function whitelistLabel(type: 'user' | 'dept', id: string) {
  const hit = whitelistOptions.value.find(o => o.subject_type === type && o.subject_id === id)
  return hit?.label || id
}

function addWhitelistEntry() {
  if (!wlSubjectId.value) return
  const type = wlSubjectType.value
  const id = wlSubjectId.value
  const key = `${type}:${id}`
  if (whitelistRows.value.some(r => r.key === key)) return
  whitelistRows.value.push({ key, subject_type: type, subject_id: id, label: whitelistLabel(type, id) })
  wlSubjectId.value = ''
}

function removeWhitelistEntry(key: string) {
  whitelistRows.value = whitelistRows.value.filter(r => r.key !== key)
}

const visibilityLoadError = ref(false)

async function loadVisibility() {
  if (!authKb.value) return
  visibilityLoadError.value = false
  try {
    const [v, g, w] = await Promise.all([
      getVisibility(authKb.value), listGrants(authKb.value), listWhitelist(authKb.value),
    ])
    visibility.value = v.data?.level || 'dept'
    checkedDepts.value = (g.data || []).map(r => r.dept_id)
    whitelistRows.value = (w.data || []).map(e => ({
      key: `${e.subject_type}:${e.subject_id}`,
      subject_type: e.subject_type,
      subject_id: e.subject_id,
      label: whitelistLabel(e.subject_type, e.subject_id),
    }))
  } catch (e: any) {
    // 加载失败时保留原状态并禁用保存，严禁清空授权列表后被误点保存覆盖原策略。
    visibilityLoadError.value = true
    MessagePlugin.error(e?.message || '加载部门授权配置失败，已禁用保存以防覆盖原策略')
  }
}

async function saveVisibility() {
  if (!authKb.value) return
  try {
    await setVisibility(authKb.value, visibility.value)
    if (visibility.value === 'dept') {
      await setGrants(authKb.value, checkedDepts.value)
    }
    if (visibility.value === 'whitelist') {
      await setWhitelist(
        authKb.value,
        whitelistRows.value.map(r => ({ subject_type: r.subject_type, subject_id: r.subject_id })),
      )
    }
    MessagePlugin.success(t('docGovernance.saved'))
  } catch (e: any) {
    MessagePlugin.error(e?.message || t('docGovernance.saveFail'))
  }
}

async function loadAuthMeta() {
  const [d, u, k] = await Promise.all([listDepartments(), listUsers(), listKBs()])
  depts.value = d.data || []
  users.value = u.data || []
  kbs.value = k.data || []
}

async function handleSyncContacts() {
  if (syncingContacts.value) return
  syncingContacts.value = true
  try {
    const res = await syncWecomContacts()
    await loadAuthMeta()
    if (authKb.value) {
      await loadVisibility()
    }
    const stats = res.data
    MessagePlugin.success(
      t('docGovernance.syncContactsSuccess', {
        departments: stats?.departments ?? depts.value.length,
        users: stats?.users ?? users.value.length,
        disabled: stats?.disabled ?? 0,
      })
    )
  } catch (e: any) {
    MessagePlugin.error(e?.message || t('docGovernance.syncContactsFail'))
  } finally {
    syncingContacts.value = false
  }
}

// 中台账号 ↔ 企微成员手动绑定
const loadingBindings = ref(false)
const savingBindId = ref('')
const accountBindings = ref<AccountBindingRow[]>([])
const wecomBindOptions = ref<WecomBindOption[]>([])
const bindDraftMap = ref<Record<string, string>>({})

const accountBindColumns = [
  { colKey: 'username', title: '账号昵称', width: 130, ellipsis: true },
  { colKey: 'email', title: '注册邮箱', minWidth: 180, ellipsis: true },
  { colKey: 'tenant_role', title: '空间角色', width: 95 },
  { colKey: 'wecom_departments', title: '已继承企微部门', minWidth: 150, ellipsis: true },
  { colKey: 'bind_select', title: '绑定企微通讯录成员', width: 340 },
]

function roleCnLabel(role: string) {
  if (role === 'owner') return '所有者'
  if (role === 'admin') return '管理员'
  if (role === 'contributor') return '编辑'
  return '访客'
}

async function loadAccountBindingsData() {
  if (!authStore.isSystemAdmin && !authStore.hasRole('admin')) return
  loadingBindings.value = true
  try {
    const res = await listAccountBindings()
    accountBindings.value = res.data?.accounts || []
    wecomBindOptions.value = res.data?.wecom_options || []
    const draft: Record<string, string> = {}
    for (const acc of accountBindings.value) {
      draft[acc.local_user_id] = acc.wecom_userid || ''
    }
    bindDraftMap.value = draft
  } catch {
    accountBindings.value = []
  } finally {
    loadingBindings.value = false
  }
}

async function handleSaveAccountBinding(row: AccountBindingRow) {
  savingBindId.value = row.local_user_id
  try {
    const targetWecomUid = bindDraftMap.value[row.local_user_id] || ''
    const res: any = await saveAccountBinding(row.local_user_id, targetWecomUid)
    MessagePlugin.success(res?.message || '已更新企微绑定')
    await loadAccountBindingsData()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '绑定失败')
  } finally {
    savingBindId.value = ''
  }
}

onMounted(async () => {
  // 若是仅靠「文件夹管理员」进入文档治理的普通访客，默认直接切到「文件夹审核」标签页
  if (!authStore.isSystemAdmin && !authStore.hasRole('contributor')) {
    activeTab.value = 'folder-approvals'
  } else {
    await loadLedger()
  }
  try {
    await loadAuthMeta()
    await loadAccountBindingsData()
  } catch { /* 部门数据未同步时静默 */ }
})
</script>

<style scoped lang="less">
.doc-governance { flex: 1; min-height: 0; height: 100%; overflow-y: auto; box-sizing: border-box; padding: 24px; }
.section-header { margin-bottom: 16px; }
.section-header h2 { margin: 0 0 4px; font-size: 20px; font-weight: 600; }
.section-desc { color: var(--td-text-color-secondary); font-size: 12px; }
.toolbar { display: flex; gap: 10px; align-items: center; margin-bottom: 16px; flex-wrap: wrap; }
.empty-hint { padding: 40px; text-align: center; color: var(--td-text-color-placeholder); }
.review-modal-doc { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; padding: 10px 12px; border-radius: 6px; background: var(--td-bg-color-secondarycontainer); }
.review-doc-title { color: var(--td-text-color-secondary); font-size: 13px; }
.dept-tree-wrap { margin-top: 16px; padding: 16px; border: 1px solid var(--td-component-border); border-radius: var(--app-radius-md); }
.dept-hint { margin-bottom: 12px; color: var(--td-text-color-secondary); font-size: 12px; }
.whitelist-wrap { margin-top: 16px; padding: 16px; border: 1px solid var(--td-component-border); border-radius: var(--app-radius-md); }
.account-bind-wrap { margin-top: 20px; padding: 16px; border: 1px solid var(--td-component-border); border-radius: var(--app-radius-md); background: var(--td-bg-color-container); }
.account-bind-header { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; margin-bottom: 12px; }
.bind-action-row { display: flex; align-items: center; gap: 8px; }
.preview-header { display: flex; justify-content: space-between; align-items: center; gap: 12px; width: 100%; padding-right: 24px; flex-wrap: wrap; }
.preview-header-main { display: flex; align-items: center; gap: 8px; min-width: 0; }
.preview-title { font-size: 15px; font-weight: 600; max-width: 340px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.preview-meta { display: flex; flex-wrap: wrap; gap: 16px; padding: 10px 12px; margin-bottom: 12px; background: var(--td-bg-color-container-hover); border-radius: 6px; font-size: 12px; color: var(--td-text-color-secondary); }
.preview-loading { display: flex; justify-content: center; align-items: center; min-height: 260px; }
.preview-error { padding: 16px 0; }
.preview-body { position: relative; height: calc(100vh - 170px); overflow: auto; }
.owner-cell { display: inline-flex; align-items: center; gap: 8px; }
.kb-location-text { font-size: 12px; color: var(--td-text-color-secondary); }
.folder-owner-rule-item { display: flex; justify-content: space-between; align-items: center; padding: 6px 8px; border-radius: 6px; background: var(--td-bg-color-secondarycontainer); margin-bottom: 6px; font-size: 12px; }
.tab-label-badge { display: inline-flex; align-items: center; gap: 6px; }
.preview-image-wrap { display: flex; justify-content: center; padding: 8px; }
.preview-image { max-width: 100%; max-height: calc(100vh - 200px); object-fit: contain; border: 1px solid var(--td-component-border); border-radius: 6px; }
.preview-pdf { width: 100%; height: calc(100vh - 190px); border: 1px solid var(--td-component-border); border-radius: 6px; }
.preview-text { margin: 0; padding: 14px; background: var(--td-bg-color-secondarycontainer); border-radius: 6px; white-space: pre-wrap; word-break: break-word; font-family: inherit; font-size: 13px; line-height: 1.65; }
.chunk-list { display: flex; flex-direction: column; gap: 12px; padding-bottom: 16px; }
.chunk-card { border: 1px solid var(--td-component-border); border-radius: 6px; padding: 10px 12px; background: var(--td-bg-color-container); }
.chunk-index { font-size: 12px; font-weight: 600; color: var(--td-text-color-secondary); margin-bottom: 6px; }
.chunk-content { margin: 0; white-space: pre-wrap; word-break: break-word; font-family: inherit; font-size: 13px; line-height: 1.6; }
.chunk-more { text-align: center; padding: 8px 0; }
</style>
