import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import {
  StreamAuthError,
  clearAuthStorage,
  forceReloginRedirect,
  isStreamAuthError,
  refreshAccessTokenShared,
  resetAuthRefreshStateForTests,
  runStreamWithAuthRetry,
  trySilentRefresh,
  type TokenRefreshResult,
} from './authRefresh.ts'
import { getAccessToken, setAccessToken } from './storageKeys.ts'

type Store = Record<string, string>

function installBrowser(pathname = '/chat') {
  const store: Store = {}
  Object.defineProperty(globalThis, 'localStorage', {
    value: {
      getItem: (key: string) => (key in store ? store[key] : null),
      setItem: (key: string, value: string) => {
        store[key] = String(value)
      },
      removeItem: (key: string) => {
        delete store[key]
      },
    },
    configurable: true,
    writable: true,
  })
  const location = { pathname, href: `http://localhost${pathname}` }
  Object.defineProperty(globalThis, 'window', {
    value: { location },
    configurable: true,
    writable: true,
  })
  return { store, location }
}

test.afterEach(() => {
  resetAuthRefreshStateForTests()
})

test('isStreamAuthError matches the class and name-only wrappers', () => {
  assert.equal(isStreamAuthError(new StreamAuthError(401)), true)
  assert.equal(isStreamAuthError({ name: 'StreamAuthError', message: 'HTTP 401' }), true)
  assert.equal(isStreamAuthError(new Error('HTTP 401')), false)
  assert.equal(isStreamAuthError('HTTP 401'), false)
})

test('concurrent 401s share a single refresh call', async () => {
  const { store } = installBrowser()
  store.infohub_refresh_token = 'rt-1'
  let calls = 0
  let release!: (value: { success: true; data: { token: string; refreshToken: string } }) => void
  const pending = new Promise<{ success: true; data: { token: string; refreshToken: string } }>(
    (resolve) => {
      release = resolve
    },
  )
  const refresh = async () => {
    calls += 1
    return pending
  }

  const first = refreshAccessTokenShared({ refresh })
  await Promise.resolve()
  const second = refreshAccessTokenShared({ refresh })
  assert.equal(calls, 1)

  release({ success: true, data: { token: 'access-2', refreshToken: 'rt-2' } })
  assert.deepEqual(await Promise.all([first, second]), ['access-2', 'access-2'])
  // Access Token 仅存内存，不落盘 localStorage
  assert.equal(getAccessToken(), 'access-2')
  assert.equal(store.infohub_token, undefined)
  // 刷新成功后不再将 refresh_token 写入 localStorage（由 HttpOnly Cookie 托管）
  assert.equal(store.infohub_refresh_token, undefined)
  assert.equal(calls, 1)
})

test('missing session tokens clears credentials, redirects, and throws an Error', async () => {
  const { store, location } = installBrowser()
  store.infohub_user = '{}'
  store.infohub_selected_tenant_id = '9'

  await assert.rejects(
    () => refreshAccessTokenShared({
      refresh: async () => {
        throw new Error('should not refresh')
      },
      messages: { pleaseRelogin: 'please-relogin', tokenRefreshFailed: 'refresh-failed' },
    }),
    (err: unknown) => err instanceof Error && err.message === 'please-relogin',
  )
  assert.equal(store.infohub_token, undefined)
  assert.equal(store.infohub_selected_tenant_id, undefined)
  assert.equal(location.href, '/login')
})

test('HttpOnly Cookie mode refreshes with empty body when only access token exists in storage', async () => {
  const { store } = installBrowser()
  store.infohub_token = 'expired-access'
  let received = 'sentinel'
  const token = await refreshAccessTokenShared({
    refresh: async (rt) => {
      received = rt
      return { success: true, data: { token: 'cookie-refreshed-access', refreshToken: 'rotated-cookie-rt' } }
    },
  })
  assert.equal(received, '')
  assert.equal(token, 'cookie-refreshed-access')
  assert.equal(getAccessToken(), 'cookie-refreshed-access')
  assert.equal(store.infohub_token, undefined)
  assert.equal(store.infohub_refresh_token, undefined)
})

