<template>
  <div class="lexiang-sync-page">
    <header class="sync-header">
      <div class="sync-heading">
        <h2>{{ t('sync.title') }}</h2>
        <span class="sync-desc">{{ t('sync.desc') }}</span>
        <div class="feature-meta">
          <t-tooltip content="「公开 / 内部普通」知识库自动同步至乐享；「内部敏感 / 核心机密」知识库与涉密文档硬拦截锁定在本地。">
            <span class="feature-meta-item is-highlight"><i class="meta-dot" />涉密库本地锁定</span>
          </t-tooltip>
          <span class="meta-sep" aria-hidden="true">·</span>
          <t-tooltip content="重复同步自动覆盖乐享同名目标页，不会产生重复副本。">
            <span class="feature-meta-item">同名覆盖更新</span>
          </t-tooltip>
          <span class="meta-sep" aria-hidden="true">·</span>
          <t-tooltip content="涉密与受控内容不外发至乐享，员工问答时自动按部门与白名单权限隔离。">
            <span class="feature-meta-item">按部门权限检索</span>
          </t-tooltip>
        </div>
      </div>
      <div class="sync-header-actions">
        <span class="runtime-badge" :class="isReal ? 'is-real' : 'is-fake'">
          {{ t('sync.runtimeMode') }}: {{ runtimeMode?.effective || '—' }}
          <small>(source={{ runtimeMode?.source_mode || '—' }} / writer={{ runtimeMode?.writer_mode || '—' }})</small>
        </span>
        <t-button size="small" variant="outline" :loading="loadingMeta" @click="loadAll">
          {{ t('sync.refresh') }}
        </t-button>
      </div>
    </header>

    <t-alert v-if="!isReal && runtimeMode" theme="warning" :message="t('sync.testModeBanner')" class="sync-alert" />
    <t-alert v-if="cl02Risk" theme="error" :message="t('sync.cl02Risk')" class="sync-alert" />
    <t-alert v-if="attachmentRisk" theme="warning" :message="t('sync.attachmentRisk')" class="sync-alert" />

    <t-tabs v-model="activeTab" class="sync-tabs">
      <!-- 映射配置 -->
      <t-tab-panel value="mappings" :label="t('sync.tab.mappings')">
        <div class="toolbar">
          <t-select v-model="sourceFilter" :placeholder="t('sync.jobs.filterSource')" clearable style="width: 190px">
            <t-option value="" :label="t('sync.all')" />
            <t-option value="kb_document" :label="t('sync.sourceType.kb_document')" />
            <t-option value="message_artifact" :label="t('sync.sourceType.message_artifact')" />
          </t-select>
          <t-input v-model="mappingKeyword" :placeholder="t('sync.jobs.keyword')" clearable style="width: 220px" />
          <t-button theme="primary" size="small" @click="openProvision()">一键建乐享同名文件夹并同步</t-button>
          <t-button variant="outline" size="small" @click="openForm()">{{ t('sync.mappings.add') }}</t-button>
        </div>

        <t-table
          row-key="mapping_id"
          :data="filteredMappings"
          :columns="mappingColumns"
          :loading="loadingMappings"
          size="small"
          hover
          stripe
          :row-class-name="mappingRowClass"
        >
          <template #kb="{ row }">
            <div class="cell-stack">
              <strong>{{ row.kb_name || t('sync.mappings.legacyMapping') }}</strong>
              <span class="mono muted">{{ row.kb_id || '—' }}</span>
            </div>
          </template>
          <template #content_types="{ row }">
            <div class="chip-row">
              <t-tag v-for="ct in row.content_types || []" :key="ct" size="small" variant="light">
                {{ t(`sync.contentType.${ct}`) }}
              </t-tag>
              <span v-if="!(row.content_types || []).length">—</span>
            </div>
          </template>
          <template #sync_confirmed="{ row }">
            <div class="cell-stack">
              <t-tag :theme="row.sync_confirmed ? 'success' : 'danger'" variant="light">
                {{ row.sync_confirmed ? t('sync.mappings.confirmed') : t('sync.mappings.unconfirmed') }}
              </t-tag>
              <span v-if="row.sync_confirmed" class="muted small">
                {{ row.sync_confirmed_by || '—' }} · {{ formatTime(row.sync_confirmed_at) }}
              </span>
              <span v-else class="danger-text small">{{ t('sync.cl02Risk') }}</span>
              <span v-if="row.sync_confirm_basis" class="muted small">{{ row.sync_confirm_basis }}</span>
            </div>
          </template>
          <template #enabled="{ row }">
            <t-tag :theme="row.enabled !== false ? 'success' : 'default'" variant="light">
              {{ row.enabled !== false ? t('sync.mappings.enabled') : t('sync.mappings.disabled') }}
            </t-tag>
          </template>
          <template #last_sync_state="{ row }">
            <t-tag :theme="stateTheme(row.last_sync_state)" variant="light">
              {{ stateLabel(row.last_sync_state) }}
            </t-tag>
          </template>
          <template #op="{ row }">
            <div class="op-row">
              <t-button size="small" variant="text" theme="primary" @click="openForm(row)">
                {{ t('sync.mappings.edit') }}
              </t-button>
              <t-button size="small" variant="text" :theme="row.enabled === false ? 'success' : 'default'" @click="toggleMapping(row)">
                {{ row.enabled === false ? t('sync.mappings.enable') : t('sync.mappings.disable') }}
              </t-button>
              <t-button size="small" variant="text" theme="primary" @click="triggerMapping(row)">
                {{ t('sync.mappings.trigger') }}
              </t-button>
              <t-button size="small" variant="text" theme="primary" @click="viewJobs(row)">
                {{ t('sync.mappings.viewJobs') }}
              </t-button>
              <t-button v-if="row.kb_id" size="small" variant="text" theme="danger" @click="confirmRevokeKB(row)">
                撤回乐享副本
              </t-button>
            </div>
          </template>
        </t-table>
      </t-tab-panel>

      <!-- 任务看板 -->
      <t-tab-panel value="jobs" :label="t('sync.tab.jobs')">
        <div class="metric-grid">
          <div class="metric-card"><span>{{ t('sync.jobs.successRate') }}</span><strong>{{ metrics.successRate }}%</strong></div>
          <div class="metric-card"><span>{{ t('sync.jobs.pending') }}</span><strong>{{ metrics.pending }}</strong></div>
          <div class="metric-card"><span>{{ t('sync.jobs.failed') }}</span><strong>{{ metrics.failed }}</strong></div>
          <div class="metric-card"><span>{{ t('sync.jobs.dead') }}</span><strong>{{ metrics.dead }}</strong></div>
          <div class="metric-card"><span>{{ t('sync.jobs.blocked') }}</span><strong>{{ metrics.blocked }}</strong></div>
          <div class="metric-card"><span>{{ t('sync.jobs.denied') }}</span><strong>{{ metrics.denied }}</strong></div>
          <div class="metric-card"><span>{{ t('sync.jobs.partial') }}</span><strong>{{ metrics.partial }}</strong></div>
          <div class="metric-card"><span>{{ t('sync.jobs.bodyNotSynced') }}</span><strong>{{ metrics.bodyNotSynced }}</strong></div>
        </div>

        <div class="toolbar">
          <t-select v-model="jobStateFilter" :placeholder="t('sync.jobs.filterState')" clearable style="width: 160px">
            <t-option value="" :label="t('sync.all')" />
            <t-option v-for="s in ALL_STATES" :key="s" :value="s" :label="stateLabel(s)" />
          </t-select>
          <t-select v-model="jobSourceFilter" :placeholder="t('sync.jobs.filterSource')" clearable style="width: 190px">
            <t-option value="" :label="t('sync.all')" />
            <t-option value="kb_document" :label="t('sync.sourceType.kb_document')" />
            <t-option value="message_artifact" :label="t('sync.sourceType.message_artifact')" />
          </t-select>
          <t-input v-model="jobKeyword" :placeholder="t('sync.jobs.keyword')" clearable style="width: 220px" />
          <span class="poll-hint">{{ t('sync.jobs.pollHint') }}</span>
          <t-button size="small" variant="outline" @click="loadJobs()">{{ t('sync.refresh') }}</t-button>
        </div>

        <t-table
          row-key="job_id"
          :data="filteredJobs"
          :columns="jobColumns"
          :loading="loadingJobs && !silentLoading"
          size="small"
          hover
          stripe
        >
          <template #state="{ row }">
            <t-tag :theme="stateTheme(aggregateOf(row).state)" variant="light">
              {{ stateLabel(aggregateOf(row).state) }}
            </t-tag>
            <t-tag v-if="aggregateOf(row).partial" size="small" theme="warning" variant="light">
              {{ t('sync.detail.partialBadge') }}
            </t-tag>
          </template>
          <template #source="{ row }">
            <div class="cell-stack">
              <strong>{{ row.kb_name || row.kb_id || row.source_id }}</strong>
              <span class="mono muted small">{{ row.source_type }}</span>
            </div>
          </template>
          <template #sections="{ row }">
            <div class="chip-row">
              <t-tag
                v-for="ct in ALL_CONTENT_TYPES"
                :key="ct"
                size="small"
                :theme="sectionTheme(row, ct)"
                variant="light"
              >
                {{ t(`sync.contentType.${ct}`) }} {{ sectionState(row, ct) || '-' }}
              </t-tag>
            </div>
          </template>
          <template #op="{ row }">
            <div class="op-row">
              <t-button size="small" variant="text" theme="primary" @click="openDetail(row)">
                {{ t('sync.jobs.detail') }}
              </t-button>
              <t-button
                v-if="row.state === 'failed' || row.state === 'dead' || aggregateOf(row).state === 'failed'"
                size="small" variant="text" theme="primary" @click="confirmRetry(row)"
              >
                {{ t('sync.jobs.retry') }}
              </t-button>
              <t-button
                v-if="row.state === 'dead'"
                size="small" variant="text" theme="warning" @click="confirmReplay(row)"
              >
                {{ t('sync.jobs.replay') }}
              </t-button>
              <t-button
                v-if="row.state === 'blocked'"
                size="small" variant="text" theme="warning" @click="openDecide(row)"
              >
                {{ t('sync.jobs.decide') }}
              </t-button>
            </div>
          </template>
        </t-table>
      </t-tab-panel>
    </t-tabs>

    <!-- 映射表单 Drawer -->
    <t-drawer
      v-model:visible="formVisible"
      :header="t('sync.form.title')"
      size="680px"
      :closeBtn="true"
      :footer="false"
    >
      <div class="drawer-body">
        <t-alert v-if="isReal" theme="success" :message="t('sync.realModeBanner')" class="sync-alert" />
        <t-alert v-else theme="warning" :message="t('sync.testModeBanner')" class="sync-alert" />
        <t-alert v-if="!form.compliance.cl02_signed" theme="error" :message="t('sync.cl02Risk')" class="sync-alert" />
        <t-alert theme="warning" :message="t('sync.attachmentRisk')" class="sync-alert" />

        <t-form :data="form" label-width="130px" class="sync-form">
          <t-form-item :label="t('sync.mappings.kb')" :required="!(form.mapping_id && !form.kb_id)" :help="formErrors.kb_id ? t(formErrors.kb_id) : ''">
            <template v-if="form.mapping_id && !form.kb_id">
              <t-input :model-value="form.kb_name || form.mapping_id" readonly />
              <span class="muted small">当前为既有固定目标映射（未绑定单一知识库），已保留原映射标识。</span>
            </template>
            <template v-else>
              <t-select
                v-if="kbSelectOptions.length"
                v-model="form.kb_id"
                filterable
                clearable
                placeholder="选择「公开」或「内部普通」知识库（涉密库已自动禁选）"
                :options="kbSelectOptions"
                @change="onSelectKB"
              />
              <t-input v-else v-model="form.kb_id" :placeholder="t('sync.form.kbPlaceholder')" />
              <span class="muted small">{{ t('sync.form.kbHint') }}</span>
            </template>
          </t-form-item>
          <t-form-item :label="t('sync.mappings.sourceType')" :required="true">
            <t-select v-model="form.source_type" :placeholder="t('sync.form.sourcePlaceholder')">
              <t-option value="kb_document" :label="t('sync.sourceType.kb_document')" />
              <t-option value="message_artifact" :label="t('sync.sourceType.message_artifact')" />
            </t-select>
          </t-form-item>
          <t-form-item :label="t('sync.mappings.target')" :required="true">
            <div class="form-inline">
              <t-input v-model="form.space_id" :placeholder="t('sync.form.spacePlaceholder')" />
              <t-input v-model="form.parent_entry_id" :placeholder="t('sync.form.parentPlaceholder')" />
            </div>
          </t-form-item>
          <t-form-item :label="t('sync.mappings.contentType')" :required="true">
            <div class="checkbox-grid">
              <t-checkbox
                v-for="ct in ALL_CONTENT_TYPES"
                :key="ct"
                v-model="form.content_types"
                :value="ct"
                :disabled="contentReadonly"
              >
                {{ t(`sync.contentType.${ct}`) }}
              </t-checkbox>
            </div>
            <span class="muted small">{{ t('sync.form.contentHint') }}</span>
          </t-form-item>
          <t-form-item :label="t('sync.form.conflictPolicy')">
            <t-input :model-value="form.conflict_policy" readonly />
            <span class="muted small">{{ t('sync.overwriteTip') }}</span>
          </t-form-item>
          <t-form-item :label="t('sync.form.enabled')">
            <t-switch v-model="form.enabled" :disabled="!canEnable" />
            <span v-if="!canEnable" class="danger-text small">{{ t('sync.form.enableBlocked') }}</span>
          </t-form-item>

          <div class="compliance-section">
            <h3>{{ t('sync.form.complianceSection') }}</h3>
            <t-form-item :label="t('sync.form.conclusion')" :required="true">
              <t-radio-group v-model="form.compliance.conclusion">
                <t-radio value="public">{{ t('sync.form.conclusionOption.public') }}</t-radio>
                <t-radio value="restricted">{{ t('sync.form.conclusionOption.restricted') }}</t-radio>
              </t-radio-group>
            </t-form-item>
            <t-form-item :label="t('sync.form.confirmer')" :required="true">
              <t-input v-model="form.compliance.confirmed_by" :placeholder="t('sync.form.confirmerPlaceholder')" />
            </t-form-item>
            <t-form-item :label="t('sync.form.confirmedAt')" :required="true">
              <t-date-picker
                v-model="form.compliance.confirmed_at"
                value-type="YYYY-MM-DD HH:mm:ss"
                enable-time-picker
                style="width: 100%"
              />
            </t-form-item>
            <t-form-item :label="t('sync.form.basis')" :required="true">
              <t-textarea v-model="form.compliance.basis" :rows="3" :placeholder="t('sync.form.basisPlaceholder')" />
            </t-form-item>
            <t-form-item :label="t('sync.form.cl02Signed')">
              <t-checkbox v-model="form.compliance.cl02_signed">{{ t('sync.form.cl02SignedHint') }}</t-checkbox>
            </t-form-item>
            <t-form-item :label="t('sync.form.secondConfirm')">
              <t-checkbox v-model="form.compliance.second_confirm">{{ t('sync.form.secondConfirmHint') }}</t-checkbox>
            </t-form-item>
          </div>

          <div v-if="formErrorList.length" class="form-errors">
            <strong>{{ t('sync.form.errorsTitle') }}</strong>
            <ul><li v-for="msg in formErrorList" :key="msg">{{ msg }}</li></ul>
          </div>

          <t-form-item>
            <t-button theme="primary" :loading="saving" @click="saveForm">{{ t('sync.mappings.save') }}</t-button>
            <t-button variant="outline" @click="formVisible = false">{{ t('sync.mappings.cancel') }}</t-button>
          </t-form-item>
        </t-form>
      </div>
    </t-drawer>

    <!-- 一键自动创建乐享同名文件夹并同步 Drawer -->
    <t-drawer
      v-model:visible="provisionVisible"
      header="一键在乐享创建同名文件夹并开启自动同步"
      size="560px"
      :closeBtn="true"
      :footer="false"
    >
      <div class="drawer-body">
        <t-alert
          theme="info"
          message="仅「公开」与「内部普通」知识库允许创建乐享目录；「内部敏感 / 核心机密 / 未设密级」知识库已自动禁选并锁死在本地 PG。"
          class="sync-alert"
        />
        <t-form :data="provisionForm" label-width="130px" class="sync-form">
          <t-form-item label="选择知识库" :required="true">
            <t-select
              v-model="provisionForm.kb_id"
              filterable
              placeholder="请选择需要同步的非涉密知识库"
              :options="kbSelectOptions"
            />
          </t-form-item>
          <t-form-item label="目标乐享 SpaceID" :required="!defaultSpaceId">
            <t-input
              v-model="provisionForm.space_id"
              :placeholder="defaultSpaceId ? `留空使用默认空间：${defaultSpaceId}` : '填写乐享空间 ID（如 16c42246...）'"
            />
          </t-form-item>
          <t-form-item label="乐享父目录 ID" :required="!defaultRootEntryId">
            <t-input
              v-model="provisionForm.parent_entry_id"
              :placeholder="defaultRootEntryId ? `留空使用默认根目录：${defaultRootEntryId}` : '填写乐享根目录 entry_id'"
            />
          </t-form-item>
          <t-form-item label="立即全量同步">
            <t-switch v-model="provisionForm.trigger_sync" />
            <span class="muted small" style="margin-left: 8px">创建同名文件夹后立即同步库内已有文档</span>
          </t-form-item>
          <t-form-item>
            <t-button theme="primary" :loading="provisioning" @click="submitProvision">立即创建文件夹并同步</t-button>
            <t-button variant="outline" @click="provisionVisible = false">取消</t-button>
          </t-form-item>
        </t-form>
      </div>
    </t-drawer>

    <!-- blocked decide 抽屉：选择 allow/deny + 理由，再二次确认 -->
    <t-drawer v-model:visible="decideVisible" :header="t('sync.jobs.decide')" size="420px" :closeBtn="true">
      <div class="drawer-body">
        <t-radio-group v-model="decideChoice">
          <t-radio value="allow">{{ t('sync.jobs.decideAllow') }}</t-radio>
          <t-radio value="deny">{{ t('sync.jobs.decideDeny') }}</t-radio>
        </t-radio-group>
        <t-textarea v-model="decideReason" :rows="3" :placeholder="t('sync.jobs.decideReason')" />
        <t-button theme="primary" :disabled="!decideChoice" @click="confirmDecide">
          {{ t('sync.jobs.decide') }}
        </t-button>
      </div>
    </t-drawer>

    <!-- 任务详情 Drawer -->
    <t-drawer
      v-model:visible="detailVisible"
      :header="t('sync.detail.title')"
      size="760px"
      :closeBtn="true"
      :footer="false"
    >
      <div v-if="selectedJob" class="detail-body">
        <div class="detail-meta">
          <div><strong>{{ t('sync.jobs.jobId') }}：</strong><span class="mono">{{ selectedJob.job_id }}</span></div>
          <div><strong>{{ t('sync.mappings.sourceType') }}：</strong>{{ selectedJob.source_type }} / {{ selectedJob.kb_id || selectedJob.source_id }}</div>
          <div><strong>{{ t('sync.detail.trigger') }}：</strong>{{ selectedJob.trigger || '—' }}</div>
        </div>

        <section class="detail-section">
          <h3>{{ t('sync.detail.dualHash') }}</h3>
          <div class="hash-grid">
            <div><span>{{ t('sync.detail.sourceHash') }}</span><code class="mono">{{ selectedJob.source_hash || '—' }}</code></div>
            <div><span>{{ t('sync.detail.targetHash') }}</span><code class="mono">{{ selectedJob.target_hash || '—' }}</code></div>
          </div>
          <div class="runtime-line">
            {{ t('sync.runtimeMode') }}: source={{ detailRuntime.source_mode || '—' }} /
            writer={{ detailRuntime.writer_mode || '—' }} /
            effective={{ detailRuntime.effective || '—' }}
          </div>
        </section>

        <section class="detail-section">
          <h3>{{ t('sync.detail.sections') }}</h3>
          <div v-if="detailAgg.showSynced" class="section-badges">
            <t-tag theme="success" variant="light">{{ t('sync.detail.syncedBadge') }}</t-tag>
            <t-tag v-if="detailAgg.partial" theme="warning" variant="light">{{ t('sync.detail.partialBadge') }}</t-tag>
          </div>
          <div v-if="detailAgg.bodyNotSynced" class="body-hardcore">
            <t-alert theme="error" :message="t('sync.detail.bodyHardCore')" />
          </div>
          <div v-if="!detailResults.length" class="empty-hint">{{ t('sync.detail.noResults') }}</div>
          <div v-for="ct in ALL_CONTENT_TYPES" :key="ct" class="result-section">
            <h4>{{ t(`sync.contentType.${ct}`) }}</h4>
            <div v-if="sectionResult(ct)" class="result-grid">
              <span>{{ t('sync.detail.state') }}: {{ stateLabel(sectionResult(ct)!.state) }}</span>
              <span>{{ t('sync.detail.result') }}: {{ sectionResult(ct)!.result || '—' }}</span>
              <span v-if="sectionResult(ct)!.reason">{{ t('sync.detail.reason') }}: {{ sectionResult(ct)!.reason }}</span>
              <span v-if="sectionResult(ct)!.error_code">{{ t('sync.detail.errorCode') }}: {{ sectionResult(ct)!.error_code }}</span>
              <span v-if="sectionResult(ct)!.target_entry_id">{{ t('sync.detail.targetEntry') }}: {{ sectionResult(ct)!.target_entry_id }}</span>
              <span v-if="sectionResult(ct)!.target_hash" class="mono">{{ t('sync.detail.targetHash') }}: {{ sectionResult(ct)!.target_hash }}</span>
            </div>
            <div v-else class="muted small">—</div>
          </div>
        </section>

        <section v-if="isDenied" class="detail-section denied-section">
          <h3>{{ t('sync.detail.deniedEvidence') }}</h3>
          <div class="evidence-row">
            <strong>{{ t('sync.detail.evidenceAudit') }}</strong>
            <template v-if="evidence.auditDeepLink">
              <router-link :to="evidence.auditDeepLink" class="audit-link">{{ evidence.auditId }}</router-link>
            </template>
            <span v-else class="muted">—</span>
          </div>
          <div class="evidence-row">
            <strong>{{ t('sync.detail.evidenceAlertId') }}</strong>
            <span class="mono">{{ evidence.alertId || '—' }}</span>
          </div>
          <div class="evidence-row">
            <strong>{{ t('sync.detail.evidenceAlert') }}</strong>
            <span>{{ evidence.alertMessage || '—' }}</span>
          </div>
          <div class="evidence-row" v-if="selectedJob.last_error">
            <strong>{{ t('sync.detail.reason') }}</strong>
            <span>{{ selectedJob.last_error }}</span>
          </div>
        </section>

        <section class="detail-section">
          <h3>{{ t('sync.detail.overwriteAudit') }}</h3>
          <router-link
            v-if="selectedJob.last_audit_id"
            :to="`/platform/audit-console?audit_id=${encodeURIComponent(String(selectedJob.last_audit_id))}`"
            class="audit-link"
          >
            {{ t('sync.detail.auditLink') }} #{{ selectedJob.last_audit_id }}
          </router-link>
          <span v-else class="muted">—</span>
        </section>
      </div>
    </t-drawer>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { DialogPlugin, MessagePlugin } from 'tdesign-vue-next'
