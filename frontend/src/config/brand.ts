// AC-15 品牌定制（SPEC-WB-04）：界面品牌统一配置。
// 所有用户可见的产品名都应该从这里取值或引用对应 i18n key；
// 上游功能名（WeKnora Cloud / CLI / Skill / REST API）是外部生态标识，
// 不属于品牌露出，保留原文以免用户找不到对应产品文档。

export const BRAND = {
  /** 产品名（界面主品牌） */
  name: '企业知识助手',
  /** 知识库产品名 */
  knowledgeBase: '企业知识库',
  /** 页面标题 */
  pageTitle: '企业知识助手',
  /** 简短描述 */
  description: '制造业企业知识库，面向制度流程与质量体系文件的智能问答助手。',
} as const

export default BRAND
