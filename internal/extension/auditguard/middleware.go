package auditguard

import (
	"net/http"
	"regexp"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

type sensitiveRoute struct {
	method    string
	pattern   *regexp.Regexp
	operation string
}

// 真正受平台双人复核保护的高危管理与审计导出操作（CL-11）。
// 不拦截普通租户日常修改 KB 名称/描述或成员管理的接口，避免锁死租户业务。
var sensitiveRoutes = []sensitiveRoute{
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/users/status$`), "system.user.status"},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/users/reset-password$`), "system.password.reset"},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/promote$`), "system.admin.grant"},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/revoke$`), "system.admin.revoke"},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/auditors/set$`), "system.auditor.set"},
	{http.MethodGet, regexp.MustCompile(`^/api/v1/system/admin/audit-log/all/export$`), "audit.export"},
}

// OperationFor returns the dual-control operation name for a request path.
func OperationFor(method, path string) string {
	for _, route := range sensitiveRoutes {
		if route.method == method && route.pattern.MatchString(path) {
			return route.operation
		}
	}
	return ""
}

// DualApprovalMiddleware blocks sensitive operations unless a valid, unexpired,
// actor-bound, single-use X-Approval-ID token is present and atomically consumed.
func DualApprovalMiddleware(store *Store) gin.HandlerFunc {
	if store == nil {
		store = NewStore(nil)
	}
	return func(c *gin.Context) {
		operation := OperationFor(c.Request.Method, c.Request.URL.Path)
		if operation == "" {
			c.Next()
			return
		}
		token := c.GetHeader("X-Approval-ID")
		if token == "" {
			token = c.Query("approval_id")
		}
		if token == "" {
			logger.Warnf(c.Request.Context(), "[auditguard] missing approval for %s %s", c.Request.Method, c.Request.URL.Path)
			c.JSON(http.StatusLocked, gin.H{"error": "Dual approval required", "operation": operation})
			c.Abort()
			return
		}
		actorID, _ := types.UserIDFromContext(c.Request.Context())
		payload, err := VerifyApprovalForActor(token, operation, actorID)
		if err != nil {
			logger.Warnf(c.Request.Context(), "[auditguard] invalid approval for %s: %v", operation, err)
			c.JSON(http.StatusLocked, gin.H{"error": "Invalid or expired approval", "operation": operation})
			c.Abort()
			return
		}
		if err := store.ConsumeTokenJTI(c.Request.Context(), payload.JTI, actorID); err != nil {
			logger.Warnf(c.Request.Context(), "[auditguard] approval token replay/consume failed for %s: %v", operation, err)
			c.JSON(http.StatusLocked, gin.H{"error": "Approval token already used or invalid", "operation": operation})
			c.Abort()
			return
		}
		c.Next()
	}
}
