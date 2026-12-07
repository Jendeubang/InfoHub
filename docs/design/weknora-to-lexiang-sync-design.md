# WeKnora → 乐享单向同步详细技术设计

> 版本：v1.0 终稿  
> 日期：2026-12-07  
> 范围：WeKnora → 乐享，单向同步，MVP 仅同步 `kb_document` 与 `message_artifact` 的正文/规范化 Markdown。  
> 状态：**可实施设计**。CL-02 当前未签字，真实受控文件禁止外发；MVP 仅使用非受控/测试数据。  
> 凭证：乐享 OpenAPI 凭证由外部注入，不读取 `.env`，不走 WorkBuddy 运行时，不输出明文密钥。

---

## 1. 项目定义与成功标准

### 1.1 一句话定义

在 WeKnora 中新增一个纯 Go 出站同步模块，通过事件触发与定时 checksum 补偿，将非受控的知识库文档正文和问答产物正文，幂等、可审计、可恢复地同步到乐享指定知识库的固定目录。

### 1.2 成功标准

| 指标 | 目标 |
|---|---|
| 一致性覆盖率 | ≥99%，基于源端与乐享端双向 checksum 比对 |
| 同步成功率 | ≥99.5% |
| 幂等率 | 100%，重复条目=0 |
| 覆盖审计率 | 100%，审计记录 pending 或 committed 均算已留痕 |
| 敏感拦截率 | 100%，敏感漏拦=0 |
| 失败可恢复率 | ≥99% |
| 受控阻断处置完整率 | 100%，blocked/denied 状态 + deny 审计 + 告警三项证据齐全 |

---

## 2. 已确认范围与边界

### 2.1 同步对象

| 对象 | source_type | 乐享目标父节点 |
|---|---|---|
| 知识库文档正文 | `kb_document` | `a378704bfd224be78ebe84621a15b9a5` |
| 问答产物正文 | `message_artifact` | `3dcf76f7dda841febcf7c7fed5844ffc` |

固定目标知识库：

```text
团队：企业知识库测试
space_id：5b0cd5742a304abf8a93c8c6b3b04d75
```

`company_from=731b1e4c9a9c11f1b7b2ea649dd4e079` 仅用于访问链接，不进入任何配置或数据库字段。

### 2.2 触发方式

- 主触发：进程内领域事件。
  - `document.published`
  - `artifact.created`
- 兜底触发：定时 checksum 补偿。
  - (a) 源端 checksum 与 `SyncState.source_hash` 比对，发现漏同步；
  - (b) 回读乐享正文 checksum 与 `SyncState.target_hash` 比对，发现乐享端人工修改。
- 手动触发与死信重放：运维接口触发，`trigger=replay`。

> 进程内事件非持久化，不允许作为唯一一致性来源；定时补偿不可省略。

### 2.3 冲突策略

业务已确认：`conflict_policy=overwrite`。

但存在合规优先级：

```text
目标端回读内容判定为非受控 → 允许 overwrite
目标端回读内容判定为受控/敏感/判定不明 → 不覆盖，state=blocked→denied，deny 审计 + 告警转人工
```

即：**受控拦截优先于 overwrite**。

### 2.4 明确不做

- 不做乐享 → WeKnora 反向同步；
- 不做双向同步；
- 不引入 LLM 改写、摘要、分类或自动决策；
- 不新增 Java 服务、不新增 MQ；
- 附件不进 MVP，`apply_upload` 仅保留适配层占位；
- 不自动删除乐享条目；
- CL-02 签字前不上传真实受控文件；
- 不设置任何合规 bypass 开关。

---

## 3. 总体架构

### 3.1 架构图

```mermaid
flowchart TD
    EV[领域事件 Trigger<br/>document.published / artifact.created] --> ENQ[Enqueue]
    CRON[ChecksumReaper<br/>双向 checksum 补偿] --> ENQ
    API[手动触发 / 死信重放] --> ENQ

    ENQ --> JOB[sync_job<br/>pending]
    JOB --> WORKER[SyncWorker<br/>pending→syncing CAS]

    WORKER --> SR[SourceReader<br/>kb_document / message_artifact]
    SR --> NM[Normalizer<br/>规范化正文 + source_hash]
    NM --> GATE1[ComplianceGate<br/>源端 fail-closed]
    GATE1 --> GATE2[目标端回读判定<br/>blocked/denied 优先]
    GATE2 --> WAL[WALCoordinator<br/>T1 审计 pending + 锁映射行]
    WAL --> LW[LexiangWriter<br/>CreateEntry / UpdatePage]
    LW --> AD[lexiang adapter<br/>OpenAPI / 重试 / 限流 / 熔断]
    AD --> LX[乐享 OpenAPI<br/>固定 space + parent_entry]

    AD --> T2[T2 回填<br/>committed + overwrite_after_hash]
    T2 --> SS[(sync_state)]
    WAL --> AUD[(AuditLog<br/>CL-11 签名水印)]

    SS -. source_hash / target_hash .-> CRON
```

