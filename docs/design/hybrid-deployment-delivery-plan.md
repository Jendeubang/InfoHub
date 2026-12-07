# 敏感数据本地推理 / 非敏感数据云 API 混合部署改造 —— 项目交付方案

> 适用项目：WeKnora v0.9.0 二次开发，本地 Docker / Web + 企微 IM 部署。  
> 文档状态：**设计定稿，尚未实施**。本文定义目标架构与分阶段落地方案，**不是立即启用云 API 的许可**。  
> 合规状态：CL-02 未签字；SPEC-IF-01 / AC-13 仍要求公有模型 API 禁用、数据不出域。当前阶段所有推理一律本地，云通道必须“可证明地禁用”。  
> 权威口径：`PUBLIC / INTERNAL / SENSITIVE / RESTRICTED` 为字段枚举；`S0 / S1 / S2 / S3` 仅为 UI/口语简称。fail-closed 统一为 `RESTRICTED(S3)`。

---

## 0. 一句话项目定义与成功标准

在 WeKnora 现有权限、知识库、审计体系上，新增一套**确定性敏感级别判定与模型路由治理层**：敏感数据永远本地推理，非敏感数据在合规解锁后可配置走云 API；以“敏感数据出域次数 = 0、误路由率 = 0%、路由决策可追溯率 = 100%”为成功标准。

---

## 1. 需求范围与业务目标

### 1.1 核心用户

| 用户 | 核心诉求 |
|---|---|
| 财务 / 人事 / 合同 / 法务 / 质量等高敏部门 | 文档、切片、问答、OCR、ASR 全程不出域，且可证明 |
| 普通知识库用户 | 合规解锁后，公开/内部知识可使用更优云模型能力 |
| 系统管理员 | 配置部门/KB/文档级别、路由策略、云通道，并可回滚 |
| 审计员 | 跨租户查询推理路由日志，导出“数据不出域证据包” |
| 信息安全 / 法务 | 数据边界可证明，云通道启用需合规签字 |

### 1.2 业务目标

| 编号 | 目标 | 度量 |
|---|---|---|
| G1 | 数据不出域 | 敏感数据出域次数恒为 0 |
| G2 | 误路由为零 | S2/S3 或未知级别路由到 remote 的次数恒为 0 |
| G3 | 可审计 | 推理请求路由决策日志覆盖率 100%，留存 180 天 |
| G4 | 可举证 | 任意时段可导出带签名水印的“数据不出域证据包” |
| G5 | 分级可治理 | 部门/KB/文档敏感级别覆盖率 100%，变更 100% 留痕 |
| G6 | fail-closed 可验收 | 缺失/冲突/超时按 `RESTRICTED(S3)`；静默改走云次数为 0 |

### 1.3 MVP 范围

本期（Phase 0~1）必须实现：

1. 敏感级别模型与部门/KB/文档三级继承，`final_level = MAX(...)`。
2. 首期仅结构化人工打标；内容启发式不得作为放行依据。
3. 唯一漏斗 `LevelGuardService` 与确定性路由策略 `RoutePolicy`。
4. 当前阶段全部推理本地；云通道可证明禁用。
5. 拆除 `selectChatModelID()` 的 prefers-remote 与请求级 override 绕过口。
6. fail-closed：`RESTRICTED(S3)`、明确“服务暂不可用”、禁止静默改走云。
7. 五类推理（LLM / Embedding / Rerank / VLM / ASR）统一本地边界。
8. 审计字段扩展、异常查询、证据包导出（复用 CL-11）。
9. Web 管理界面与审计台增强。
10. A/B/C/D 四个一票否决回归用例。

### 1.4 明确不做

| 不做项 | 原因 |
|---|---|
| 立即启用任何云推理 API | CL-02 未签字，SPEC-IF-01/AC-13 禁止 |
| S2/S3 出域或专项例外 | 违背核心目标，本期不预设 |
| 模型自动定级并自动放行 | 不可复现、不可证明 |
| 拆分混合检索请求分别路由 | 片段串味、云调用面扩大，重度否决 |
| 新建独立高敏系统 | 权限与审计双套会漂移 |
| 上传真实受控文件 | CL-02 未签，RSK-09 最高风险 |
| 宣称支持 MySQL 在线迁移 | 仓库未接线，本期只保留备份 DDL |

