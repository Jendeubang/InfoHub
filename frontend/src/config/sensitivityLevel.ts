// 敏感级别单一真相源（Stage 2 混合部署）：
// API 与数据库一律使用英文枚举 PUBLIC / INTERNAL / SENSITIVE / RESTRICTED；
// S0~S3 仅用于界面简称展示，与可见性（public/dept/whitelist）严格正交。

export type SensitivityLevel = 'PUBLIC' | 'INTERNAL' | 'SENSITIVE' | 'RESTRICTED'

export interface SensitivityLevelMeta {
  value: SensitivityLevel
  code: 'S0' | 'S1' | 'S2' | 'S3'
  label: string
  description: string
  theme: 'success' | 'primary' | 'warning' | 'danger'
  localOnly: boolean
}

export const SENSITIVITY_LEVELS: SensitivityLevelMeta[] = [
  {
    value: 'PUBLIC',
    code: 'S0',
    label: '公开 · 可用云端AI',
    description: '对外公开资料；允许调用云端大模型，响应快、效果好',
    theme: 'success',
    localOnly: false,
  },
  {
    value: 'INTERNAL',
    code: 'S1',
    label: '内部普通 · 可用云端AI',
    description: '企业日常内部资料（如普通群聊、一般通知）；云开关开启时可用云端大模型',
    theme: 'primary',
    localOnly: false,
  },
  {
    value: 'SENSITIVE',
    code: 'S2',
    label: '内部敏感 · 仅限本地AI',
    description: '财务/人事/合同/工艺等敏感资料；强制仅用内网本地模型，绝不发往云端',
    theme: 'warning',
    localOnly: true,
  },
  {
    value: 'RESTRICTED',
    code: 'S3',
    label: '核心机密 · 仅限本地AI',
    description: '最高保护级别（未标密知识库默认兜底）；强制仅用内网本地模型，绝不出企业内网',
    theme: 'danger',
    localOnly: true,
  },
]

export const CLOUD_ELIGIBLE_LEVELS = SENSITIVITY_LEVELS.filter(item => !item.localOnly)

export function getSensitivityMeta(level?: string): SensitivityLevelMeta {
  return SENSITIVITY_LEVELS.find(item => item.value === level) ?? SENSITIVITY_LEVELS[3]
}
