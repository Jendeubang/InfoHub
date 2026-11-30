# 可见性权限回归矩阵

本矩阵锁定企业知识助手“谁能检索哪个知识库”的正确性，重点防止以下回归：

1. 多 KB 合并检索只校验 `primaryKB`，导致越过第二个 KB 的部门/白名单限制。
2. 权限被拒后仍把“无权”表述成“知识库中没有相关内容”。
3. `dept` 模式尚未配置授权时误伤正常上线（应 audit-only 放行）。
4. 请求级 `PermissionState` 跨请求泄漏，导致串话术。

矩阵中的自动化用例全部使用内存 fake（`VisibilityLookup` / `GrantLookup` / `LifecycleRule` /
`AuditLogService`），**不依赖真实数据库、外部服务或网络**。

## 如何运行

```bash
go test ./internal/extension/retrieval/... -run TestPermissionMatrix
go test ./internal/application/service/chat_pipeline/... -run 'TestPrepareMessages.*PermissionNote'
```

## 自动化矩阵（单测为权威）

| # | 场景 | 输入 / 前置条件 | 期望检索行为 | 期望状态 / 审计 | 覆盖用例 |
|---|------|----------------|--------------|----------------|----------|
| 1 | public 放行 | `level=public`；grant 查询被设为 panic | 不放宽也不收窄；`primary` 与 `KnowledgeBaseIDs` 原样透传；调用底层检索 | `PermissionDenied=false`；无审计 | `TestPermissionMatrixScopeVisibility/public_放行且不查询授权`、`TestPermissionMatrixGuardPublicAllowed` |
| 2 | dept 有权 | `level=dept`；`HasAnyGrant=true`；`CanAccess=true` | 放行 | `PermissionDenied=false` | `TestPermissionMatrixScopeVisibility/dept_有权` |
| 3 | dept 无权 | `level=dept`；`HasAnyGrant=true`；`CanAccess=false` | 返回空结果；**不调用**底层检索 | `PermissionDenied=true`；`retrieval.access_denied`/`failure` | `TestPermissionMatrixScopeVisibility/dept_无权`、`TestPermissionMatrixGuardDepartmentDenied`、`TestPermissionMatrixGuardDenyAlsoAudits` |
| 4 | whitelist 用户命中 | `level=whitelist`；白名单含该 `localUserID` | 放行 | `PermissionDenied=false` | `TestPermissionMatrixScopeVisibility/whitelist_用户命中`、`TestPermissionMatrixGuardWhitelistAllowed/alice` |
| 5 | whitelist 部门命中 | `level=whitelist`；`kb_whitelist_entry` 的 dept 记录命中用户部门 | 放行 | `PermissionDenied=false` | `TestPermissionMatrixScopeVisibility/whitelist_部门命中`、`TestPermissionMatrixGuardWhitelistAllowed/carol` |
| 6 | whitelist 未命中 | `level=whitelist`；用户与部门均不在白名单 | 拒绝（fail-closed） | `PermissionDenied=true` | `TestPermissionMatrixScopeVisibility/whitelist_用户与部门均未命中` |
| 7 | 未配置授权 warning 放行 | `level=dept`；`HasAnyGrant=false` | **放行**，正常调用底层检索 | `PermissionDenied=false`；`retrieval.guard_warning`/`success` | `TestPermissionMatrixScopeVisibility/未配置授权_warning_放行`、`TestPermissionMatrixGuardUnconfiguredGrantsWarnAndAllow` |
| 8 | 已配置授权但无本地身份 | `level=dept`；context 无 userID | 拒绝（fail-closed） | 拒绝错误 | `TestPermissionMatrixScopeVisibility/已配置授权但无身份_fail-closed` |
| 9 | 已配置授权但为合成身份 | `userID=system-7` | 拒绝（fail-closed） | 拒绝错误 | `TestPermissionMatrixScopeVisibility/已配置授权但为合成身份_fail-closed` |
| 10 | 多 KB 部分无权 | `primary=kb-prod`；`KnowledgeBaseIDs=[kb-prod,kb-ceo,kb-public]`；`kb-ceo` 无权 | 剔除 `kb-ceo`，仅以 `[kb-prod,kb-public]` 调用底层；`primary` 不变 | `PermissionDenied=true` | `TestPermissionMatrixMultiKBPartialDenial` |
| 11 | 多 KB 全部无权 | 两个 KB 均无权 | 返回空；**不调用**底层检索 | `PermissionDenied=true` | `TestPermissionMatrixMultiKBAllDenied` |
| 12 | 多 KB 全部无权（rerank 路径） | 同上，调用 `HybridSearchWithRerank` | 返回非空指针但 `Results` 为空；**不调用**底层 | `PermissionDenied=true` | `TestPermissionMatrixMultiKBAllDeniedWithRerank` |
| 13 | 主 KB 无权、备用 KB 有权 | `primary=kb-prod` 无权；`kb-other` 有权 | `primary` 切换到 `kb-other`，范围仅保留有权 KB | `PermissionDenied=true` | `TestPermissionMatrixMultiKBDeniedPrimaryMovesToAllowed` |
| 14 | PermissionState 基础语义 | 无状态 / 空 kbID / 重复注入 / 两个独立请求 | 无状态默认未拒绝；空 kbID 仅置位不记 ID；重复注入复用同一状态；状态不跨请求 | 见左 | `TestPermissionMatrixPermissionState` |
| 15 | 权限提示词注入（拒绝） | `PermissionDenied(ctx)=true` | 系统消息 `messages[0]` 含 `PermissionDeniedPromptNote` 且含统一话术原文 | — | `TestPrepareMessagesInjectsPermissionNoteWhenDenied` |
| 16 | 权限提示词注入（有引用） | 拒绝同时存在有权来源引用 | 提示词仍然注入（是否采用统一话术由模型判断） | — | `TestPrepareMessagesInjectsPermissionNoteWithCitations` |
| 17 | 权限提示词不注入（未拒绝/无状态） | `PermissionDenied(ctx)=false` 或 context 无状态 | 系统消息不含 “Permission boundary note” | — | `TestPrepareMessagesOmitsPermissionNoteWhenNotDenied`、`TestPrepareMessagesOmitsPermissionNoteWithoutState` |
| 18 | 话术一致性 | `PermissionDeniedPromptNote` 与 `PermissionDeniedReply` | 提示词必须包含统一话术逐字文本 | — | `TestPermissionMatrixPermissionState/统一话术与提示词保持一致` |

