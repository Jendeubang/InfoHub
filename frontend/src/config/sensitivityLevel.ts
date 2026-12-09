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
    label: 'S0 公开 (PUBLIC)',
    description: '公开非敏感内容；云通道解锁且开关开启时可路由至云端模型',
    theme: 'success',
    localOnly: false,
  },
  {
    value: 'INTERNAL',
    code: 'S1',
    label: 'S1 内部 (INTERNAL)',
    description: '一般内部资料；云通道解锁且策略允许时可路由至云端模型',
    theme: 'primary',
    localOnly: false,
  },
  {
    value: 'SENSITIVE',
    code: 'S2',
    label: 'S2 敏感 (SENSITIVE)',
    description: '财务/人事/质量/合同等敏感数据；永久强制本地推理，禁止出域',
    theme: 'warning',
    localOnly: true,
  },
  {
    value: 'RESTRICTED',
    code: 'S3',
    label: 'S3 受控 (RESTRICTED)',
    description: '核心受控/未标密默认级别（Fail-Closed）；永久强制本地推理，禁止出域',
    theme: 'danger',
    localOnly: true,
  },
]

export const CLOUD_ELIGIBLE_LEVELS = SENSITIVITY_LEVELS.filter(item => !item.localOnly)

export function getSensitivityMeta(level?: string): SensitivityLevelMeta {
  return SENSITIVITY_LEVELS.find(item => item.value === level) ?? SENSITIVITY_LEVELS[3]
}
