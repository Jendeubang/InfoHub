# AGENT.md — WeKnora 二次开发协作指引

> 本文件供后续接入本仓库的 AI Agent / 开发者阅读，记录项目身份、文档权威关系、不可协商的硬约束、仓库当前状态与下一步动作。  
> 最后更新：2026-11-23。更新本文件时须同步 `.workbuddy/memory/YYYY-MM-DD.md`。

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

## 3. 仓库当前状态（2026-11-23）

| 项                     | 状态                                                                      |
| --------------------- | ----------------------------------------------------------------------- |
| Git 基线                | commit `8cac54f`（`baseline: WeKnora v0.9.0 upstream`），tag `v0.9.0-base` |
| 跟踪文件                  | 6403 个，工作区干净                                                            |
| `internal/extension/` | **尚未创建**，所有二次开发新增代码放这里                                                  |
| `.workbuddy/`         | 已通过 `.git/info/exclude` 本地排除，不进版本库（未改上游 `.gitignore`）                   |
| 实现阶段                  | 尚未进入 Implement；SDD 处于 Tasks 完成、GATE-0 未过                                |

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

---

## 5. 源码核对修正（文档与实际的差异）

这几条是逐文件核查过的，后续实现以**实际源码**为准：

| 项      | 文档说法         | 实际情况                                                                                                                      | 处理                              |
| ------ | ------------ | ------------------------------------------------------------------------------------------------------------------------- | ------------------------------- |
| 迁移最高编号 | 000118       | 实际已到 `000137_im_session_mode_indexes`                                                                                     | **新增迁移从 000138 起**，写 000119 会冲突 |
| 企微接入   | 默认 websocket | `internal/im/wecom/factory.go:20` 为 `ResolveMode(channel, "websocket")`；凭据 `bot_id`/`bot_secret`/`ws_endpoint`/`bot_name` | 配置为主，暂不改代码                      |
| 模型端点配置 | `.env` 注入    | `.env.example` 第 394~404 行有 `LLM_BASE_URL` / `LLM_PROVIDER=openai` / `EMBEDDING_BASE_URL`（注释态）                            | 走 OpenAI 兼容通道，私网地址              |
| 企微源码能力 | 复用重连         | `internal/im/wecom/` 下有 `reconnect_test.go`、`longconn.go`、`ws_adapter.go`、`webhook_adapter.go`                            | 直接复用，勿重写                        |
| Go 版本  | 1.26         | `go.mod` 为 `go 1.26.0`                                                                                                    | 一致                              |

---

## 6. 当前门禁：GATE-0 未过

MS0 假设：企微长连接 + 私有模型 + 数据边界三者能同时成立。失败即止损。

| CL    | 内容                                                                   | 失败后果                            |
| ----- | -------------------------------------------------------------------- | ------------------------------- |
| CL-01 | 企微「智能机器人」长连接能否开通（拿 `bot_id`/`bot_secret`）                            | 评估 webhook + 公网反代，需安全评审，工期 +3 周 |
| CL-02 | 私有云专属 VPC 能否合规承载受控质量文件（书面签字）                                         | **项目停止，回立项评审**                  |
| CL-03 | GPU 实例规格、显存、并发上限                                                     | 降小模型 + 量化 + 限并发（ERR-21）         |
| CL-05 | WeKnora `Organization` 是否等价部门树（读 `internal/handler/organization.go`） | 不等价则自建部门表                       |

出口标准：AC-01（企微收到带引用答案）+ AC-13（零公有模型 API 调用、断公网全流程通）通过，CL-01/02/03 有关闭结论。

**在 CL-02 签字前，禁止上传真实受控文件**（RSK-09，最高级风险）。

---

## 7. 下一步动作（按序）

**当前（门禁关闭前，不写业务代码）**

1. CL-01：企微管理员开通智能机器人 → 拿 `bot_id`/`bot_secret` → 起服务配渠道 → 群内 @ 提问，验 AC-01。
2. CL-02：法务 / 信息安全 / 质量部书面签字确认私有云承载受控文件。
3. CL-03 + T-05：1 卡 GPU 部署 vLLM + Qwen 量化版、BGE-M3 Embedding、BGE-Reranker；私网端点写进 `.env`。
4. T-33：VPC 安全组白名单；T-21：断公网 + 抓包回归 AC-13。

**GATE-0 通过后的代码落点**

1. T-11：建 100~150 题评测集（含 30 道反例题），先有 measuring stick。
2. T-09 / T-12：新增迁移，从 **000138** 起，up/down 成对。
3. `internal/extension/retrieval/guard.go`：权限下推 + published + 有效期，IM/Web 共用（依赖先关闭 CL-05、CL-08）。
4. T-03：企微回复拼装，附 `doc_no + doc_version + effective_from`，超长分片。

```text
关键路径：T-02 → T-05 → T-11 → T-17 → T-18 → T-19 → T-23 → T-25 → T-26
```

共享盘/PDM 同步（F7 / T-35）是二期；首期由质量部人工上传 200 份核心文件验证价值——先证明有人用，再解决自动化。

---

## 8. 关键文件索引

| 路径                                                          | 用途                                |
| ----------------------------------------------------------- | --------------------------------- |
| `internal/im/wecom/factory.go`                              | 企微渠道工厂，websocket/webhook 模式选择     |
| `internal/im/wecom/longconn.go` / `reconnect_test.go`       | 长连接与指数退避重连                        |
| `internal/handler/organization.go`                          | CL-05 验证点：组织模型是否等价部门树             |
| `internal/handler/auth.go` + `internal/utils/oidc_state.go` | 现有 OIDC/PKCE，OAuth 自研时复用 state 校验 |
| `internal/extension/`（待建）                                   | 所有二次开发新增代码的唯一落点                   |
| `migrations/versioned/`                                     | 版本化迁移，当前最高 000137                 |
| `.env.example`                                              | 第 360~404 行为 LLM / Embedding 配置项  |
| `.workbuddy/memory/YYYY-MM-DD.md`                           | 本地工作日志（不进版本库）                     |



---

## 9. 常见坑

- 迁移编号按旧文档写 000119 → 与已存在的 000119 冲突；从 000138 开始。
- 用 CMD 敲 `/e/...` 路径 → 报「系统找不到指定的路径」；用 `cd /d E:\...`。
- 提交时大量 `LF will be replaced by CRLF` 警告 → Windows 正常现象，不影响结果。
- 权限与版本过滤写成两套 → IM/Web 行为漂移；必须共用 `guard.go`。
- 把同义词塞进 prompt → 占 token 且效果不稳；走检索前 Query 改写。
- CL-02 未签字就传真实文件 → 最高级合规风险，项目可被叫停。