import { formatDateTime } from '@/utils'
import {
  ALL_CONTENT_TYPES,
  type ContentResult,
  type ContentType,
  type MappingResult,
  type RuntimeMode,
  type SourceType,
  type SyncJob,
  type SyncMapping,
  type SyncState,
  getMappings,
  getSyncKnowledgeBases,
  listSyncJobs,
  provisionLexiangFolder,
  retryJob,
  replayDeadLetter,
  revokeLexiangSync,
  decideBlocked,
  saveMapping,
  triggerSync,
  type SaveMappingPayload,
  type SyncApiError,
  type SyncKBOverviewItem,
} from '@/extensions/api/sync'
import {
  AUDIT_CONSOLE_PATH,
  aggregateContentResults,
  canEnableMapping,
  contentTypeReadonly,
  deniedEvidence,
  effectiveContentTypes,
  isRealMode,
  jobMetrics,
  sortMappingsUnconfirmedFirst,
  syncErrorMessage,
  validateMappingForm,
  type MappingFormValues,
} from '@/extensions/syncHelpers'

const { t, te } = useI18n()
const route = useRoute()
const router = useRouter()

const ALL_STATES: SyncState[] = ['pending', 'syncing', 'synced', 'failed', 'skipped', 'blocked', 'denied', 'dead']

