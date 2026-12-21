<template>
  <div class="artifact-library">
    <div class="header" style="--wails-draggable: drag">
      <div class="header-title" style="--wails-draggable: drag">
        <h2 style="--wails-draggable: drag">
          <ResourceIcon type="artifact" :size="24" />
          {{ $t('artifactLibrary.title') }}
        </h2>
        <p class="header-subtitle" style="--wails-draggable: drag">
          自动沉淀企微机器人、网页对话与智能体生成的文档、PDF、Word、Excel 产物，支持多格式导出与一键归档至知识库
        </p>
      </div>
      <div class="header-actions">
        <t-radio-group
          v-if="canViewAll"
          v-model="scope"
          variant="default-filled"
          size="small"
          @change="reload"
        >
          <t-radio-button value="mine">我的产物</t-radio-button>
          <t-radio-button value="all">全员机器人产物</t-radio-button>
        </t-radio-group>
        <t-button theme="primary" size="small" @click="openCreateDialog">
          <template #icon><t-icon name="add" /></template>
          新建文档 / PDF
        </t-button>
      </div>
    </div>

    <div class="toolbar">
      <div class="toolbar-left">
        <div class="category-tabs" role="tablist" :aria-label="$t('artifactLibrary.typeFilter')">
          <button
            v-for="c in ARTIFACT_CATEGORIES"
            :key="c"
            type="button"
            role="tab"
            :aria-selected="category === c"
            @click="setCategory(c)"
          >
            {{ $t(`artifactLibrary.categories.${c}`) }}
          </button>
        </div>
        <t-select
          v-model="sourceFilter"
          size="small"
          style="width: 148px"
          @change="reload"
        >
          <t-option value="all" label="全部来源" />
          <t-option value="im" label="企微 / IM 机器人" />
          <t-option value="web" label="网页对话" />
          <t-option value="manual" label="手动新建" />
          <t-option value="sandbox" label="技能沙盒" />
        </t-select>
      </div>
      <t-input
        v-model="keyword"
        class="search-input"
        :placeholder="$t('artifactLibrary.searchPlaceholder')"
        :aria-label="$t('artifactLibrary.searchPlaceholder')"
        clearable
      >
        <template #prefix-icon><t-icon name="search" size="16px" /></template>
      </t-input>
    </div>

    <div ref="scrollRoot" class="library-main">
      <div v-if="loading && !unifiedItems.length" class="artifact-rows">
        <div v-for="n in 6" :key="'skel-' + n" class="artifact-row is-skeleton">
          <t-skeleton animation="gradient" :row-col="[[{ width: '32px', height: '38px', type: 'rect' },
            { width: '40%', height: '14px' }]]" />
        </div>
      </div>

      <EmptyState
        v-else-if="loadError && !unifiedItems.length"
        icon="error-circle"
        :title="$t('artifactLibrary.loadFailed')"
      >
        <t-button variant="outline" @click="reload">{{ $t('artifactLibrary.retry') }}</t-button>
      </EmptyState>

      <EmptyState
        v-else-if="!unifiedItems.length && isFiltered"
        icon="search"
        :title="$t('artifactLibrary.noMatches.title')"
        :description="$t('artifactLibrary.noMatches.description')"
      >
        <t-button variant="outline" @click="clearFilters">{{ $t('artifactLibrary.clearFilters') }}</t-button>
      </EmptyState>

      <EmptyState
        v-else-if="!unifiedItems.length"
        icon="folder-open"
        title="暂无沉淀产物"
        description="让企微机器人或网页对话「生成一份方案 / 报告 / 表格 / PDF」，或点击回答下方的「沉淀为产物」按钮，文件会自动汇总到这里。"
      >
        <t-button theme="primary" variant="outline" @click="openCreateDialog">立即新建文档 / PDF 产物</t-button>
      </EmptyState>

      <template v-else>
        <div class="result-count">{{ $t('artifactLibrary.total', { count: total }) }}</div>
        <section v-for="section in sections" :key="section.group" class="date-section">
          <h3 class="date-heading">{{ $t(`artifactLibrary.groups.${section.group}`) }}</h3>
          <ul class="artifact-rows">
            <li
              v-for="item in section.items"
              :key="item.uid"
              class="artifact-row"
              @click="openPreview(item)"
            >
              <button type="button" class="artifact-open" :title="$t('artifactLibrary.preview')">
                <ArtifactFileIcon :file-name="item.file_name" />
                <span class="artifact-body">
                  <span class="artifact-name-row">
                    <span class="artifact-name" :title="item.file_name">{{ item.file_name }}</span>
                    <t-tag
                      size="small"
                      variant="light"
                      :theme="sourceTagTheme(item.source_channel)"
                      class="source-tag"
                    >
                      {{ sourceLabel(item.source_channel) }}
                    </t-tag>
                  </span>
                  <span class="artifact-meta">
                    <span>{{ formatArtifactSize(item.file_size) }}</span>
                    <span class="meta-sep">·</span>
                    <span>{{ formatArtifactDateTime(item.created_at) }}</span>
                    <template v-if="item.owner_name">
                      <span class="meta-sep">·</span>
                      <span>{{ item.owner_name }}</span>
                    </template>
                    <template v-if="item.version_count > 1">
                      <span class="meta-sep">·</span>
                      <span class="version-badge">
                        {{ $t('artifactLibrary.versions', { count: item.version_count }) }}
                      </span>
                    </template>
                  </span>
                </span>
              </button>

              <button
                v-if="item.session_id && item.source_channel !== 'manual'"
                type="button"
                class="session-link"
                :title="$t('artifactLibrary.openSession')"
                @click.stop="openSession(item)"
              >
                <t-icon name="chat" size="14px" />
                <span>{{ item.session_title || $t('artifactLibrary.untitledSession') }}</span>
              </button>

              <!-- 归档入知识库（仅机器人/对话沉淀产物） -->
              <t-tooltip v-if="item.kind === 'generated' && canArchiveKB" content="一键归档至知识库">
                <t-button
                  class="row-action"
                  variant="text"
                  shape="square"
                  size="small"
                  @click.stop="openArchiveModal(item)"
                >
                  <template #icon><t-icon name="folder-add" size="16px" /></template>
                </t-button>
              </t-tooltip>

              <!-- 多格式导出下载（机器人/对话产物支持 PDF / Word / Excel / MD 互转） -->
              <t-dropdown
                v-if="item.kind === 'generated'"
                :options="exportMenuOptions"
                trigger="click"
                @click="(opt: any) => handleDownload(item, opt?.value)"
              >
                <t-button
                  class="row-action"
                  variant="text"
                  shape="square"
                  size="small"
                  title="下载 / 转换格式（PDF、Word、Excel、MD）"
                  :loading="isDownloading(item)"
                  @click.stop
                >
                  <template #icon><t-icon name="download" size="16px" /></template>
                </t-button>
              </t-dropdown>
              <t-button
                v-else
                class="row-action"
                variant="text"
                shape="square"
                size="small"
                :title="$t('artifactLibrary.download')"
                :aria-label="$t('artifactLibrary.download')"
                :loading="isDownloading(item)"
                @click.stop="handleDownload(item)"
              >
                <template #icon><t-icon name="download" size="16px" /></template>
              </t-button>

              <t-button
                class="row-action row-action--danger"
                variant="text"
                shape="square"
                size="small"
                :title="$t('artifactLibrary.delete')"
                :aria-label="$t('artifactLibrary.delete')"
                :loading="isDeleting(item)"
                @click.stop="handleDelete(item)"
              >
                <template #icon><t-icon name="delete" size="16px" /></template>
              </t-button>
            </li>
          </ul>
        </section>
      </template>
    </div>

    <!-- 预览抽屉 -->
    <t-drawer
      v-model:visible="previewVisible"
      class="artifact-library-preview"
      placement="right"
      size="min(900px, 92vw)"
      attach="body"
      :footer="false"
      :close-on-overlay-click="true"
      :close-on-esc-keydown="true"
      @closed="closePreview"
    >
      <template #header>
        <div v-if="previewItem" class="preview-header">
          <ArtifactFileIcon class="preview-header-icon" :file-name="previewItem.file_name" />
          <div class="preview-header-text">
            <div class="preview-header-title" :title="previewItem.file_name">{{ previewItem.file_name }}</div>
            <div class="preview-header-sub">
              <t-tag size="small" variant="light" :theme="sourceTagTheme(previewItem.source_channel)">
                {{ sourceLabel(previewItem.source_channel) }}
              </t-tag>
              <span v-if="previewItem.owner_name" class="muted-meta">{{ previewItem.owner_name }}</span>
              <span class="muted-meta">{{ formatArtifactDateTime(previewItem.created_at) }}</span>
            </div>
          </div>
          <div ref="previewActions" class="preview-actions" />
          <template v-if="previewItem.kind === 'generated'">
            <t-button size="small" variant="outline" :loading="isDownloading(previewItem)" @click="handleDownload(previewItem, 'pdf')">
              下载 PDF
            </t-button>
            <t-button size="small" variant="outline" :loading="isDownloading(previewItem)" @click="handleDownload(previewItem, 'docx')">
              下载 Word
            </t-button>
            <t-button v-if="canArchiveKB" size="small" theme="primary" variant="outline" @click="openArchiveModal(previewItem)">
              归档入库
            </t-button>
          </template>
          <t-button
            v-else
            class="row-action"
            variant="text"
            shape="square"
            size="small"
            :title="$t('artifactLibrary.download')"
            :loading="isDownloading(previewItem)"
            @click="handleDownload(previewItem)"
          >
            <template #icon><t-icon name="download" size="16px" /></template>
          </t-button>
          <t-button
            class="row-action"
            variant="text"
            shape="square"
            size="small"
            :title="$t('common.close')"
            @click="previewVisible = false"
          >
            <template #icon><t-icon name="close" size="16px" /></template>
          </t-button>
        </div>
      </template>

      <div v-if="previewItem" class="preview-body preview-body--relative">
        <SecurityWatermark />
        <!-- 原有沙盒产物预览 -->
        <DocumentPreview
          v-if="previewItem.kind === 'sandbox' && previewItem.sandboxRaw"
          :key="previewItem.uid"
          :toolbar-target="previewActions"
          :session-id="previewItem.sandboxRaw.session_id"
          :message-id="previewItem.sandboxRaw.message_id"
          :artifact-index="previewItem.sandboxRaw.index"
          :file-type="previewFileType"
          :file-name="previewItem.file_name"
          :active="previewVisible"
          fill-height
        />
        <!-- 机器人/对话沉淀产物预览 -->
        <div v-else class="gen-preview-wrap">
          <div class="gen-preview-mode-bar">
            <t-radio-group v-model="genPreviewMode" variant="default-filled" size="small" @change="onGenPreviewModeChange">
              <t-radio-button value="markdown">文档阅读视图</t-radio-button>
              <t-radio-button value="pdf">PDF 排版预览</t-radio-button>
            </t-radio-group>
          </div>
          <div v-if="genPreviewLoading" class="gen-preview-loading">
            <t-loading text="正在加载产物内容..." />
          </div>
          <iframe
            v-else-if="genPreviewMode === 'pdf' && genPdfObjectUrl"
            :src="genPdfObjectUrl"
            class="gen-preview-pdf"
            title="PDF 产物预览"
          />
          <pre v-else class="gen-preview-markdown">{{ genPreviewMarkdown }}</pre>
        </div>
      </div>
    </t-drawer>

    <!-- 新建文档 / PDF 产物弹窗 -->
    <t-dialog
      v-model:visible="createVisible"
      header="新建文档 / PDF 产物"
      width="620px"
      :confirm-btn="{ content: '立即生成并沉淀', loading: creating }"
      @confirm="handleCreateArtifact"
    >
      <t-form label-width="90px">
        <t-form-item label="文档标题" required>
          <t-input v-model="createForm.title" placeholder="例如：2026年Q1质量异常复盘报告" />
        </t-form-item>
        <t-form-item label="生成格式">
          <t-radio-group v-model="createForm.format">
            <t-radio value="pdf">PDF 文档 (.pdf)</t-radio>
            <t-radio value="docx">Word 文档 (.docx)</t-radio>
            <t-radio value="xlsx">Excel 表格 (.xlsx)</t-radio>
            <t-radio value="md">Markdown (.md)</t-radio>
          </t-radio-group>
        </t-form-item>
        <t-form-item label="正文内容" required>
          <t-textarea
            v-model="createForm.content"
            :rows="10"
            placeholder="支持 Markdown 标题（# / ##）、列表与表格（| 列1 | 列2 |）..."
          />
        </t-form-item>
      </t-form>
    </t-dialog>

    <!-- 归档至知识库弹窗 -->
    <t-dialog
      v-model:visible="archiveVisible"
      header="将产物归档录入知识库"
      :confirm-btn="{ content: '确认归档', loading: archiving }"
      @confirm="confirmArchiveToKB"
    >
      <t-form label-width="96px">
        <t-form-item label="待归档产物">
          <span>{{ archiveTarget?.file_name }}</span>
        </t-form-item>
        <t-form-item label="目标知识库" required>
          <t-select v-model="archiveKbId" filterable placeholder="选择要录入的目标知识库" style="width: 100%">
            <t-option v-for="kb in kbOptions" :key="kb.id" :value="kb.id" :label="kb.name" />
          </t-select>
        </t-form-item>
      </t-form>
      <div style="font-size: 12px; color: var(--td-text-color-secondary); margin-top: 8px">
        说明：若目标知识库配置了根目录/文件夹负责人，归档后将自动进入「文档治理 → 文件夹审核」待负责人审批生效。
      </div>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { downloadArtifact } from '@/api/chat'
