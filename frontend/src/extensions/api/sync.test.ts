import assert from 'node:assert/strict'
import test from 'node:test'

import { SyncApiError, toSyncApiError, unwrapSyncEnvelope } from '../syncShared'

test('unwrapSyncEnvelope explicitly unwraps {success,data}', () => {
  assert.deepEqual(unwrapSyncEnvelope({ success: true, data: { mappings: [], runtime_mode: {} } }), {
    mappings: [], runtime_mode: {},
  })
  assert.deepEqual(unwrapSyncEnvelope({ success: true, data: null }), null)
})

test('unwrapSyncEnvelope throws on error envelope and missing body', () => {
  assert.throws(
    () => unwrapSyncEnvelope({ success: false, data: {}, error: { code: 40301, message: 'compliance denied' } }),
    (e) => e instanceof SyncApiError && e.code === 40301 && e.message === 'compliance denied',
  )
  assert.throws(
    () => unwrapSyncEnvelope(undefined),
    (e) => e instanceof SyncApiError && e.code === undefined,
  )
  assert.throws(() => unwrapSyncEnvelope({} as any))
})

test('toSyncApiError reads nested error.code/message from request interceptor', () => {
  const err = toSyncApiError({ status: 409, message: 'conflict', error: { code: 40901, message: 'in flight' } })
  assert.equal(err.code, 40901)
  assert.equal(err.message, 'in flight')
  assert.equal(err.httpStatus, 409)

  const flat = toSyncApiError({ status: 400, code: '40001', message: 'bad param' })
  assert.equal(flat.code, 40001)
  assert.equal(flat.message, 'bad param')

  const network = toSyncApiError({ message: 'network error' })
  assert.equal(network.code, undefined)
  assert.equal(network.message, 'network error')

  const empty = toSyncApiError(null)
  assert.equal(empty.message, '同步服务请求失败')
})