const activeTab = ref<'mappings' | 'jobs'>(
  route.query.tab === 'jobs' ? 'jobs' : 'mappings',
)
const loadingMeta = ref(false)
const loadingMappings = ref(false)
const loadingJobs = ref(false)
const silentLoading = ref(false)
const saving = ref(false)

const runtimeMode = ref<RuntimeMode | null>(null)
const mappings = ref<SyncMapping[]>([])
const jobs = ref<SyncJob[]>([])
const kbOverview = ref<SyncKBOverviewItem[]>([])
const defaultSpaceId = ref('')
const defaultRootEntryId = ref('')

const kbSelectOptions = computed(() => kbOverview.value.map((item) => ({
  value: item.kb_id,
  label: `${item.kb_name} — ${item.sensitivity_label}${item.mapped ? ' [已绑定]' : ''}`,
  disabled: !item.sync_allowed,
})))

function onSelectKB(kbId: any) {
  const found = kbOverview.value.find((k) => k.kb_id === String(kbId || ''))
  if (found) {
    form.value.kb_name = found.kb_name
  }
}

const sourceFilter = ref('')
const mappingKeyword = ref('')
const jobStateFilter = ref('')
const jobSourceFilter = ref('')
const jobKeyword = ref('')

const isReal = computed(() => isRealMode(runtimeMode.value))
const contentReadonly = computed(() => contentTypeReadonly(runtimeMode.value))
const cl02Risk = computed(() => mappings.value.some(
  (m) => m.cl02_signed === false || m.compliance_conclusion === 'restricted',
))
const attachmentRisk = computed(() => jobs.value.some((j) => (j.attachment_count ?? 0) > 0))