### 3.2 模块目录

```text
internal/extension/lexiangsync/
  model.go
  ports.go
  repository_ports.go
  config.go

internal/application/service/
  sync_orchestrator.go
  sync_worker.go
  checksum_reaper.go
  retry_scheduler.go
  audit_recorder.go
  normalizer.go
  wal_coordinator.go

internal/application/repository/
  sync_state_repo.go
  sync_target_mapping_repo.go
  sync_job_repo.go

internal/application/adapter/event/
  event_adapter.go

internal/application/adapter/lexiang/
  client.go
  auth.go
  create_entry.go
  update_page.go
  read_page.go
  retry.go
  circuit_breaker.go

internal/api/
  handler_lexiang_sync.go
```

依赖方向：

```text
api → application/service → extension/lexiangsync（端口）
service → repository / adapter（构造函数注入）
adapter/event → service.Enqueue
adapter/lexiang → 实现 extension/lexiangsync.writer 端口
```

禁止循环依赖；领域层不 import application 或 adapter。

### 3.3 核心组件

| 组件 | 职责 |
|---|---|
| SourceReader | 读取文档正文、问答产物正文与稳定元数据 |
| Normalizer | 生成规范化 Markdown 与 `source_hash` |
| ComplianceGate | 源端/目标端 fail-closed 合规判定 |
| WALCoordinator | 覆盖前写 pending 审计、锁映射行、补偿 T2 回填 |
| LexiangWriter | 创建/更新乐享页面，处理幂等与覆盖 |
| lexiang adapter | OpenAPI 鉴权、重试、限流、熔断、回读 |
| ChecksumReaper | 源端与乐享端双向 checksum 补偿 |
| SyncState | 保存 source→target 映射、双 hash、状态、重试信息 |
| AuditLog | 复用现有审计与 CL-11 签名水印，不另建审计表 |

---

## 4. 关键数据流

### 4.1 kb_document 同步

```text
document.published
  → Enqueue(source_type=kb_document, source_id, source_version)
  → sync_job pending
  → SyncWorker CAS pending→syncing
  → SourceReader 读取文档正文
  → Normalizer 生成规范化 Markdown + source_hash
  → ComplianceGate 源端判定，非受控才继续
  → ChecksumReaper/WAL 前置判定
  → 无 sync_state 记录：CreateEntry → target_entry_id → state=synced
  → hash 相同：state=skipped
  → hash 变化：回读乐享正文 → 目标端受控判定 → WAL → UpdatePage → T2 回填
  → RecordOutcome + AuditLog
```

目标父节点：

```text
a378704bfd224be78ebe84621a15b9a5
```

### 4.2 message_artifact 同步

```text
artifact.created
  → Enqueue(source_type=message_artifact, source_id, source_version)
  → 同 kb_document 主链路
  → 多版本仅最新版本生效，旧版本入队即 skipped
  → 目标父节点：3dcf76f7dda841febcf7c7fed5844ffc
```

问答产物更可能含敏感内容，因此源端与目标端门禁都执行相同 fail-closed 规则。

### 4.3 覆盖链路 WAL

```text
T1 本地事务：
  - 写 AuditLog details.status=pending
  - 写 audit_id / decision / result=blocked / overwrite_before_hash / overwrite_before_summary
  - 锁 sync_state 映射行
  - T1 失败：不调用乐享，任务失败并被补偿

远程调用（第二阶段）：
  - 回读乐享正文，确认当前状态
  - 目标端受控判定：受控/不明 → blocked→denied + deny 审计 + 告警，不覆盖
  - 非受控 → block_update_page 覆盖

T2 回填：
  - AuditLog status=committed
  - overwrite_after_hash
  - sync_state.source_hash / target_hash / state=synced / last_audit_id
  - 回填失败保留 pending，由 ReplayPendingAudits 补偿
```

> 注意：不同专项文档对 T1/T2/T3 的命名有历史差异。本设计统一采用“T1 审计预写 → 远程乐享覆盖 → T2 本地回填”三段表述；问题单和代码中不再使用 T3 作为权威阶段名。

