/**
 * Shared access-token refresh used by both axios and the chat SSE client.
 *
 * Refresh tokens rotate, so concurrent 401s must queue behind one in-flight
 * /auth/refresh. The SSE handshake runs on raw fetch and cannot use the
 * axios interceptor; both planes call {@link refreshAccessTokenShared}.
 */

import { getApiBaseUrl } from './api-base'
import {
  ALL_AUTH_STORAGE_KEYS,
  clearAccessToken,
  getAccessToken,
  getStorageItem,
  isExplicitlyLoggedOut,
  markLoggedOut,
  resetAccessTokenForTests,
  setAccessToken,
} from './storageKeys'

type AuthSession = {
  generation: number
  accessToken: string | null
  refreshToken: string | null
}

let sessionGeneration = 0
let activeRefresh: { session: AuthSession; promise: Promise<string> } | null = null
let silentRefreshFailedAt = 0
const SILENT_REFRESH_RETRY_COOLDOWN_MS = 3000

export class AuthSessionChangedError extends Error {
  constructor() {
    super('Authentication session changed during token refresh')
    this.name = 'AuthSessionChangedError'
  }
}

/** Detach pending refreshes when the local session is explicitly ended. */
export function invalidateAuthRefresh() {
  sessionGeneration += 1
  activeRefresh = null
  silentRefreshFailedAt = 0
}

function sameSession(a: AuthSession, b: AuthSession): boolean {
  return a.generation === b.generation
    && a.accessToken === b.accessToken
    && a.refreshToken === b.refreshToken
}

function assertCurrentSession(session: AuthSession) {
  if (activeRefresh?.session !== session || session.generation !== sessionGeneration) {
    throw new AuthSessionChangedError()
  }
  // Storage may have changed in another tab or been overwritten in memory.
  if (getAccessToken() !== session.accessToken
    || getStorageItem('refreshToken') !== session.refreshToken) {
    throw new AuthSessionChangedError()
  }
}

export type TokenRefreshResult = {
  success: boolean
  data?: { token: string; refreshToken: string }
  message?: string
}

export type RefreshAccessTokenOptions = {
  refresh?: (refreshToken: string) => Promise<TokenRefreshResult>
  messages?: {
    pleaseRelogin: string
    tokenRefreshFailed: string
  }
}

const defaultMessages = {
  pleaseRelogin: 'Please log in again',
  tokenRefreshFailed: 'Token refresh failed',
}

export class StreamAuthError extends Error {
  constructor(readonly status: number) {
    super(`HTTP ${status}`)
    this.name = 'StreamAuthError'
  }
}

export function isStreamAuthError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false
  if (err instanceof StreamAuthError) return true
  return (err as { name?: string }).name === 'StreamAuthError'
}

export function isEmbedPage(): boolean {
  if (typeof window === 'undefined') return false
  return window.location.pathname.startsWith(`${getApiBaseUrl()}/embed/`)
}

export function redirectToLogin() {
  if (typeof window === 'undefined') return
  const loginPath = `${getApiBaseUrl()}/login`
  if (window.location.pathname === loginPath) return
  if (isEmbedPage()) return
  window.location.href = loginPath
}

export function clearAuthStorage() {
  invalidateAuthRefresh()
  clearAccessToken()
  markLoggedOut()
  for (const key of ALL_AUTH_STORAGE_KEYS) {
    try {
      localStorage.removeItem(key)
    } catch {
      // Storage may be unavailable. Still attempt the remaining keys and
      // allow callers to reject waiting requests and redirect to login.
    }
  }
}

export function forceReloginRedirect() {
  clearAuthStorage()
  redirectToLogin()
}

async function defaultRefresh(refreshToken: string): Promise<TokenRefreshResult> {
  const { refreshToken: refreshTokenAPI } = await import('../api/auth/index')
  return refreshTokenAPI(refreshToken)
}

let silentRefreshInflight: Promise<string | null> | null = null

/**
 * 页面刷新后静默通过 HttpOnly Cookie 换取新的纯内存 Access Token。
 * 失败（未登录 / Cookie 过期）时静默返回 null，绝不弹错或强制重定向。
 */