const mappingColumns = [
  { colKey: 'kb', title: t('sync.mappings.kb'), minWidth: 180 },
  { colKey: 'source_type', title: t('sync.mappings.sourceType'), width: 120, cell: (_h: any, { row }: any) => t(`sync.sourceType.${row.source_type || 'kb_document'}`) },
  { colKey: 'target', title: t('sync.mappings.target'), minWidth: 240, cell: (_h: any, { row }: any) => `${row.space_id || '—'} / ${row.parent_entry_id || '—'}` },
  { colKey: 'content_types', title: t('sync.mappings.contentType'), minWidth: 220 },
  { colKey: 'sync_confirmed', title: t('sync.mappings.confirmStatus'), minWidth: 200 },
  { colKey: 'enabled', title: t('sync.mappings.enabled'), width: 90 },
  { colKey: 'last_sync_state', title: t('sync.mappings.lastSync'), width: 110 },
  { colKey: 'target_entry_id', title: t('sync.mappings.targetEntryId'), width: 160, ellipsis: true },
  { colKey: 'op', title: t('sync.mappings.op'), width: 260 },
]

const jobColumns = [
  { colKey: 'job_id', title: t('sync.jobs.jobId'), width: 170, ellipsis: true },
  { colKey: 'source', title: t('sync.mappings.kb'), minWidth: 160 },
  { colKey: 'state', title: t('sync.jobs.state'), width: 160 },
  { colKey: 'sections', title: t('sync.detail.sections'), minWidth: 360 },
  { colKey: 'trigger', title: t('sync.detail.trigger'), width: 100 },
  { colKey: 'attempt', title: t('sync.jobs.attempts'), width: 90 },
  { colKey: 'created_at', title: t('sync.jobs.time'), width: 175, cell: (_h: any, { row }: any) => formatTime(row.created_at) },
  { colKey: 'op', title: t('sync.mappings.op'), width: 230 },
]