---

## 2. 系统架构与技术选型

### 2.1 架构分层图

```mermaid
flowchart TB
    UI["Web / OpenAPI / 企微 IM"] --> GW["Gin Router / Middleware<br/>鉴权 / RBAC / 可见性"]
    GW --> LV["敏感级别模型<br/>部门 → KB → 文档<br/>MAX / 未知=S3"]
    LV --> GD["LevelGuardService<br/>唯一漏斗：收集每个 KB/命中文档级别"]
    GD --> POL["RoutePolicy<br/>确定性路由 / 单调不减 / 五类推理统一决策"]
    CFG[("配置与策略中心<br/>级别标签 / 部门基线 / 模型池<br/>合规标志 / 云开关")] -.-> LV
    CFG -.-> POL
    POL --> GUARD["二次守卫<br/>prepareChatModel / 各推理入口<br/>endpoint_type 一致性校验"]
    GUARD --> LOCAL["本地推理池<br/>source=local<br/>LLM/Embedding/Rerank/VLM/ASR"]
    GUARD --> CLOUD["云 API 池<br/>source=remote<br/>当前物理禁用"]
    LOCAL -.-> EGW["网络出站阻断<br/>默认拒绝 + 白名单空集"]
    CLOUD --> EGW
    POL -.-> AUD["审计与证据中心<br/>9 元组 / CL-11 签名水印 / 180 天"]
    GUARD -.-> AUD
    EGW -.-> AUD
```

### 2.2 核心组件

| 组件 | 职责 | 不变量 |
|---|---|---|
| 敏感级别模型 | `PUBLIC/INTERNAL/SENSITIVE/RESTRICTED`，部门→KB→文档 MAX 继承 | 级别不得低于部门基线；缺失/非法→`RESTRICTED` |
| `LevelGuardService` | 复用 retrieval guard 装饰器模式，校验每个实际检索 KB，收集命中文档级别 | 请求局部状态，绝不跨请求共享 |
| `RoutePolicy` | 按级别、部门授权、合规标志、云开关生成 `RoutingDecision` | S2/S3/未知绝不返回云；级别只升不降 |
| 二次守卫 | 在 LLM / Embedding / Rerank / VLM / ASR 调用前校验池归属 | 不一致强制切本地并审计，绝不静默放行 |
| 本地推理池 | `source=local`，容器内网部署 | 无默认网关/公网路由；所有失败的降级终点 |
| 云 API 池 | 复用现有 provider 抽象 | 当前白名单为空、开关 OFF |
| EgressGuard | 出站默认拒绝 + 单一白名单代理 | 应用层失效时物理阻断 |
| 审计证据中心 | 复用 AuditLog + CL-11 导出 | 只记元数据不记 prompt 正文 |

### 2.3 技术选型

| 领域 | 主选方案 | 被否决方案 | 原因 |
|---|---|---|---|
| 拦截方式 | 复用 `internal/extension/retrieval/guard.go` 唯一漏斗 | handler/pipeline/provider 多处各自判断 | 行为漂移、漏判即出域 |
| 级别数据来源 | 部门/KB/文档结构化标签 + 确定性 MAX | 模型自动分类自动放行 | 不可复现、不可证明 |
| 路由引擎 | 内嵌 Go 策略，与 `ChatManage` 同进程 | 独立 LiteLLM 路由代理 | 多一跳、新出站面、业务语义割裂 |
| 敏感推理 | 本地 vLLM/Ollama/GPUStack，仅 `source=local` | 公有云 VPC 专区 | 数据仍离开企业网络域，不满足 AC-13 |
| 非敏感 API | 复用现有 providers | 各厂商原生 SDK 直连 | 破坏统一限流/计量/审计 |
| 网络兜底 | 默认拒绝出站 + 白名单代理 | 仅靠应用层开关 | bug/配置错误即可绕过 |
| 审计证据 | 复用 CL-11 `ExportAllTenantsAuditLog` + HMAC 签名水印 | 新建独立审计系统 | 口径割裂、丢失双人复核能力 |

---

