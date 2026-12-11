<template>
  <span class="qa-fb-group">
    <t-tooltip content="回答有帮助（点赞）" placement="top">
      <t-button
        size="small"
        variant="outline"
        shape="round"
        :class="['qa-fb-btn', { 'is-active-up': currentRating === 'up' }]"
        :loading="submitting && pendingRating === 'up'"
        @click.stop="handleThumbUp"
      >
        <t-icon name="thumb-up" size="14px" />
      </t-button>
    </t-tooltip>
    <t-tooltip content="回答有误或缺资料（点踩并纠偏）" placement="top">
      <t-button
        size="small"
        variant="outline"
        shape="round"
        :class="['qa-fb-btn', { 'is-active-down': currentRating === 'down' }]"
        @click.stop="openDownDialog"
      >
        <t-icon name="thumb-down" size="14px" />
      </t-button>
    </t-tooltip>

    <t-dialog
      v-model:visible="dialogVisible"
      header="纠偏反馈 · 帮助知识库越用越准"
      width="480px"
      :confirm-btn="{ content: '提交反馈', loading: submitting }"
      cancel-btn="取消"
      @confirm="submitDown"
    >
      <div class="qa-fb-form">
        <div class="qa-fb-field">
          <div class="qa-fb-label">问题类型</div>
          <t-radio-group v-model="reasonCategory" variant="default-filled" size="small">
            <t-radio-button
              v-for="opt in FEEDBACK_REASON_OPTIONS"
              :key="opt.value"
              :value="opt.value"
            >
              {{ opt.label }}
            </t-radio-button>
          </t-radio-group>
        </div>
        <div class="qa-fb-field">
          <div class="qa-fb-label">补充说明或正确口径（选填，将同步到「知识盲区台账」）</div>
          <t-textarea
            v-model="comment"
            :autosize="{ minRows: 3, maxRows: 6 }"
            placeholder="例如：ABS 烘料温度应为 80°C、2 小时，当前回答引用的数值有误..."
          />
        </div>
      </div>
    </t-dialog>
  </span>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { MessagePlugin } from 'tdesign-vue-next'
import { FEEDBACK_REASON_OPTIONS, submitQaFeedback } from '@/extensions/api/qa-feedback'

const props = defineProps<{
  sessionId?: string
  messageId?: string
  requestId?: string
  queryText?: string
  answerText?: string
}>()

const currentRating = ref<'up' | 'down' | ''>('')
const submitting = ref(false)
const pendingRating = ref<'up' | 'down' | ''>('')
const dialogVisible = ref(false)
const reasonCategory = ref<string>('inaccurate')
const comment = ref('')

const handleThumbUp = async () => {
  if (submitting.value) return
  submitting.value = true
  pendingRating.value = 'up'
  try {
    await submitQaFeedback({
      session_id: props.sessionId || '',
      message_id: props.messageId || '',
      request_id: props.requestId || '',
      rating: 'up',
      query_text: props.queryText || '',
      answer_text: props.answerText || '',
      channel: 'web',
    })
    currentRating.value = 'up'
    MessagePlugin.success('感谢您的认可')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '提交点赞失败')
  } finally {
    submitting.value = false
    pendingRating.value = ''
  }
}

const openDownDialog = () => {
  dialogVisible.value = true
}

const submitDown = async () => {
  if (submitting.value) return
  submitting.value = true
  pendingRating.value = 'down'
  try {
    await submitQaFeedback({
      session_id: props.sessionId || '',
      message_id: props.messageId || '',
      request_id: props.requestId || '',
      rating: 'down',
      reason_category: reasonCategory.value,
      comment: comment.value.trim(),
      query_text: props.queryText || '',
      answer_text: props.answerText || '',
      channel: 'web',
    })
    currentRating.value = 'down'
    dialogVisible.value = false
    MessagePlugin.success('已登记至「系统监控 → 问答反馈与知识盲区」台账')
  } catch (e: any) {
    MessagePlugin.error(e?.message || '提交反馈失败')
  } finally {
    submitting.value = false
    pendingRating.value = ''
  }
}
</script>

<style scoped lang="less">
.qa-fb-group {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.qa-fb-btn.is-active-up {
  color: #07c05f;
  border-color: #07c05f;
  background: rgba(7, 192, 95, 0.08);
}

.qa-fb-btn.is-active-down {
  color: #e34d59;
  border-color: #e34d59;
  background: rgba(227, 77, 89, 0.08);
}

.qa-fb-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.qa-fb-field {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.qa-fb-label {
  font-size: 13px;
  font-weight: 500;
  color: var(--td-text-color-primary);
}
</style>