const filteredMappings = computed(() => sortMappingsUnconfirmedFirst(
  mappings.value.filter((m) => {
    if (sourceFilter.value && m.source_type !== sourceFilter.value) return false
    if (mappingKeyword.value) {
      const kw = mappingKeyword.value.toLowerCase()
      return [m.kb_name, m.kb_id, m.mapping_id, m.target_entry_id]
        .some((v) => String(v || '').toLowerCase().includes(kw))
    }
    return true
  }),
))

const filteredJobs = computed(() => jobs.value.filter((j) => {
  if (jobStateFilter.value && j.state !== jobStateFilter.value) return false
  if (jobSourceFilter.value && j.source_type !== jobSourceFilter.value) return false
  if (jobKeyword.value) {
    const kw = jobKeyword.value.toLowerCase()
    return [j.job_id, j.kb_name, j.kb_id, j.source_id, j.target_entry_id]
      .some((v) => String(v || '').toLowerCase().includes(kw))
  }
  return true
}))

const metrics = computed(() => jobMetrics(jobs.value))

function formatTime(value?: string | null): string {
  return formatDateTime(value)
}

function stateLabel(state?: string): string {
  if (!state) return '—'
  return te(`sync.state.${state}`) ? t(`sync.state.${state}`) : state
}

function stateTheme(state?: string): string {
  switch (state) {
    case 'synced': return 'success'
    case 'failed': case 'dead': case 'denied': return 'danger'
    case 'pending': case 'syncing': return 'primary'
    case 'blocked': case 'skipped': return 'warning'
    default: return 'default'
  }
}

function mappingRowClass(row: SyncMapping): string {
  return row.sync_confirmed ? '' : 'unconfirmed-row'
}

function toConclusion(value?: string): 'public' | 'restricted' | '' {
  return value === 'public' || value === 'restricted' ? value : ''
}

const aggregateCache = new Map<string, ReturnType<typeof aggregateContentResults>>()
function aggregateOf(job: SyncJob) {
  const cached = aggregateCache.get(job.job_id)
  if (cached) return cached
  const agg = aggregateContentResults(job.content_results || [], {
    errorCode: job.error_code, state: job.state,
  })
  aggregateCache.set(job.job_id, agg)
  return agg
}

function sectionOf(job: SyncJob, ct: ContentType): ContentResult | undefined {
  return (job.content_results || []).find((r) => r?.content_type === ct)
}
function sectionState(job: SyncJob, ct: ContentType): string {
  return sectionOf(job, ct)?.state || ''
}
function sectionTheme(job: SyncJob, ct: ContentType): string {
  return stateTheme(sectionOf(job, ct)?.state)
}