## 3. 数据库设计摘要

### 3.1 新增数据对象

| 类别 | 对象 | 说明 |
|---|---|---|
| 级别字典与映射 | `sensitivity_level_catalog`、`sensitivity_legacy_label_map` | 固化 0..3 与英文枚举映射，兼容 CL-08 旧标签 |
| 级别配置 | `dept_sensitivity`、`kb_sensitivity`、`knowledge_sensitivity`、`chunks` 新增列 | 三级继承 + 切片级别物化，缺失即 S3 |
| 建议与治理 | `sensitivity_suggestions`、`sensitivity_change_requests`、`dual_review_approvals` | 建议表非权威，路由永不读取；变更需审批 |
| 策略与池 | `routing_policies`、`model_pool_registry`、`egress_config_snapshots` | 策略版本、模型池归属、白名单快照 |
| 决策日志 | `routing_decision_logs`、`routing_decision_refs` | 五 stage 调用日志 + 部门/KB/文档引用 |
| 证据包 | `evidence_packages`、`evidence_package_items` | 复用 CL-11 签名水印，四段证据完整性校验 |
| 现有审计扩展 | `audit_logs` 增 4 列 | sensitivity_level / route_decision / policy_version / routing_log_id |

### 3.2 关键约束

- DB 权威列 `*_level SMALLINT 0..3`，生成列输出英文枚举；`S0~S3` 不进入存储枚举。
- `final_level >= phase_a_level`：级别单调不减。
- `final_level < 2 OR endpoint_type='local'`：S2/S3 永不 remote。
- `NOT (override_attempted AND final_level>=2 AND override_ignored=false)`：越权 override 必须忽略。
- `NOT (local_unavailable AND endpoint_type='remote')`：本地不可用不得静默走云。
- 视图 `v_knowledge_effective_sensitivity` 作为判定基准，缺失/非法统一 `RESTRICTED`。
- 审计只记 ID、级别、长度哈希，禁止 prompt、片段、用户问题正文。

### 3.3 迁移

- 在线迁移仅两条：`migrations/versioned`（PG/ParadeDB 共用）与 `migrations/sqlite`。
- 本次号段：PG `000152~000154`，SQLite `000058~000060`。
- MySQL 未接线，仅保留备份 DDL，不宣称支持 `DB_DRIVER=mysql`。
- 回滚：先回代码，再按 `000154 → 000153 → 000152` 逆序 down（SQLite `060 → 059 → 058`）。

---

## 4. 前后端与智能体实现要点

### 4.1 智能体与模型路由

- 决策必须在 prompt 拼接与任何外部 API 调用之前完成。
- 两阶段锁存：
  - Phase A：检索前，payload 仅 query 文本；`MAX(部门基线, 请求 KB 级别)`，只决定 query embedding / query rewrite。
  - Phase B：检索后、prompt 拼接前，payload 已含命中片段；`MAX(Phase A, 命中文档级别)`，决定 Rerank / VLM / ASR / LLM。
- Rerank 必归 Phase B，判据是“payload 是否接触文档片段”，不是调用时间先后。
- 三道闸门：
  1. `resolveChatModelID`：不信任客户端 `SummaryModelID` / 密级声明，忽略越权 override。
  2. `selectChatModelID`：删除 prefer-remote；唯一本地白名单 `source=local`；litellm、未知、空值、未登记均按 remote + `cloud_eligible=false` + 告警。
  3. `prepareChatModel`：各推理入口二次守卫，池不一致强制重绑并审计。
- 内网 litellm 本地代理如需使用，必须显式修改 `models.source=local` 并经人工核验登记；严禁只改 registry 覆盖层。
- `RoutingDecision` 扩展字段 `DecisionID / ModelIDs / Phase / LatchedLocal / FailClosed` 均 `omitempty`，服务端派生；`DecisionID` 为审计关联键。

### 4.2 后端