import { deleteArtifactLibraryItem, listArtifactLibrary, type ArtifactLibraryItem } from '@/api/artifacts'
import {
  archiveArtifactToKB,
  createGeneratedArtifact,
  deleteGeneratedArtifact,
  downloadGeneratedArtifact,
  getGeneratedArtifactContent,
  listGeneratedArtifacts,
  type GeneratedArtifactFormat,
  type GeneratedArtifactItem,
} from '@/extensions/api/artifact-hub'
import { listKBs } from '@/extensions/api/doc-governance'
import { useAuthStore } from '@/stores/auth'
import {
  ARTIFACT_CATEGORIES,
  artifactCategoryExtensions,
  groupArtifactsByDate,
  parseArtifactCategory,
  type ArtifactCategory,
} from '@/utils/artifactLibrary'
import { formatArtifactDateTime, formatArtifactSize } from '@/utils/sessionArtifacts'
import { resolveFilePreviewExt } from '@/utils/filePreview'
import { useConfirmDelete } from '@/components/settings/useConfirmDelete'
import EmptyState from '@/components/EmptyState.vue'
import ResourceIcon from '@/components/icons/ResourceIcon.vue'
import DocumentPreview from '@/components/document-preview.vue'
import SecurityWatermark from '@/components/SecurityWatermark.vue'
import ArtifactFileIcon from '@/views/chat/components/ArtifactFileIcon.vue'