function reportError(e: unknown) {
  const err = e as SyncApiError
  const code = err?.code
  const key = code === undefined ? '' : `sync.error.${code}`
  MessagePlugin.error(key && te(key) ? t(key) : syncErrorMessage(code, err?.message))
}

async function loadMappings(silent = false) {
  if (!silent) loadingMappings.value = true
  try {
    const data: MappingResult = await getMappings()
    runtimeMode.value = data.runtime_mode || null
    mappings.value = data.mappings || []
  } catch (e) {
    reportError(e)
  } finally {
    loadingMappings.value = false
  }
}

async function loadJobs(silent = false) {
  silentLoading.value = silent
  if (!silent) loadingJobs.value = true
  try {
    const data = await listSyncJobs({ limit: 100 })
    jobs.value = data.jobs || []
    aggregateCache.clear()
  } catch (e) {
    if (!silent) reportError(e)
  } finally {
    loadingJobs.value = false
    silentLoading.value = false
  }
}

async function loadKBOverview() {
  try {
    const data = await getSyncKnowledgeBases()
    kbOverview.value = data.knowledge_bases || []
    defaultSpaceId.value = data.default_space_id || ''
    defaultRootEntryId.value = data.default_root_entry_id || ''
  } catch {
    // 非核心降级：下拉不可用时自动回退手工输入
  }
}

async function loadAll() {
  loadingMeta.value = true
  await Promise.all([loadMappings(), loadJobs(), loadKBOverview()])
  loadingMeta.value = false
}

// ---------- 一键建乐享同名文件夹 & 撤回 ----------
const provisionVisible = ref(false)
const provisioning = ref(false)
const provisionForm = ref({
  kb_id: '',
  space_id: '',
  parent_entry_id: '',
  trigger_sync: true,
})

function openProvision() {
  provisionForm.value = {
    kb_id: '',
    space_id: defaultSpaceId.value,
    parent_entry_id: defaultRootEntryId.value,
    trigger_sync: true,
  }
  provisionVisible.value = true
}

async function submitProvision() {
  if (!provisionForm.value.kb_id) {
    MessagePlugin.warning('请选择一个允许同步的非涉密知识库')
    return
  }
  const found = kbOverview.value.find((k) => k.kb_id === provisionForm.value.kb_id)
  provisioning.value = true
  try {
    const res = await provisionLexiangFolder({
      kb_id: provisionForm.value.kb_id,
      kb_name: found?.kb_name || '',
      space_id: provisionForm.value.space_id.trim(),
      parent_entry_id: provisionForm.value.parent_entry_id.trim(),
      trigger_sync: provisionForm.value.trigger_sync,
    })
    MessagePlugin.success(res.already_mapped
      ? '该知识库已绑定乐享目录，已触发增量同步'
      : `已在乐享自动创建同名文件夹 (${res.folder_entry_id}) 并开启同步`)
    provisionVisible.value = false
    await loadAll()
  } catch (e) {
    reportError(e)
  } finally {
    provisioning.value = false
  }
}

function confirmRevokeKB(row: SyncMapping) {
  const dialog = DialogPlugin.confirm({
    header: '撤回该知识库的乐享副本',
    body: `确认停用「${row.kb_name || row.kb_id}」的乐享同步，并撤回/清空已推送到乐享的文档副本吗？`,
    confirmBtn: { content: '确认撤回', theme: 'danger' },
    onConfirm: async () => {
      try {
        const res = await revokeLexiangSync({ kb_id: row.kb_id, reason: '管理员手动撤回乐享副本' })
        MessagePlugin.success(`已停用同步并撤回 ${res.revoked_count} 篇乐享文档副本`)
        await loadAll()
      } catch (e) {
        reportError(e)
      } finally {
        dialog.hide()
      }
    },
  })
}

// 受控轮询：document.hidden 时暂停，仅 jobs tab 激活时运行。
let pollTimer: number | undefined
function restartPolling() {
  if (pollTimer !== undefined) {
    window.clearInterval(pollTimer)
    pollTimer = undefined
  }
  if (typeof document !== 'undefined' && !document.hidden && activeTab.value === 'jobs') {
    pollTimer = window.setInterval(() => {
      if (typeof document !== 'undefined' && !document.hidden) void loadJobs(true)
    }, 5000)
  }
}
function onVisibilityChange() {
  restartPolling()
}
watch(activeTab, (next) => {
  void router.replace({ query: { ...route.query, tab: next } })
  restartPolling()
  if (next === 'jobs') void loadJobs()
})
watch(() => route.query.tab, (next) => {
  const value = next === 'jobs' ? 'jobs' : 'mappings'
  if (value !== activeTab.value) activeTab.value = value
})
onMounted(() => {
  void loadAll()
  document.addEventListener('visibilitychange', onVisibilityChange)
  restartPolling()
})
onUnmounted(() => {
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (pollTimer !== undefined) window.clearInterval(pollTimer)
})

// ---------- 映射表单 ----------
const formVisible = ref(false)
const editingId = ref<string | null>(null)
const blankForm = (): MappingFormValues => ({
  kb_id: '', kb_name: '', source_type: 'kb_document', space_id: '', parent_entry_id: '',
  content_types: effectiveContentTypes(runtimeMode.value, [...ALL_CONTENT_TYPES]),
  conflict_policy: 'overwrite', sync_confirmed: false, enabled: false,
  compliance: {
    conclusion: '', confirmed_by: '', confirmed_at: '', basis: '',
    cl02_signed: false, second_confirm: false,
  },
})
const form = ref<MappingFormValues>(blankForm())
const formErrors = computed(() => validateMappingForm(form.value, runtimeMode.value))
const formErrorList = computed(() => Object.values(formErrors.value).filter(Boolean).map((v) => t(v as string)))
const canEnable = computed(() => canEnableMapping(form.value, runtimeMode.value))

