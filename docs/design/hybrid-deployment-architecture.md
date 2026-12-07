# 敏感数据本地推理 / 非敏感数据云 API 混合部署改造 —— 总体架构设计

> 面向 WeKnora v0.9.0 二次开发、本地 Docker 部署。
> 状态：**目标架构 + 分阶段落地方案，不是启用云 API 的许可**。当前阶段 CL-02 未签字、SPEC-IF-01/AC-13 生效，所有推理一律本地，云通道须"**可证明地禁用**"（出站白名单不含云推理域名，配置快照可供证据包引用）。
> 与需求侧设计（`.workbuddy/testdata/混合部署改造-需求侧设计-许可研.md`）对齐：敏感级别、确定性路由、五类推理、两条链路、CL-11 证据包。
> **命名约定（产品侧已确认）**：字段枚举以架构侧英文名为准 `PUBLIC / INTERNAL / SENSITIVE / RESTRICTED`，`S0/S1/S2/S3` 仅作需求侧口语简称保留，一一对应、恒序 `PUBLIC < INTERNAL < SENSITIVE < RESTRICTED`。
> 本文不含任何密钥信息，未读取 `.env`。

---

## 1. 一句话架构结论

在 WeKnora 现有 `ChatModelID` 解析链路与五类推理调用上，复用 `internal/extension/retrieval/guard.go` 的**唯一漏斗装饰器模式**，前置一层**确定性**的"敏感级别判定 → 路由决策"，以"**默认本地、SENSITIVE/RESTRICTED(S2/S3) 必本地、整次按 MAX、未知即 RESTRICTED(S3)、级别单调不减**"为铁律；云 API 仅在"PUBLIC/INTERNAL(S0/S1) + 部门授权 + 合规解锁 + 全局开关 ON"四重确认后经白名单代理放行，并以**网络出站阻断**作物理兜底、**CL-11 签名审计**全程举证。

---

## 2. 架构分层图

```mermaid
flowchart TB
    subgraph L1["接入层 (router / middleware)"]
        UI["Web / 企微 IM / OpenAPI / Agent"]
        GW["Gin Router<br/>routes_chat.go · routes_knowledge.go"]
        MW["鉴权 / RBAC / 可见性授权<br/>access.go · kb_access.go · rbac.go"]
    end

    subgraph L2["判定与策略层 (新增，确定性代码，唯一漏斗)"]
        LV["敏感级别模型 S0~S3<br/>部门基线 → KB → 文档继承<br/>MAX(fail-closed: 未知=S3)"]
        GD["① LevelGuardService<br/>唯一拦截点 (装饰器)<br/>收集命中文档级别 → 请求级 ctx"]
        POL["② RoutePolicy<br/>级别单调不减 / 五类推理统一决策"]
        CFG[("配置与策略中心<br/>级别标签 · 部门基线 · 模型归属<br/>合规标志 · 云开关")]
    end

    subgraph L3["执行层 (models / providers)"]
        GUARD["③ 二次守卫<br/>prepareChatModel / 各推理入口<br/>endpoint_type 与 level 一致性校验"]
        LOCAL["④ 本地推理池<br/>Source=local<br/>LLM / Embedding / Rerank / VLM / ASR"]
        CLOUD["⑤ 云 API 池<br/>Source=remote (现有 provider)<br/>当前物理禁用 / 开关默认 OFF"]
    end

    subgraph L4["两条推理链路"]
        ONLINE["在线问答<br/>query_understand → retrieval → LLM"]
        ASYNC["文档入库异步任务<br/>解析 → OCR/VLM → Embedding → ASR"]
    end

    subgraph L5["兜底与治理层"]
        EGW["⑥ 网络出站阻断<br/>默认拒绝出站 + 白名单代理<br/>云域名不在白名单"]
        AUD["⑦ 审计与配置中心<br/>AuditLog + CL-11 签名/水印<br/>180天留存 · Auditor跨租户"]
    end

    UI --> GW --> MW --> LV --> GD --> POL
    CFG -.->|"策略下发"| LV
    CFG -.->|"策略下发"| POL
    GD --> ONLINE
    GD --> ASYNC
    ONLINE --> GUARD
    ASYNC --> GUARD
    POL -->|"S2/S3 / 未知 → 强制本地"| GUARD
    POL -->|"S0/S1 + 四重确认"| GUARD
    GUARD --> LOCAL
    GUARD --> CLOUD
    LOCAL -.->|"物理无外网路由"| EGW
    CLOUD --> EGW
    POL -.->|"决策留痕"| AUD
    GUARD -.->|"调用留痕"| AUD
    EGW -.->|"放行/阻断留痕"| AUD
```

**信任边界**：级别判定与路由决策必须为**服务端确定性代码**，绝不交给模型（模型自动分类仅可作为建议、人工确认后生效）；本地推理池容器**不得配置默认网关/公网路由**；云 API 池是唯一允许出站的进程组，且当前白名单为空。

---

## 3. 核心组件

