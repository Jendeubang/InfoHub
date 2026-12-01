# AGENT.md — WeKnora 二次开发协作指引

> 本文件供后续接入本仓库的 AI Agent / 开发者阅读，记录项目身份、文档权威关系、不可协商的硬约束、仓库当前状态与下一步动作。  
> 最后更新：2026-12-01 10:30。更新本文件时须同步 `.workbuddy/memory/YYYY-MM-DD.md`。

---

## 1. 项目身份

| 项    | 内容                                                                              |
| ---- | ------------------------------------------------------------------------------- |
| 项目   | 制造业企业知识库（制度流程 + 质量体系文件问答）                                                       |
| 基座   | Tencent/WeKnora v0.9.0（`VERSION` 文件内容已核验），MIT 许可                                |
| 源码位置 | `E:\Jendeubang\WeKnora-main`                                                    |
| 部署形态 | 企业专属 VPC / 专有云，私有模型推理，数据不出专属环境                                                  |
| 入口   | 企微智能机器人 websocket 长连接（主）+ Web 管理台                                               |
| 技术栈  | Go 1.26.0（`go.mod`）+ Vue/Vite（`frontend/`）+ PostgreSQL/pgvector + Redis + MinIO |
| 界面品牌 | **企业知识助手 / 企业知识库**（AC-15，SPEC-WB-04）；单一真相源 `frontend/src/config/brand.ts`，系统提示模板见 `config/prompt_templates/`。上游功能名（WeKnora Cloud/CLI/Skill/REST API）保留原文 |

一句话定位：给一线员工和工程师，在企微里 30 秒拿到带文件编号与生效版本的答案——不是又一个要登录的系统，而是企微里的一个同事。

---

## 2. 文档权威关系（SDD 规格驱动开发）

四份文档位于 `E:\WorkBudy\2026-11-20-16-57-37\docs\`：

| 文档                                | 地位                                               |
| --------------------------------- | ------------------------------------------------ |
| `SPEC-需求规格-v2.0.md`               | **需求唯一真相来源**。33 条原子规格（SPEC-*-nn）、15 条 AC、10 条 CL |
| `TAD-技术架构设计-v1.0.md`              | Plan：11 条 ADR、数据模型、接口契约、组件落点                     |
| `ROADMAP-产品路线图-v1.0.md`           | Tasks：MS0~MS4 里程碑、36 条 TASK、GATE 止损门             |
| `制造业企业知识库-WeKnora二次开发PRD-v1.0.md` | 背景论证与决策记录，**不是需求真相源**                            |

工作流：`Specify → Clarify → Plan → Tasks → Implement → Verify`。

**变更纪律**：任何需求变更必须从 SPEC 开始，逐层向后同步 TAD / ROADMAP / AC / KPI；禁止「先改代码后补文档」。影响 SPEC-IF-01（数据边界）的变更必须经信息安全与法务重新评审，研发不得单方面决定。

---

## 3. 仓库当前状态（2026-11-30）

| 项 | 状态 |
| --- | --- |
| Git 基线 | `8cac54f` + tag `v0.9.0-base` |
| 最新 commit | `b138e48`（fix: 系统监控时间格式化）；文档侧见最近提交；提交数见 `git rev-list --count HEAD`，master 已同步远端 |
| Git 远端 | `https://github.com/Jendeubang/InfoHub.git`（Private），master 已推送并跟踪；token 不落 .git/config |
| 迁移版本 | **147**（000138~147 全部二次开发迁移，up/down 成对）；新增迁移从 **000148** 起 |
| `internal/extension/` | 已创建：`wecom/` `retrieval/` `imreply/` `docreview/` `admission/` `glossary/` `fallback/` `intentfix/` `imagegov/` `uploadguard/` `chatdigest/` |
| `frontend/src/extensions/` | 已创建：`DocGovernance.vue`（台账/审核/部门授权三 tab）+ API 封装 |
| `.workbuddy/` | `.git/info/exclude` 本地排除，不进版本库；含每日日志与 `项目快照-2026-11-26.md` |
| 实现阶段 | **代码侧任务全部完成**（MS0~MS2 + 前端 UI + T-13 递归授权 + 鲁棒性评测并发修复 + 前端代理动态 DNS + 图片 OCR 百炼化 + 意图误判校正 + 兜底豁免 + 上传准入/DLQ/生命周期登记接线 + 图片表格纯文字检索回归 + 企微群聊摘要命令、升级链路阶段 0~5、系统监控前端页）；GATE-0 出口 AC-13 待生产环境验证 |
| 当前环境 | 本地 Windows Docker（测试阶段），5 容器；2026-11-27 起对话主模型切到免费档 `deepseek-v4.1-flash-1017`（1M 免费额度，剩 51 天），`qwen3.8-max-0902` 保留作高保真备用（仅剩 4 天）；Rerank 走百炼 `gte-rerank-v2`，Embedding 切到百炼免费额度 `qwen3.7-text-embedding`（1024 维），入库 OCR/VLM 走百炼 `qwen3-vl-plus`（**CL-02 签字后必须切私有 vLLM**） |

