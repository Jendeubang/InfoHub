import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

import i18n, {
  SUPPORTED_MAIN_LOCALES,
  ensureFullLocaleMessages,
  initI18n,
  isAuthLocaleLoaded,
  isLocaleLoaded,
  loadAuthLocaleMessages,
  normalizeMainLocale,
  setI18nLanguage,
} from './index.ts'

const I18N_DIR = dirname(fileURLToPath(import.meta.url))

test('i18n entry keeps only zh-CN and uses dynamic two-stage loading', () => {
  assert.deepEqual(SUPPORTED_MAIN_LOCALES, ['zh-CN'])
  const source = readFileSync(join(I18N_DIR, 'index.ts'), 'utf8')
  assert.equal(
    /^\s*import\s+[\w*{}\s,]+\s+from\s+['"]\.\/locales\//m.test(source),
    false,
    'src/i18n/index.ts must not statically import ./locales/* modules',
  )
  assert.match(source, /import\(['"]\.\/locales\/zh-CN\.ts['"]\)/)
  assert.match(source, /import\(['"]\.\/locales\/zh-CN-auth\.ts['"]\)/)
})

test('normalizeMainLocale always returns zh-CN for single-locale enterprise build', () => {
  for (const tag of ['zh-CN', 'zh', 'zh-TW', 'en-US', 'ja-JP', 'ko-KR', 'ru-RU', '']) {
    assert.equal(normalizeMainLocale(tag), 'zh-CN')
  }
})

test('auth locale loads lightweight bundle before full zh-CN bundle upgrades messages', async () => {
  await loadAuthLocaleMessages()
  assert.equal(isAuthLocaleLoaded(), true)
  assert.equal(i18n.global.t('auth.login'), '登录')
  assert.equal(i18n.global.t('common.close'), '关闭')

  await ensureFullLocaleMessages()
  assert.equal(isLocaleLoaded('zh-CN'), true)
  assert.equal(i18n.global.t('common.close'), '关闭')

  const initial = await initI18n()
  assert.equal(initial, 'zh-CN')
  assert.equal(await setI18nLanguage('en-US'), 'zh-CN')
})