- 新增内部服务：`LevelGuardService`、`RoutePolicy`、`EgressGuard`、`HybridConfigService`。
- `resolveChatModelID` / `selectChatModelID` / `prepareChatModel` 三处拦截点必须提供回归测试。
- 对外 API 统一前缀 `/api/v1/system/admin/hybrid/*`，覆盖级别配置、策略配置、开关、审计查询、证据包导出。
- 权限：配置写 = SystemAdmin；日志查询 = Auditor/SystemAdmin；证据包导出 = Auditor 发起 + 双人复核。
- 双人复核复用 `X-Approval-ID`；证据包 operation 固定 `hybrid.evidence_export`。
- `anomaly_type` 四类：`egress_violation`、`override_blocked`、`silent_fallback`、`level_anomaly`。真正出域类为前两类中的 `egress_violation` 与 `silent_fallback`；`override_blocked` 与 `level_anomaly` 是防御成功事件，不应误报为出域。

### 4.3 前端

- 新增 extension 页面：敏感级别配置、路由策略配置、审计增强、证据包导出。
- 界面展示 `S0~S3 + 中文名`，API/DB 使用英文枚举；映射集中在 `src/config/sensitivityLevel.ts`，禁止硬编码。
- 敏感级别与 `public/dept/whitelist` 可见性并列展示、异色板、固定说明：“可见性=谁能看；敏感级别=数据去哪算”。
- 云通道门禁严格判定：`unlock_state='unlocked'` + 五个 prereq 全 satisfied + `whitelist_snapshot.cloudDomainCount===0`；字段缺失或 >0 一律锁定。
- 前端 fail-closed 仅作 UX；服务端必须独立复核，不信任前端。
- S2/S3 会话禁用/隐藏模型选择器，不发送 `SummaryModelID`；`showInferenceBadge` 默认 false。
- 审计详情展示 9 元组、`phaseBreakdown`、五类 endpoint、异常标签；`endpoint_type` API 值为 `local|remote`。

### 4.4 审计与证据

固定 9 元组：`subject_id / dept_id / kb_ids / hit_doc_ids / each_doc_level / final_level / route_decision / endpoint_type / timestamp / result`。扩展：`overrideAttempted / fallbackToLocal / phaseBreakdown / endpoints / level_degraded / anomaly_reason`。禁止写 prompt 正文、命中片段原文、用户问题原文。

---

## 5. 里程碑、依赖与人力假设

### 5.1 人力假设

- 1 名资深 Go 工程师：后端 99 人天。
- 1 名前端工程师：前端 13 人天。
- 项目总计 **112 人天**。
- 不含：合规审批等待、GPU 采购、UI 视觉设计、MySQL 接线。
- Effort 101 为 US-1 下修前旧后端数字，不得再作总口径。

### 5.2 交付波次与依赖

| 波次 | 内容 | 关键依赖 | 验收重点 |
|---|---|---|---|
| Wave 0 | US-6 + US-10 不依赖级别数据的部分 | 无 schema 依赖 | 云通道物理禁用；拆 prefers-remote、堵 override、二次守卫；配置快照 |
| Wave 1 | US-1 → US-2；补齐 US-10 级别相关断言 | 级别 schema | 部门/KB/文档三级标密；MAX；未标注 S3；审核留痕 |
| Wave 2 | US-5 + US-11 + US-4（含 4a）+ US-3 + US-12 | Wave 1 | 共用唯一漏斗；五类推理；两阶段单调不减；A/B/C/D 回归 |
| Wave 3 | US-7 + US-8 | Wave 2 日志字段 | 审计筛查、异常清单、证据包、双人复核签名水印 |
| Wave 4 | US-9（S0/S1 可走云） | CL-02 签字；SPEC-IF-01 变更；AC-13 通过；云白名单合规评审 | 金丝雀 + 开关灰度；一键关云；成本与零出域监控 |

---

## 6. 部署上线方案

### 6.1 环境与网络

- 四层环境：DEV / SIT / UAT / PROD；单镜像 tag 晋升，配置与代码分离。
- 当前阶段五网段：应用网、本地推理网（internal 无默认网关）、数据网、出站代理网、云池网（当前不部署）。
- 出站默认拒绝，云 API 统一经白名单代理；本地池容器无公网路由。

### 6.2 零出域五层证据