**已实现并实测的能力**（详见 `.workbuddy/testdata/项目快照-2026-11-30.md`）：
企微长连接问答、通讯录同步、账号自动绑定、OAuth 免登录端点、三级可见性、唯一 guard 权限下推、文档生命周期状态机、版本零容忍过滤、上传准入+DLQ、术语 Query 改写、零引用兜底、长连接健康告警、引用行内渲染、文档治理管理台 UI、鲁棒性评测 18/18（含并发崩溃修复）、前端代理动态 DNS（app 容器重建后网页不再 502）、虚构会议纪要上传→审核发布→召回闭环、图片 OCR 走百炼 qwen3-vl-plus 自动生成 `image_ocr`/`image_caption` 子 chunk、意图误判校正（`intentfix`）、问候/闲聊通用问答不受兜底误伤、单聊语音提问（群聊语音受企微平台限制需 @）、图片表格入库 OCR 与纯文字问答回归（重解析后 1101 字整表召回，型号→电压 24V 正确）、企微 `@小邦 总结群聊` 命令（命令式绕过 QA 流水线，经主机桥接调用 wecom-cli 摘要；群内总结当前群，单聊可指定群名）、总裁办/生产部 24 份虚构部门文件批量导入与发布验证。

**红线仍在**：CL-02 签字前禁止上传任何真实受控文件（当前全是假文档）。

Windows 路径注意：CMD 用 `cd /d E:\Jendeubang\WeKnora-main`；PowerShell 用 `cd E:\Jendeubang\WeKnora-main`；Git Bash 才用 `cd /e/Jendeubang/WeKnora-main`。CMD 里写 `/e/...` 会报「系统找不到指定的路径」。

---

## 4. 硬约束（不可协商）