## 手工 / API 回归矩阵

以下步骤描述在**已具备相应测试数据的环境**中的人工核验方式；自动化用例使用 fake 复现了
同一组决策，不需要真实数据库即可获得等价判定。执行 API 核验时请只使用测试账号与测试数据。

| 场景 | API 操作 | 期望响应 / 现象 |
|------|----------|----------------|
| public KB | 任意登录用户对该 KB 发起检索提问 | 正常返回答案与引用；回答中不出现权限话术 |
| dept 有权 | 用户部门命中 `kb_dept_grant`（含祖先 `include_children`）后检索 | 正常返回答案与引用 |
| dept 无权 | 用户部门不在授权范围后检索 | 回答为统一话术：`当前问题涉及你没有权限访问的知识库。若需检索，请联系管理员申请相应权限。`；无来自该 KB 的引用；审计出现 `retrieval.access_denied` |
| whitelist 用户 | 以 `kb_whitelist_entry(subject_type=user)` 命中的账号检索 | 正常返回答案与引用 |
| whitelist 部门 | 以部门记录命中的账号检索 | 正常返回答案与引用 |
| whitelist 未命中 | 既非白名单用户、部门也不命中的账号检索 | 统一话术；无引用 |
| 未配置授权 | 新建 `dept` KB，未写任何 `kb_dept_grant`，随即检索 | 放行并正常回答；审计出现 `retrieval.guard_warning`（success） |
| 多 KB 部分无权 | 一次提问同时命中 `kb-prod`（有权）与 `kb-ceo`（无权） | 答案只引用 `kb-prod`；`kb-ceo` 内容绝不出现在引用或正文中 |
| 多 KB 全部无权 | 一次提问涉及的所有 KB 均无权 | 统一话术；空引用；不泄露任何 KB 内容 |
| 按 ID 读取 | 对无权 KB 中的文档直接请求详情 / 下载 / 分块 | 与检索一致的拒绝（403/404），不能通过猜 ID 绕过 |
| 话术一致性 | 触发拒绝后查看回答 | 回答逐字等于 `retrieval.PermissionDeniedReply`，不出现“知识库中没有相关内容” |

## 维护约定

- 修改 `guard.go` 的 `scopedSearch`、`scope.go` 的 `Apply` 或 `permission_state.go` 时，必须同步
  更新本矩阵并运行上述用例。
- 新增可见性级别或授权表时，在“自动化矩阵”新增一行并在
  `internal/extension/retrieval/permission_matrix_test.go` 增加对应用例。
- 严禁把请求级 `blocked` / `PermissionState` 放到服务单例字段上（并发写与跨请求串数据）。
