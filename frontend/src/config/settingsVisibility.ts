/**
 * 设置侧边栏显隐控制清单（集中管理，避免改动上游路由/权限定义）。
 * 如需恢复某一项，仅需将其 key 从集合中移除即可。
 */
export const HIDDEN_SETTINGS_SECTIONS: ReadonlySet<string> = new Set([
  // 账户
  'assistant',
  'mymemory',
  'envvars',
  'credentialvault',
  // 空间
  'memory',
  // 模型（上游商业云接入壳）
  'weknoracloud',
  // 发布集成
  'integration-embed',
  'integration-cli',
  'integration-chrome',
  'integration-claw',
  // 数据与扩展
  'sandbox',
])

export function isSettingsSectionHidden(key: string): boolean {
  return HIDDEN_SETTINGS_SECTIONS.has(key)
}