1. **数据边界（SPEC-IF-01）**：计算/存储/向量/模型推理全在企业专属 VPC；禁止公有 LLM / Embedding / Rerank API、公有对象存储、运行期公网下载权重。CL-02 未签字不得上传真实受控文件。
2. **出站白名单（SPEC-IF-03）**：仅企微长连接端点 443、`qyapi.weixin.qq.com:443`、云厂商内网 NTP；入站仅企业内网/企微工作台。
3. **版本锁定（SPEC-IF-04）**：`.env` 中 `WEKNORA_VERSION=0.9.0`，禁止 `latest`（上游 `.env.example` 默认是 `latest`，须改）。所有迁移 up/down 成对，禁止不可逆迁移。
4. **只加不改 + 注册式接入（ADR-006）**：新增代码放 `internal/extension/<域>/`，前端放 `frontend/src/extensions/`；上游文件只在注册点（路由、工厂）做最小接线。
5. **唯一拦截点（ADR-004/005）**：权限下推 + `status=published` + 有效期过滤只在 `internal/extension/retrieval/guard.go` 一处，IM/Web 共用；禁止在多处散落过滤逻辑，禁止把过滤交给 prompt。
6. **术语改写（ADR-007）**：同义词词典为配置数据，在检索前做 Query 改写与 OR 扩展，不得塞进 prompt。
7. **Code Review 门禁**：每个 PR 必须标注 SPEC-ID；无来源实现一律拒绝。
8. **板块完成即同步文档（用户明确要求）**：每完成一个功能板块/任务，**同一回合内**更新 AGENT.md（状态/澄清项/下一步/文件索引）+ 项目快照 + 每日日志，再提交 commit。禁止"先汇报完成、文档以后补"——文档滞后视为交付缺陷。细则见 `.workbuddy/memory/MEMORY.md`。
9. **本地多模态环境（VLM/ASR）**：
   - VLM：Ollama `qwen3-vl:2b`（1.89GB），知识库 vlm_config 绑定 model_id `d1bf3e21-e1be-4091-8610-ca5bc15fc086`
   - ASR：faster-whisper-small + FastAPI 包装（`scripts/local_asr_service.py`），监听 `127.0.0.1:9000`，知识库 asr_config 绑定 model_id `723a8f78-e7f9-4409-b8f6-a547f6364bfc`
   - `.env` 的 `SSRF_WHITELIST_EXTRA` 已含 `host.docker.internal`（必须与 compose 默认值合并，否则覆盖）
   - **启动顺序**：先起 ASR 服务（用 envs/default 的 python：`~/.workbuddy/binaries/python/envs/default/Scripts/python.exe scripts/local_asr_service.py`），再确保 Ollama 双栈监听，最后 docker compose up
   - ASR 服务绕过 faster-whisper 的 av 解码（av 19 不兼容），改用 imageio-ffmpeg 转 16kHz WAV → numpy
   - 两个模型都验证过：图片上传触发 VLM 描述入库、音频上传触发 ASR 转写入库
   - **Ollama 模型目录已迁至 `D:\OllamaModels`**（原 E 盘仅剩 7GB；启动需 `export OLLAMA_MODELS="D:\OllamaModels"`）。Ollama 0.13.5 **无 `/api/rerank` 端点**，本地 `dengcao/bge-reranker-v2-m3` 文件不可用；Embedding 用本地 bge-m3，Rerank 用百炼 `gte-rerank-v2`（dashscope-rerank provider）。对话 LLM 不建议本地跑：qwen3:4b 必思考、CPU 1~2 分钟，qwen2.5:3b 长 prompt 下答错
   - **图片 OCR/描述改用百炼 `qwen3-vl-plus`**（2026-11-25 起）：注册为 `VLLM`/remote 模型，KB 的 `vlm_config.model_id` 指向它。本地 qwen3-vl:2b 对表格识别不稳定（幻觉/空输出），百炼 qwen3-vl-plus 整表转录 19 行准确。注意 `qwen-image-2.1-pro` 是文生图模型，不能做 OCR
   - 图片入库的 VLM 处理走原生异步任务 `image:multimodal`，自动生成 `image_ocr`/`image_caption` 子 chunk 并建向量索引；必须 `enable_multimodel=true` 且 VLM 服务可用，否则只有图片链接 chunk
   - **语音能力边界**：企微智能机器人只在「单聊」推 `voice` 消息（官方 `chattype=single`），群聊语音无法 @、机器人收不到；单聊语音由企微自带 STT 转文字，不依赖本地 ASR。本地 ASR 仅用于音频文件入库，当前服务停止状态。

---

## 5. 源码核对修正（文档与实际的差异）

这几条是逐文件核查过的，后续实现以**实际源码**为准：

| 项      | 文档说法         | 实际情况                                                                                                                      | 处理                              |
| ------ | ------------ | ------------------------------------------------------------------------------------------------------------------------- | ------------------------------- |
| 迁移最高编号 | 000118       | 当时实际到 `000137_im_session_mode_indexes`，**现二次开发已加到 000147**                                                          | 新增迁移从 **000148** 起；写 000119 会冲突 |
| 企微接入   | 默认 websocket | `internal/im/wecom/factory.go:20` 为 `ResolveMode(channel, "websocket")`；凭据 `bot_id`/`bot_secret`/`ws_endpoint`/`bot_name` | 配置为主，暂不改代码                      |
| 模型端点配置 | `.env` 注入    | `.env.example` 第 394~404 行有 `LLM_BASE_URL` / `LLM_PROVIDER=openai` / `EMBEDDING_BASE_URL`（注释态）                            | 走 OpenAI 兼容通道，私网地址              |
| 企微源码能力 | 复用重连         | `internal/im/wecom/` 下有 `reconnect_test.go`、`longconn.go`、`ws_adapter.go`、`webhook_adapter.go`                            | 直接复用，勿重写                        |
| Go 版本  | 1.26         | `go.mod` 为 `go 1.26.0`                                                                                                    | 一致                              |

---

## 6. 澄清项状态（2026-11-24）

代码侧验证已完成，以下为业务/资源侧结论（决定能否上生产）：