test('trySilentRefresh populates memory access token and never throws on failure', async () => {
  const { store } = installBrowser('/platform/knowledge-bases')
  const ok = await trySilentRefresh(async () => ({
    success: true,
    data: { token: 'silent-access', refreshToken: 'ignored-cookie-rt' },
  }))
  assert.equal(ok, 'silent-access')
  assert.equal(getAccessToken(), 'silent-access')
  assert.equal(store.infohub_token, undefined)

  resetAuthRefreshStateForTests()
  const fail = await trySilentRefresh(async () => {
    throw new Error('401 no cookie')
  })
  assert.equal(fail, null)
  assert.equal(getAccessToken(), null)
})

test('a failed refresh clears the newly irrelevant session and redirects', async () => {
  const { store, location } = installBrowser()
  store.infohub_refresh_token = 'rt-dead'
  store.infohub_token = 'expired'
  store.infohub_selected_tenant_id = '9'

  await assert.rejects(
    () => refreshAccessTokenShared({
      refresh: async () => ({ success: false, message: 'revoked' }),
    }),
    /revoked/,
  )
  assert.equal(store.infohub_refresh_token, undefined)
  assert.equal(store.infohub_selected_tenant_id, undefined)
  assert.equal(location.href, '/login')
})

async function settleRefreshes(promises: Promise<string>[]) {
  let timer: ReturnType<typeof setTimeout> | undefined
  try {
    return await Promise.race([
      Promise.allSettled(promises),
      new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error('refresh callers did not settle')), 1000)
      }),
    ])
  } finally {
    clearTimeout(timer)
  }
}