| # | 组件 | 职责 | 关键不变量 |
|---|------|------|-----------|
| — | **敏感级别模型** `PUBLIC/INTERNAL/SENSITIVE/RESTRICTED`（S0~S3 简称） | 部门基线 → KB → 文档三级继承，`final_level = MAX(...)`；与"可见性级别(public/dept/whitelist)"**正交独立建模**；**首期仅结构化标签人工打标**，内容启发式自动定级不得作为放行依据（仅 Phase 3 人工确认前的建议） | 级别不得被设为低于部门基线；缺失/非法/解析失败 → **RESTRICTED(S3)** 并告警 |
| ① | **LevelGuardService**（唯一漏斗） | 复用 `retrieval/guard.go` 装饰器模式，装饰 `interfaces.KnowledgeBaseService` 及各推理服务；收集 `kb_ids / hit_doc_ids / each_doc_level` 到**请求局部 ctx**，取 MAX 锁定 `final_level` | 校验**每一个**实际检索 KB（非仅 primaryKB），对齐现有 `scopedSearch` 的多 KB 实现；请求局部状态绝不跨请求共享 |
| ② | **RoutePolicy** | 依 `final_level` + 部门授权 + 合规标志 + 云开关，为五类推理统一解析 `RoutingDecision{Pool, EndpointType, ModelID, PolicyVersion, AllowEgress, FinalLevel}` | S2/S3 或未知**绝不**返回云池；级别**单调不减**（只抬升不放松） |
| ③ | **二次守卫** | 在 `prepareChatModel()` 及 Embedding/Rerank/VLM/ASR 调用前校验目标 `endpoint_type` 与 `final_level` 一致 | 不一致强制切本地并审计，绝不静默放行 |
| ④ | **本地推理池** | `Source=local`，容器内网部署，覆盖 LLM/Embedding/Rerank/VLM/ASR | 网络无出站能力；所有失败的降级终点 |
| ⑤ | **云 API 池** | 复用 `internal/models/providers` 统一抽象 | 仅 `AllowEgress=true` 可达；当前白名单为空、开关默认 OFF |
| ⑥ | **网络出站阻断** | 容器默认拒绝出站；云 API 统一经域名白名单正向代理；本地池网段与外网隔离 | 应用层失效时敏感数据**物理无法出域**；白名单配置快照入证据包 |
| ⑦ | **审计与配置中心** | 复用 `AuditLog` + `ExportAllTenantsAuditLog`（CL-11 已具备 HMAC 签名 + 水印 + 跨租户） | 记录 9 元组；只记元数据**不记 prompt 正文**；180 天留存；证据包双人复核 |

### 3.1 敏感级别 → 推理路由矩阵
| 简称 | 字段枚举（准） | 当前阶段（CL-02 未签） | 目标阶段（合规解锁后） |
|------|--------------|----------------------|----------------------|
| S0 | `PUBLIC` | **全部本地** | 本地，或管理员显式开启后走云（可配置、可一键回退） |
| S1 | `INTERNAL` | **全部本地** | 本地，或管理员显式开启后走云（可配置、可一键回退） |
| S2 | `SENSITIVE` | **全部本地** | **永久强制本地，禁止出域** |
| S3 | `RESTRICTED` | **全部本地** | **永久强制本地，禁止出域（最高保护）** |
| 混合检索命中多级别 | — | **按最高级别，整次全部本地** | 按最高级别；命中任一 S2/S3 则**整次**本地 |

上述四类级别适用于**五类推理**：LLM / Embedding / Rerank / VLM / ASR（US-12 已升级 Must）。

---

## 4. 关键数据流

### 4.1 敏感问答（S2，红线链路）
```
请求 → 鉴权/可见性授权(public/dept/whitelist，与级别正交)
     → LevelGuardService：dept基线=S2, KB=S2, 命中文档=S2 → final_level=MAX=S2
     → RoutePolicy：AllowEgress=false，五类推理全部绑定本地端点
     → 忽略客户端伪造的 SummaryModelID / 级别声明
     → 二次守卫校验 endpoint_type=local ✓
     → 命中片段回传 → Phase B 抬升级别（若命中更高级文档）
     → Rerank 按 Phase B 级别绑定本地端点（rerank payload 已持有片段文本）
     → RAG 片段拼入 prompt → 本地 LLM（容器无外网路由）
     → 审计 9 元组（final_level=S2, route_decision=local, result=success）
```
> 关键：`prepareMessagesWithModelContext`（`common.go:79-84`）把命中片段渲染进**同一个** contexts 占位符，是单一 payload；路由必须在拼 prompt **之前**锁定。
> **Rerank 归 Phase B**：其 payload 为「候选片段文本 + query」，已接触片段，端点选择必须绑定检索后抬升的级别，否则低级判定会把 SENSITIVE 片段送进远程 rerank 端点（US-12 红线）。

### 4.2 非敏感问答（S0/S1）
```
判定 = S0/S1 → [当前] 开关 OFF + 白名单不含云域名 → 仍走本地
             → [目标] 四重确认 → 云池 → 白名单代理 → 审计
若检索结果出现任一 S2/S3 → 级别单调抬升 → **Phase B 的 Rerank/VLM/ASR/LLM 全部回落本地**（已发出的 Phase A query embedding 仍受部门/KB 级别约束）
```

### 4.3 模型调用失败
```
云调用超时/限流/5xx → 退避重试≤2次 + 熔断计数 → 降级本地池
严禁反向降级：S2/S3 永不进云，故不存在"云失败后泄密"路径
本地池也无可用模型 → 明确返回"服务暂不可用"，不得静默改走云
审计：result=failed + fallback_to_local + 错误码（不含正文）
```

### 4.4 判定失败 / 路由异常（fail-closed）
```
级别缺失/非法/冲突/判定服务超时 → final_level=S3
→ 五类推理强制本地 + 级别异常告警 + 审计
→ 不影响用户获得基于本地推理的正常回答（对齐 US-5）
→ 本地不可用才返回安全拒绝；任何情况下不调用云
```

### 4.5 文档入库异步链路
```
上传(US-2 标注，未标注按 S3) → 审核复核
→ LevelGuardService 确定文档级 final_level
→ 解析 → OCR/VLM → Embedding → ASR 全部按同一 final_level 路由
→ 任一分片/子任务级别更高 → 整份文档任务抬升，禁止分片分别路由
```

---

## 5. 技术选型表