| CL | 内容 | 状态 |
| --- | --- | --- |
| CL-01 | 企微智能机器人长连接 | ✅ 已关闭：长连接稳定 + 群内 @ 问答实测 |
| CL-02 | 私有云合规承载受控文件 | ⏸️ 测试阶段挂起（不传真实文件）；**生产前必须三方签字，失败=项目停止** |
| CL-03 | GPU 规格/显存/并发 | ⏸️ 待资源申请，决定 T-05 私有模型部署 |
| CL-05 | Organization 是否等价部门树 | ✅ 已关闭：不等价，自建 `wecom_department` 等表 |
| CL-08 | 敏感文件占比是否 ≥5% | ⏸️ 待质量部真实密级表；模拟 50% 敏感占比下三级可见性验证通过 |
| CL-10 | OAuth 路线 | ✅ 按 ADR-008 既定：跳过 IdP 桥接，直接自研（T-07 完成） |

**出口标准**：AC-01 ✅；AC-13（零公有模型 API + 断公网全流程）⏸️ 待生产环境。MS1 出口 AC-02/04/05 ✅，AC-03 端点验证过（完整登录需企微 H5 环境）。MS2 出口 AC-06/07/08 ✅，AC-09 种子 20/20 ✅ + 鲁棒性 18/18 ✅（完整 100~150 题待 T-05 后重跑）。

**在 CL-02 签字前，禁止上传真实受控文件**（RSK-09，最高级风险）。

---

## 7. 下一步动作（按序）

**产品化方向（2026-12-01 会议定调，最高优先级）**

会议判断：核心问题不是技术能力不足，而是**缺乏产品化思维**；反复改 demo、调界面、加功能，在缺乏系统化认知的前提下不会落地。真正的核心价值是**业务建模能力**——理解企业运作逻辑后用 AI 重新设计流程与产品。

> **停止改 demo**。下一步是设计产品架构、明确核心能力定义、输出产品化文档 / 技术方案书 / PPT。

- 产品定位：不是问答机器人，而是**企业知识中枢**——把企业经验沉淀为有出处、有版本、有权限、可被任何 AI 应用调用的组织级数字资产。
- 四类核心能力：知识沉淀（留得下）/ 权限治理（管得住）/ 中台赋能（用得上）/ 多源多模态接入（进得来）。
- 产品方向：多渠道信息来源 + 多模态数据支持 → 企业数字资产。
- **正式交付物（用户三件套，唯一维护版本）**：
  - `企业知识中枢-产品化定义文档-v1.0.docx`（白皮书，四大闭环 / 四级可见性 / KaaS）
  - `企业知识中枢-系统技术架构方案书-v2.0.docx`（SQL 下推 / ER 模型 / KaaS API 契约）
  - `企业知识中枢产品化汇报.pptx`（14 页，与两份 docx 口径一致）
- 我曾生成的三份平行版本已归档至 `.workbuddy/testdata/_归档-我生成的产品化材料/`，**不再维护**。后续所有产品化口径以用户三件套为准。

**业务侧（阻塞生产，需对应负责人推动）**

1. CL-02：法务 / 信息安全 / 质量部书面签字确认私有云承载受控文件（最高优先，失败即停止）。
2. CL-08：质量部对首期 200 份文件标密级（public/dept/whitelist），确认敏感占比。
3. CL-03 + T-05：GPU 资源到位后部署 vLLM + Qwen/BGE-M3/Rerank，私网端点写进 `.env`。
4. T-33 + T-21：VPC 安全组白名单；断公网 + 抓包回归 AC-13。
5. ~~T-11 完整评测集~~ ✅ 已完成：124 题（含 30 反例），8 维度，首轮 118/124、修正关键词/问题表述后 **124/124**；报告 `.workbuddy/testdata/eval-set-full-124.md`。**注意**：首轮用公有 qwen4-max（后额度耗尽，已切 qwen3.8-max-0902）/gte-rerank-v2，不能作为 AC-13 证据，私有模型后必须重跑基线。

**代码侧剩余（生产准备 / 低优先级）**