### 4.4 受控目标阻断

回读乐享正文后，若判定受控/敏感/不明：

```text
state: blocked → denied（人工拒绝后）
decision: deny
result: blocked（自动阻断）或 denied（人工拒绝）
overwrite_before_summary: NULL
action: 不调用 UpdatePage
audit: deny 审计 + alert_id
notify: 告警转人工
```

`blocked`、`denied`、`dead` 三态不可合并：

| 状态 | 含义 |
|---|---|
| `blocked` | 自动门禁命中受控，待人工处理，中间态 |
| `denied` | 人工复核拒绝，合规终态 |
| `dead` | 重试耗尽/不可恢复，技术死信终态 |

---

## 5. 幂等、hash 与状态机

### 5.1 双键模型

| 键 | 构成 | 用途 |
|---|---|---|
| 映射键 | `UQ(source_type, source_id)` | 一个源对象只映射一个乐享 `target_entry_id` |
| 去重/并发键 | `(source_type, source_id, source_version)` | 同版本重复事件去重，防低版本覆盖高版本 |

`mapping_id` 是普通字段，仅用于目标白名单校验，不进入唯一键。

### 5.2 hash 口径

- `source_hash`：对规范化 SyncPayload 的语义摘要做 SHA-256。
- `target_hash`：对回读乐享正文规范化 Markdown 做 SHA-256。
- `checksum` 仅是可观测埋点别名，不落库。
- 排除：源 ID、source_version、created/updated、company_from、trace_id、随机排序集合、附件标识。
- 包含：标题、规范化正文、稳定来源引用、稳定元数据。

### 5.3 权威状态

最终八态顺序固定：

```text
pending / syncing / synced / failed / skipped / blocked / denied / dead
```

`running/success` 为废弃旧称，禁止出现在字段值、DDL、断言和日志中。

状态与 result 映射：

| state | result |
|---|---|
| synced | success |
| blocked | blocked |
| denied | denied |
| dead | failed |
| syncing / skipped / failed | 中间/技术态 |

主要转换：

```text
new → pending
pending → syncing（CAS）
syncing → synced / failed / skipped / blocked / dead
blocked → synced（人工放行后 replay）
blocked → denied（人工拒绝）
denied → pending（仅人工显式 reopen/replay）
dead → pending（人工重放）
```

---

## 6. 数据模型

### 6.1 三张表

| 表 | 用途 |
|---|---|
| `sync_target_mapping` | 固定目标映射、白名单、启用状态 |
| `sync_state` | source→target 映射、source_hash、target_hash、状态、重试信息 |
| `sync_job` | 每次同步任务流水、幂等键、重试与审计关联 |

审计复用现有 `audit_logs`，不新建 `sync_audit`。

### 6.2 sync_state 关键字段

```text
source_type
source_id
source_version
mapping_id
target_space_id
target_parent_id
target_entry_id
source_hash
target_hash
overwrite_before_hash
overwrite_after_hash
state
trigger
conflict_policy
result
decision
last_audit_id
last_error
attempt_count
retry_at
last_sync_at
last_checked_at
row_version
deleted_at
```

唯一约束：

```text
UQ(source_type, source_id)
```

### 6.3 AuditLog 覆盖字段

落在 `details` JSON：

```text
decision = allow | deny
result = success | blocked | denied | failed
override_existing_target = true
overwrite_before_hash
overwrite_after_hash
overwrite_before_summary   // nullable，受控时 NULL
operator = system
trigger = event | checksum | replay
audit_id
alert_id
status = pending | committed
credential_fingerprint
watermark
```

CL-11 水印：

```text
AuditExportSignature + domain-separated kind = lexiang_overwrite
```

### 6.4 迁移号段

本次乐享同步专用：

```text
PG:    000155 ~ 000157
SQLite:000061 ~ 000063
```

原因：

- 实盘最高 PG `000151`，SQLite `000057`；
- 混合部署设计已预留 PG `000152~000154` / SQLite `000058~000060`；
- 乐享同步后续顺延。

---

## 7. 后端接口设计

### 7.1 HTTP API

统一前缀：

```text
/api/v1/sync
```

| API | Method | 权限点 | 用途 |
|---|---|---|---|
| `/sync/trigger` | POST | `sync:trigger` | 手动触发同步 |
| `/sync/status` | GET | 源读权限 | 查询同步状态 |
| `/sync/mapping` | GET | `sync:mapping:read` | 查询映射 |
| `/sync/mapping` | POST | `sync:mapping:write` | 更新映射，建议复核 |
| `/sync/retry` | POST | `sync:retry` | 重试失败任务 |
| `/sync/deadletter/replay` | POST | `sync:deadletter:replay` | 死信重放 |
| `/sync/jobs` | GET | `sync:mapping:read` | 运维看板 |