interface UnifiedArtifactRow {
  uid: string
  kind: 'generated' | 'sandbox'
  id: string
  file_name: string
  file_type: string
  file_size: number
  created_at: string
  session_id: string
  session_title: string
  source_channel: string
  owner_name: string
  version_count: number
  sandboxRaw?: ArtifactLibraryItem
  generatedRaw?: GeneratedArtifactItem
}

const SEARCH_DEBOUNCE_MS = 300

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const confirmDelete = useConfirmDelete()

const category = ref<ArtifactCategory>(parseArtifactCategory(route.query.type))
const keyword = ref(typeof route.query.q === 'string' ? route.query.q : '')
const sourceFilter = ref<'all' | 'im' | 'web' | 'manual' | 'sandbox'>('all')
const scope = ref<'mine' | 'all'>('mine')
const canViewAll = ref(false)
const canArchiveKB = computed(() => authStore.isSystemAdmin || authStore.hasRole('contributor'))

const unifiedItems = ref<UnifiedArtifactRow[]>([])
const total = ref(0)
const loading = ref(false)
const loadError = ref(false)
const downloading = reactive<Record<string, boolean>>({})
const deleting = reactive<Record<string, boolean>>({})
const scrollRoot = ref<HTMLElement | null>(null)

const exportMenuOptions = [
  { content: '下载原文件', value: '' },
  { content: '导出为 PDF (.pdf)', value: 'pdf' },
  { content: '导出为 Word (.docx)', value: 'docx' },
  { content: '导出为 Excel (.xlsx)', value: 'xlsx' },
  { content: '导出为 Markdown (.md)', value: 'md' },
]