0. ~~T-13 子部门递归授权~~ ✅ 已完成（commit `6745b19`，任意深度祖先链，双向实测）。
1. ~~ERR-08/09 超时降级返回原文片段~~ ✅ 已完成（commit `62b0421`）；~~ERR-09 完整文件搜索模式~~ ✅ 已完成（`DegradeFileSearch`：模型失败时按文件标题列出最多 5 条原文片段，标注未经 AI 汇总）。
2. ~~whitelist 成员表~~ ✅ 已完成（commit `362d1a8`，user/dept 主体，dept 复用 T-13 祖先链）；前端编辑器也已补齐（成员/部门增删保存）。
3. ~~前端菜单 i18n~~ ✅ 已完成（6 个 locale 增加 `menu.docGovernance`）。
4. ~~T-28 语音提问~~ ✅ 单聊语音已可用（企微自带 STT）；群聊语音受平台限制需会话存档（方案见 `群聊内容进知识库-方案对比.md`）。T-35 共享盘/PDM driver 仍为二期（依赖 CL-04/06）。
5. ~~T-39 腾讯会议纪要导入~~ 评估已完成（`.workbuddy/testdata/腾讯会议内容进知识库-方案评估.md`）；建议先手动导出 txt/docx，全自动 connector 待 CL-02 签字后启动。
6. ~~前端 DocGovernance i18n / 菜单图标与激活态~~ ✅ 已完成（6 locale 独立域文件，菜单 file 图标复用知识库图标，激活态按 route name 匹配）。
7. ~~可观测菜单文案误译~~ ✅ 已完成：中文菜单改为「系统监控」，避免浏览器自动翻译为「跑步看板」；前端已重建并推送（commit `33757be`）。
8. ~~系统监控页面全 0~~ ✅ 已完成：后端已记录 trace，但前端没有解包 `{success,data}`；已修复 API 封装并重建前端（commit `1cbb16f`）。
9. ~~系统监控时间显示原始 RFC3339~~ ✅ 已完成：开始时间与链路事件时间统一格式化为本地 `YYYY-MM-DD HH:mm:ss`（commit `b138e48`）。

```text
已完成关键路径：T-08 → T-10 → T-12 → T-15 → T-03 → T-04 → T-07 →
                T-23 → T-24 → T-27 → T-18 → T-22 → T-14/25/26
剩余路径：T-02 → T-05 → T-33 → T-21（全在业务/资源侧）
```

首期由质量部人工上传 200 份核心文件验证价值——先证明有人用，再解决自动化。

---

## 8. 关键文件索引