| 领域 | 主选方案 | 备选（被否决） | 否决原因 | 适用前提 |
|------|---------|--------------|---------|---------|
| 级别判定与拦截 | **复用 `internal/extension/retrieval/guard.go` 的唯一漏斗装饰器**，扩展到五类推理服务 | 在 handler / pipeline / provider 多处各自判断 | 行为漂移、漏判即出域；ADR-004/005/006 已确立唯一汇聚点模式，现有已核实 12 处调用 | 各推理入口均经 `interfaces.*Service` 注入，可统一装饰 |
| 级别数据来源 | 部门/KB/文档三级元数据 + 确定性 MAX 继承 | 模型自动分类并自动放行 | 不可复现、不可证明，合规不可接受；模型仅可给建议、人工确认 | 需要人工标密流程（CL-08）配套 |
| 路由引擎 | 内嵌 Go 策略 `internal/routing` + `internal/extension/modelrouter`，配置化规则 | 独立 LiteLLM 路由代理 | 多一跳引入新出站面；规则与部门/KB/文档级别语义割裂，难做单调不减 | 与 `ChatManage` 同进程 |
| 敏感推理 | 本地 vLLM / Ollama / GPUStack，复用 `ModelSourceLocal` | 公有云私有化专区 / VPC 镜像 | 数据与 prompt 仍离开企业网络域，不满足 AC-13 | 需本地 GPU 资源【待确认规模】 |
| 非敏感 API | 复用现有 `internal/models/providers` 统一抽象 | 各厂商原生 SDK 直连 | 破坏统一 provider/限流/计量层 | provider 已具备超时/重试 |
| 网络兜底 | 容器默认拒绝出站 + 单一白名单正向代理 | 仅靠应用层开关 | 可被 bug/配置错误绕过；合规要求"可证明地禁用" | 本地池与云池分属不同网络命名空间 |
| 审计与举证 | 复用 `AuditLog` + `ExportAllTenantsAuditLog`（`utils/audit_signature.go` HMAC 签名+水印，ADR-012/CL-11） | 新建独立审计系统 | 割裂口径、丢失既有双人复核与签名能力 | 现有导出已跨租户且带签名 |

---

## 6. 被否决方案

1. **模型级硬编码**（DefaultSettings 按部门配固定模型，无运行时判定）：无法处理一问多 KB、命中片段级别高于部门、共享 Agent 跨租户；且现有 `selectChatModelID()` **明确优先 `Source=remote`**（`session_knowledge_qa.go:315`），沿用会直接导致敏感数据出域。
2. **敏感数据脱敏后调云 API**：脱敏召回率不可证明、财务实体易漏；AC-13 要求数据不出域，脱敏后出域仍违规且不可逆。
3. **按分片路由**（低级片段走云、高级片段走本地）：见 §10.1 路由粒度确认——prompt 是单一 payload、跨片 merge 会串味、云调用面翻倍、审计 `final_level` 无法表达为单值。**重度否决**。
4. **敏感部门单独部署一套系统**：需求侧已否决；复用现有租户/部门/KB/权限/审计体系，避免权限漂移与运维分叉。
5. **模型自动判定敏感级别并自动放行**：不可复现不可证明；智能体仅可做建议。

---

## 7. 非功能性目标

| 维度 | 目标 | 实现手段 | 验证方式 |
|------|------|---------|---------|
| **安全** | S2/S3 及未知级别出域次数恒为 0；误路由率 0% | fail-closed；整次 MAX；级别单调不减；唯一漏斗；二次守卫；网络白名单为空 + 配置快照 | 伪造 `SummaryModelID=云模型` + S2 KB 请求，断言本地调用且代理无日志 |
| **可用性** | 云故障问答不中断；本地链路 SLA【待确认】 | 云池熔断/退避；本地为唯一降级终点；本地多副本；判定/策略内存查表 | 故障注入云 API 全超时，断言降级本地成功 |
| **性能** | 路由决策可控；不破坏流式 | 级别查表内存化；判定目标 P99 < 5ms【待确认】；复用现有流式链路 | 压测对比开关前后首 token 延迟 |
| **成本** | Phase 2 非敏感流量导云降本；成本可归属 | 部门/KB 成本标签；`RecordModelUsage` 扩展 endpoint_type 维度 | 按部门/级别出成本报表 |
| **可审计** | 每次推理 9 元组齐全；证据包可举证 | `subject_id/dept_id/kb_ids/hit_doc_ids/each_doc_level/final_level/route_decision/endpoint_type/timestamp/result`；CL-11 签名+水印；180 天；Auditor 跨租户 | 抽样请求可还原决策链；筛出"S2/S3 且 endpoint=云"应为空 |

---

## 8. 与现有 WeKnora 模块结合点（具体到目录/文件）

