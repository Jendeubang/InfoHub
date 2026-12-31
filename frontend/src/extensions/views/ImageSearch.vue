<template>
  <div class="image-search-page">
    <div class="section-header">
      <h2>{{ t('menu.imageSearch') }}</h2>
      <span class="section-desc">支持按图中文字搜群聊截图/白板照片（零模型费用本地 RapidOCR），也支持上传图片找相似图</span>
      <t-tag v-if="ocrMetaLoaded" theme="success" variant="light" size="small">
        已索引 {{ withOcrTotal }} 张含文字图片
      </t-tag>
    </div>

    <t-tabs v-model="activeTab" class="mode-tabs">
      <t-tab-panel value="ocr" label="搜图里的文字（本地 OCR）" />
      <t-tab-panel value="visual" label="以图搜相似图" />
    </t-tabs>

    <!-- Tab 1：搜图里的文字 -->
    <section v-if="activeTab === 'ocr'" class="panel ocr-panel">
      <div class="ocr-toolbar">
        <t-input
          v-model="ocrQuery"
          class="ocr-input"
          clearable
          placeholder="输入截图或照片里的文字（多个词用空格分隔，例如：驾驶舱 异常提醒）"
          @enter="runOCRSearch"
          @clear="runOCRSearch"
        />
        <t-select
          v-model="selectedKbs"
          class="ocr-kb-select"
          multiple
          clearable
          :options="kbOptions"
          placeholder="全部有权限的知识库"
        />
        <t-button theme="primary" :loading="ocrLoading" @click="runOCRSearch">搜索图片文字</t-button>
        <t-button
          v-if="isAdmin"
          variant="outline"
          :loading="backfilling"
          @click="handleBackfillOCR"
        >
          补全缺失图片 OCR
        </t-button>
      </div>

      <div class="quick-hints">
        <span class="hint-label">快捷试试：</span>
        <t-tag
          v-for="word in quickExamples"
          :key="word"
          size="small"
          variant="outline"
          class="hint-tag"
          @click="applyQuickWord(word)"
        >
          {{ word }}
        </t-tag>
      </div>

      <div v-if="ocrLoading" class="empty">正在检索图片文字...</div>
      <div v-else-if="!ocrItems.length" class="empty">
        {{ ocrQuery.trim() ? '未找到包含该文字的图片，可尝试减少关键词或切换知识库范围' : '暂无已识别文字的图片，可在群聊沉淀或知识库上传图片后使用' }}
      </div>
      <div v-else>
        <div class="result-summary">
          共命中 <strong>{{ ocrTotal }}</strong> 张图片
          <span v-if="ocrQuery.trim()">（关键词：{{ ocrQuery.trim() }}）</span>
        </div>
        <div class="ocr-grid">
          <article
            v-for="item in ocrItems"
            :key="item.chunk_id + '|' + item.url"
            class="ocr-card"
            @click="openPreview(item)"
          >
            <div class="ocr-thumb-wrap">
              <img
                v-if="thumbMap[item.url]"
                :src="thumbMap[item.url]"
                :alt="item.caption || item.knowledge_title"
                class="ocr-thumb"
                loading="lazy"
              />
              <div v-else class="ocr-thumb-placeholder">加载缩略图中...</div>
            </div>
            <div class="ocr-card-body">
              <div class="ocr-card-title" :title="item.caption || item.knowledge_title">
                {{ item.caption || item.knowledge_title || '未命名图片' }}
              </div>
              <div class="ocr-card-meta">
                <t-tag size="small" variant="light">{{ item.kb_name || shortKb(item.knowledge_base_id) }}</t-tag>
                <span class="ocr-time">{{ formatDateTime(item.updated_at) }}</span>
              </div>
              <p class="ocr-snippet">
                <template v-for="(seg, idx) in highlightSegments(item.snippet || item.ocr_text, ocrQuery)" :key="idx">
                  <mark v-if="seg.hit" class="ocr-mark">{{ seg.text }}</mark>
                  <span v-else>{{ seg.text }}</span>
                </template>
              </p>
            </div>
          </article>
        </div>
      </div>
    </section>

    <!-- Tab 2：保留原有以图搜相似图 -->
    <div v-else class="search-layout">
      <section class="panel upload-panel">
        <h3>选择图片</h3>
        <label class="file-drop" for="image-file-input">
          <input
            id="image-file-input"
            type="file"
            accept="image/png,image/jpeg,image/webp,image/gif"
            @change="onFileChange"
          />
          <span class="drop-icon">＋</span>
          <span class="drop-title">点击选择图片</span>
          <span class="drop-tip">支持 PNG / JPG / WEBP / GIF，单张不超过 8MB</span>
          <span v-if="selectedFileName" class="selected-name">已选择：{{ selectedFileName }}</span>
        </label>
        <div class="field">
          <label>检索范围（知识库）</label>
          <t-select
            v-model="selectedKbs"
            multiple
            :options="kbOptions"
            placeholder="请选择至少一个知识库"
            clearable
          />
        </div>
        <t-button
          theme="primary"
          block
          :loading="loading"
          :disabled="!selectedFile"
          @click="runSearch"
        >
          开始搜索
        </t-button>
        <p v-if="error" class="error">{{ error }}</p>
      </section>

      <section class="panel result-panel">
        <h3>检索结果 <span v-if="results.length" class="count">{{ results.length }} 条</span></h3>
        <div v-if="!results.length && !loading" class="empty">
          上传图片后点击「开始搜索」，相似内容会显示在这里
        </div>
        <div v-for="(item, i) in results" :key="item.id + '-' + i" class="result-item">
          <div class="result-head">
            <span class="rank">{{ i + 1 }}</span>
            <strong>{{ item.knowledge_title || '未命名' }}</strong>
            <span class="score">{{ formatScore(item.score) }}</span>
          </div>
          <div class="result-meta">
            {{ chunkTypeLabel(item.chunk_type) }} · {{ shortKb(item.knowledge_base_id) }}
          </div>
          <div v-if="item.content" class="result-content">{{ item.content }}</div>
        </div>
      </section>
    </div>

    <!-- 原图与完整 OCR 预览弹窗 -->
    <t-dialog
      v-model:visible="previewVisible"
      :header="previewItem?.caption || previewItem?.knowledge_title || '图片文字详情'"
      width="860px"
      :footer="false"
    >
      <div v-if="previewItem" class="preview-layout">
        <div class="preview-img-box">
          <img
            v-if="previewFullUrl"
            :src="previewFullUrl"
            :alt="previewItem.caption || previewItem.knowledge_title"
            class="preview-img"
          />
          <div v-else class="ocr-thumb-placeholder">正在加载原图...</div>
        </div>
        <div class="preview-text-box">
          <div class="preview-meta">
            <t-tag size="small" variant="light">{{ previewItem.kb_name || shortKb(previewItem.knowledge_base_id) }}</t-tag>
            <span>{{ formatDateTime(previewItem.updated_at) }}</span>
          </div>
          <div class="preview-actions">
            <t-button size="small" theme="primary" variant="outline" @click="copyOCRText(previewItem.ocr_text)">
              复制识别文字
            </t-button>
            <t-button size="small" variant="outline" @click="jumpToKB(previewItem.knowledge_base_id)">
              打开所属知识库
            </t-button>
          </div>
          <div class="preview-ocr-label">OCR 识别全文</div>
          <pre class="preview-ocr-text">
            <template v-for="(seg, idx) in highlightSegments(previewItem.ocr_text, ocrQuery)" :key="idx">
              <mark v-if="seg.hit" class="ocr-mark">{{ seg.text }}</mark>
              <span v-else>{{ seg.text }}</span>
            </template>
          </pre>
        </div>
      </div>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils'
