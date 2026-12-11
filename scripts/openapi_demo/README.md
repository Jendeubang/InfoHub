# 外部业务系统 Open API 对接示例（`/api/open/v1/*`）

本目录提供面向 **ERP（如金蝶云星空）、OA、CRM、客服系统** 等第三方系统的最小化对接范例，帮助开发团队在 5 分钟内跑通「业务单据自动推送 → 员工身份透传检索 → 托管智能问答 → 离职员工自动拦截」完整闭环。

## 目录内容

| 文件 | 说明 | 依赖 |
| :--- | :--- | :--- |
| `erp_sync_and_ask.py` | 端到端 Python 演练脚本（覆盖 6 个端点、幂等跳过/更新、员工透传、SSE 流式问答与自动清理） | 仅 Python 3 标准库（零第三方依赖） |
| `curl_examples.sh` | 全部 6 个端点的 `curl` 速查范例，适合 Java / C# / Node 等后端对照改写 | `curl` |

## 前置准备

1. 在管理台 **系统设置 → API 密钥** 创建一把租户级 API Key：
   - 勾选所需最小权限能力位：`retrieve`（纯召回）、`chat`（托管问答）、`ingest`（文档写入/删除）、`impersonate`（启用 `X-Acting-User-ID` 员工身份透传时勾选）；
   - 按需限定该密钥允许访问的知识库 ID 范围。
2. 确认服务端环境变量 `FEATURE_OPEN_API_ENABLED=true`（`enterprise` / `regulated` 档位默认开启）。

## 快速运行（Python 零依赖示例）

```bash
python scripts/openapi_demo/erp_sync_and_ask.py \
  --base-url http://127.0.0.1:8080 \
  --api-key sk-your-tenant-api-key \
  --kb-id <目标知识库ID> \
  --acting-user <在职员工企微userid或本地user_id>
```

常用可选参数：
- `--stream`：使用 SSE 流式输出验证 `POST /api/open/v1/ask`；
- `--disabled-user <离职员工ID>`：同步验证离职/禁用员工请求被 `403 USER_DISABLED` 拦截；
- `--keep-doc`：演练后保留推送的演示文档（默认演练结束后自动 `DELETE` 清理，不留脏数据）。

## 关键请求头与错误码速查

| 项目 | 说明 |
| :--- | :--- |
| `X-API-Key` | 必填，租户级 API 密钥 |
| `X-Acting-User-ID` | 可选，传入员工企微 `userid` 或本地 `user_id`，自动按该员工真实部门树与白名单执行权限过滤 |
| `401 UNAUTHORIZED` | 缺失或无效 API Key |
| `403 CAPABILITY_DENIED` | 密钥未开通对应能力位（如缺少 `ingest` 或 `chat`） |
| `403 KB_SCOPE_DENIED` | 请求的知识库不在密钥允许的知识库范围内 |
| `403 USER_DISABLED` | `X-Acting-User-ID` 对应员工已在企微离职或被禁用，强制拒绝 |
| `429 RATE_LIMITED` | 触发令牌桶限流，按响应头 `Retry-After` 重试 |