| 现有位置 | 结合方式 | 性质 |
|---------|---------|------|
| `internal/types/model.go` | 复用 `ModelSource`（local/remote 及云厂商枚举）作池归属 | 复用 |
| `internal/types/audit_log.go` | 新增 `routing.*`/`classification.*` action；扩展 Details 为 9 元组 | 扩展 |
| **新增** `internal/types/sensitivity_level.go` | `SensitivityLevel(S0~S3)`、三级实体、MAX 继承、非法值→S3、`IsMonotonicAllowed()` | 新增 |
| `internal/types/visibility.go` / 现有 `public/dept/whitelist` | **保持一致，不与敏感级别共用字段**——两维正交独立建模 | 隔离 |
| `internal/types/default_settings.go` | 新增按级别的默认模型槽位（并行结构），不改现有租户级字段 | 扩展 |
| `internal/types/chat_manage.go` | `PipelineContext/State` 增加 `FinalLevel`/`RoutingDecision`/`HitDocLevels`；`Clone()` 正确复制 | 扩展 |
| `internal/types/qa_request.go` | 可选增加级别提示字段（**仅提示，服务端不信任**） | 扩展 |
| `internal/extension/retrieval/guard.go` | **核心复用**：`GuardService` 装饰器 + `scopedSearch` 已校验每个 KB；扩展为收集 `each_doc_level` 写入请求局部 ctx（参照 `MarkPermissionDenied(ctx, kbID)` 状态写法） | 核心改造 |
| `internal/extension/retrieval/permission_state.go` / `dept_tree.go` | 复用部门树与请求级状态作为级别继承的载体 | 复用 |
| `internal/extension/uploadguard/decorator.go` | US-2 上传标注与等级复核挂点（覆盖 datasource/FAQ/wiki 多入口） | 扩展 |
| `internal/application/service/session_qa_helpers.go` `resolveChatModelID()` | **主拦截点（US-10 红线）**：优先级解析前插入 `final_level` 锁定与路由，忽略越权 override | 核心改造 |
| `internal/application/service/session_knowledge_qa.go` `selectChatModelID()` | **必须改造（US-10 红线）**：第 315 行 prefer-remote 改为级别驱动、fail-closed 本地 | 核心改造 |
| `internal/application/service/chat_pipeline/common.go` `prepareChatModel()` | **二次守卫（US-10 红线）**：`GetChatModel()` 前校验 endpoint_type 与 final_level | 核心改造 |
| **回归测试点 A（US-10 必留）** | `session_knowledge_qa_test.go` 新增用例：SENSITIVE KB + 系统默认首选 remote 模型 → 断言返回 **local** 模型 ID，出站代理无日志 | 新增测试 |
| **回归测试点 B（US-10 必留）** | `session_qa_helpers_test.go` 新增用例：SENSITIVE KB + 请求级 `SummaryModelID=云模型` → 断言被服务端忽略、返回 **local** 模型 ID + 产生审计 | 新增测试 |
| **回归测试点 C（US-11 必留）** | 注入判定冲突/超时/本地不可用 → 断言 `final_level=RESTRICTED`、明确"服务暂不可用"、静默降级走云次数=0 | 新增测试 |
| **回归测试点 D（US-12 必留）** | 请求 KB=S0，但检索命中含 S2 片段 → 断言 **Rerank 端点=local**、出站代理无 rerank 请求记录（防"低级 KB 把高级片段送进远程 rerank"） | 新增测试 |
| `internal/application/service/chat_pipeline/` 其余文件 | 参照 `PluginChatCompletion` 的 `EventManager/Plugin` 注入路由插件；决策在 prompt 拼接前完成；`query_understand.go`/`search.go`/`rerank.go` 覆盖在线链路五类推理 | 扩展 |
| `internal/application/service/knowledge_process.go` / `wiki_ingest*` | 文档入库异步链路的 OCR/VLM/Embedding/ASR 路由（US-2/US-3 覆盖面） | 扩展 |
| `internal/application/service/audit_log.go` | 落 9 元组路由审计 | 核心改造 |
| `internal/handler/audit_log.go` `ExportAllTenantsAuditLog` | CL-11 已具备签名+水印+跨租户导出；US-8 只需补路由字段与双人复核封装 | 复用 |
| `internal/utils/audit_signature.go` | `AuditExportSignature` 已覆盖"字节+水印元数据"签名，直接复用 | 复用 |
| `internal/middleware/` | 新增 `classification_guard.go`、`egress_guard.go`；复用 `access.go`/`kb_access.go`/`rbac.go`/`audit_provider.go` | 新增+复用 |
| `internal/router/routes_chat.go` / `routes_knowledge.go` / `deployment_capabilities.go` | QA 与入库路由挂载守卫；新增级别配置 API；暴露 `hybrid_routing` 能力位 | 扩展 |
| `internal/extension/` | 新增 `modelrouter/`、`egressguard/`；复用 `chataudit/audit.go`、`fallback/guard.go`、`observability` | 新增+复用 |
| `internal/models/providers/` + `limiter/` | 本地走 `builtin.go`/`gpustack.go`/`litellm.go`；云复用现有 provider；`GetChatModel` 出口统一池校验；复用 `limiter` 做熔断 | 复用+守卫 |
| `internal/config/` + `types/system_setting.go` | 合规标志、云开关、部门基线、白名单从配置/密钥中心注入，**不读 `.env`、不落库明文密钥**；配置快照入证据包 | 扩展 |
| `migrations/versioned/`（PostgreSQL / ParadeDB 共用）与 `migrations/sqlite/` | 三级级别字段/表，**仅两条在线迁移序列**（实证：`internal/container/container.go:1091 initDatabase()` 的 switch 只有 `postgres`/`sqlite` 两分支，其余返回 `unsupported database driver`；`migrations/paradedb/` 只有初始化与导入指引，无增量序列，运行时走 `versioned`） | 新增 |
| `migrations/mysql/README.md` + `00-init-db.sql` | **不接线**：MySQL 仅提供备份 DDL 附录并标注"未接线"。接线需另立项目（gorm mysql 方言 + golang-migrate DSN + JSONB/数组/BM25 降级 + 外部向量库），不属 US-1 范围 | 不改 |
| `docker-compose*.yml` / `helm/` | 本地池与云池网络分段、本地池移除默认路由、出站白名单空集校验 | 部署改造 |

---

## 9. 风险与缓解

| 风险 | 等级 | 缓解 |
|------|------|------|
| S2/S3 或未知级别出域 | **一票否决** | fail-closed=S3；整次 MAX；级别单调不减；唯一漏斗；二次守卫；网络白名单物理兜底；配置双人复核 |
| **Rerank 被误归 Phase A 导致片段出域** | **一票否决** | 明确"按 payload 是否接触片段"划分阶段；Rerank 绑定 Phase B 抬升后的级别；新增断言：S0 KB + 命中 S2 片段 → rerank 端点必须为 local（US-12 回归） |
| `selectChatModelID` prefer-remote 惯性回归 | 高 | 强制改造 + 回归测试（S2 KB 必返本地、伪造 override 必被忽略） |
| 多处散落判定导致行为漂移 | 高 | 严格沿用 `retrieval/guard.go` 唯一装饰器漏斗；新增入口必须走 DI 注入而非直接调用 |
| 级别与可见性字段混用 | 高 | 独立类型、独立表字段、独立 API；评审检查项 |
| 请求级状态跨请求串扰 | 高 | 参照现有 guard 的"请求局部、绝不共享"约束；`Clone()` 显式复制级别字段 |
| 云开关在 CL-02 未签时被误开 | **极高** | 开关绑定合规标志、启动自检、白名单空集校验、配置快照入证据包、开启需审批+审计 |
| 审计泄露 prompt 正文 | 中 | 只记元数据与长度哈希；定期审计审计表 |
| 本地模型 `Source` 标记缺失 | 中 | 启动校验模型清单完整性，缺失者一律视为不可用于云并告警 |

