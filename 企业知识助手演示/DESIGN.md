# 企业知识助手 · 项目演示设计

## 需求对齐

- 主题：企业知识助手（制造业企业知识库，WeKnora v0.9.0 二次开发）
- 目标：向客户 / 领导演示项目成果，说明“是什么、解决什么、做到什么程度、下一步”
- 受众：客户决策者、公司领导（非技术为主，兼顾技术可信度）
- 页数：12 页
- 风格：科技未来（Tech）—— 深色底、窄体大字、冷蓝光晕，与已定制的产品界面品牌一致

## 全局视觉约定

### ① 画布与安全区
- 画布 1280×720，padding 60px，内容区 1160×600（y 60–660）
- 页眉 y 60–110，标题 y 110–190，正文 y 190–640，页脚 y=670
- 封面 / 封底 / 高潮页允许全出血

### ② 配色方案（科技未来 · 深色冲击）
- 主色 accent：`#63A7D4`
- 底色 bg：`#0B1521`（深空蓝）
- 文字：一级 `#FFFFFF`、二级 `#A9CFE7`、正文 `#E7E8E9`、辅助 `#C9CCCE`
- 卡片底 surface：`#232C37`；分隔线 line：`#60676F`
- 强调色：青绿 `#2DD4BF`（关键数字 / 核心标注）
- 深色区块 deep_bg：`#0B1521`，深底文字 `#FFFFFF`
- 图表系列色：`#24428F` `#3A5CBC` `#63A7D4` `#8FBCE4` `#E3F1F8` `#13263B`
- 色彩面积：主色 ≤60%，辅色 ≤30%，强调色 ≤10%

### ③ 字体系统
- 中文标题：思源黑体 Bold（若不可用回落 微软雅黑 Bold）
- 中文正文：思源黑体 Regular（回落 微软雅黑）
- 西文 / 数字：Barlow Condensed（标题与巨型数字），正文西文随中文字体
- 字号阶梯：封面主标题 88px / 章节大字 64px / 巨型数字 96px / 页面主标题 36px / 卡片小标 24px / 正文 18–20px / 标签 16px / 脚注 14px

### ④ 视觉母题
- 主标题下方 1px 贯通细线（仅主标题一处，x 60→1220）
- 页脚左下固定「企业知识助手」小字，右下页码
- 章节编号用 Barlow Condensed 大字，青绿色

### ⑤ 配图清单
- `logo.png`：用户提供的品牌头像（1080×1067 裁剪为 256×256），用于封面右下角、封底
- 其余页面用 SVG 矢量图形（流程链、层级、架构、图表），不使用生成图片

## 逐页设计

### P01 封面 · hero / peak
- title：企业知识助手
- layout：大字报式（深色满底 + 超大标题 + 右下角 logo）
- visual：右下角 logo.png（96×96），背景用 SVG 细线知识网络
- density：字数约 40 / 图片 1 张 / 留白约 55%
- anti_pattern：禁止浅灰底 + 中等标题；禁止堆功能点
- description：主标题「企业知识助手」88px，副标「制造业企业知识库 · 让每一份知识都有出处」，底部一行「基于 Tencent/WeKnora v0.9.0 二次开发」

### P02 目录 · supporting / valley
- title：目录
- layout：经典纵排
- visual：四个章节编号 + 名称 + 页码，1px 行分隔线
- density：字数约 60 / 图片 0 / 留白约 50%
- anti_pattern：禁止章节简述；禁止卡片容器
- description：01 项目背景与目标 / 02 核心能力 / 03 技术与验证 / 04 部署与下一步

### P03 行业痛点 · supporting / valley
- title：制造业知识管理的三个现实
- layout：三栏非均分（5:3:2）
- visual：主栏「查不到」大字 + 两个副栏「不敢用」「管不住」
- density：字数约 180 / 图片 0 / 留白约 30%
- anti_pattern：禁止等宽三栏；禁止空泛形容词
- description：查不到（知识散落在文件柜 / 群聊 / 个人电脑）；不敢用（答案没有出处，新人不敢照做）；管不住（旧版作废但还在传，谁看过哪版说不清）

### P04 方案总览 · hero / peak
- title：一个入口，三种确定性
- layout：左标题色块 + 右内容（m）
- visual：右侧三层列表：有出处 / 有版本 / 有权限
- density：字数约 160 / 图片 0 / 留白约 30%
- anti_pattern：禁止三等分卡片；禁止把主张拆成并列小卡
- description：定位一句话「企微里 30 秒拿到带文件编号与生效版本的答案」；三种确定性分别是引用可追溯、版本零容忍、三级权限

