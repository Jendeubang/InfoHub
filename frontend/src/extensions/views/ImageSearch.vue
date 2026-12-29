<template>
  <div class="image-search-page">
    <div class="section-header">
      <h2>{{ t('menu.imageSearch') }}</h2>
      <span class="section-desc">用一张图片，找出知识库中相似的图纸、照片与案例</span>
    </div>

    <div class="search-layout">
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
            placeholder="留空表示全部有权限的知识库"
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
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { searchByImage, type ImageSearchResult } from '@/extensions/api/image-search'
import { listKnowledgeBases } from '@/api/knowledge-base'

const { t } = useI18n()
const loading = ref(false)
const error = ref('')
const selectedFile = ref<File | null>(null)
const selectedFileName = ref('')
const selectedKbs = ref<string[]>([])
const kbOptions = ref<Array<{ label: string; value: string }>>([])
const results = ref<ImageSearchResult[]>([])

onMounted(async () => {
  try {
    const resp: any = await listKnowledgeBases({ creator: 'all' })
    const rows = resp?.data?.items || resp?.data?.knowledge_bases || resp?.data || []
    kbOptions.value = rows.map((kb: any) => ({
      label: kb.name,
      value: kb.id,
    }))
  } catch {
    // 拉取失败不影响手动搜索，留空即全库
  }
})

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
.section-header { display: flex; align-items: baseline; gap: 16px; margin-bottom: 20px; }
.section-header h2 { font-size: 22px; margin: 0; }
.section-desc { color: var(--td-text-color-secondary); font-size: 13px; }
.search-layout { display: flex; gap: 20px; align-items: flex-start; }
.panel { background: var(--td-bg-color-container); border: 1px solid var(--td-component-stroke); border-radius: 8px; padding: 20px; }
.panel h3 { margin: 0 0 16px; font-size: 16px; }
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
</style>
