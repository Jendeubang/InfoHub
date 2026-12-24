// 企业扩展管理台页面的侧边栏 AI 副驾驶上下文与专属快捷问题配置（纯增量单一真相源）

export type ExtensionAssistantPageId =
  | 'doc_governance'
  | 'hybrid_routing'
  | 'chat_capture'
  | 'wecom_workspace'
  | 'observability'
  | 'audit_console'

export interface ExtensionAssistantPageMeta {
  title: string
  description: string
  sections: Record<string, string>
  starters: string[]
}

export const EXTENSION_ASSISTANT_PAGES: Record<ExtensionAssistantPageId, ExtensionAssistantPageMeta> = {
  doc_governance: {
    title: '文档治理',
    description: '我已感知你当前在「文档治理」页面，可帮你解答受控文档审批流、部门/白名单授权及版本作废规则。',
    sections: {
      ledger: '文档台账',
      auth: '部门授权',
      'folder-approvals': '文件夹审核',
      simulator: '权限透视镜',
      'page-acl': '页面权限配置',
    },
    starters: [
      '受控文档如何从草稿审批发布生效？旧版本会自动作废吗？',
      '部门可见、全员可见和个人白名单授权有什么区别？',
      '临近有效期的受控文件如何预警并触发修订？',
    ],
  },
  hybrid_routing: {
    title: '混合部署',
    description: '我已感知你当前在「混合部署」页面，可帮你解释四级数据密级、涉密本地向量锁与云端出域门禁。',
    sections: {
      policy: '全局路由策略',
      kb: '知识库敏感级别',
      dept: '部门敏感基线',
    },
    starters: [
      '公开、内部普通、内部敏感、核心机密四级密级有什么区别？',
      '为什么升级为「内部敏感 / 核心机密」前必须先绑定本地向量模型？',
      '如何确认涉密问答 100% 走了本地 Ollama 而没有发往云端？',
    ],
  },
  chat_capture: {
    title: '群聊知识沉淀',
    description: '我已感知你当前在「群聊知识沉淀」页面，可帮你配置免审核日/周/月分层归档与语音转写沉淀。',
    sections: {
      archives: '日/周/月自动归档',
      candidates: '候选采集与审核',
      configs: '群沉淀策略配置',
    },
    starters: [
      '如何配置群聊免审核自动沉淀并维护日/周/月唯一归档文档？',
      '群聊沉淀后，怎么向机器人提问「近一周或近一个月群里发生了什么」？',
      '群聊语音消息是怎么通过本地 ASR 转写并自动过滤水聊的？',
    ],
  },
  wecom_workspace: {
    title: '企微会议与微盘',
    description: '我已感知你当前在「企微会议与微盘」页面，可帮你排查会议智能纪要提取、微盘递归同步与解析自愈。',
    sections: {
      configs: '同步策略配置',
      items: '同步台账记录',
    },
    starters: [
      '企微会议开会时需要开启什么选项才能自动沉淀纪要和待办？',
      '微盘同步支持哪些文件格式？源文件更新后会自动覆盖吗？',
      '如果同步台账里的文档显示解析失败，如何自动自愈或重试？',
    ],
  },
  observability: {
    title: '系统监控',
    description: '我已感知你当前在「系统监控」页面，可帮你解读问答耗时瓶颈、Token 用量与估算成本。',
    sections: {
      overview: '监控总览',
      trace_detail: '问答链路详情',
    },
    starters: [
      '系统监控里的输入/输出 Token 和估算成本是怎么计算的？',
      '单次问答耗时偏长时，怎么通过完整处理链路定位瓶颈阶段？',
      '如何排查某条问答链路中用户提问与 AI 回复是否命中预期知识库？',
    ],
  },
  audit_console: {
    title: '日志审计',
    description: '我已感知你当前在「日志审计」页面，可帮你说明三权分立边界、双人复核高危导出工单与审计溯源。',
    sections: {
      logs: '审计日志明细',
      approvals: '双人复核审批',
    },
    starters: [
      '高危审计日志导出的「双人复核」审批工单流程怎么操作？',
      '系统管理员和独立审计员在三权分立下各自有什么权限边界？',
      '外部系统通过 Open API 调用知识库时会在审计日志留下哪些记录？',
    ],
  },
}

export function getExtensionAssistantPage(page?: string): ExtensionAssistantPageMeta | null {
  if (!page) return null
  return (EXTENSION_ASSISTANT_PAGES as Record<string, ExtensionAssistantPageMeta>)[page] || null
}
