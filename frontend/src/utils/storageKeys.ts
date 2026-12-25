/**
 * 统一的浏览器存储键定义与平滑迁移工具。
 *
 * 将历史 `weknora_*` / `WeKnora_*` 键平滑迁移到 `infohub_*` 命名空间：
 * - 读取时优先返回新键；若新键不存在且旧键有值，自动写入新键并清理旧键（零强制登出）。
 * - 写入时只写新键并删除旧键。
 * - 删除时同时清除新键和旧键。
 *
 * 必须保持零外部依赖，方便独立测试与首屏早期加载。
 */

export const STORAGE_KEYS = {
  token: 'infohub_token',
  refreshToken: 'infohub_refresh_token',
  user: 'infohub_user',
  tenant: 'infohub_tenant',
  knowledgeBases: 'infohub_knowledge_bases',
  currentKb: 'infohub_current_kb',
  selectedTenantId: 'infohub_selected_tenant_id',
  selectedTenantName: 'infohub_selected_tenant_name',
  memberships: 'infohub_memberships',
  liteMode: 'infohub_lite_mode',
  autoSetupFailed: 'infohub_auto_setup_failed',
  settings: 'infohub_settings',
  theme: 'infohub_theme',
  liteLastPath: 'infohub_lite_last_path',
  pendingInviteToken: 'infohub_pending_invite_token',
} as const

export const LEGACY_STORAGE_KEYS: Record<keyof typeof STORAGE_KEYS, string> = {
  token: 'weknora_token',
  refreshToken: 'weknora_refresh_token',
  user: 'weknora_user',
  tenant: 'weknora_tenant',
  knowledgeBases: 'weknora_knowledge_bases',
  currentKb: 'weknora_current_kb',
  selectedTenantId: 'weknora_selected_tenant_id',
  selectedTenantName: 'weknora_selected_tenant_name',
  memberships: 'weknora_memberships',
  liteMode: 'weknora_lite_mode',
  autoSetupFailed: 'weknora_auto_setup_failed',
  settings: 'WeKnora_settings',
  theme: 'WeKnora_theme',
  liteLastPath: 'weknora_lite_last_path',
  pendingInviteToken: 'weknora_pending_invite_token',
}

export type StorageKeyName = keyof typeof STORAGE_KEYS

const AUTH_KEY_NAMES: StorageKeyName[] = [
  'token',
  'refreshToken',
  'user',
  'tenant',
  'knowledgeBases',
  'currentKb',
  'selectedTenantId',
  'selectedTenantName',
  'memberships',
]

const LOCAL_MIGRATION_KEYS: StorageKeyName[] = [
  ...AUTH_KEY_NAMES,
  'liteMode',
  'autoSetupFailed',
  'theme',
]

const SESSION_MIGRATION_KEYS: StorageKeyName[] = [
  'liteLastPath',
  'pendingInviteToken',
]

export const ALL_AUTH_STORAGE_KEYS: readonly string[] = AUTH_KEY_NAMES.flatMap((name) => [
  STORAGE_KEYS[name],
  LEGACY_STORAGE_KEYS[name],
])

function readFrom(storage: Storage, key: string, legacyKey: string): string | null {
  const current = storage.getItem(key)
  if (current !== null) return current
  const legacy = storage.getItem(legacyKey)
  if (legacy !== null) {
    try {
      storage.setItem(key, legacy)
      storage.removeItem(legacyKey)
    } catch {
      // 存储只读或配额不足时仍返回旧值，保证不强制登出
    }
    return legacy
  }
  return null
}

function writeTo(storage: Storage, key: string, legacyKey: string, value: string): void {
  storage.setItem(key, value)
  try {
    storage.removeItem(legacyKey)
  } catch {
    // ignore cleanup failure
  }
}

function removeFrom(storage: Storage, key: string, legacyKey: string): void {
  let firstError: unknown = null
  try {
    storage.removeItem(key)
  } catch (err) {
    firstError = err
  }
  try {
    storage.removeItem(legacyKey)
  } catch (err) {
    if (!firstError) firstError = err
  }
  if (firstError) throw firstError
}

export function getStorageItem(name: StorageKeyName): string | null {
  return readFrom(localStorage, STORAGE_KEYS[name], LEGACY_STORAGE_KEYS[name])
}

export function setStorageItem(name: StorageKeyName, value: string): void {
  writeTo(localStorage, STORAGE_KEYS[name], LEGACY_STORAGE_KEYS[name], value)
}