import { listKnowledgeBases } from '@/api/knowledge-base'
import { galleryImageRequest } from '@/views/knowledge/gallery/galleryImageSrc'
import {
  searchByImage,
  searchImagesByOCR,
  triggerBackfillGalleryOCR,
  type ImageSearchResult,
  type OCRImageItem,
} from '@/extensions/api/image-search'

const { t } = useI18n()
const router = useRouter()
const authStore = useAuthStore()

const isAdmin = computed(() => {
  const role = String(authStore.user?.role || '').toLowerCase()
  return Boolean(authStore.user?.is_system_admin) || role === 'admin' || role === 'owner'
})

const activeTab = ref('ocr')
const quickExamples = ['驾驶舱', 'WorkBuddy', '小智蜂', '组织重构', '异常提醒']

// OCR 搜索状态
const ocrQuery = ref('')
const ocrLoading = ref(false)
const ocrMetaLoaded = ref(false)
const ocrItems = ref<OCRImageItem[]>([])
const ocrTotal = ref(0)
const withOcrTotal = ref(0)
const backfilling = ref(false)

// 缩略图与原图 ObjectURL 缓存（严格按批次与卸载释放，防止内存泄漏）
const thumbMap = ref<Record<string, string>>({})
const previewVisible = ref(false)
const previewItem = ref<OCRImageItem | null>(null)
const previewFullUrl = ref('')
const objectUrls = new Set<string>()
let abortCtrl = new AbortController()