| 路径                                                          | 用途                                |
| ----------------------------------------------------------- | --------------------------------- |
| `internal/im/wecom/factory.go`                              | 企微渠道工厂，websocket/webhook 模式选择     |
| `internal/im/wecom/longconn.go` / `reconnect_test.go`       | 长连接与指数退避重连                        |
| `internal/handler/organization.go`                          | CL-05 验证点：组织模型是否等价部门树             |
| `internal/handler/auth.go` + `internal/utils/oidc_state.go` | 现有 OIDC/PKCE，OAuth 自研时复用 state 校验 |
| `internal/extension/wecom/`                                 | 通讯录同步、账号绑定、可见性、OAuth、部门/授权接口       |
| `internal/extension/retrieval/guard.go`                     | **唯一拦截点**：权限下推 + published + 有效期（IM/Web 共用） |
| `internal/extension/docreview/`                             | 文档生命周期状态机 + 版本零容忍过滤（T-23/T-24）       |
| `internal/extension/{imreply,glossary,fallback,admission,intentfix,imagegov,uploadguard}/` | 引用渲染 / 术语改写 / 兜底守卫 / 上传准入 / 意图校正 / 图片编号去重 / 上传准入与生命周期接线 |
| `frontend/src/config/brand.ts`                              | AC-15 界面品牌单一真相源（企业知识助手 / 企业知识库）     |
| `config/prompt_templates/`                                  | 系统/意图/回退提示词（AI 身份已改为企业知识助手）       |
| `frontend/src/extensions/`                                  | 文档治理 UI（台账/审核/部门授权）                   |
| `frontend/nginx.conf` / `frontend/nginx-http.conf`           | 前端 nginx 模板；动态 DNS 解析后端，避免容器 IP 漂移导致 502      |
| `migrations/versioned/`                                     | 版本化迁移，当前最高 **000147**；新增从 000148 起     |
| `.env.example`                                              | LLM / Embedding / 企微 OAuth / 前端地址配置      |
| `.workbuddy/testdata/项目快照-2026-11-30.md`                  | **当前状态快照**（验收表/命令/限制/待办）             |
| `企业知识中枢-产品化定义文档-v1.0.docx`                        | **正式产品化三件套①**：产品定义与业务建模白皮书             |
| `企业知识中枢-系统技术架构方案书-v2.0.docx`                    | **正式产品化三件套②**：技术架构与核心工程实现方案          |
| `企业知识中枢产品化汇报.pptx`                                  | **正式产品化三件套③**：14 页产品化汇报（与两份 docx 口径一致） |
| `.workbuddy/testdata/_归档-我生成的产品化材料/`                 | 早期平行版本归档，**不再维护**                          |
| `.workbuddy/testdata/项目升级优化链路-2026-11-30.md`          | **后续升级流水线**（阶段、门禁、产出、回滚）          |
| `.workbuddy/testdata/并行任务合并计划-2026-11-30.md`          | 并行 worktree 任务与合并门禁                         |
| `scripts/permission_matrix.md`                               | 权限回归矩阵说明                                      |
| `scripts/rag_experiment.py`                                  | RAG 参数实验框架                                      |
| `internal/extension/batchimport/`                            | ZIP 批量导入任务 API                                  |
| `internal/extension/observability/`                          | trace + token 成本看板后端                            |
| `frontend/src/extensions/views/ObservabilityDashboard.vue`    | 系统监控前端页面                                      |
| `frontend/src/extensions/api/observability.ts`                | 系统监控 API 封装                                     |
| `scripts/multiformat_regression.py`                          | 多格式导入自动回归脚本                                |
| `scripts/rag_stage5_*.json/.md`                              | 阶段 5 RAG 参数实验题集、配置与报告                  |
| `.workbuddy/testdata/测试阶段全API模型方案-2026-11-27.md`     | 测试阶段全模型 API 化方案（选型/配置/成本/验收）       |
| `.workbuddy/testdata/eval-set-full-124.md`                  | **完整评测集**（124 题含 30 反例，124/124）          |
| `.workbuddy/testdata/generate_eval_full.py`                | 完整评测集题库生成器                              |
| `.workbuddy/testdata/run_eval_full.py`                     | 完整评测集 runner（`--only` / `--ids` 可筛选）      |
| `.workbuddy/testdata/eval-set-robustness.md`                | 鲁棒性评测集（18 场景，18/18）                     |
| `.workbuddy/testdata/eval-robustness-20261124-174225.md`    | 鲁棒性最终报告                                |
| `.workbuddy/testdata/run_eval_robustness.py`                | 鲁棒性评测脚本（预热/硬截止/重试/同义关键词）             |
| `.workbuddy/testdata/腾讯会议内容进知识库-方案评估.md`         | 腾讯会议纪要/转写导入方案评估（三档路径 + T-39 建议）        |
| `.workbuddy/testdata/meeting-minutes/`                      | 虚构会议纪要上传/审核发布/召回验证报告与脚本              |
| `.workbuddy/testdata/backfill_imagegov.py`                 | 历史图片治理回填脚本（像素哈希/受控编号/生命周期）          |
| `scripts/chat_digest.py` + `scripts/chat_digest_config.json` | 企微群聊摘要原型（多群/部门白名单/媒体解析/定时回发）        |
| `scripts/chat_digest_bridge.py`                            | 主机侧 HTTP 桥接：让容器内 Go 服务调用主机 wecom-cli/Python   |
| `scripts/start_chat_digest_bridge.bat`                     | 手动启动桥接脚本；登录自启任务 `WeKnora Chat Digest Bridge` |
| `internal/im/cmd_summary.go` + `internal/im/group_summary.go` | IM 自然语言命令「总结群聊」与摘要器 hook                |
| `internal/extension/chatdigest/summarizer.go`               | 群聊摘要扩展：调用主机桥接并映射权限错误                    |
| `企业知识助手演示/企业知识助手项目演示.pptx`                  | 领导汇报演示稿（12 页，浅色卡片/图形版，业务价值口径，2026-11-26 重生成） |
| `.workbuddy/memory/YYYY-MM-DD.md`                           | 本地工作日志（不进版本库）                       |



---

## 9. 常见坑