1. 网络层：`ip route`、抓包证明本地池无外网路由。
2. 代理层：白名单空集 + `domains_hash`。
3. 应用层：能力位 `cloudDomainCount=0`、策略 `v0-local-only`、启动自检。
4. 数据层：DB CHECK 拒绝 S2/S3→remote，异常查询 0 行。
5. 测试层：A/B/C/D 断言出站代理无敏感调用记录。

### 6.3 CI/CD 与发布

- 流水线：校验 → 构建 → 测试 → 镜像 → 部署；A/B/C/D + D2/E/F/G/H 为合并硬门槛。
- 迁移先行：000152/058 → 000153/059 → 000154/060；全增量、N-1 兼容。
- Wave 0~3 滚动发布 + 影子验证；Wave 4 金丝雀 + 开关灰度，灰度维度为租户→部门→KB→阶段。
- 一键关云 hot path <1 分钟：开关 OFF → 白名单清空 → 快照 → 全本地；不改 DB schema。
- DB down 严格逆序；先归档证据包，禁止 force 到更高版本。

### 6.4 监控与告警

P0：误路由 >0、真正出域事件 >0、静默走云 >0、白名单快照不一致、能力位被篡改。  
其他：override 拦截、fail-closed/级别异常、本地不可用、策略版本异常、云失败降级、云配额 70/90/100%。

### 6.5 密钥

`SYSTEM_SIGNING_KEY`、云 API Key、模型端点、白名单域名均走密钥中心引用注入。不读取 `.env`，不落库明文，不进入快照与审计。云 Key 双密钥轮换，泄露时一键关云并轮换。

---

## 7. 测试与验收清单

### 7.1 测试策略

七层：单元、集成、API、E2E、安全网络、性能、合规验收。Must 故事必须正向 + 异常双用例；Should 可按 Phase 2 延后。

### 7.2 四个硬门槛

| 门槛 | 验收 |
|---|---|
| A | SENSITIVE KB + 系统默认 remote → 实际选 local，出站无记录 |
| B | SENSITIVE KB + 伪造 `SummaryModelID` → 忽略越权值并审计，拦截率 100% |
| C | 判定冲突/超时/本地不可用 → `RESTRICTED(S3)`、明确报错、静默走云=0 |
| D | 请求 KB=S0 但命中 S2 片段 → Rerank 端点=local、phase=B、出站无 rerank 记录 |

任一不过即 No-Go。

### 7.3 专项验收

- 云通道可证明禁用：EG-01~08，覆盖快照、白名单空集、断网抓包、字段缺失、`cloudDomainCount>0`、篡改能力位。
- 五类推理 × 两条链路：LLM / Embedding / Rerank / VLM / ASR；在线问答 + 入库异步。
- 迁移：号段核对、up/down、N-1、批量回填幂等、7 条 DB CHECK 拒绝。
- 审计证据：9 元组、无正文泄露、签名水印、双人复核、跨租户、异常清单恒空。
- 性能：路由决策 P99 < 5ms【待确认基线】、首 token、吞吐、前端 LCP/INP/CLS【待确认】。

### 7.4 Go / No-Go

上线放行需同时满足：A/B/C/D 全绿；真正出域与误路由为 0；密钥零明文；迁移与回滚演练完成；断网验收通过；证据包演练通过；CL-02 合规门禁满足。US-9 走云不得随本期放行。

---

## 8. 风险清单与应对

| 风险 | 概率 | 影响 | 应对 |
|---|---|---|---|
| prefers-remote 回归导致敏感出域 | 中 | 一票否决 | Wave 0 先拆；A/B 硬门槛；DB CHECK |
| Rerank 误归 Phase A 导致片段出域 | 中 | 一票否决 | payload 判据；D 门槛；`assertEndpointAllowed` 断言 Phase B |
| litellm/未知 source 被误判本地 | 高 | 严重 | 只有 `source=local` 才 local；其余 remote + `cloud_eligible=false` |
| 白名单快照缺失或伪造 | 中 | 严重 | 服务端独立复核；字段缺失即锁定；能力位篡改 P0 告警 |
| 前端 fail-open 误用 | 中 | 严重 | 现有 `isDeploymentCapabilitySupported` 不用于云门禁 |
| 自动分类误判 | 中 | 严重 | 首期仅结构化人工打标；AI 建议不自动生效 |
| 本地 GPU 容量不足 | 中 | 高 | 资源预算【待确认】；本地多副本； refuses 而不走云 |
| 审计泄露 prompt 正文 | 低 | 严重 | 只记 9 元组与哈希；审计写入测试巡检 |
| 迁移失败/回滚顺序错误 | 低 | 高 | 纯增量、N-1 兼容、严格 down 顺序、回滚演练 |
| 共享 Agent 跨租户越权 | 中 | 严重 | 默认 `RESTRICTED(S3)`；待信息安全确认 |
| CL-02 未签误开云 | 中 | 一票否决 | 当前物理禁用；Wave 4 独立评审 |