---

## 10. 路由粒度确认与 Effort 校准（回应需求侧【待确认】#5、#10）

### 10.1 路由粒度：**整次请求，禁止分片**（架构侧明确结论，与需求侧倾向一致）
1. **结构原因**：`prepareMessagesWithModelContext`（`common.go:79-84`）把所有命中片段渲染进**同一个** contexts 占位符，是单一 payload；分片路由要么是多次云调用，要么是同一 prompt 内的"逻辑隔离"——后者没有物理边界。
2. **安全风险**：`merge.go`/`merge_overlap.go` 存在跨片合并与重叠处理，高级片段可能被带入低级分片；分片还使云调用次数翻倍，扩大出站面。
3. **可证明性**：整次单一 `final_level` + 单一决策点最易举证；分片会让 `final_level` 变成集合，需求侧定义的 9 元组审计字段无法表达。
4. **实现落点**：沿用 `retrieval/guard.go` 唯一漏斗，`scopedSearch` 已校验每一个实际检索 KB；扩展为收集 `hit_doc_ids/each_doc_level` 到请求局部 ctx，取 MAX 锁定。
5. **重要补充——两阶段与单调抬升**（**按 payload 是否接触文档片段划分，不是按调用时间先后**）：
   - **Phase A（检索前，payload 仅含 query 文本）**：级别 = `MAX(部门基线, 请求 KB 级别)`，只决定 **query embedding / query rewrite** 等尚未接触文档片段的调用。
   - **Phase B（检索后、prompt 拼接前，payload 已含命中片段）**：级别 = `MAX(Phase A, 命中文档级别)`，决定 **Rerank / VLM / ASR / LLM 生成**端点。
   - **Rerank 必须归 Phase B**：rerank 的 payload 是「候选片段文本 + query」，已经持有文档片段。若 Phase A 判为 PUBLIC/INTERNAL 就把 rerank 发往远程端点，而命中片段含 SENSITIVE/RESTRICTED 内容，这批片段会随 rerank 请求出域——正是 US-12 要堵的漏洞。
   - 级别**只升不降**；已按本地执行的环节不因后续发现低级文档而"补走云"。文档入库异步链路因级别预先已知，单阶段即可。

### 10.2 Effort 校准（人天，1 名资深 Go 工程师；含单测，不含合规审批等待/GPU 采购/UI 视觉设计）
| US | 初估 | **校准** | 校准依据（基于真实代码） |
|----|------|---------|------------------------|
| US-1 | 8 | **11** | 三级模型 + **两条在线迁移序列**（`versioned` PG/ParadeDB 共用 + `sqlite`；MySQL 未接线，不计入）+ MAX 继承 + "不得低于部门基线"校验 + 管理 API + 变更审计 + 前端配置页 |
| US-2 | 5 | **8** | 复用 `uploadguard/decorator.go`，但需覆盖 datasource/FAQ/wiki 多入库入口 + 未标注 S3 + 审核复核留痕 |
| US-3 | 5 | **9** | 主拦截点 + `prepareChatModel` 二次守卫 + 命中级别回传 ctx + LLM 本地绑定 + 伪造 override 回归测试 |
| US-4 | 5 | **7** | guard 已校验每个 KB，需扩展收集 `each_doc_level` 并跨 fanout/merge 保持整次一致 |
| US-5 | 3 | **5** | 反序列化边界非法值→S3 + 告警接入 + 异常审计 |
| US-6 | 3 | **9** | "可证明地禁用"成本被低估：合规标志绑定、启动自检、配置快照、白名单空集校验、Docker/Helm 网络改造 |
| US-7 | 5 | **9** | 审计扩 9 字段 + 跨租户查询 + "S2/S3 且云"异常筛查 + 索引/180 天留存 |
| US-8 | 5 | **4** | **下修**：CL-11 已具备 `ExportAllTenantsAuditLog` 签名+水印+跨租户 + `utils/audit_signature.go`；仅需补路由字段与双人复核封装 |
| US-9 | 8 | **12** | 云池路由 + 熔断/退避 + 一键回退 + 成本看板；需覆盖五类推理的接口预留 |
| **US-10** | 5 | **6** | 红线专项：`selectChatModelID` 拆 prefers-remote + `resolveChatModelID` 忽略越权 override + `prepareChatModel` 二次守卫 + 2 条回归断言（其中守卫与 US-3 共用，不重复计价） |
| **US-11** | 3 | **4** | 在 US-5 的 fail-closed 之上补：明确"服务暂不可用"错误路径 + "静默降级走云次数=0"可观测指标 + 连续 N 次告警 |
| **US-12** | 5 | **15** | **最大增量**：Embedding/Rerank/VLM/ASR 四类推理的拦截点改造（在线 `search.go`/`rerank.go`/`query_understand.go`，异步 `knowledge_process.go`/`image_pipeline*`/OCR/ASR）+ 各自本地模型槽位 + 出站零调用断言 |
| **合计（后端）** | 60 | **99** | 约 1.65×；增量主要在 US-1/US-6/US-7 的"合规可证明性"与 US-12 的五类推理覆盖面。US-1 已从 13 下修至 11（MySQL 未接线，仅两条在线迁移序列）。**此为后端口径；项目总计 = 后端 99 + 前端 13 = 112 人天（主理人终裁，§10.2.1）** |