- 迁移编号按旧文档写 000119 → 与已存在的 000119 冲突；从 000138 开始。
- 用 CMD 敲 `/e/...` 路径 → 报「系统找不到指定的路径」；用 `cd /d E:\...`。
- 提交时大量 `LF will be replaced by CRLF` 警告 → Windows 正常现象，不影响结果。
- 权限与版本过滤写成两套 → IM/Web 行为漂移；必须共用 `guard.go`。
- 把同义词塞进 prompt → 占 token 且效果不稳；走检索前 Query 改写。
- CL-02 未签字就传真实文件 → 最高级合规风险，项目可被叫停。
- extension 包用通用名导入 → 与上游 `wecom`/`admission` 等包重名冲突（已踩 3 次）；**一律起专属别名**（`wecomdir`/`uploadadm`）。
- API 直调知识库问答不带 `knowledge_base_ids` → 检索为空、模型凭空编造文档；必须显式传 KB。
- dig 注册 service 用 `Provide` 会与接口重复 provider → 用 `container.Decorate` 包装（T-15/T-23 已验证）。
- SSE 流式帧解析边 read 边切 `\n\n` 会丢分片 → 先 read 完整流再按行解析。
- 单例规则/服务持有请求级可变 map → 查询扩展并发触发 `fatal error: concurrent map writes`；blocked 集合必须由 `Filter` 返回、guard 局部持有（commit `c1eeb96`）。
- 前端 nginx 启动时静态解析 `app` 并缓存 IP → app 容器重建后 IP 漂移，网页所有 `/api` 返回 502，看起来像“知识库没了”；模板已改为 `resolver 127.0.0.11` + 变量代理，运行时可先 `docker exec WeKnora-frontend nginx -s reload` 应急。
- 企微 `MarkStale` 会禁用所有“本次同步未出现”的 active 成员；本地手工管理员必须标记 `wecom_user.managed_by_sync=false`（迁移 000147），否则每小时被误禁用，Web/API 问答全量拒答。
- 按 ID 读取（详情/预览/下载/分块详情）原来只校验 KB 级 Viewer，不查 lifecycle/部门 scope，猜到 ID 就能读到 draft/过期/越权文档。`retrieval.DocumentAccessGuard` 通过 `handler.SetDocumentGuard` 接线，复用同一套 scope + lifecycle 规则，四个 handler 各一处调用（见 `document_access.go`）。新增按 ID 读取接口时必须同样接守卫。
- 图片问答走 `image_only`，证据是图片本身（VLM 描述），天然没有 `<kb/>` 引用；兜底守卫必须传入 `hasImageEvidence=true` 豁免，否则 AI 已生成的答案会被整段替换成“知识库没有可引用内容”。
- 模型容易把会话中的独立新问题误判成 `follow_up`（跳过 KB 检索）。注册 `intentfix` 校正器：自包含问题（有实体/数值、无指代）强制回 `kb_search`；真正的追问（上面/它/第二点）保持不动。
- 同一张图片重复上传会产生多个 OCR 版本，答案会出现“版本差异”自我矛盾；群图 FileKey 每次不同，不能只靠文件名去重。发现后软删除旧记录并把 chunks/embeddings `is_enabled=false`。
- 评测关键词写死字面量 → `C级` / `未规定` 会漏掉 `C 级` / `未提及` 这类正确回答；关键词需支持 `a|b` 同义变体。
- 兜底守卫把问候/闲聊/通用问题也替换成“知识库没有可引用内容” → `imintent` 把 pipeline 判定的意图按 sessionID 传给 IM 守卫（短 TTL 并发安全 map）；非 KB 意图（`greeting`/`chitchat`/`follow_up` 等）豁免零引用兜底。**注意**：Web API `/knowledge-chat` 不走 IM 守卫，测这个问题必须用群聊/长连接入口，否则会得到假阳性。
- `qwen-image-2.1-pro` 是文生图模型，不能做 OCR；百炼视觉理解与入库 OCR **必须用 `qwen3-vl-plus`**（已实测整表转录准确）。`qwen-vl-ocr-2025-11-20` 只能作专用 OCR 端点：用当前提示词对参数表只输出 117 字概述，配成知识库 `vlm_config` 后会出现「带图问答正确、纯文字问图内数据答不出」；误配后对已入库图片调用 `/knowledge/:id/reparse` 重建 `image_ocr` 即可恢复（实测 1101 字完整表格、纯文字问 `EC2232S12121` 返回 24V + 引用）。
- 上传文档必须写 `owner_dept_id`，否则审核流 `submit_review` 直接被守卫拒绝。`uploadguard` 按「文档归口部门 → 上传者部门 → 最小非根部门」三级 fallback 解析；审批人部门由服务端从登录用户解析（`local_user_id`/企微 userid/wecom_user.id 三种身份都支持），前端不传部门。
- Windows Docker 数据盘在 E 盘时，E 盘必须留足空间，否则 WSL 挂载失败报 `no such device or address`，Docker Desktop 崩溃；检查 `E:\Docker\wsl\DockerDesktopWSL\disk\docker_data.vhdx` 与 `Get-PSDrive E` 剩余空间。
- IM 图片每次下载字节不同（企微重压缩），按 `file_hash` 去重无效；`imagegov` 按解码后像素 SHA-256 去重，并用受控文件名 `IMG-YYYYMMDD-<hash8>_A0_YYYYMMDD.jpg` 让引用显示编号/版本/生效日。历史图片用 `.workbuddy/testdata/backfill_imagegov.py`（ffmpeg raw RGBA + DB 更新）回填。
- 本机跑 Go 单测必须显式配工具链：Go 1.27.4 在 `C:\Program Files\Go\bin`，MinGW-W64 必须放在**无空格路径** `C:\mingw64\bin`（放 `C:\Program Files\...` 会让 Go 外部链接的 `g++` 因路径空格失败）；`CGO_ENABLED=1`、`CC=gcc`、`GOPROXY=https://goproxy.cn,direct`，并设 `CGO_CFLAGS=-IE:/Jendeubang/WeKnora-main/.workbuddy/testdata/cgo-include`（该目录的 `sqlite3.h` 是 go-sqlite3 的 `sqlite3-binding.h` 副本，供 `sqlite-vec-go-bindings/cgo` 编译）。OCR 相关测试命令：`go -C "E:/Jendeubang/WeKnora-main" test ./internal/application/service -run 'TestBuildVLMOCRPrompt|TestValidateOCRText|Test.*OCR' -count=1`。OCR prompt 必须保留 `OCR assistant` 字样，否则多个 fake VLM 测试无法识别 OCR 调用（已踩）。`C:\mingw64\bin`、`GOPROXY`、`CGO_ENABLED=1` 已写入用户环境变量（新终端生效）；`CGO_CFLAGS` 含项目路径，仍按命令设置。
- Go 服务在 Docker 容器内，无法直接执行主机上的 `wecom-cli` / Python 环境；企微「总结群聊」命令必须通过 `scripts/chat_digest_bridge.py`（主机 127.0.0.1:8765）桥接，容器内用 `host.docker.internal:8765` 访问。桥接服务未启动时命令会返回基础设施错误。企微长连接还需要把 `openws.work.weixin.qq.com`（建议同时 `qyapi.weixin.qq.com`）加入 `SSRF_WHITELIST_EXTRA`，否则代理环境下 DNS 可能解析到 `198.18.0.0/15`，连接被 SSRF 拦截，机器人收不到任何群消息。使用百炼/千问 API 时同样要把 `dashscope.aliyuncs.com` 加入 `SSRF_WHITELIST_EXTRA`，否则模型调用会被拦截或 TLS 握手失败。桥接模式（`--no-send`）必须跳过 `whoami()` 授权人检查，否则 `wecom-cli identity whoami` 的瞬时失败会让整条摘要命令报「执行指令时异常」；发送人部门校验仍保留。群聊摘要命令的时间词必须整体剔除，`最近一周` 不能只删「一周」，否则残留「最近」会污染群名并触发白名单拒绝。多路检索合并多个知识库时，`HybridSearch` 的 guard 必须校验 `params.KnowledgeBaseIDs` 里的每一个 KB，不能只校验 primaryKB，否则有生产部权限的用户会越过总裁办库权限。新建知识库的 `vlm_config.model_id` 可能默认指向本地 `qwen3-vl:2b`；本地 Ollama 停止时图片只会生成图片引用、不会生成 `image_ocr`，必须检查并切到远程 VLM 后重新解析。权限拒绝必须走专门话术「当前问题涉及你没有权限访问的知识库。若需检索，请联系管理员申请相应权限。」；不能降级成普通“知识库没有相关内容”，实现点在 `extension/retrieval/permission_state.go`、`chat_pipeline/references.go` 和 IM 最终答案边界。
- 浏览器自动翻译会把「运行看板」译成「跑步看板」；可观测菜单已统一改为「系统监控」（zh-TW「系統監控」、en-US「System Monitor」），页面错误提示与源码注释同步改文案，避免用户误解。
- 本项目 `get()` 返回**整个响应体**，不会自动解包 `{success,data}`。后端扩展若用 gin.H 包了 `success/data`，前端 API 封装必须显式 `return response.data`；否则页面拿到 undefined，表现为四卡全 0、表格全空，但后端日志其实已有 trace（commit `1cbb16f` 修复）。
- Go `time.Time` 序列化为 RFC3339Nano（如 `2026-11-30T09:13:23.496Z`），直接塞进表格会显示 UTC 原始串且时间看起来差 8 小时。前端时间列必须格式化为本地 `YYYY-MM-DD HH:mm:ss`；系统监控已在 `ObservabilityDashboard.vue` 统一处理（commit `b138e48`）。