const sections = computed(() => groupArtifactsByDate(unifiedItems.value as any))
const isFiltered = computed(() => category.value !== 'all' || keyword.value.trim() !== '' || sourceFilter.value !== 'all')

function sourceLabel(ch: string) {
  if (ch === 'sandbox') return '技能沙盒'
  if (ch === 'manual') return '手动新建'
  if (ch?.startsWith('im')) return '企微/IM 机器人'
  return '网页对话'
}

function sourceTagTheme(ch: string): 'primary' | 'success' | 'warning' | 'default' {
  if (ch?.startsWith('im')) return 'success'
  if (ch === 'web') return 'primary'
  if (ch === 'sandbox') return 'warning'
  return 'default'
}

let ticket = 0

async function loadAll() {
  const mine = ++ticket
  loading.value = true
  loadError.value = false
  try {
    const fileTypes = artifactCategoryExtensions(category.value)
    const tasks: Promise<void>[] = []
    let genRows: UnifiedArtifactRow[] = []
    let sbRows: UnifiedArtifactRow[] = []

    if (sourceFilter.value !== 'sandbox') {
      tasks.push(
        listGeneratedArtifacts({
          keyword: keyword.value,
          fileTypes,
          source: sourceFilter.value,
          scope: scope.value,
          page: 1,
          pageSize: 60,
        }).then((res: any) => {
          canViewAll.value = Boolean(res?.can_view_all)
          const list: GeneratedArtifactItem[] = Array.isArray(res?.data) ? res.data : []
          genRows = list.map((g) => ({
            uid: `gen:${g.id}`,
            kind: 'generated',
            id: g.id,
            file_name: g.file_name,
            file_type: g.file_type,
            file_size: g.file_size,
            created_at: g.created_at,
            session_id: g.session_id || '',
            session_title: g.session_title || '',
            source_channel: g.source_channel || 'web',
            owner_name: g.owner_name || '',
            version_count: 1,
            generatedRaw: g,
          }))
        }),
      )
    }

    if (sourceFilter.value === 'all' || sourceFilter.value === 'sandbox') {
      tasks.push(
        listArtifactLibrary({
          keyword: keyword.value,
          fileTypes,
          page: 1,
          pageSize: 50,
        })
          .then((res: any) => {
            const list: ArtifactLibraryItem[] = Array.isArray(res?.data) ? res.data : []
            sbRows = list.map((s) => ({
              uid: `sb:${s.message_id}:${s.index}`,
              kind: 'sandbox',
              id: `${s.message_id}:${s.index}`,
              file_name: s.file_name,
              file_type: s.file_type,
              file_size: s.file_size,
              created_at: s.created_at,
              session_id: s.session_id,
              session_title: s.session_title,
              source_channel: 'sandbox',
              owner_name: '',
              version_count: s.version_count || 1,
              sandboxRaw: s,
            }))
          })
          .catch(() => {
            // 未开启沙盒时静默跳过原有沙盒产物列表
            sbRows = []
          }),
      )
    }

    await Promise.all(tasks)
    if (mine !== ticket) return
    const merged = [...genRows, ...sbRows].sort(
      (a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime(),
    )
    unifiedItems.value = merged
    total.value = merged.length
  } catch (err) {
    if (mine !== ticket) return
    console.error('[ArtifactLibrary] load failed:', err)
    loadError.value = true
  } finally {
    if (mine === ticket) loading.value = false
  }
}

function reload() {
  void loadAll()
}

function syncQuery() {
  const query = { ...route.query }
  if (category.value === 'all') delete query.type
  else query.type = category.value
  const q = keyword.value.trim()
  if (q) query.q = q
  else delete query.q
  void router.replace({ query })
}

function setCategory(next: ArtifactCategory) {
  if (category.value === next) return
  category.value = next
}

function clearFilters() {
  category.value = 'all'
  keyword.value = ''
  sourceFilter.value = 'all'
}

let searchTimer: ReturnType<typeof setTimeout> | null = null
watch(keyword, () => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    searchTimer = null
    syncQuery()
    reload()
  }, SEARCH_DEBOUNCE_MS)
})
watch(category, () => {
  syncQuery()
  reload()
})