// 以图搜图状态
const loading = ref(false)
const error = ref('')
const selectedFile = ref<File | null>(null)
const selectedFileName = ref('')
const selectedKbs = ref<string[]>([])
const kbOptions = ref<Array<{ label: string; value: string }>>([])
const results = ref<ImageSearchResult[]>([])

function releaseAllObjectUrls() {
  abortCtrl.abort()
  abortCtrl = new AbortController()
  for (const u of objectUrls) {
    URL.revokeObjectURL(u)
  }
  objectUrls.clear()
  thumbMap.value = {}
  previewFullUrl.value = ''
}

onBeforeUnmount(releaseAllObjectUrls)

onMounted(async () => {
  try {
    const resp: any = await listKnowledgeBases({ creator: 'all' })
    const rows = resp?.data?.items || resp?.data?.knowledge_bases || resp?.data || []
    kbOptions.value = rows.map((kb: any) => ({
      label: kb.name,
      value: kb.id,
    }))
  } catch {
    // 知识库下拉加载失败不阻塞 OCR 搜索
  }
  await runOCRSearch()
})

async function fetchAuthImageUrl(rawUrl: string, kbId: string, thumb: boolean, signal: AbortSignal): Promise<string> {
  const req = galleryImageRequest(rawUrl, kbId, thumb ? { thumb: true, width: 480 } : undefined)
  if (!req) return rawUrl
  try {
    const resp = await fetch(req.url, { headers: req.headers, signal })
    if (!resp.ok || signal.aborted) return ''
    const blob = await resp.blob()
    if (signal.aborted) return ''
    const objUrl = URL.createObjectURL(blob)
    objectUrls.add(objUrl)
    return objUrl
  } catch {
    return ''
  }
}

async function hydrateThumbnails(items: OCRImageItem[]) {
  const signal = abortCtrl.signal
  const queue = items.filter((it) => it.url && !thumbMap.value[it.url])
  const concurrency = 4
  const workers = Array.from({ length: Math.min(concurrency, queue.length) }, async () => {
    while (queue.length > 0 && !signal.aborted) {
      const it = queue.shift()
      if (!it) break
      const url = await fetchAuthImageUrl(it.url, it.knowledge_base_id, true, signal)
      if (url && !signal.aborted) {
        thumbMap.value = { ...thumbMap.value, [it.url]: url }
      }
    }
  })
  await Promise.all(workers)
}

async function runOCRSearch() {
  ocrLoading.value = true
  releaseAllObjectUrls()
  try {
    const data = await searchImagesByOCR({
      q: ocrQuery.value,
      kbIds: selectedKbs.value,
      limit: 24,
      offset: 0,
    })
    ocrItems.value = data.items || []
    ocrTotal.value = data.total || 0
    withOcrTotal.value = data.with_ocr_total || 0
    ocrMetaLoaded.value = true
    void hydrateThumbnails(ocrItems.value)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '图片文字检索失败')
  } finally {
    ocrLoading.value = false
  }
}

function applyQuickWord(word: string) {
  ocrQuery.value = word
  void runOCRSearch()
}

async function handleBackfillOCR() {
  backfilling.value = true
  try {
    const stats = await triggerBackfillGalleryOCR(50)
    MessagePlugin.success(`补全完成：扫描 ${stats.scanned} 张，新增识别 ${stats.updated} 张，无字 ${stats.empty} 张，失败 ${stats.failed} 张`)
    await runOCRSearch()
  } catch (e: any) {
    MessagePlugin.error(e?.message || '补全图片 OCR 失败')
  } finally {
    backfilling.value = false
  }
}