export async function trySilentRefresh(
  refresh: (refreshToken?: string) => Promise<TokenRefreshResult> = defaultRefresh,
): Promise<string | null> {
  if (isEmbedPage() || isExplicitlyLoggedOut()) return null
  const existing = getAccessToken()
  if (existing) {
    silentRefreshFailedAt = 0
    return existing
  }
  if (silentRefreshFailedAt > 0 && Date.now() - silentRefreshFailedAt < SILENT_REFRESH_RETRY_COOLDOWN_MS) {
    return null
  }
  if (silentRefreshInflight) return silentRefreshInflight
  const generation = sessionGeneration
  silentRefreshInflight = (async () => {
    try {
      const response = await refresh('')
      if (generation !== sessionGeneration) return null
      if (!response?.success || !response.data?.token) {
        silentRefreshFailedAt = Date.now()
        return null
      }
      silentRefreshFailedAt = 0
      setAccessToken(response.data.token)
      return response.data.token
    } catch {
      if (generation === sessionGeneration) {
        silentRefreshFailedAt = Date.now()
      }
      return null
    } finally {
      silentRefreshInflight = null
    }
  })()
  return silentRefreshInflight
}

/**
 * Refresh the access token, de-duplicated within the current session.
 *
 * Only a still-current session can persist tokens or clear credentials on
 * failure. Superseded callers reject without changing the replacement session.
 */
export async function refreshAccessTokenShared(
  options: RefreshAccessTokenOptions = {},
): Promise<string> {
  const messages = { ...defaultMessages, ...options.messages }
  const refresh = options.refresh ?? defaultRefresh

  let session: AuthSession
  try {
    session = {
      generation: sessionGeneration,
      accessToken: getAccessToken(),
      refreshToken: getStorageItem('refreshToken'),
    }
  } catch (error) {
    forceReloginRedirect()
    throw error
  }

  if (activeRefresh && sameSession(activeRefresh.session, session)) {
    return activeRefresh.promise
  }

  const promise = (async () => {
    // Install the attempt before running code that can fail synchronously.
    await Promise.resolve()
    let committing = false
    try {
      assertCurrentSession(session)
      // Refresh Token 已迁移至后端 HttpOnly Cookie；仅当本地既无 accessToken 又无旧 refreshToken 时才视为未登录。
      if (!session.refreshToken && !session.accessToken) throw new Error(messages.pleaseRelogin)
      const response = await refresh(session.refreshToken || '')
      assertCurrentSession(session)
      if (!response.success || !response.data?.token) {
        throw new Error(response.message || messages.tokenRefreshFailed)
      }

      const { token } = response.data
      committing = true
      setAccessToken(token)
      try {
        localStorage.removeItem('infohub_refresh_token')
        localStorage.removeItem('weknora_refresh_token')
      } catch {
        /* ignore */
      }
      return token
    } catch (error) {
      if (error instanceof AuthSessionChangedError) throw error
      if (activeRefresh?.session !== session || session.generation !== sessionGeneration) {
        throw new AuthSessionChangedError()
      }
      if (!committing) {
        try {
          assertCurrentSession(session)
        } catch (sessionError) {
          if (sessionError instanceof AuthSessionChangedError) throw sessionError
          // Inaccessible storage keeps the existing fail-closed cleanup policy.
        }
      }
      clearAuthStorage()
      redirectToLogin()
      throw error
    } finally {
      // An old attempt must never release a replacement session's refresh lock.
      if (activeRefresh?.session === session) activeRefresh = null
    }
  })()
  activeRefresh = { session, promise }
  return promise
}

/**
 * Replay an SSE handshake once after a 401. Refresh failure already
 * redirected; a second 401 after a successful refresh is surfaced to the
 * caller without wiping the newly minted session (axios does the same).
 *
 * Returns undefined when a newer send or an abort superseded the replay.
 */
export async function runStreamWithAuthRetry<T>(options: {
  run: (token: string) => Promise<T>
  initialToken: string
  isEmbed: boolean
  isCurrent: () => boolean
  refreshAccessToken: () => Promise<string>
  reloginMessage: string
}): Promise<T | undefined> {
  try {
    return await options.run(options.initialToken)
  } catch (err) {
    if (!isStreamAuthError(err) || options.isEmbed) throw err

    let refreshedToken: string
    try {
      refreshedToken = await options.refreshAccessToken()
    } catch {
      throw new Error(options.reloginMessage)
    }

    if (!options.isCurrent()) return undefined

    try {
      return await options.run(refreshedToken)
    } catch (retryErr) {
      if (isStreamAuthError(retryErr)) {
        throw new Error(options.reloginMessage)
      }
      throw retryErr
    }
  }
}

/** Reset module locks between unit tests. */
export function resetAuthRefreshStateForTests() {
  invalidateAuthRefresh()
  silentRefreshInflight = null
  silentRefreshFailedAt = 0
  resetAccessTokenForTests()
}
