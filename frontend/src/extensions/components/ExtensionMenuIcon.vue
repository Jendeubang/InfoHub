<template>
  <!-- 文档治理：带审批勾选的受控文档 -->
  <svg v-if="name === 'doc-governance'" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <path d="M5.5 2.75H11.5L15.25 6.5V16.25C15.25 16.8 14.8 17.25 14.25 17.25H5.5C4.95 17.25 4.5 16.8 4.5 16.25V3.75C4.5 3.2 4.95 2.75 5.5 2.75Z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" />
    <path d="M11.25 2.75V6.75H15.25" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" />
    <path d="M7.5 11.75L9.25 13.5L12.75 9.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
  </svg>

  <!-- 群聊沉淀：对话气泡归档 -->
  <svg v-else-if="name === 'chat-capture'" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <path d="M3.25 5.25C3.25 4.15 4.15 3.25 5.25 3.25H13.75C14.85 3.25 15.75 4.15 15.75 5.25V10.5C15.75 11.6 14.85 12.5 13.75 12.5H8.5L5.25 15.25V12.5H5.25C4.15 12.5 3.25 11.6 3.25 10.5V5.25Z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" />
    <path d="M6.75 6.75H12.25" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
    <path d="M6.75 9.25H10.25" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
    <path d="M12.75 15.75H16.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
    <path d="M14.75 13.75V16.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
  </svg>

  <!-- 企微会议与微盘：云端文档同步 -->
  <svg v-else-if="name === 'wecom-workspace'" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <path d="M6.25 14.75H5.5C3.7 14.75 2.25 13.3 2.25 11.5C2.25 9.85 3.48 8.48 5.08 8.28C5.63 5.82 7.82 4 10.45 4C13.45 4 15.9 6.38 15.95 9.36C17.02 9.75 17.75 10.78 17.75 11.95C17.75 13.5 16.5 14.75 14.95 14.75H13.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
    <path d="M10 10.25V16.25" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
    <path d="M7.75 12.25L10 10L12.25 12.25" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
  </svg>

  <!-- 系统监控：脉冲波形监测 -->
  <svg v-else-if="name === 'observability'" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <rect x="2.5" y="3.25" width="15" height="11.5" rx="2" stroke="currentColor" stroke-width="1.5" />
    <path d="M5.25 9.5H7.4L8.8 6.5L10.8 12L12.3 9.5H14.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
    <path d="M7.25 17.25H12.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
  </svg>

  <!-- 日志审计：安全盾牌与合规校验 -->
  <svg v-else-if="name === 'audit-console'" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <path d="M10 2.5L16.25 5V9.75C16.25 13.45 13.6 16.35 10 17.5C6.4 16.35 3.75 13.45 3.75 9.75V5L10 2.5Z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" />
    <path d="M7.5 10.1L9.2 11.8L12.75 8.25" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
  </svg>

  <!-- 混合部署路由：本地与云端分流节点 -->
  <svg v-else-if="name === 'hybrid-routing'" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <circle cx="5" cy="5.5" r="2" stroke="currentColor" stroke-width="1.5" />
    <circle cx="15" cy="5.5" r="2" stroke="currentColor" stroke-width="1.5" />
    <circle cx="10" cy="15" r="2" stroke="currentColor" stroke-width="1.5" />
    <path d="M5 7.5V9.5C5 10.6 5.9 11.5 7 11.5H13C14.1 11.5 15 10.6 15 9.5V7.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
    <path d="M10 11.5V13" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
  </svg>

  <!-- 乐享同步：双向同步箭头 -->
  <svg v-else-if="name === 'lexiang-sync'" viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <path d="M15.75 8.5A6 6 0 0 0 5.3 5.55L4 6.75" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
    <path d="M4 3.75V6.75H7" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
    <path d="M4.25 11.5A6 6 0 0 0 14.7 14.45L16 13.25" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
    <path d="M16 16.25V13.25H13" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
  </svg>

  <!-- 兜底默认图标：简洁文档 -->
  <svg v-else viewBox="0 0 20 20" fill="none" xmlns="http://www.w3.org/2000/svg">
    <path d="M5.5 2.75H11.5L15.25 6.5V16.25C15.25 16.8 14.8 17.25 14.25 17.25H5.5C4.95 17.25 4.5 16.8 4.5 16.25V3.75C4.5 3.2 4.95 2.75 5.5 2.75Z" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" />
    <path d="M7.5 10.25H12.5M7.5 13.25H11" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
  </svg>
</template>

<script setup lang="ts">
defineProps<{
  name: string
}>()
</script>
