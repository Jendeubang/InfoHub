<template>
  <div
    v-if="enabled"
    ref="hostRef"
    class="security-watermark-host"
    aria-hidden="true"
  />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'

const props = withDefaults(
  defineProps<{
    tag?: string
    opacity?: number
  }>(),
  {
    tag: '内部受控 · 严禁外传',
    opacity: 0.11,
  },
)

const authStore = useAuthStore()
const hostRef = ref<HTMLElement | null>(null)
let observer: MutationObserver | null = null
let themeObserver: MutationObserver | null = null
let layerEl: HTMLDivElement | null = null

const enabled = computed(() => {
  if (typeof window === 'undefined') return false
  const cfg = (window as Window & {
    __RUNTIME_CONFIG__?: { DOC_WATERMARK_ENABLED?: boolean }
  }).__RUNTIME_CONFIG__
  if (cfg && cfg.DOC_WATERMARK_ENABLED === false) return false
  return true
})

function formatNow(): string {
  const d = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function buildWatermarkDataURL(): string {
  const user = authStore.user
  const tenant = authStore.tenant
  const name = user?.username || user?.email || '已登录成员'
  const email = user?.email && user.email !== name ? ` · ${user.email}` : ''
  const line1 = `${name}${email}`
  const tenantName = tenant?.name ? `${tenant.name} · ` : ''
  const line2 = `${tenantName}${formatNow()} · ${props.tag}`

  const isDark =
    typeof document !== 'undefined' &&
    document.documentElement.getAttribute('theme-mode') === 'dark'

  const canvas = document.createElement('canvas')
  const width = 340
  const height = 210
  canvas.width = width
  canvas.height = height
  const ctx = canvas.getContext('2d')
  if (!ctx) return ''

  ctx.clearRect(0, 0, width, height)
  ctx.save()
  ctx.translate(width / 2, height / 2)
  ctx.rotate((-24 * Math.PI) / 180)
  ctx.textAlign = 'center'
  ctx.textBaseline = 'middle'
  ctx.fillStyle = isDark
    ? `rgba(255, 255, 255, ${Math.min(props.opacity + 0.04, 0.22)})`
    : `rgba(15, 23, 42, ${props.opacity})`

  ctx.font = '600 13px -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif'
  ctx.fillText(line1, 0, -10)
  ctx.font = '400 11px -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif'
  ctx.fillText(line2, 0, 12)
  ctx.restore()
  return canvas.toDataURL('image/png')
}

function renderLayer() {
  const host = hostRef.value
  if (!host || !enabled.value) return
  const dataUrl = buildWatermarkDataURL()
  if (!dataUrl) return

  if (!layerEl || !host.contains(layerEl)) {
    layerEl = document.createElement('div')
    host.appendChild(layerEl)
  }
  layerEl.setAttribute('data-security-watermark', '1')
  layerEl.style.cssText = [
    'position: absolute',
    'inset: 0',
    'pointer-events: none',
    'user-select: none',
    'z-index: 40',
    `background-image: url("${dataUrl}")`,
    'background-repeat: repeat',
    'background-size: 340px 210px',
    'opacity: 1',
    'display: block',
    'visibility: visible',
  ].join(' !important; ') + ' !important;'
}

function attachObservers() {
  const host = hostRef.value
  if (!host || typeof MutationObserver === 'undefined') return
  observer?.disconnect()
  observer = new MutationObserver(() => {
    if (!hostRef.value) return
    if (!layerEl || !hostRef.value.contains(layerEl) || layerEl.style.display === 'none' || layerEl.style.visibility === 'hidden') {
      renderLayer()
    }
  })
  observer.observe(host, {
    childList: true,
    subtree: true,
    attributes: true,
    attributeFilter: ['style', 'class', 'hidden'],
  })

  themeObserver?.disconnect()
  themeObserver = new MutationObserver(() => renderLayer())
  themeObserver.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['theme-mode'],
  })
}

onMounted(() => {
  renderLayer()
  attachObservers()
})

watch(
  () => [authStore.user?.username, authStore.user?.email, authStore.tenant?.name, props.tag],
  () => renderLayer(),
)

onBeforeUnmount(() => {
  observer?.disconnect()
  themeObserver?.disconnect()
  layerEl = null
})
</script>

<style scoped>
.security-watermark-host {
  position: absolute;
  inset: 0;
  pointer-events: none;
  user-select: none;
  z-index: 40;
  overflow: hidden;
}
</style>