**RICE 排序（按校准 Effort，Reach 取需求侧定性描述的相对值；红线项优先于分数）**：
`US-11/US-10（红线，不参与分数排序） > US-5 (5.7) > US-4 (3.1) > US-6 (3.0) > US-3 (1.9) > US-8 (1.7) > US-12 (0.84) > US-7 (0.8) > US-1 (0.65) > US-2 (0.32) > US-9 (0.25)`

> **US-1 分数口径（避免两文档打架）**：RICE = Reach × Impact × Confidence / Effort。US-1 取 Reach=4（"管理员/全库"相对值）、Impact=2、Confidence=0.9，故 Effort=13 时 7.2/13≈0.55；Effort 下修至 11 后应为 **7.2/11≈0.65**。排序不变（仍位于 US-7 0.8 与 US-2 0.32 之间）。**注意 Reach 是 4 不是 2**——需求侧表格里 Impact=2，勿把 Impact 误当 Reach 得出 0.33。

**但 RICE 排序 ≠ 交付顺序**（US-1 是 US-3/4/5/12 的硬依赖，US-6、US-10 可独立先行）。建议按依赖分波次：
- **Wave 0（独立先行，红线焊死）**：**US-6 + US-10 的"无需级别数据"部分** —— 物理禁用云通道并产出配置快照；直接拆除 `selectChatModelID()` 的 prefers-remote、`resolveChatModelID()` 的越权 override、`prepareChatModel()` 二次守卫。此步不依赖 US-1 schema，因为当前云通道本就全禁，可先把红线焊死。
- **Wave 1（基础）**：US-1 → US-2（US-2 依赖 US-1 schema；US-10 的级别相关回归断言在本波补齐）。
- **Wave 2（核心内聚批次）**：US-5 + US-11 + US-4 + US-3 + US-12 —— 共用同一 guard 漏斗，一次性交付并配套回归测试；US-12 是全链路五类推理覆盖，成本最高但必须与 US-3 同批，否则"问答本地、检索出域"的合规缺口仍然存在。
- **Wave 3（举证）**：US-7 + US-8（复用 CL-11）。
- **Wave 4（Phase 2）**：US-9。

### 10.2.1 前端 Effort 补校（人天，1 名前端工程师；含单测，不含 UI 视觉设计）
| US | 前端校准 | 依据 |
|----|---------|------|
| US-10 | **3** | `overrideAttempted` 展示 + 越权拦截 anomaly 筛选 + 锁定态门禁 UI（云通道开关 fail-closed） |
| US-11 | **4** | S3 呈现 + "服务暂不可用"错误态 + `silent_fallback` 指标 + 四类 `anomaly_type` 筛选 |
| US-12 | **6** | 五类推理 endpoint 分列展示 + `stage` 筛选 + `phaseBreakdown` 两阶段视图（A/B 阶段与单调性举证） |
| **合计（前端）** | **13** | 与后端 US-10/11/12 的 6+4+15=25 人天相加，三条新增红线全端合计 **38 人天** |

> **项目总计 Effort（主理人终裁，对外/汇编固定口径）**：**后端 99 人天 + 前端 13 人天 = 项目总计 112 人天**。101 为 US-1 下修前的旧后端数字，**不得再作为总口径**。US-1 Effort=11、RICE=0.65、排序第 8，Wave 0~4 不变。

### 10.3 与需求侧的一致性确认（产品侧 6 点结论已全部采纳）
1. **命名**：字段枚举统一为 `PUBLIC/INTERNAL/SENSITIVE/RESTRICTED`，`S0~S3` 仅作口语简称；恒序 `PUBLIC < INTERNAL < SENSITIVE < RESTRICTED`。架构 §3.1 路由矩阵已同时列出两种写法。
2. **打标方式**：首期（Phase 0~1）**仅结构化标签人工打标**（部门基线 + KB/文档标签）；内容启发式自动定级**不得作为放行依据**，仅作 Phase 3 人工确认前的建议。已移除架构中"内容启发式参与判定"的表述——原【待确认】第 3 项关闭。
3. **部门映射**：财务/人事/合同/法务/质量默认 `SENSITIVE(S2)`，普通部门默认 `INTERNAL(S1)`；具体映射来源（SSO claim / 组织表 / 独立配置）仍【待确认】。
4. **共享 Agent 跨租户继承**：产品侧不拍板，架构侧建议采用 **owner 工作区密级上限** 且按"取高不取低"合并访问范围内所有 KB；跨租户共享默认按 `RESTRICTED(S3)` 处理，除非信息安全显式批准白名单——**需与信息安全确认后定稿**。
5. **US-12 出域边界**：Embedding/Rerank/VLM/ASR 已升级 Must；检索片段视为敏感数据一部分，问答模型在本地但检索走远程 API 同样判为出域违规。
6. **fail-closed**：采纳为可验收规则（US-11/G6），"静默降级走云次数=0"作为可观测指标；本地不可用明确报"服务暂不可用"。
7. **可见性 vs 敏感级别正交**：独立类型、独立字段、独立 API；可见性回答"谁能看"（既有 public/dept/whitelist 与 `kb_access.go`），敏感级别回答"数据去哪算"（本设计），不复用同一字段。
8. **确定性逻辑**：级别判定、MAX 继承、路由决策全部落在 `LevelGuardService`/`RoutePolicy` 确定性代码内，模型不参与决策。
9. **覆盖面**：五类推理（LLM/Embedding/Rerank/VLM/ASR）+ 两条链路（在线问答、文档入库异步含 OCR/VLM/ASR）均已纳入 §8 结合点。

---

## 11. 【待确认】项