async function openPreview(item: OCRImageItem) {
  previewItem.value = item
  previewFullUrl.value = thumbMap.value[item.url] || ''
  previewVisible.value = true
  const full = await fetchAuthImageUrl(item.url, item.knowledge_base_id, false, abortCtrl.signal)
  if (full && previewItem.value?.chunk_id === item.chunk_id) {
    previewFullUrl.value = full
  }
}

async function copyOCRText(text: string) {
  try {
    await navigator.clipboard.writeText(text || '')
    MessagePlugin.success('已复制 OCR 识别文字')
  } catch {
    MessagePlugin.warning('复制失败，请手动选中文本复制')
  }
}

function jumpToKB(kbId: string) {
  previewVisible.value = false
  if (kbId) {
    void router.push(`/platform/knowledge-bases/${encodeURIComponent(kbId)}`)
  }
}

// 纯文本安全高亮分段（不使用 v-html，杜绝 XSS）
function highlightSegments(text: string, query: string): Array<{ text: string; hit: boolean }> {
  if (!text) return []
  const tokens = Array.from(new Set(query.trim().split(/\s+/).filter(Boolean)))
    .sort((a, b) => b.length - a.length)
  if (!tokens.length) return [{ text, hit: false }]
  const escaped = tokens.map((tok) => tok.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
  const re = new RegExp(`(${escaped.join('|')})`, 'gi')
  const parts = text.split(re)
  const lowerSet = new Set(tokens.map((tok) => tok.toLowerCase()))
  return parts
    .filter((p) => p.length > 0)
    .map((p) => ({ text: p, hit: lowerSet.has(p.toLowerCase()) }))
}

function onFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  selectedFile.value = input.files?.[0] || null
  selectedFileName.value = selectedFile.value?.name || ''
  results.value = []
  error.value = ''
}

function fileToDataUri(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(file)
  })
}

async function runSearch() {
  error.value = ''
  results.value = []
  const file = selectedFile.value
  if (!file) {
    MessagePlugin.warning('请先选择一张图片')
    return
  }
  if (file.size > 8 * 1024 * 1024) {
    MessagePlugin.warning('图片不能超过 8MB')
    return
  }

  loading.value = true
  try {
    const dataUri = await fileToDataUri(file)
    results.value = await searchByImage(dataUri, selectedKbs.value, 20)
    if (!results.value.length) MessagePlugin.info('没有找到相似内容')
  } catch (e: any) {
    error.value = e?.message || '检索失败，请稍后重试'
  } finally {
    loading.value = false
  }
}

function formatScore(score: number) {
  return typeof score === 'number' ? score.toFixed(4) : String(score)
}

function shortKb(id: string) {
  return id ? id.slice(0, 8) + '…' : '-'
}

function chunkTypeLabel(type: string) {
  const map: Record<string, string> = {
    image_vector: '相似图片',
    image_ocr: '图片文字',
    image_caption: '图片描述',
    text: '相关文档',
    summary: '文档摘要',
  }
  return map[type] || type
}
</script>