---

## 9. 决策与权衡

| 决策 | 结论 | 被否决方案与原因 |
|---|---|---|
| 枚举命名 | 字段/API 用英文枚举，UI 用 S0~S3 | 直接存 S0~S3：与架构/审计英文契约不一致 |
| fail-closed | 统一 `RESTRICTED(S3)` | SENSITIVE：冲突/超时比缺失更不确定，应取最高 |
| 路由粒度 | 整次请求，禁止分片 | 分片会串味、扩大云调用面、审计无法表达单值 |
| Rerank 阶段 | Phase B | Phase A：payload 已含片段，远程会出域 |
| 本地判定 | 唯一漏斗 + 确定性代码 | 多处判定/模型自动放行：不可复现不可证明 |
| litellm | 非 local 即 remote，人工核验才可改 source | 未知/未登记按 local：fail-open，可能经远程代理出域 |
| 迁移方言 | 两条在线序列 + MySQL 备份 DDL | 宣称三套在线：仓库未接线 |
| 证据包 | 复用 CL-11 | 新建审计系统：口径割裂 |
| 云通道 | 当前可证明禁用，Wave 4 才开 | 现在启用云 API：违反 CL-02 / SPEC-IF-01 / AC-13 |
| 前端门禁 | UX fail-closed，服务端独立复核 | 信前端：不可作为安全边界 |

---

## 10. 【待确认】与外部签字项

1. **CL-02**：受控文件承载合规签字；未签前禁止真实受控文件入系统。
2. **SPEC-IF-01 / AC-13**：任何云 API 放行必须先完成变更评审。
3. **共享 Agent 跨租户密级继承**：当前按 `RESTRICTED(S3)` 保守实现，需信息安全/法务拍板。
4. 部门基线映射来源：SSO claim / 组织表 / 独立配置。
5. 本地 GPU 规模、QPS、首 token 与端到端 SLA。
6. 云白名单域名、Phase 2 目标占比与成本预算。
7. 级别变更审批角色、是否纳入双人复核。
8. S2/S3 合规解锁后是否允许专项例外。
9. 审计与证据包保留期；证据包建议 ≥1 年。
10. 现有模型 `Source` 标记完整性与自定义端点重分类。

---

## 11. 专项文档索引

| 文档 | 路径 |
|---|---|
| 需求侧设计 | `.workbuddy/testdata/混合部署改造-需求侧设计-许可研.md` |
| 总体架构 | `docs/design/hybrid-deployment-architecture.md` |
| 智能体与模型路由 | `.workbuddy/testdata/混合部署改造-智能体与模型路由设计-安智体.md` |
| 数据模型 | `.workbuddy/testdata/混合部署改造-数据模型设计-储海量.md` |
| 前端设计 | `.workbuddy/testdata/混合部署改造-前端设计-颜可心.md` |
| 后端设计 | `.workbuddy/testdata/混合部署改造-后端设计-程不宕.md` |
| 部署与运维 | `.workbuddy/testdata/混合部署改造-部署与运维设计-陆上线.md` |
| 测试与验收 | `.workbuddy/testdata/混合部署改造-测试与验收设计-凌无缺.md` |

---

## 12. 结论

本方案技术上可分层落地：先把敏感链路锁死在本地并做到可证明，再在非敏感 KB、合规签字、白名单代理与开关灰度全部满足条件后，才允许 S0/S1 走云 API。当前阶段的正确动作不是“接入云 API”，而是**先完成 Wave 0~3、跑通 A/B/C/D 与零出域五层证据、等待合规签字**。
