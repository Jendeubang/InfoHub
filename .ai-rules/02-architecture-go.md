# 02. Go 后端架构与可靠性规范

对应评审 Agent：`ArchitectureAgent`（权重 **25%**）

## 架构准则
1. **模块化与扩展注册**
   - 企业级增量能力统一放入 `internal/extension/<module>/`，通过 `internal/extension/registry` 注册开关并对齐 `/api/v1/system/capabilities`。
   - 新增或修改受控扩展路由时，必须在 `internal/router/router.go` 中挂载 `pageacl.RequirePageAccess`。
2. **租户与会话隔离**
   - 所有查询、写入与缓存键必须携带 `tenant_id` 作用域；MCP 工具必须使用调用方绑定身份的最新权限状态，禁止绕过权限过滤。
3. **错误处理与上下文透传**
   - HTTP handler 内禁止使用 `context.Background()`，优先透传 `c.Request.Context()`。
   - 业务代码严禁使用 `panic()` 处理可预期错误，统一返回明确 `error` 或标准 JSON 错误信封。
4. **并发与单飞控制**
   - 共享状态更新、token 刷新、启动期建表必须具备幂等与单飞/互斥保护，避免竞态与重复写库。