// ---------------- 预览抽屉 ----------------
const previewItem = ref<UnifiedArtifactRow | null>(null)
const previewVisible = ref(false)
const previewActions = ref<HTMLElement | null>(null)
const genPreviewMode = ref<'markdown' | 'pdf'>('markdown')
const genPreviewLoading = ref(false)
const genPreviewMarkdown = ref('')
const genPdfObjectUrl = ref('')

const previewFileType = computed(() => {
  const item = previewItem.value
  return item ? resolveFilePreviewExt(item.file_name, item.file_type) : ''
})

function revokePdfUrl() {
  if (genPdfObjectUrl.value) {
    URL.revokeObjectURL(genPdfObjectUrl.value)
    genPdfObjectUrl.value = ''
  }
}

function closePreview() {
  revokePdfUrl()
  previewItem.value = null
  genPreviewMarkdown.value = ''
}

async function openPreview(item: UnifiedArtifactRow) {
  revokePdfUrl()
  previewItem.value = item
  previewVisible.value = true
  if (item.kind !== 'generated') return

  genPreviewMode.value = item.file_type.toLowerCase() === '.pdf' ? 'pdf' : 'markdown'
  genPreviewLoading.value = true
  try {
    const res = await getGeneratedArtifactContent(item.id)
    genPreviewMarkdown.value = res?.data?.content_markdown || ''
    if (genPreviewMode.value === 'pdf') {
      await loadGenPdfBlob(item.id)
    }
  } catch (e: any) {
    MessagePlugin.error(e?.message || '加载产物内容失败')
  } finally {
    genPreviewLoading.value = false
  }
}