统一响应：

```json
{
  "code": 0,
  "message": "ok",
  "data": {},
  "request_id": "..."
}
```

### 7.2 错误码

| 错误码 | 含义 |
|---|---|
| 40001 | 参数错误 |
| 40301 | 合规拒绝，fail-closed |
| 40302 | 越权 |
| 40401 | 未找到 |
| 40901 | 白名单越界或在途任务 |
| 42901 | 限流 |
| 50001 | 内部或乐享 5xx/超时 |
| 50002 | WAL T1 审计预写失败，不调用乐享 |

### 7.3 核心端口

```go
type SourceReader interface {
    ReadDocument(ctx context.Context, id string) (*SourceRecord, error)
    ReadArtifact(ctx context.Context, id string) (*SourceRecord, error)
    ListForChecksum(ctx context.Context, since time.Time) ([]*SourceRecord, error)
}

type Normalizer interface {
    Normalize(ctx context.Context, rec *SourceRecord) (*SyncPayload, string, error)
}

type ComplianceGate interface {
    Check(ctx context.Context, payload *SyncPayload) (Decision, error)
    CheckReadback(ctx context.Context, htmlOrMarkdown string, meta map[string]any) (Decision, error)
}

type LexiangWriter interface {
    CreateEntry(ctx context.Context, req *CreateEntryReq) (*WriteResult, error)
    UpdatePage(ctx context.Context, req *UpdatePageReq) (*WriteResult, error)
    ReadPageMarkdown(ctx context.Context, entryID string) (string, string, error)
}

type RetryScheduler interface {
    Next(ctx context.Context, job *SyncJob, attempt int, cause error) (time.Time, bool)
}
```

---

## 8. 乐享 OpenAPI 适配

### 8.1 已实测能力

| 能力 | 逻辑接口 |
|---|---|
| 创建页面 | `entry_create_entry(entry_type=page, parent_entry_id, name)` |
| 更新页面 | `block_fetch_page` + `block_update_page` |
| 回读正文 | `entry_describe_ai_parse_content` 或 `block_fetch_page` |
| 文件上传 | `apply_upload`，MVP 不接入 |
| 外部幂等键 | 未见，必须本地映射兜底 |

### 8.2 适配策略

- 超时：连接 3s，请求 15s；
- 重试：仅 5xx、超时、429；
- 不重试：4xx 鉴权/参数错误；
- 退避：指数退避，建议 base 5s，max 15min，最多 8 次【可按运维口径调整】；
- 限流：令牌桶；
- 熔断：连续 10 次 5xx 熔断 30s；
- 降级：任务保留 pending，等待补偿；
- 禁止记录密钥和正文，只记录脱敏指纹。

---

## 9. 安全与合规

### 9.1 合规门禁

- CL-02 当前未签；
- 真实受控文件禁止外发；
- fail-closed：判定不明按受控处理；
- 脱敏不等于放行；
- 不设任何 bypass 开关；
- MVP 仅非受控/测试数据。

### 9.2 两道独立门禁

1. 源端门禁：读取源对象后、创建/调用乐享前执行；
2. 目标端回读门禁：发现乐享端人工修改、准备覆盖前执行。

目标端受控时，覆盖不得执行。

### 9.3 凭证

- 外部注入；
- 启动即校验，fail-fast；
- 不读 `.env`；
- 不走 WorkBuddy 运行时；
- 日志、错误栈、审计、指标中不出现明文；
- 仅记录 `sha256(token)[:8]` 等脱敏指纹。

### 9.4 双人复核

MVP 默认关闭，但保留 `ReviewGate` 接口：

```go
type ReviewGate interface {
    Required(ctx context.Context, payload *SyncPayload) (bool, error)
}
```

后续敏感或证据包外发可启用。

---

## 10. 可观测性

### 10.1 埋点字段

```text
source_type
source_id
source_version
checksum
target_space
target_parent
target_entry_id
trigger
conflict_policy
result
audit_id
timestamp
cost_ms
```

`decision` 通过 `audit_id` 关联审计记录。

### 10.2 核心指标