### P05 核心能力：企微问答 · supporting / valley
- title：在企微里问，30 秒拿到答案
- layout：流程链（g）
- visual：SVG 流程「提问 → 意图识别 → 检索判断 → 生成引用答案 → IM 回复」，5 个节点横向箭头连接
- density：字数约 150 / 图片 0 / 留白约 25%
- anti_pattern：禁止等宽卡片横排；禁止把流程画成并列
- description：主入口是企微智能机器人长连接；支持文字 / 图片 / 单聊语音；问候闲聊直接答，知识问题走 RAG

### P06 核心能力：引用可追溯 · supporting / valley
- title：每个答案都能点开原文
- layout：左图右文（6:4）
- visual：左侧 SVG 示意「答案 + 来源标签 → 原文抽屉 + 高亮」，右侧文字三层
- density：字数约 170 / 图片 0 / 留白约 25%
- anti_pattern：禁止 50:50 对半；禁止只说“可追溯”不给机制
- description：答案带 `<kb doc=编号 版本 生效日>`；Web 端点引用打开原文抽屉并高亮到对应 chunk；模型没把握时零引用兜底，不编造

### P07 核心能力：文档生命周期 · supporting / valley
- title：受控文件，从草稿到发布全程可管
- layout：流程链（g）
- visual：SVG 状态机「draft → in_review → published → superseded / expired → archived」
- density：字数约 160 / 图片 0 / 留白约 25%
- anti_pattern：禁止罗列状态不画流转；禁止等宽卡片
- description：上传自动生成 draft 台账并解析归口部门；审核发布；批准新版自动把旧版置 superseded；只有 published 且在有效期内可被召回

### P08 核心能力：权限与版本 · supporting / valley
- title：三级权限 + 版本零容忍
- layout：对比式（h）
- visual：左「可见性 public / dept / whitelist」，右「版本 A/0 作废 vs A/1 现行」，中间竖线
- density：字数约 170 / 图片 0 / 留白约 25%
- anti_pattern：禁止两区高度不对等；禁止无数据的“更安全”
- description：可见性三档 + 部门树递归授权 + 白名单；A/0 与 A/1 阈值对比（统一 0.10mm vs 分级 0.05/0.10mm），旧版禁止作为判定依据

### P09 核心能力：图片与会议纪要 · supporting / valley
- title：图片表格和会议纪要也能进知识库
- layout：左标题色块 + 右内容（m）
- visual：右侧两条能力链：图片 → 像素哈希 → 受控编号 → OCR chunk；纪要 → 上传 → 审核 → 问答
- density：字数约 180 / 图片 0 / 留白约 25%
- anti_pattern：禁止并列四卡；禁止只列格式不写机制
- description：19 行材料参数表 OCR 准确转录；同图多次上传按像素内容去重；腾讯会议纪要手动导入全链路已实测通过

### P10 技术架构 · supporting / valley
- title：只加不改的插件化架构
- layout：层级 / 分层架构（j）
- visual：SVG 四层架构图：接入层 / 业务层 / 扩展层 / 基础设施层，标注 2 个装饰器 + 5 个 hook + 3 个路由注册
- density：字数约 180 / 图片 0 / 留白约 20%
- anti_pattern：禁止把架构画成并列卡片；禁止文字穿线
- description：ADR-006 只加不改；所有二次开发在 internal/extension 与 frontend/src/extensions；上游只在 container/router 约 10 处接线，季度 rebase 冲突面小

### P11 验证结果 · hero / peak
- title：124 题评测，全部通过
- layout：巨型数字 + 洞察（a）
- visual：左侧巨型数字「124/124」96px 青绿色，右侧 8 维度分布小表
- density：字数约 130 / 图片 0 / 留白约 30%
- anti_pattern：禁止把数字塞进卡片角落；禁止等宽卡片横排
- description：8 个维度：正常检索 30 / 反例 30 / 版本 12 / 跨文档 12 / 术语 12 / 图片 12 / 会议纪要 8 / 数字边界 8；首轮 118/124，修正标准后 124/124

### P12 结尾 · ending / peak
- title：下一步
- layout：收束金句 + 落款（b）
- visual：底部 logo.png 64×64，中央大字金句
- density：字数约 80 / 图片 1 张 / 留白约 55%
- anti_pattern：禁止只写“谢谢”；禁止堆联系人表格
- description：金句「让每一份知识都有出处，让每一次回答都可追溯」；下方两行：当前测试阶段（云端模型 + 假文档）→ 生产目标（私有 vLLM + 合规签字 + 200 份真实文件）