async function loadGenPdfBlob(id: string) {
  revokePdfUrl()
  const blob = await downloadGeneratedArtifact(id, 'pdf')
  const typed = blob.type === 'application/pdf' ? blob : new Blob([blob], { type: 'application/pdf' })
  genPdfObjectUrl.value = URL.createObjectURL(typed)
}

async function onGenPreviewModeChange(val: string | number | boolean) {
  if (val === 'pdf' && previewItem.value?.kind === 'generated' && !genPdfObjectUrl.value) {
    genPreviewLoading.value = true
    try {
      await loadGenPdfBlob(previewItem.value.id)
    } catch (e: any) {
      MessagePlugin.error(e?.message || '加载 PDF 预览失败')
    } finally {
      genPreviewLoading.value = false
    }
  }
}

function openSession(item: UnifiedArtifactRow) {
  if (!item.session_id) return
  previewVisible.value = false
  void router.push(`/platform/chat/${item.session_id}`)
}

// ---------------- 下载 / 删除 ----------------
function isDownloading(item: UnifiedArtifactRow) {
  return !!downloading[item.uid]
}

async function handleDownload(item: UnifiedArtifactRow, formatOverride?: string) {
  if (downloading[item.uid]) return
  downloading[item.uid] = true
  try {
    let blob: Blob
    let downloadName = item.file_name || 'artifact'
    if (item.kind === 'generated') {
      const fmt = (formatOverride || '') as GeneratedArtifactFormat | ''
      blob = await downloadGeneratedArtifact(item.id, fmt || undefined)
      if (fmt) {
        const base = item.file_name.replace(/\.[^.]+$/, '')
        downloadName = `${base}.${fmt}`
      }
    } else if (item.sandboxRaw) {
      blob = await downloadArtifact(item.sandboxRaw.session_id, item.sandboxRaw.message_id, item.sandboxRaw.index)
    } else {
      return
    }
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = downloadName
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch (err) {
    console.error('[ArtifactLibrary] download failed:', err)
    MessagePlugin.error(t('artifactLibrary.downloadFailed'))
  } finally {
    downloading[item.uid] = false
  }
}

function isDeleting(item: UnifiedArtifactRow) {
  return !!deleting[item.uid]
}

function handleDelete(item: UnifiedArtifactRow) {
  if (isDeleting(item)) return
  confirmDelete({
    title: t('artifactLibrary.deleteTitle'),
    body: t('artifactLibrary.deleteConfirm', { name: item.file_name }),
    onConfirm: () => performDelete(item),
  })
}

async function performDelete(item: UnifiedArtifactRow) {
  if (deleting[item.uid]) return
  deleting[item.uid] = true
  try {
    if (item.kind === 'generated') {
      await deleteGeneratedArtifact(item.id)
    } else if (item.sandboxRaw) {
      await deleteArtifactLibraryItem(item.sandboxRaw)
    }
    const at = unifiedItems.value.findIndex((row) => row.uid === item.uid)
    if (at >= 0) {
      unifiedItems.value.splice(at, 1)
      total.value = Math.max(0, total.value - 1)
    }
    if (previewItem.value?.uid === item.uid) previewVisible.value = false
    MessagePlugin.success(t('artifactLibrary.deleted'))
  } catch (err) {
    console.error('[ArtifactLibrary] delete failed:', err)
    MessagePlugin.error(t('artifactLibrary.deleteFailed'))
  } finally {
    deleting[item.uid] = false
  }
}

// ---------------- 新建文档 / PDF 产物 ----------------
const createVisible = ref(false)
const creating = ref(false)
const createForm = reactive<{ title: string; format: GeneratedArtifactFormat; content: string }>({
  title: '',
  format: 'pdf',
  content: '',
})

function openCreateDialog() {
  createForm.title = ''
  createForm.format = 'pdf'
  createForm.content = ''
  createVisible.value = true
}

async function handleCreateArtifact() {
  if (!createForm.title.trim() || !createForm.content.trim()) {
    MessagePlugin.warning('请填写文档标题与正文内容')
    return
  }
  creating.value = true
  try {
    const res: any = await createGeneratedArtifact({
      title: createForm.title.trim(),
      content: createForm.content.trim(),
      format: createForm.format,
      source_channel: 'manual',
    })
    MessagePlugin.success(res?.message || '已生成并沉淀至产物库')
    createVisible.value = false
    await loadAll()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '创建产物失败')
  } finally {
    creating.value = false
  }
}