function openForm(row?: SyncMapping) {
  editingId.value = row?.mapping_id || null
  if (row) {
    form.value = {
      mapping_id: row.mapping_id,
      kb_id: row.kb_id || '',
      kb_name: row.kb_name,
      source_type: row.source_type || 'kb_document',
      space_id: row.space_id || '',
      parent_entry_id: row.parent_entry_id || '',
      content_types: effectiveContentTypes(runtimeMode.value, row.content_types || []),
      conflict_policy: row.conflict_policy || 'overwrite',
      sync_confirmed: row.sync_confirmed === true,
      enabled: row.enabled !== false,
      compliance: {
        conclusion: toConclusion(row.compliance_conclusion),
        confirmed_by: row.sync_confirmed_by || '',
        confirmed_at: row.sync_confirmed_at || '',
        basis: row.sync_confirm_basis || '',
        cl02_signed: row.cl02_signed === true,
        second_confirm: row.sync_confirmed === true,
      },
    }
  } else {
    form.value = blankForm()
  }
  formVisible.value = true
}

async function saveForm() {
  if (Object.keys(formErrors.value).length > 0) {
    MessagePlugin.warning(t('sync.form.errorsTitle'))
    return
  }
  saving.value = true
  try {
    const payload: SaveMappingPayload = {
      ...form.value,
      source_type: form.value.source_type || undefined,
      mapping_id: editingId.value || form.value.mapping_id || '',
      content_types: effectiveContentTypes(runtimeMode.value, form.value.content_types),
      compliance_conclusion: form.value.compliance.conclusion,
      compliance_confirmed_by: form.value.compliance.confirmed_by,
      compliance_confirmed_at: form.value.compliance.confirmed_at,
      compliance_basis: form.value.compliance.basis,
      compliance_second_confirm: form.value.compliance.second_confirm,
      cl02_signed: form.value.compliance.cl02_signed,
    }
    await saveMapping(payload)
    MessagePlugin.success(t('sync.mappings.saved'))
    formVisible.value = false
    await loadMappings()
  } catch (e) {
    reportError(e)
  } finally {
    saving.value = false
  }
}

function toggleMapping(row: SyncMapping) {
  const nextEnabled = row.enabled === false
  if (nextEnabled) {
    const formToCheck: MappingFormValues = {
      kb_id: row.kb_id || '', source_type: row.source_type || 'kb_document',
      space_id: row.space_id, parent_entry_id: row.parent_entry_id,
      content_types: row.content_types || [], conflict_policy: row.conflict_policy || 'overwrite',
      sync_confirmed: true, enabled: true,
      compliance: {
        conclusion: toConclusion(row.compliance_conclusion),
        confirmed_by: row.sync_confirmed_by || '',
        confirmed_at: row.sync_confirmed_at || '',
        basis: row.sync_confirm_basis || '',
        cl02_signed: row.cl02_signed === true,
        second_confirm: true,
      },
    }
    if (!canEnableMapping(formToCheck, runtimeMode.value)) {
      MessagePlugin.error(t('sync.form.enableBlocked'))
      openForm(row)
      return
    }
  }
  const dialog = DialogPlugin.confirm({
    header: t('sync.mappings.toggle'),
    body: t('sync.mappings.toggleConfirm', { name: row.kb_name || row.kb_id || row.mapping_id }),
    onConfirm: async () => {
      try {
        await saveMapping({
          ...row, enabled: nextEnabled,
          content_types: effectiveContentTypes(runtimeMode.value, row.content_types || []),
        })
        MessagePlugin.success(t('sync.mappings.saved'))
        await loadMappings()
      } catch (e) { reportError(e) } finally { dialog.hide() }
    },
  })
}

async function triggerMapping(row: SyncMapping) {
  try {
    await triggerSync({
      source_type: row.source_type || 'kb_document',
      source_id: row.kb_id || row.mapping_id,
    })
    MessagePlugin.success(t('sync.mappings.triggered'))
    activeTab.value = 'jobs'
  } catch (e) { reportError(e) }
}

function viewJobs(row: SyncMapping) {
  jobKeyword.value = row.kb_id || row.mapping_id
  activeTab.value = 'jobs'
}

// ---------- 任务操作（二次确认） ----------
function confirmRetry(row: SyncJob) {
  const dialog = DialogPlugin.confirm({
    header: t('sync.jobs.retry'),
    body: t('sync.jobs.retryConfirm', { id: row.job_id }),
    confirmBtn: { content: t('sync.jobs.retry'), theme: 'primary' },
    onConfirm: async () => {
      try {
        await retryJob(row.job_id)
        MessagePlugin.success(t('sync.jobs.retryDone'))
        await loadJobs()
      } catch (e) { reportError(e) } finally { dialog.hide() }
    },
  })
}

function confirmReplay(row: SyncJob) {
  const dialog = DialogPlugin.confirm({
    header: t('sync.jobs.replay'),
    body: t('sync.jobs.replayConfirm', { id: row.job_id }),
    confirmBtn: { content: t('sync.jobs.replay'), theme: 'warning' },
    onConfirm: async () => {
      try {
        await replayDeadLetter({ job_id: row.job_id, reason: 'operator replay from console' })
        MessagePlugin.success(t('sync.jobs.replayDone'))
        await loadJobs()
      } catch (e) { reportError(e) } finally { dialog.hide() }
    },
  })
}

const decideVisible = ref(false)
const decideJob = ref<SyncJob | null>(null)
const decideChoice = ref<'allow' | 'deny'>('allow')
const decideReason = ref('')
function openDecide(row: SyncJob) {
  decideJob.value = row
  decideChoice.value = 'allow'
  decideReason.value = ''
  decideVisible.value = true
}
function confirmDecide() {
  const job = decideJob.value
  if (!job || !decideChoice.value) return
  const decision = decideChoice.value
  const reason = decideReason.value
  const dialog = DialogPlugin.confirm({
    header: t('sync.jobs.decide'),
    body: t('sync.jobs.decideConfirm', {
      id: job.job_id,
      decision: t(decision === 'allow' ? 'sync.jobs.decideAllow' : 'sync.jobs.decideDeny'),
    }),
    confirmBtn: { content: t('sync.jobs.decide'), theme: decision === 'deny' ? 'danger' : 'primary' },
    onConfirm: async () => {
      try {
        await decideBlocked({ job_id: job.job_id, decision, reason })
        MessagePlugin.success(t('sync.jobs.decideDone'))
        decideVisible.value = false
        await loadJobs()
      } catch (e) { reportError(e) } finally { dialog.hide() }
    },
  })
}