function deferredRefresh() {
  let resolve!: (result: TokenRefreshResult) => void
  let reject!: (error: Error) => void
  const promise = new Promise<TokenRefreshResult>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function assertSessionChanged(result: PromiseSettledResult<string>) {
  assert.equal(result.status, 'rejected')
  if (result.status === 'rejected') {
    assert.equal(result.reason.name, 'AuthSessionChangedError')
  }
}

for (const outcome of ['success', 'failure'] as const) {
  test(`stale refresh ${outcome} leaves a replacement session intact`, async () => {
    const { store, location } = installBrowser()
    store.infohub_token = 'A-expired'
    store.infohub_refresh_token = 'A-refresh'
    const old = deferredRefresh()
    const settled = settleRefreshes([
      refreshAccessTokenShared({ refresh: () => old.promise }),
      refreshAccessTokenShared({ refresh: () => old.promise }),
    ])
    await Promise.resolve()

    // Another tab replaces localStorage without calling this module's logout hook.
    setAccessToken('B-access')
    store.infohub_refresh_token = 'B-refresh'
    store.infohub_user = '{"id":"B"}'
    if (outcome === 'success') {
      old.resolve({ success: true, data: { token: 'A-new', refreshToken: 'A-new-refresh' } })
    } else {
      old.reject(new Error('old session revoked'))
    }

    for (const result of await settled) assertSessionChanged(result)
    assert.equal(getAccessToken(), 'B-access')
    assert.equal(store.infohub_token, undefined)
    assert.equal(store.infohub_refresh_token, 'B-refresh')
    assert.equal(store.infohub_user, '{"id":"B"}')
    assert.equal(location.href, 'http://localhost/chat')
  })
}

test('replacement-session callers share their own refresh even after the old one finishes', async () => {
  const { store } = installBrowser()
  store.infohub_token = 'A-expired'
  store.infohub_refresh_token = 'A-refresh'
  const old = deferredRefresh()
  const oldSettled = settleRefreshes([
    refreshAccessTokenShared({ refresh: () => old.promise }),
    refreshAccessTokenShared({ refresh: () => old.promise }),
  ])
  await Promise.resolve()

  store.infohub_token = 'B-expired'
  store.infohub_refresh_token = 'B-refresh'
  const current = deferredRefresh()
  let calls = 0
  const refresh = async (refreshToken: string) => {
    assert.equal(refreshToken, 'B-refresh')
    calls += 1
    return current.promise
  }
  const first = refreshAccessTokenShared({ refresh })
  const second = refreshAccessTokenShared({ refresh })
  await Promise.resolve()
  old.resolve({ success: true, data: { token: 'A-new', refreshToken: 'A-new-refresh' } })
  for (const result of await oldSettled) assertSessionChanged(result)

  const third = refreshAccessTokenShared({ refresh })
  current.resolve({ success: true, data: { token: 'B-new', refreshToken: 'B-new-refresh' } })
  assert.deepEqual(await Promise.all([first, second, third]), ['B-new', 'B-new', 'B-new'])
  assert.equal(calls, 1)
  assert.equal(getAccessToken(), 'B-new')
  assert.equal(store.infohub_token, undefined)
  assert.equal(store.infohub_refresh_token, undefined)
})

test('an old failure cannot clear a newer completed refresh', async () => {
  const { store, location } = installBrowser()
  store.infohub_refresh_token = 'A-refresh'
  const old = deferredRefresh()
  const oldSettled = settleRefreshes([refreshAccessTokenShared({ refresh: () => old.promise })])
  await Promise.resolve()
  store.infohub_refresh_token = 'B-refresh'
  assert.equal(await refreshAccessTokenShared({
    refresh: async () => ({ success: true, data: { token: 'B-new', refreshToken: 'B-new-refresh' } }),
  }), 'B-new')
  old.reject(new Error('A failed late'))
  assertSessionChanged((await oldSettled)[0])
  assert.equal(getAccessToken(), 'B-new')
  assert.equal(store.infohub_token, undefined)
  assert.equal(store.infohub_refresh_token, undefined)
  assert.equal(location.href, 'http://localhost/chat')
})

test('logout invalidates a refresh even if the same credentials are restored', async () => {
  const { store, location } = installBrowser()
  store.infohub_token = 'access'
  store.infohub_refresh_token = 'refresh'
  const old = deferredRefresh()
  const settled = settleRefreshes([refreshAccessTokenShared({ refresh: () => old.promise })])
  await Promise.resolve()
  clearAuthStorage()
  setAccessToken('access')
  store.infohub_refresh_token = 'refresh'
  old.resolve({ success: true, data: { token: 'old-result', refreshToken: 'old-result-refresh' } })
  assertSessionChanged((await settled)[0])
  assert.equal(getAccessToken(), 'access')
  assert.equal(location.href, 'http://localhost/chat')
})

test('a refresh cannot restore credentials after logout', async () => {
  const { store } = installBrowser()
  store.infohub_refresh_token = 'refresh'
  const old = deferredRefresh()
  const settled = settleRefreshes([refreshAccessTokenShared({ refresh: () => old.promise })])
  await Promise.resolve()
  clearAuthStorage()
  old.resolve({ success: true, data: { token: 'old-result', refreshToken: 'old-result-refresh' } })
  assertSessionChanged((await settled)[0])
  assert.equal(store.infohub_token, undefined)
  assert.equal(store.infohub_refresh_token, undefined)
})

test('changing only the access token also supersedes a pending refresh', async () => {
  const { store } = installBrowser()
  store.infohub_token = 'access'
  store.infohub_refresh_token = 'refresh'
  const old = deferredRefresh()
  const settled = settleRefreshes([refreshAccessTokenShared({ refresh: () => old.promise })])
  await Promise.resolve()
  setAccessToken('replacement-access')
  old.resolve({ success: true, data: { token: 'old-result', refreshToken: 'old-result-refresh' } })
  assertSessionChanged((await settled)[0])
  assert.equal(getAccessToken(), 'replacement-access')
})

test('a storage read failure releases the refresh lock for a later call', async () => {
  const { store, location } = installBrowser()
  store.infohub_refresh_token = 'rt-1'
  const storageError = new DOMException('Storage access denied', 'SecurityError')
  const getItem = localStorage.getItem
  localStorage.getItem = () => { throw storageError }
  let calls = 0
  const refresh = async () => {
    calls += 1
    return { success: true, data: { token: 'fresh', refreshToken: 'rt-2' } }
  }

  await assert.rejects(refreshAccessTokenShared({ refresh }), error => error === storageError)
  assert.equal(calls, 0)
  assert.equal(location.href, '/login')

  localStorage.getItem = getItem
  store.infohub_refresh_token = 'rt-retry'
  const [retry] = await settleRefreshes([refreshAccessTokenShared({ refresh })])
  assert.deepEqual(retry, { status: 'fulfilled', value: 'fresh' })
  assert.equal(calls, 1)
})

test('cleanup failure still rejects every queued caller and attempts the other keys', async () => {
  const { store, location } = installBrowser()
  store.infohub_refresh_token = 'rt-1'
  store.infohub_token = 'expired'
  store.infohub_selected_tenant_id = '9'
  const removeItem = localStorage.removeItem
  localStorage.removeItem = (key: string) => {
    if (key === 'infohub_token') throw new DOMException('Storage access denied', 'SecurityError')
    removeItem(key)
  }
  let fail!: (error: Error) => void
  const pending = new Promise<never>((_, reject) => { fail = reject })
  const refreshError = new Error('refresh provider failed')
  const first = refreshAccessTokenShared({ refresh: () => pending })
  const second = refreshAccessTokenShared({ refresh: () => pending })
  const settled = settleRefreshes([first, second])
  fail(refreshError)

  for (const result of await settled) {
    assert.deepEqual(result, { status: 'rejected', reason: refreshError })
  }
  assert.equal(store.infohub_selected_tenant_id, undefined)
  assert.equal(location.href, '/login')

  localStorage.removeItem = removeItem
  store.infohub_refresh_token = 'rt-retry'
  const [retry] = await settleRefreshes([refreshAccessTokenShared({
    refresh: async () => ({ success: true, data: { token: 'fresh', refreshToken: 'rt-2' } }),
  })])
  assert.deepEqual(retry, { status: 'fulfilled', value: 'fresh' })
})

test('memory access token refresh still succeeds when localStorage writes are blocked', async () => {
  const { store, location } = installBrowser()
  store.infohub_refresh_token = 'rt-1'
  localStorage.setItem = () => { throw new DOMException('Storage quota exceeded', 'QuotaExceededError') }
  localStorage.removeItem = () => { throw new DOMException('Storage access denied', 'SecurityError') }
  let release!: (result: { success: boolean; data: { token: string; refreshToken: string } }) => void
  const pending = new Promise<{ success: boolean; data: { token: string; refreshToken: string } }>(
    resolve => { release = resolve },
  )
  const first = refreshAccessTokenShared({ refresh: () => pending })
  const second = refreshAccessTokenShared({ refresh: () => pending })
  const settled = settleRefreshes([first, second])
  release({ success: true, data: { token: 'mem-token', refreshToken: 'rt-2' } })

  assert.deepEqual(await settled, [
    { status: 'fulfilled', value: 'mem-token' },
    { status: 'fulfilled', value: 'mem-token' },
  ])
  assert.equal(getAccessToken(), 'mem-token')
  assert.equal(store.infohub_token, undefined)
  assert.equal(location.href, 'http://localhost/chat')
})

test('runStreamWithAuthRetry refreshes once and replays with the new token', async () => {
  installBrowser()
  const tokens: string[] = []
  const result = await runStreamWithAuthRetry({
    initialToken: 'expired',
    isEmbed: false,
    isCurrent: () => true,
    refreshAccessToken: async () => 'fresh',
    reloginMessage: 'please-relogin',
    run: async (token) => {
      tokens.push(token)
      if (token === 'expired') throw new StreamAuthError(401)
      return `ok:${token}`
    },
  })
  assert.deepEqual(tokens, ['expired', 'fresh'])
  assert.equal(result, 'ok:fresh')
})

test('embed visitors are not refreshed or redirected', async () => {
  let refreshed = 0
  await assert.rejects(
    () => runStreamWithAuthRetry({
      initialToken: 'embed-token',
      isEmbed: true,
      isCurrent: () => true,
      refreshAccessToken: async () => {
        refreshed += 1
        return 'nope'
      },
      reloginMessage: 'please-relogin',
      run: async () => {
        throw new StreamAuthError(401)
      },
    }),
    (err: unknown) => err instanceof StreamAuthError,
  )
  assert.equal(refreshed, 0)
})

test('a second handshake 401 after a successful refresh does not wipe tokens', async () => {
  const { store, location } = installBrowser()
  store.infohub_token = 'expired'
  store.infohub_refresh_token = 'rt-1'
  location.href = 'http://localhost/chat'

  await assert.rejects(
    () => runStreamWithAuthRetry({
      initialToken: 'expired',
      isEmbed: false,
      isCurrent: () => true,
      refreshAccessToken: async () => {
        const token = await refreshAccessTokenShared({
          refresh: async () => ({
            success: true,
            data: { token: 'fresh', refreshToken: 'rt-2' },
          }),
        })
        return token
      },
      reloginMessage: 'please-relogin',
      run: async () => {
        throw new StreamAuthError(401)
      },
    }),
    (err: unknown) => err instanceof Error && err.message === 'please-relogin',
  )
  assert.equal(getAccessToken(), 'fresh')
  assert.equal(store.infohub_token, undefined)
  assert.equal(store.infohub_refresh_token, undefined)
  assert.equal(location.href, 'http://localhost/chat')
})

test('a superseded send skips the replay', async () => {
  let runs = 0
  const result = await runStreamWithAuthRetry({
    initialToken: 'expired',
    isEmbed: false,
    isCurrent: () => false,
    refreshAccessToken: async () => 'fresh',
    reloginMessage: 'please-relogin',
    run: async () => {
      runs += 1
      throw new StreamAuthError(401)
    },
  })
  assert.equal(runs, 1)
  assert.equal(result, undefined)
})

test('forceReloginRedirect does not bounce embed visitors to /login', () => {
  const { store, location } = installBrowser('/embed/ch-1')
  store.infohub_token = 'jwt'
  forceReloginRedirect()
  assert.equal(store.infohub_token, undefined)
  assert.equal(location.href, 'http://localhost/embed/ch-1')
})

test('legacy weknora_* tokens migrate seamlessly during refresh', async () => {
  const { store } = installBrowser()
  store.weknora_token = 'legacy-expired'
  store.weknora_refresh_token = 'legacy-rt-1'
  const token = await refreshAccessTokenShared({
    refresh: async (rt) => {
      assert.equal(rt, 'legacy-rt-1')
      return { success: true, data: { token: 'new-access', refreshToken: 'new-rt' } }
    },
  })
  assert.equal(token, 'new-access')
  assert.equal(getAccessToken(), 'new-access')
  assert.equal(store.infohub_token, undefined)
  assert.equal(store.infohub_refresh_token, undefined)
  assert.equal(store.weknora_token, undefined)
  assert.equal(store.weknora_refresh_token, undefined)
})

test('chat stream wires the shared retry and keeps the abort controller', () => {
  const source = readFileSync(new URL('../api/chat/streame.ts', import.meta.url), 'utf8')
  assert.match(source, /runStreamWithAuthRetry/)
  assert.match(source, /isStreamAuthError/)
  assert.match(source, /streamAbort/)
  assert.doesNotMatch(source, /forceReloginRedirect/)
})

test('trySilentRefresh debounces repeated calls after failure within cooldown window', async () => {
  installBrowser('/')
  let calls = 0
  const failingRefresh = async () => {
    calls += 1
    return { success: false, message: 'unauthorized' }
  }
  assert.equal(await trySilentRefresh(failingRefresh), null)
  assert.equal(await trySilentRefresh(failingRefresh), null)
  assert.equal(calls, 1)
  // reset / logout clears cooldown immediately
  resetAuthRefreshStateForTests()
  assert.equal(await trySilentRefresh(failingRefresh), null)
  assert.equal(calls, 2)
})