// ---------------- 归档至知识库 ----------------
const archiveVisible = ref(false)
const archiving = ref(false)
const archiveTarget = ref<UnifiedArtifactRow | null>(null)
const archiveKbId = ref('')
const kbOptions = ref<Array<{ id: string; name: string }>>([])

async function openArchiveModal(item: UnifiedArtifactRow) {
  archiveTarget.value = item
  archiveKbId.value = ''
  archiveVisible.value = true
  if (kbOptions.value.length === 0) {
    try {
      const res = await listKBs()
      kbOptions.value = res?.data || []
    } catch {
      kbOptions.value = []
    }
  }
}

async function confirmArchiveToKB() {
  if (!archiveTarget.value || !archiveKbId.value) {
    MessagePlugin.warning('请选择目标知识库')
    return
  }
  archiving.value = true
  try {
    const res: any = await archiveArtifactToKB(archiveTarget.value.id, archiveKbId.value)
    if (res?.pending_approval || res?.data?.pending_approval) {
      MessagePlugin.warning(res?.message || '已提交至受控知识库，等待负责人审核录入', 6000)
    } else {
      MessagePlugin.success(res?.message || '产物已成功归档录入知识库')
    }
    archiveVisible.value = false
  } catch (e: any) {
    MessagePlugin.error(e?.message || '归档至知识库失败')
  } finally {
    archiving.value = false
  }
}

onMounted(() => {
  void loadAll()
})

onBeforeUnmount(() => {
  revokePdfUrl()
  if (searchTimer) clearTimeout(searchTimer)
  ticket++
})
</script>

<style scoped lang="less">
@import '@/components/css/artifact-filter-tabs.less';
@import (reference) '@/components/css/resource-card.less';

.artifact-library { .resource-list-content(); }

.header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  margin-bottom: 16px;
  flex-shrink: 0;

  .header-title {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  h2 {
    display: flex;
    align-items: center;
    gap: 8px;
    margin: 0;
    color: var(--td-text-color-primary);
    font-family: var(--app-font-family);
    font-size: var(--app-text-4xl);
    font-weight: 600;
    line-height: 32px;
  }
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}

.header-subtitle {
  margin: 0;
  color: var(--td-text-color-secondary);
  font-size: var(--app-text-base);
  line-height: 20px;
}

.toolbar {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: var(--app-space-3);
  padding-bottom: var(--app-space-3);
  border-bottom: 1px solid var(--td-component-stroke);
}

.toolbar-left {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}

.category-tabs {
  .artifact-filter-tabs();
  button { display: inline-flex; align-items: center; height: 26px; padding: 0 12px; }
}

.search-input {
  width: 260px;
  max-width: 100%;
  :deep(.t-input) { border-radius: var(--app-radius-sm); }
}

.library-main {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  display: flex;
  flex-direction: column;
  padding: var(--app-space-3) 0 var(--app-space-6);
}

.result-count {
  color: var(--td-text-color-placeholder);
  font-size: var(--app-text-sm);
  padding: 0 var(--app-space-2) var(--app-space-1);
}