// ---------- 任务详情 ----------
const detailVisible = ref(false)
const selectedJob = ref<SyncJob | null>(null)
const detailAgg = computed(() => aggregateContentResults(
  selectedJob.value?.content_results || [],
  { errorCode: selectedJob.value?.error_code, state: selectedJob.value?.state },
))
const detailRuntime = computed<RuntimeMode>(() => selectedJob.value?.runtime_mode || runtimeMode.value || {
  source_mode: '', writer_mode: '', effective: '',
})
const detailResults = computed(() => selectedJob.value?.content_results || [])
const isDenied = computed(() => selectedJob.value?.state === 'denied'
  || selectedJob.value?.decision === 'deny'
  || selectedJob.value?.result === 'denied')
const evidence = computed(() => deniedEvidence(selectedJob.value || {}))
function sectionResult(ct: ContentType): ContentResult | undefined {
  return detailResults.value.find((r) => r?.content_type === ct)
}
function openDetail(row: SyncJob) {
  selectedJob.value = row
  detailVisible.value = true
}

// 供组件测试直接断言的状态/证据入口（纯函数，不依赖 DOM）。
defineExpose({
  aggregateContentResults,
  validateMappingForm,
  effectiveContentTypes,
  deniedEvidence,
  isRealMode,
  jobMetrics,
  AUDIT_CONSOLE_PATH,
})
</script>

<style scoped>
.lexiang-sync-page { flex: 1; min-height: 0; height: 100%; overflow-y: auto; box-sizing: border-box; padding: 20px 24px; }
.sync-header { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 16px; }
.sync-heading h2 { margin: 0 0 4px; font-size: var(--app-text-3xl); font-weight: 600; }
.sync-desc, .muted { color: var(--td-text-color-secondary); font-size: var(--app-text-sm); }
.small { font-size: var(--app-text-xs); }
.danger-text { color: var(--td-error-color); }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
.runtime-badge { padding: 4px 10px; border-radius: var(--app-radius-xl); font-size: var(--app-text-sm); background: var(--td-bg-color-container-hover); }
.runtime-badge.is-real { color: var(--td-success-color); }
.runtime-badge.is-fake { color: var(--td-warning-color); }
.runtime-badge small { font-size: var(--app-text-2xs); opacity: .8; }
.sync-header-actions { display: flex; align-items: center; gap: 12px; }
.sync-alert { margin-bottom: 10px; }
.feature-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-top: 6px; font-size: 12px; line-height: 1.5; color: var(--td-text-color-placeholder); }
.feature-meta-item { display: inline-flex; align-items: center; gap: 5px; cursor: help; border-bottom: 1px dashed transparent; transition: color 0.15s ease, border-color 0.15s ease; }
.feature-meta-item:hover { color: var(--td-text-color-primary); border-bottom-color: var(--td-border-level-2-color); }
.feature-meta-item.is-highlight { color: var(--td-text-color-secondary); }
.meta-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--td-success-color); flex-shrink: 0; }
.meta-sep { color: var(--td-border-level-2-color); user-select: none; }
.sync-tabs :deep(.t-tabs__content) { padding-top: 12px; }
.toolbar { display: flex; align-items: center; gap: 10px; margin-bottom: 14px; flex-wrap: wrap; }
.poll-hint { color: var(--td-text-color-placeholder); font-size: var(--app-text-sm); }
.cell-stack { display: flex; flex-direction: column; gap: 2px; }
.chip-row { display: flex; flex-wrap: wrap; gap: 4px; }
.op-row { display: flex; flex-wrap: wrap; gap: 2px; }
.metric-grid { display: grid; grid-template-columns: repeat(8, minmax(0, 1fr)); gap: 10px; margin-bottom: 16px; }
.metric-card { display: flex; flex-direction: column; gap: 6px; padding: 12px; border: 1px solid var(--td-component-border); border-radius: var(--app-radius-md); background: var(--td-bg-color-container); }
.metric-card span { color: var(--td-text-color-secondary); font-size: var(--app-text-sm); }
.metric-card strong { font-size: var(--app-text-3xl); }
.unconfirmed-row { background: var(--td-error-color-1); }
.drawer-body, .detail-body { padding: 4px 4px 20px; }
.form-inline { display: flex; gap: 10px; width: 100%; }
.checkbox-grid { display: flex; flex-wrap: wrap; gap: 12px; }
.compliance-section { margin-top: 18px; padding-top: 14px; border-top: 1px solid var(--td-component-border); }
.compliance-section h3 { margin: 0 0 12px; font-size: var(--app-text-lg); }
.form-errors { margin: 10px 0; padding: 10px 14px; border-radius: var(--app-radius-sm); background: var(--td-error-color-1); color: var(--td-error-color); font-size: var(--app-text-sm); }
.form-errors ul { margin: 6px 0 0; padding-left: 18px; }
.detail-meta { display: flex; flex-direction: column; gap: 6px; margin-bottom: 16px; font-size: var(--app-text-md); }
.detail-section { margin-bottom: 20px; padding: 14px; border: 1px solid var(--td-component-border); border-radius: var(--app-radius-md); }
.detail-section h3 { margin: 0 0 12px; font-size: var(--app-text-lg); }
.detail-section h4 { margin: 0 0 6px; font-size: var(--app-text-md); }
.hash-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.hash-grid > div { display: flex; flex-direction: column; gap: 4px; }
.hash-grid code { word-break: break-all; font-size: var(--app-text-xs); }
.runtime-line { margin-top: 10px; font-size: var(--app-text-sm); color: var(--td-text-color-secondary); }
.section-badges { display: flex; gap: 6px; margin-bottom: 10px; }
.body-hardcore { margin-bottom: 12px; }
.result-section { padding: 10px 0; border-top: 1px dashed var(--td-component-border); }
.result-grid { display: flex; flex-wrap: wrap; gap: 8px 16px; font-size: var(--app-text-sm); }
.denied-section { border-color: var(--td-error-color); }
.evidence-row { display: flex; gap: 12px; padding: 6px 0; font-size: var(--app-text-sm); border-bottom: 1px solid var(--td-component-border); }
.evidence-row strong { min-width: 130px; }
.audit-link { color: var(--td-brand-color); font-size: var(--app-text-sm); }
.empty-hint { padding: 20px; text-align: center; color: var(--td-text-color-placeholder); }
@media (max-width: 1200px) { .metric-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); } }
</style>
