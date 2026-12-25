# 01. 安全与合规规范

对应评审 Agent：`SecurityAgent`（权重 **35%**）

## 强制红线（P0 — 阻断合并）
1. **认证凭证边界**
   - Access Token 仅允许驻留纯内存（`frontend/src/utils/storageKeys.ts` 的 `setAccessToken` / `getAccessToken`），严禁写入 `localStorage` / `sessionStorage`。
   - Refresh Token 必须由后端通过 `HttpOnly; Secure; SameSite=Lax; Path=/api/v1/auth` Cookie 下发与轮转，严禁前端持久化。
   - 任何日志、测试输出、截图或提交代码中严禁包含真实 JWT、Bearer Token、API Key、私钥、密码或 `.env` 内容。
2. **密钥与敏感配置管理**
   - 所有第三方凭证必须通过环境变量或 GitHub Secrets 注入。

## 高危准则（P1）
3. **鉴权与隔离**
   - 所有企业扩展接口必须挂载 RBAC 守卫，受页面权限矩阵控制的接口必须挂载 `pageacl.RequirePageAccess`。
   - 群聊数据检索与沉淀必须严格按 `chat_id` 隔离，禁止跨群串密。
   - 无隔离沙箱部署下，技能包上传/安装写入端点必须经过 `handler.RequireSandboxEnabled` 熔断，默认包大小上限收紧为 `20MB`。
4. **Web 安全头与 XSS 防护**
   - 容器 Nginx 必须通过 `$forwarded_proto` map 透传上游 `X-Forwarded-Proto`，禁止用 `$scheme` 覆写 `https`。
   - 严禁重新添加废弃的 `X-XSS-Protection`。
   - `frontend/index.html` 禁止新增内联 `<script>`，统一外置到 `frontend/public/*.js`。
   - 使用 `v-html` 时必须经过 DOMPurify / `sanitizeHTML` 清洗。
5. **SQL 安全**
   - 禁止使用 `fmt.Sprintf` 直接拼接 SQL，统一使用 GORM 参数化占位符。