.date-section + .date-section { margin-top: var(--app-space-3); }

.date-heading {
  margin: 0;
  padding: var(--app-space-2) var(--app-space-2) var(--app-space-1);
  color: var(--td-text-color-secondary);
  font-size: var(--app-text-sm);
  font-weight: 500;
}

.artifact-rows { margin: 0; padding: 0; list-style: none; }

.artifact-row {
  display: flex;
  align-items: center;
  gap: var(--app-space-3);
  padding: 10px var(--app-space-2);
  border-radius: var(--app-radius-md);
  cursor: pointer;
  transition: background var(--app-motion-fast) ease;

  &:hover { background: var(--td-bg-color-container-hover); }
  &.is-skeleton { cursor: default; &:hover { background: transparent; } }
}

.artifact-open {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: var(--app-space-3);
  padding: 0;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.artifact-body { flex: 1; min-width: 0; }

.artifact-name-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.artifact-name {
  color: var(--td-text-color-primary);
  font-size: var(--app-text-base);
  font-weight: 500;
  line-height: 1.4;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.source-tag { flex-shrink: 0; }

.artifact-meta {
  margin-top: 2px;
  display: flex;
  align-items: center;
  gap: var(--app-space-1);
  color: var(--td-text-color-placeholder);
  font-size: var(--app-text-sm);
  line-height: 1.3;
  white-space: nowrap;
}

.meta-sep { opacity: 0.6; }
.version-badge { color: var(--td-text-color-secondary); }

.session-link {
  flex: 0 1 220px;
  min-width: 0;
  display: inline-flex;
  align-items: center;
  gap: var(--app-space-1);
  padding: 4px 8px;
  border: 0;
  border-radius: var(--app-radius-sm);
  background: transparent;
  color: var(--td-text-color-secondary);
  font: inherit;
  font-size: var(--app-text-sm);
  cursor: pointer;

  span { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
  &:hover { background: var(--td-bg-color-secondarycontainer); color: var(--td-brand-color); }
}

.row-action.t-button {
  flex-shrink: 0;
  width: 30px;
  height: 30px;
  border-radius: var(--app-radius-sm);
  color: var(--td-text-color-secondary);

  &:not(.t-is-disabled):not(.t-is-loading):hover {
    background: color-mix(in srgb, var(--td-text-color-primary) 10%, var(--td-bg-color-container));
    color: var(--td-text-color-primary);
  }
  :deep(.t-button__icon) { margin: 0; }
  &--danger:not(.t-is-disabled):not(.t-is-loading):hover {
    background: var(--td-error-color-1);
    color: var(--td-error-color);
  }
}

.preview-body--relative { position: relative; }

.gen-preview-wrap {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  padding: 8px 12px 12px;
  gap: 10px;
}

.gen-preview-mode-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.gen-preview-loading {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
}

.gen-preview-pdf {
  flex: 1;
  width: 100%;
  min-height: 72vh;
  border: 1px solid var(--td-component-border);
  border-radius: 6px;
}

.gen-preview-markdown {
  flex: 1;
  margin: 0;
  padding: 16px;
  overflow: auto;
  background: var(--td-bg-color-secondarycontainer);
  border-radius: 6px;
  white-space: pre-wrap;
  word-break: break-word;
  font-family: inherit;
  font-size: 13px;
  line-height: 1.7;
}
</style>

<style lang="less">
.artifact-library-preview {
  .t-drawer__header { padding: 10px 16px; }
  .t-drawer__body { padding: 8px; display: flex; flex-direction: column; }
  .preview-header { display: flex; align-items: center; gap: var(--app-space-2); width: 100%; min-width: 0; }
  .preview-header-icon { width: 26px; height: 32px; }
  .preview-header-text { flex: 1; min-width: 0; }
  .preview-header-title {
    color: var(--td-text-color-primary);
    font-size: var(--app-text-md);
    font-weight: 600;
    line-height: 1.4;
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  .preview-header-sub { display: flex; align-items: center; gap: 8px; margin-top: 2px; }
  .muted-meta { font-size: 12px; color: var(--td-text-color-secondary); }
  .preview-actions { flex-shrink: 0; }
  .preview-body { flex: 1; min-height: 0; display: flex; flex-direction: column; }
}
</style>