1. 部门基线级别映射表及其来源（SSO claim / 组织表 / 独立配置）；产品侧已给出建议默认值（财务/人事/合同/法务/质量=SENSITIVE，普通部门=INTERNAL），来源待定。
2. **共享 Agent 跨租户密级继承规则**：产品侧倾向采纳架构 fail-closed 口径（owner 工作区上限 + 跨租户默认 RESTRICTED/S3），但属越权边界业务判断，产品侧不拍板，已升级为需求 §9.2 第 16 项，请 team-lead 拉信息安全/法务确认。**在拍板前架构侧按 S3 fail-closed 保守实现**，待结论回填后再调整。
3. 本地推理资源规模与性能预算（GPU、QPS、首 token/端到端 SLA）。
4. 云 API 白名单域名与 Phase 2 目标占比/成本预算（对比 CL-03 GPU 资源）。
5. 级别变更审批角色与流程（是否纳入双人复核）。
6. SENSITIVE/RESTRICTED 合规解锁后是否永久禁止出域、是否允许专项评审例外（本期不预设）。
7. CL-02 签署时间点、灰度范围、审批流、回滚预案。
8. 现有模型 `Source` 标记完整性、自定义兼容端点是否需重分类。
> 已关闭：【待确认】"内容启发式是否纳入判定"——产品侧确认首期仅结构化人工打标，启发式不得作为放行依据。

---

## 12. 前后端契约确认（供前端专项设计对齐）

### 12.1 能力位（`/system/deployment-capabilities`）
- 新增两个 key：`hybrid.classification`、`hybrid.routing`，加入 `internal/handler/deployment_capabilities.go` 的 `DeploymentCapabilityKeys` 白名单。
- `DeploymentCapability` 结构做**向后兼容的增量扩展**（omitempty，不影响既有 key）：
```go
type DeploymentCapability struct {
    Supported  bool              `json:"supported"`
    Reason     string            `json:"reason,omitempty"`
    UnlockState string           `json:"unlock_state,omitempty"` // "locked" | "unlocked"
    Prereqs    []DeploymentPrereq `json:"prereqs,omitempty"`
    WhitelistSnapshot struct {
        CloudDomainCount int `json:"cloudDomainCount"` // 出站白名单中的云推理域名数
    } `json:"whitelist_snapshot,omitempty"`
}
type DeploymentPrereq struct {
    ID        string `json:"id"`        // CL-02 / SPEC-IF-01 / AC-13 / CL-08 / SPEC-IF-03
    Satisfied bool   `json:"satisfied"`
    Reason    string `json:"reason,omitempty"`
}
```
- `whitelist_snapshot.cloudDomainCount` **确认提供**，取自出站代理配置的实时快照（服务端计算，非客户端输入）。当前阶段恒为 **0**；前端将其纳入 fail-closed（缺字段或 >0 一律锁定）是正确且必要的——它正是"可证明地禁用"的前端证据。
- **服务端门禁为权威**：前端 fail-closed 判定（`supported===true && unlock_state==='unlocked' && 全部 prereqs.satisfied && whitelist_snapshot.cloudDomainCount===0`）仅作 UX 收敛；**服务端在启用云通道时必须独立复核同一组 prereqs 与白名单快照**，不信任前端。现有 `isDeploymentCapabilitySupported` 的 fail-open 语义保持不变，不得用于门禁。
- 当前阶段 `hybrid.routing.unlock_state = "locked"`，`whitelist_snapshot.cloudDomainCount = 0`，且 `prereqs` 中 CL-02 等项 `satisfied=false`。

### 12.2 审计筛选（`/api/v1/system/admin/audit-log/all`）
现有 `AuditLogQuery`（`internal/types/interfaces/audit_log.go:16`）无这些维度，需在服务端扩展 `parseAuditQuery`（`internal/handler/audit_log.go:272`）与仓储层过滤。字段口径确认如下：

| 参数 | 类型 | 口径（服务端权威定义） |
|------|------|----------------------|
| `dept_id` | string | 部门 ID，取自审计 Details 的 `dept_id` |
| `final_level[]` | enum[] | **仅接受 `PUBLIC/INTERNAL/SENSITIVE/RESTRICTED`，不接受 `UNKNOWN`**——fail-closed 保证 `final_level` 恒为合法枚举值；"未知级别"通过 `anomaly=true` 或 `level_degraded=true` 表达 |
| `endpoint_type` | enum | **`local` / `remote`**（与 `ModelSource` 一致；不要写 `cloud`，UI 文案可显示"云端"但 API 值固定 `remote`） |
| `egress_allowed` | bool | 映射 `RoutingDecision.AllowEgress`，服务端策略派生，非客户端输入 |
| `anomaly` | bool | 服务端谓词，不接受客户端自定义规则：`action LIKE 'routing.%' AND ((final_level IN ('SENSITIVE','RESTRICTED') AND endpoint_type='remote') OR (final_level IN ('SENSITIVE','RESTRICTED') AND allow_egress=true) OR level_degraded=true AND egress=true)`。当前阶段结果应恒为空，可直接作为 AC-13 验收断言 |
| `level_degraded` | bool | **建议新增**：原始观测缺失/非法/冲突而被强制置为 RESTRICTED 的记录（前端"未知级别"筛选的实际对应项） |
| `stage` | enum[] | **新增，确认纳入本期**：`LLM / Embedding / Rerank / VLM / ASR`（五类推理）。服务端在审计行上写入 `stage` 字段（单次推理调用一条记录，或决策记录内 `stages[]` 数组），按 `stage` 过滤。理由：US-12 要求按五类推理逐类核验 endpoint，缺此维度无法在审计台按类筛查远程调用 |
| `anomaly_type` | enum[] | **新增**：服务端统一定义四类，前端仅透传：`egress_violation`（敏感级别走 remote / allow_egress=true）、`override_blocked`（越权 SummaryModelID 被忽略）、`silent_fallback`（云失败静默改走云）、`level_anomaly`（判定缺失/非法/冲突/超时被强制 RESTRICTED）。与 `anomaly` 布尔的关系：`anomaly=true` 等价 `anomaly_type∈{egress_violation, silent_fallback}`（真正出域类）；`override_blocked`/`level_anomaly` 是 fail-closed 生效的防御事件，单独可查但不应判为"出域违规" |
| 分页 | — | 沿用 `after_id` 游标 + `next_cursor`，服务端过滤后再分页，前端不二次过滤 |

