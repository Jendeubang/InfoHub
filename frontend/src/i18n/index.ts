import { watch } from 'vue'
import { createI18n } from 'vue-i18n'
import { isEmbedPage } from '../utils/authRefresh.ts'
import { getAccessToken } from '../utils/storageKeys.ts'
import { pluralRules } from './pluralizationRules.ts'
import { BUILT_IN_DEFAULT } from './resolveDefaultLocale.ts'

// 企业版统一仅保留简体中文，避免多语言包膨胀与扩展页中英混杂。
export const SUPPORTED_MAIN_LOCALES = ['zh-CN'] as const

export type SupportedMainLocale = (typeof SUPPORTED_MAIN_LOCALES)[number]

type LocaleModule = { default: Record<string, unknown> }

const LOCALE_LOADERS: Record<SupportedMainLocale, () => Promise<LocaleModule>> = {
  'zh-CN': () => import('./locales/zh-CN.ts'),
}

const AUTH_LOCALE_LOADER = () => import('./locales/zh-CN-auth.ts')

export function normalizeMainLocale(_raw?: string | null): SupportedMainLocale {
  return 'zh-CN'
}

function writeStoredLocale(locale: string): void {
  try {
    if (typeof localStorage !== 'undefined' && typeof localStorage.setItem === 'function') {
      localStorage.setItem('locale', locale)
    }
  } catch {
    // Ignore storage quota/security errors.
  }
}

function isEmbedSurface(): boolean {
  if (isEmbedPage()) return true
  if (typeof document !== 'undefined' && typeof document.getElementById === 'function') {
    return document.getElementById('embed-app') !== null
  }
  return false
}

function isAuthEntryPath(): boolean {
  if (typeof window === 'undefined') return false
  const p = window.location.pathname || ''
  if (p === '/login' || p === '/register' || p.endsWith('/login') || p.endsWith('/register')) {
    return true
  }
  // 根路径未持有内存访问令牌时先按轻量认证包启动，待鉴权通过后再按需加载完整中文包。
  return (p === '/' || p === '') && !getAccessToken()
}

const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  fallbackLocale: BUILT_IN_DEFAULT,
  globalInjection: true,
  pluralRules,
  warnHtmlMessage: false,
  messages: {},
})

const loadedLocales = new Set<SupportedMainLocale>()
const inflightLoads = new Map<SupportedMainLocale, Promise<SupportedMainLocale>>()
const embedSeedMessages = new Map<SupportedMainLocale, Record<string, unknown>>()
let authLocaleLoaded = false
let authLocaleInflight: Promise<SupportedMainLocale> | null = null

function mergePlainRecords(
  base: Record<string, unknown>,
  override: Record<string, unknown>,
): Record<string, unknown> {
  const out: Record<string, unknown> = { ...base }
  for (const [key, val] of Object.entries(override)) {
    const prev = out[key]
    if (
      val &&
      typeof val === 'object' &&
      !Array.isArray(val) &&
      prev &&
      typeof prev === 'object' &&
      !Array.isArray(prev)
    ) {
      out[key] = mergePlainRecords(
        prev as Record<string, unknown>,
        val as Record<string, unknown>,
      )
    } else {
      out[key] = val
    }
  }
  return out
}

export function isLocaleLoaded(locale: string): boolean {
  return loadedLocales.has(normalizeMainLocale(locale))
}

export function isAuthLocaleLoaded(): boolean {
  return authLocaleLoaded || loadedLocales.has('zh-CN')
}

export async function loadAuthLocaleMessages(): Promise<SupportedMainLocale> {
  if (loadedLocales.has('zh-CN') || authLocaleLoaded) {
    return 'zh-CN'
  }
  if (authLocaleInflight) {
    return authLocaleInflight
  }
  authLocaleInflight = AUTH_LOCALE_LOADER()
    .then((mod) => {
      if (!loadedLocales.has('zh-CN')) {
        const current = i18n.global.getLocaleMessage('zh-CN') as unknown as Record<string, unknown>
        const merged = mergePlainRecords(mod.default, current || {})
        i18n.global.setLocaleMessage('zh-CN', merged as never)
      }
      authLocaleLoaded = true
      return 'zh-CN' as SupportedMainLocale
    })
    .finally(() => {
      authLocaleInflight = null
    })
  return authLocaleInflight
}

export async function loadLocaleMessages(_rawLocale?: string): Promise<SupportedMainLocale> {
  const target: SupportedMainLocale = 'zh-CN'
  if (loadedLocales.has(target)) {
    return target
  }
  const existing = inflightLoads.get(target)
  if (existing) {
    return existing
  }
  const task = LOCALE_LOADERS[target]()
    .then((mod) => {
      const embedSeed = embedSeedMessages.get(target)
      const bundle = embedSeed ? mergePlainRecords(embedSeed, mod.default) : mod.default
      i18n.global.setLocaleMessage(target, bundle as never)
      loadedLocales.add(target)
      authLocaleLoaded = true
      return target
    })
    .finally(() => {
      inflightLoads.delete(target)
    })
  inflightLoads.set(target, task)
  return task
}

export async function ensureFullLocaleMessages(): Promise<SupportedMainLocale> {
  return loadLocaleMessages('zh-CN')
}

export function syncEmbedSharedLocale(_rawLocale?: string): SupportedMainLocale {
  const target: SupportedMainLocale = 'zh-CN'
  i18n.global.locale.value = target
  void loadLocaleMessages(target).catch(() => {})
  return target
}

export function seedEmbedLocaleMessages(
  bundles: Partial<Record<SupportedMainLocale, Record<string, unknown>>>,
  _activeLocale?: string,
): SupportedMainLocale {
  const seed = bundles['zh-CN']
  if (seed) {
    embedSeedMessages.set('zh-CN', seed)
    if (loadedLocales.has('zh-CN')) {
      const current = i18n.global.getLocaleMessage('zh-CN') as unknown as Record<string, unknown>
      i18n.global.setLocaleMessage('zh-CN', mergePlainRecords(seed, current) as never)
    } else {
      i18n.global.setLocaleMessage('zh-CN', seed as never)
    }
  }
  return syncEmbedSharedLocale('zh-CN')
}

export async function setI18nLanguage(_rawLocale?: string): Promise<SupportedMainLocale> {
  const target = await loadLocaleMessages('zh-CN')
  i18n.global.locale.value = target
  writeStoredLocale(target)
  return target
}

let bootstrapPromise: Promise<SupportedMainLocale> | null = null

export function initI18n(): Promise<SupportedMainLocale> {
  if (!bootstrapPromise) {
    const loader = isAuthEntryPath() ? loadAuthLocaleMessages : () => loadLocaleMessages('zh-CN')
    const task = loader()
      .then((loaded) => {
        i18n.global.locale.value = loaded
        return loaded
      })
      .catch((err) => {
        bootstrapPromise = null
        throw err
      })
    bootstrapPromise = task
  }
  return bootstrapPromise
}

watch(
  () => i18n.global.locale.value,
  (next) => {
    if (next && !isEmbedSurface() && !isAuthEntryPath()) {
      void loadLocaleMessages(next).catch(() => {})
    }
  },
)

if (typeof window !== 'undefined' && !isEmbedSurface()) {
  void initI18n().catch((err) => {
    console.warn('[InfoHub] Initial locale bundle failed to preload; will retry on bootstrap:', err)
  })
}

export default i18n
