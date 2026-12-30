import assert from 'node:assert/strict'
import test from 'node:test'

import { galleryImageRequest } from './galleryImageSrc.ts'

const KB_PROXY = '/api/v1/knowledge-bases/kb-1/files?file_path='

// The default local storage writes local:// handles; they, and every other
// storage scheme, must reach the knowledge-base proxy instead of <img src>.
for (const url of [
  'local://10001/exports/a.png',
  'minio://bucket/a.png',
  'cos://bucket/a.png',
  's3://bucket/a.png',
  'resource://AbCdEfGhIjKlMnOpQrStUv',
  'storage://backend-1/local://10001/a.png',
]) {
  test(`${url.split('://')[0]}:// images load through the knowledge-base file proxy`, () => {
    assert.equal(galleryImageRequest(url, 'kb-1')?.url, `${KB_PROXY}${encodeURIComponent(url)}`)
  })
}

test('thumb option appends thumbnail query parameters for proxied images', () => {
  assert.equal(
    galleryImageRequest('resource://AbCdEfGhIjKlMnOpQrStUv', 'kb-1', { thumb: true })?.url,
    `${KB_PROXY}${encodeURIComponent('resource://AbCdEfGhIjKlMnOpQrStUv')}&thumb=1&w=480`,
  )
  assert.equal(
    galleryImageRequest('local://10001/exports/a.png', 'kb-1', { thumb: true, width: 320 })?.url,
    `${KB_PROXY}${encodeURIComponent('local://10001/exports/a.png')}&thumb=1&w=320`,
  )
  assert.equal(galleryImageRequest('https://cdn.example.com/a.png', 'kb-1', { thumb: true }), null)
})

test('browser-renderable URLs are used as is', () => {
  assert.equal(galleryImageRequest('https://cdn.example.com/a.png', 'kb-1'), null)
  assert.equal(galleryImageRequest('', 'kb-1'), null)
})