export function removeStorageItem(name: StorageKeyName): void {
  removeFrom(localStorage, STORAGE_KEYS[name], LEGACY_STORAGE_KEYS[name])
}

export function getSessionItem(name: StorageKeyName): string | null {
  return readFrom(sessionStorage, STORAGE_KEYS[name], LEGACY_STORAGE_KEYS[name])
}

export function setSessionItem(name: StorageKeyName, value: string): void {
  writeTo(sessionStorage, STORAGE_KEYS[name], LEGACY_STORAGE_KEYS[name], value)
}

export function removeSessionItem(name: StorageKeyName): void {
  removeFrom(sessionStorage, STORAGE_KEYS[name], LEGACY_STORAGE_KEYS[name])
}

const LOGGED_OUT_SESSION_KEY = 'infohub_logged_out'

// 纯内存 Access Token：彻底脱离 localStorage，杜绝 XSS 持久化窃取令牌。
let memoryAccessToken: string | null = null

function clearPersistedAccessTokens(): void {
  if (typeof localStorage === 'undefined') return
  try {
    localStorage.removeItem(STORAGE_KEYS.token)
  } catch {
    // ignore storage errors
  }
  try {
    localStorage.removeItem(LEGACY_STORAGE_KEYS.token)
  } catch {
    // ignore storage errors
  }
}

/** 读取当前内存 Access Token；若存在旧版 localStorage 残留，一次性迁入内存并立即擦盘。 */
export function getAccessToken(): string | null {
  if (memoryAccessToken) return memoryAccessToken
  if (typeof localStorage === 'undefined') return null
  try {
    const legacy = localStorage.getItem(STORAGE_KEYS.token) ?? localStorage.getItem(LEGACY_STORAGE_KEYS.token)
    if (legacy) {
      memoryAccessToken = legacy
      clearPersistedAccessTokens()
      return legacy
    }
  } catch {
    // ignore storage errors
  }
  return null
}

/** 仅在内存中更新 Access Token，并确保 localStorage 中不保留任何明文令牌。 */
export function setAccessToken(token: string | null): void {
  memoryAccessToken = token && token.trim() ? token : null
  clearPersistedAccessTokens()
  if (memoryAccessToken) {
    clearLoggedOut()
  }
}

/** 清空内存与历史残留的 Access Token。 */
export function clearAccessToken(): void {
  memoryAccessToken = null
  clearPersistedAccessTokens()
}

export function markLoggedOut(): void {
  try {
    if (typeof sessionStorage !== 'undefined') {
      sessionStorage.setItem(LOGGED_OUT_SESSION_KEY, '1')
    }
  } catch {
    // ignore
  }
}

export function clearLoggedOut(): void {
  try {
    if (typeof sessionStorage !== 'undefined') {
      sessionStorage.removeItem(LOGGED_OUT_SESSION_KEY)
    }
  } catch {
    // ignore
  }
}

export function isExplicitlyLoggedOut(): boolean {
  try {
    if (typeof sessionStorage !== 'undefined') {
      return sessionStorage.getItem(LOGGED_OUT_SESSION_KEY) === '1'
    }
  } catch {
    // ignore
  }
  return false
}

/** 仅用于测试重置纯内存令牌状态。 */
export function resetAccessTokenForTests(): void {
  memoryAccessToken = null
}

/** 幂等迁移全部历史键到 infohub_* 命名空间（令牌迁入纯内存并擦盘）。 */
export function migrateLegacyStorageKeys(): void {
  getAccessToken()
  try {
    if (typeof localStorage !== 'undefined') {
      for (const name of LOCAL_MIGRATION_KEYS) {
        if (name === 'token' || name === 'refreshToken') {
          try { localStorage.removeItem(LEGACY_STORAGE_KEYS[name]) } catch { /* ignore */ }
          continue
        }
        readFrom(localStorage, STORAGE_KEYS[name], LEGACY_STORAGE_KEYS[name])
      }
      // 刷新令牌由后端 HttpOnly Cookie 托管，启动时顺手清理旧盘残留
      try { localStorage.removeItem(STORAGE_KEYS.refreshToken) } catch { /* ignore */ }
    }
  } catch {
    // ignore unavailable localStorage
  }
  try {
    if (typeof sessionStorage !== 'undefined') {
      for (const name of SESSION_MIGRATION_KEYS) {
        readFrom(sessionStorage, STORAGE_KEYS[name], LEGACY_STORAGE_KEYS[name])
      }
    }
  } catch {
    // ignore unavailable sessionStorage
  }
}