<style scoped>
.image-search-page { flex: 1; min-height: 0; height: 100%; overflow-y: auto; box-sizing: border-box; padding: 24px; }
.section-header { display: flex; align-items: center; gap: 12px; margin-bottom: 14px; flex-wrap: wrap; }
.section-header h2 { font-size: 22px; margin: 0; }
.section-desc { flex: 1; color: var(--td-text-color-secondary); font-size: 13px; min-width: 260px; }
.mode-tabs { margin-bottom: 16px; }
.panel { background: var(--td-bg-color-container); border: 1px solid var(--td-component-stroke); border-radius: 8px; padding: 20px; }
.panel h3 { margin: 0 0 16px; font-size: 16px; }
.ocr-panel { display: flex; flex-direction: column; gap: 14px; }
.ocr-toolbar { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
.ocr-input { flex: 1; min-width: 260px; }
.ocr-kb-select { width: 220px; }
.quick-hints { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.hint-label { font-size: 12px; color: var(--td-text-color-secondary); }
.hint-tag { cursor: pointer; }
.result-summary { font-size: 13px; color: var(--td-text-color-secondary); margin-bottom: 10px; }
.ocr-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(260px, 1fr)); gap: 16px; }
.ocr-card {
  border: 1px solid var(--td-component-stroke);
  border-radius: 8px;
  overflow: hidden;
  background: var(--td-bg-color-container);
  cursor: pointer;
  transition: border-color 0.2s, box-shadow 0.2s;
  display: flex;
  flex-direction: column;
}
.ocr-card:hover { border-color: var(--td-brand-color); box-shadow: 0 4px 12px rgba(0, 0, 0, 0.06); }
.ocr-thumb-wrap { height: 168px; background: var(--td-bg-color-secondarycontainer); display: flex; align-items: center; justify-content: center; overflow: hidden; }
.ocr-thumb { width: 100%; height: 100%; object-fit: cover; display: block; }
.ocr-thumb-placeholder { font-size: 12px; color: var(--td-text-color-placeholder); }
.ocr-card-body { padding: 12px; display: flex; flex-direction: column; gap: 8px; }
.ocr-card-title { font-size: 13px; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.ocr-card-meta { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.ocr-time { font-size: 12px; color: var(--td-text-color-placeholder); }
.ocr-snippet { margin: 0; font-size: 12px; line-height: 1.55; color: var(--td-text-color-secondary); display: -webkit-box; -webkit-line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
.ocr-mark { background: rgba(250, 173, 20, 0.35); color: inherit; padding: 0 2px; border-radius: 2px; }
.preview-layout { display: grid; grid-template-columns: minmax(0, 1.15fr) minmax(0, 1fr); gap: 18px; }
.preview-img-box { background: var(--td-bg-color-secondarycontainer); border-radius: 8px; min-height: 280px; display: flex; align-items: center; justify-content: center; overflow: hidden; }
.preview-img { max-width: 100%; max-height: 62vh; object-fit: contain; display: block; }
.preview-text-box { display: flex; flex-direction: column; gap: 10px; min-width: 0; }
.preview-meta { display: flex; align-items: center; gap: 10px; font-size: 12px; color: var(--td-text-color-secondary); }
.preview-actions { display: flex; gap: 8px; }
.preview-ocr-label { font-size: 12px; font-weight: 600; color: var(--td-text-color-secondary); }
.preview-ocr-text { margin: 0; white-space: pre-wrap; word-break: break-word; font-family: inherit; font-size: 13px; line-height: 1.65; background: var(--td-bg-color-secondarycontainer); padding: 12px; border-radius: 6px; max-height: 46vh; overflow: auto; }
.search-layout { display: flex; gap: 20px; align-items: flex-start; }
.upload-panel { width: 380px; flex-shrink: 0; }
.result-panel { flex: 1; min-width: 0; }
.file-drop {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  min-height: 150px;
  border: 1px dashed var(--td-component-stroke);
  border-radius: 8px;
  background: var(--td-bg-color-container-hover);
  cursor: pointer;
  text-align: center;
  padding: 16px;
  transition: border-color .2s;
}
.file-drop:hover { border-color: var(--td-brand-color); }
.file-drop input { display: none; }
.drop-icon { font-size: 28px; color: var(--td-brand-color); line-height: 1; }
.drop-title { font-size: 14px; margin-top: 10px; }
.drop-tip { font-size: 12px; color: var(--td-text-color-secondary); margin-top: 6px; }
.selected-name { font-size: 12px; color: var(--td-brand-color); margin-top: 10px; word-break: break-all; }
.field { margin: 20px 0; }
.field label { display: block; font-size: 13px; margin-bottom: 8px; color: var(--td-text-color-secondary); }
.count { color: var(--td-text-color-secondary); font-size: 13px; font-weight: normal; }
.empty { color: var(--td-text-color-placeholder); padding: 60px 0; text-align: center; }
.error { color: var(--td-error-color); font-size: 13px; margin-top: 12px; }
.result-item { border-top: 1px solid var(--td-component-stroke); padding: 14px 0; }
.result-head { display: flex; align-items: center; gap: 10px; }
.result-head strong { flex: 1; font-size: 14px; }
.rank { color: var(--td-text-color-secondary); font-size: 13px; }
.score { color: var(--td-success-color); font-size: 13px; font-weight: bold; }
.result-meta { color: var(--td-text-color-secondary); font-size: 12px; margin: 6px 0 0 24px; }
.result-content { color: var(--td-text-color-primary); font-size: 13px; line-height: 1.6; margin: 8px 0 0 24px; white-space: pre-wrap; max-height: 160px; overflow: hidden; }
@media (max-width: 768px) { .preview-layout { grid-template-columns: 1fr; } }
</style>
