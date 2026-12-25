import assert from 'node:assert/strict'
import test from 'node:test'
import {
  LEGACY_STORAGE_KEYS,
  STORAGE_KEYS,
  clearAccessToken,
  getAccessToken,
  getSessionItem,
  getStorageItem,
  migrateLegacyStorageKeys,
  removeStorageItem,
  resetAccessTokenForTests,
  setAccessToken,
  setStorageItem,
} from './storageKeys.ts'

function makeMemoryStorage() {
  const map = new Map<string, string>()
  return {
    map,
    storage: {
      getItem: (k: string) => map.get(k) ?? null,
      setItem: (k: string, v: string) => { map.set(k, String(v)) },
      removeItem: (k: string) => { map.delete(k) },
    } as Storage,
  }
}

test('migrates legacy localStorage keys seamlessly without logout', () => {
  const local = makeMemoryStorage()
  const session = makeMemoryStorage()
  Object.defineProperty(globalThis, 'localStorage', { value: local.storage, configurable: true })
  Object.defineProperty(globalThis, 'sessionStorage', { value: session.storage, configurable: true })

  local.map.set(LEGACY_STORAGE_KEYS.token, 'jwt-old')
  local.map.set(LEGACY_STORAGE_KEYS.tenant, '{"id":"1"}')
  local.map.set(LEGACY_STORAGE_KEYS.theme, 'dark')
  session.map.set(LEGACY_STORAGE_KEYS.pendingInviteToken, 'inv-1')

  migrateLegacyStorageKeys()

  // Access Token 迁入纯内存并从 localStorage 彻底擦除；非敏感键迁入 infohub_*
  assert.equal(getAccessToken(), 'jwt-old')
  assert.equal(local.map.has(STORAGE_KEYS.token), false)
  assert.equal(local.map.has(LEGACY_STORAGE_KEYS.token), false)
  assert.equal(local.map.get(STORAGE_KEYS.tenant), '{"id":"1"}')
  assert.equal(local.map.get(STORAGE_KEYS.theme), 'dark')
  assert.equal(session.map.get(STORAGE_KEYS.pendingInviteToken), 'inv-1')
  assert.equal(session.map.has(LEGACY_STORAGE_KEYS.pendingInviteToken), false)
  resetAccessTokenForTests()
})

test('setAccessToken stays memory-only and scrubs localStorage', () => {
  const local = makeMemoryStorage()
  const session = makeMemoryStorage()
  Object.defineProperty(globalThis, 'localStorage', { value: local.storage, configurable: true })
  Object.defineProperty(globalThis, 'sessionStorage', { value: session.storage, configurable: true })
  local.map.set(STORAGE_KEYS.token, 'stale-disk-token')

  setAccessToken('mem-jwt-1')
  assert.equal(getAccessToken(), 'mem-jwt-1')
  assert.equal(local.map.has(STORAGE_KEYS.token), false)
  assert.equal(local.map.has(LEGACY_STORAGE_KEYS.token), false)

  clearAccessToken()
  assert.equal(getAccessToken(), null)
})

test('prefers new key over legacy key and cleans both on remove', () => {
  const local = makeMemoryStorage()
  Object.defineProperty(globalThis, 'localStorage', { value: local.storage, configurable: true })

  local.map.set(STORAGE_KEYS.token, 'jwt-new')
  local.map.set(LEGACY_STORAGE_KEYS.token, 'jwt-old')
  assert.equal(getStorageItem('token'), 'jwt-new')

  setStorageItem('selectedTenantId', '42')
  assert.equal(local.map.get(STORAGE_KEYS.selectedTenantId), '42')
  assert.equal(local.map.has(LEGACY_STORAGE_KEYS.selectedTenantId), false)

  removeStorageItem('token')
  assert.equal(local.map.has(STORAGE_KEYS.token), false)
  assert.equal(local.map.has(LEGACY_STORAGE_KEYS.token), false)
})

test('getSessionItem migrates legacy session key lazily', () => {
  const session = makeMemoryStorage()
  Object.defineProperty(globalThis, 'sessionStorage', { value: session.storage, configurable: true })
  session.map.set(LEGACY_STORAGE_KEYS.liteLastPath, '/platform/doc-governance')

  assert.equal(getSessionItem('liteLastPath'), '/platform/doc-governance')
  assert.equal(session.map.get(STORAGE_KEYS.liteLastPath), '/platform/doc-governance')
  assert.equal(session.map.has(LEGACY_STORAGE_KEYS.liteLastPath), false)
})
