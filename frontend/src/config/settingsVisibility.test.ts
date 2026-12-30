import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { HIDDEN_SETTINGS_SECTIONS, isSettingsSectionHidden } from './settingsVisibility.ts'

const KEPT_SECTIONS = [
  // 账户
  'general',
  'userprofile',
  // 空间
  'tenant',
  'members',
  'defaults',
  'chathistory',
  // 模型
  'models',
  'ollama',
  // 发布集成
  'integration-im',
  'integration-api',
  'integration-mcpserver',
  // 数据与扩展
  'vectorstore',
  'parser',
  'storage',
  'websearch',
  // 系统管理
  'system-global',
  'model-catalog',
  'runtime-queues',
  'platform-api-keys',
  'system-audit-log',
  // 平台
  'system',
]

const HIDDEN_LIST = [
  'assistant',
  'mymemory',
  'envvars',
  'credentialvault',
  'memory',
  'weknoracloud',
  'integration-embed',
  'integration-cli',
  'integration-chrome',
  'integration-claw',
  'sandbox',
]

test('keeps exactly the approved 21 settings sidebar sections visible', () => {
  for (const key of KEPT_SECTIONS) {
    assert.equal(isSettingsSectionHidden(key), false, `${key} should stay visible`)
  }
  assert.equal(KEPT_SECTIONS.length, 21)
})

test('hides exactly the 11 unused settings sidebar sections', () => {
  for (const key of HIDDEN_LIST) {
    assert.equal(isSettingsSectionHidden(key), true, `${key} should be hidden`)
  }
  assert.equal(HIDDEN_SETTINGS_SECTIONS.size, 11)
})

test('Settings.vue wires isSettingsSectionHidden into visibility and navigation guards', () => {
  const source = readFileSync(new URL('../views/settings/Settings.vue', import.meta.url), 'utf8')
  assert.ok(source.includes('isSettingsSectionHidden'), 'Settings.vue must import and check isSettingsSectionHidden')
})