| 指标 | 目标/告警 |
|---|---|
| 同步成功率 | ≥99.5% |
| 幂等率 | 100%，重复条目=0 |
| 覆盖审计率 | 100% |
| 敏感漏拦 | 0 |
| 受控阻断处置完整率 | 100% |
| 一致性覆盖率 | ≥99%，双向 checksum 定义 |
| 死信数 | 增长即 P1 |
| 缺审计覆盖 | P0 |
| 密钥明文 | P0 一票否决 |

### 10.3 告警

P0：

- 密钥明文或读取 `.env`；
- 受控外发或漏拦；
- 越权写非白名单目标；
- 幂等失效导致重复条目；
- 覆盖无审计；
- fail-closed 失效或存在 bypass；
- 受控阻断派生数据绕过门禁。

---

## 11. 测试与验收

### 11.1 测试环境红线

- 只用非受控/测试数据；
- 乐享测试条目统一加 `[QA-TEST]` 标识；
- 测试凭证外部注入；
- 不自动删除乐享条目；
- 真实受控文件不得进入测试夹具、日志、快照、摘要。

### 11.2 核心回归

| 用例 | 验收 |
|---|---|
| TC-01 | kb_document 同步到指定 space/parent，写 source_hash/target_entry_id |
| TC-02 | message_artifact 仅最新有效，跨类型同 ID 不串线 |
| TC-03 | 事件丢失后 checksum 补偿补同步 |
| TC-04 | 同版本重复事件不重复创建，低版本不覆盖高版本 |
| TC-05 | 乐享人工修改后，非受控目标 overwrite + WAL 审计 |
| TC-05N4 | 目标端受控 → 不覆盖、denied/deny/result=denied、告警 |
| TC-06 | 源端受控 fail-closed，零乐享写请求 |
| TC-07 | 凭证全程无明文，不读 `.env` |
| TC-08 | 失败重试、死信、按 source_id 重放闭合 |
| MIG | 三表 up/down、唯一键、乐观锁，迁移号正确 |

### 11.3 Go/No-Go

Go 条件：

- 冒烟 100%；
- US-01~US-08 全过；
- 无 P0/P1 未关闭；
- 无一票否决项；
- 北极星指标达标；
- SEC-01~05/09/10 通过；
- 灰度回滚就绪。

No-Go：

- 任一票否决；
- 真实受控外发；
- 覆盖无审计；
- fail-closed 失效；
- 凭证载体未确认；
- 指标不达标。

---

## 12. 实施步骤

| 步骤 | 内容 |
|---|---|
| P0 | 建三表迁移、固定目标映射种子、仓储接口 |
| P1 | SourceReader + Normalizer + source_hash |
| P2 | ComplianceGate + 目标端回读门禁 |
| P3 | lexiang adapter：CreateEntry/UpdatePage/ReadPageMarkdown |
| P4 | WALCoordinator + AuditLog 回填补偿 |
| P5 | SyncWorker + ChecksumReaper + 双键幂等 |
| P6 | HTTP API + 可观测性 + 灰度开关 |
| P7 | 测试环境联调、A/B/C 验收、证据包演练 |

---

## 13. 风险与待确认

### 13.1 已冻结项

以下不再讨论：

- 方向：WeKnora → 乐享；
- CL-02 未签，fail-closed，不设 bypass；
- 附件 Won't；
- overwrite 仅适用于非受控目标；
- 八态顺序 `pending/syncing/synced/failed/skipped/blocked/denied/dead`；
- 字段 `source_hash/target_hash/overwrite_before_hash/overwrite_after_hash`；
- 三表 + 复用 AuditLog；
- 迁移号 PG `000155~000157` / SQLite `000061~000063`。

### 13.2 实施前待确认

1. 乐享 OpenAPI 凭证注入载体与轮换机制；
2. 受控/敏感判定依据与白名单放行人；
3. 乐享直连 API 的具体 path、字段、限流阈值；
4. FindChildBySource / Source 字段是否开放（仅作为第二道幂等防线，不作 MVP 依赖）；
5. checksum 比对范围与回读频率；
6. 定时补偿周期与分布式锁方案；
7. 重试阈值与死信保留期；
8. `message_artifact` 是否需要人工审核后再同步；
9. 测试数据脱敏标准与清理责任人；
10. 审计保留期与通知被覆盖方的机制。

---

## 14. 结论

本设计采用纯 Go 单体扩展模块，以固定目标白名单、双键幂等、双向 checksum 补偿、WAL 覆盖审计和 fail-closed 合规门禁，保证 WeKnora 内容单向、可审计、可恢复地同步到乐享。

当前阶段只允许非受控/测试数据跑通链路。真实受控文件必须等 CL-02 签字、信息安全与法务确认后再评估放行。
