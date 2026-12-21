<template>
  <t-dropdown :options="options" trigger="click" @click="onSelect">
    <t-tooltip content="沉淀为产物（支持 PDF / Word / Excel / Markdown）" placement="top">
      <t-button size="small" variant="outline" shape="round" :loading="saving" @click.stop>
        <t-icon name="file-export" size="14px" />
      </t-button>
    </t-tooltip>
  </t-dropdown>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { createGeneratedArtifact, type GeneratedArtifactFormat } from '@/extensions/api/artifact-hub'

const props = defineProps<{
  content: string
  title?: string
  sessionId?: string
  sessionTitle?: string
  messageId?: string
}>()

const saving = ref(false)

const options = [
  { content: '沉淀为 PDF 文档 (.pdf)', value: 'pdf' },
  { content: '沉淀为 Word 文档 (.docx)', value: 'docx' },
  { content: '沉淀为 Excel 表格 (.xlsx)', value: 'xlsx' },
  { content: '沉淀为 Markdown (.md)', value: 'md' },
]

function deriveTitle(rawContent: string, fallback?: string): string {
  const heading = rawContent.match(/^#{1,3}\s+(.+)$/m)
  if (heading?.[1]) {
    return heading[1].replace(/[*_`~]/g, '').trim().slice(0, 40)
  }
  if (fallback?.trim()) return fallback.trim().slice(0, 40)
  const firstLine = rawContent
    .split('\n')
    .map((l) => l.replace(/[*_`#>-]/g, '').trim())
    .find((l) => l.length > 0)
  return (firstLine || 'AI对话沉淀文档').slice(0, 40)
}

async function onSelect(item: { value?: string | number }) {
  const fmt = String(item?.value || 'pdf') as GeneratedArtifactFormat
  const text = (props.content || '').trim()
  if (!text) {
    MessagePlugin.warning('回答内容为空，无法沉淀为产物')
    return
  }
  if (saving.value) return
  saving.value = true
  try {
    const title = deriveTitle(text, props.title)
    const res: any = await createGeneratedArtifact({
      title,
      content: text,
      format: fmt,
      session_id: props.sessionId || '',
      session_title: props.sessionTitle || '',
      message_id: props.messageId || '',
      source_channel: 'web',
    })
    MessagePlugin.success(res?.message || `已沉淀至「产物」库（.${fmt}）`)
  } catch (e: any) {
    MessagePlugin.error(e?.message || '沉淀为产物失败')
  } finally {
    saving.value = false
  }
}
</script>