**US-12 五类推理 endpoint 可见性**：审计记录**必须支持按推理调用粒度返回**——每条五类推理调用写一条 `routing.inference` 行（含 `stage`、`endpoint_type`、`decision_id`），或在 `routing.decision` 行的 Details 中用 `endpoints{LLM,Embedding,Rerank,VLM,ASR}` map 逐类给出 endpoint。**不接受只返回单一 `endpoint_type`**，否则 US-12"五类推理各自 endpoint 可见 + 出站零记录"无法举证。

### 12.3 路由决策元数据（服务端写入，前端只读）
`routing.decision` 审计记录的 `Details` JSONB 固定包含：
`subject_id / dept_id / kb_ids / hit_doc_ids / each_doc_level / final_level / route_decision / endpoint_type / allow_egress / policy_version / timestamp / result`，另有 `level_degraded`、`anomaly_reason`（当异常时）。

**确认新增三项（供 US-10/US-11/US-4a 举证）**：
- `overrideAttempted: bool` —— 请求级 `SummaryModelID`/密级声明是否被服务端识别为越权并忽略（US-10 证据）；
- `fallbackToLocal: bool` —— 是否发生云失败后降级本地（US-11 证据，当前阶段恒 false）；
- `phaseBreakdown: [{phase:'A'|'B', level, stages[], endpointType}]` —— **确认提供**。服务端从 `LevelState` 的两阶段快照生成：`phase A` 的 `level = MAX(部门基线, 请求 KB 级别)`、`stages` 含 query embedding/rewrite；`phase B` 的 `level = MAX(Phase A, 命中文档级别)`、`stages` 含 rerank/LLM（及实际执行的 VLM/ASR）。这是 US-4a"两阶段单调不减"唯一可举证载体，不可省略；单调性断言 `Rank(phaseB.level) >= Rank(phaseA.level)` 由服务端在写入时校验。
- `endpoints: {LLM,Embedding,Rerank,VLM,ASR}` —— 逐类 endpoint map，满足 US-12 可见性。

**禁止写入 prompt 正文、命中片段原文、用户问题原文**；只记 ID、级别、长度哈希。前端"本地推理"标识取自 `endpoint_type=local`，不得由客户端密级声明推导。

### 12.4 `anomaly_reason` 取值域（供前端分类标签映射）
服务端权威枚举，与 `anomaly_type` 四类的对应关系：

| `anomaly_type` | `anomaly_reason` 取值 | 含义 |
|----------------|---------------------|------|
| `egress_violation` | `SENSITIVE_LEVEL_TO_REMOTE` / `RESTRICTED_LEVEL_TO_REMOTE` / `DEGRADED_LEVEL_WITH_EGRESS` | 敏感级别（或降级级别）请求被路由至 remote 或 allow_egress=true |
| `override_blocked` | `OVERRIDE_MODEL_REJECTED` / `OVERRIDE_LEVEL_REJECTED` | 请求级 `SummaryModelID` / 密级声明被服务端忽略（fail-closed 防御成功，非出域） |
| `silent_fallback` | `FALLBACK_TARGET_REMOTE` / `FALLBACK_UNAUDITED` | 云失败后静默改走任意外部端点（本期恒为 0） |
| `level_anomaly` | `LEVEL_MISSING` / `LEVEL_INVALID` / `LEVEL_CONFLICT` / `LEVEL_TIMEOUT` | 级别判定缺失/非法/来源冲突/超时，被强制置 RESTRICTED |

**注意**：`override_blocked` 与 `level_anomaly` 是防御生效事件，前端分类标签应与真正出域类（`egress_violation`/`silent_fallback`）在视觉上区分（如中性色 vs 告警色），避免把成功拦截误报为违规。

### 12.5 枚举命名
API/审计字段**一律使用英文枚举** `PUBLIC/INTERNAL/SENSITIVE/RESTRICTED`；`S0~S3` 仅可作 UI 展示简称，映射常量必须由前端定义在单一文件（如 `config/sensitivityLevel.ts`），不可在多处硬编码，且回传服务端必须用英文值。

### 12.6 fail-closed 级别口径裁决（US-11 与架构冲突）
需求侧 US-11 正文曾写 `SENSITIVE`，架构 §4.4/红线与需求 §3.2 写 `RESTRICTED(S3)`。**架构裁决：统一为 `RESTRICTED(S3)`**（需求侧已全文修订完毕），理由：
1. §3.2 是全局不变量——"级别缺失/非法/解析失败一律按 S3"；US-11 的 `SENSITIVE` 属措辞不一致，非有意放宽；
2. US-11 场景还包含"判定冲突/超时"，比单纯"缺失"更不确定，取最高级别才符合 fail-closed；
3. 前端与 Agent 侧均已按更严格的 S3 实现，改 S2 会造成三份文档回退。
此裁决不影响路由行为（S2/S3 均强制本地），仅统一审计 `final_level` 与举证口径。

---

## 附：不可妥协红线
1. `SENSITIVE(S2)/RESTRICTED(S3)` 或未知级别数据永不经任何外部模型 API。
2. 判定不确定一律 `RESTRICTED(S3)`（fail-closed），且不影响本地正常回答。
3. 跨级别命中按整次最高级别路由，禁止分片；级别单调不减。
4. 应用层路由失效时网络出站阻断仍须阻止出域。
5. 级别判定与路由必须是确定性代码，绝不交给模型；首期仅结构化人工打标。
6. 五类推理（LLM/Embedding/Rerank/VLM/ASR）统一纳入本地边界，检索片段视为敏感数据一部分。
7. 当前阶段云通道可证明地禁用，本文仅目标设计。
