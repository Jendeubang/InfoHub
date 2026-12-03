package auditguard

import (
	"net/http"
	"regexp"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/gin-gonic/gin"
)

type sensitiveRoute struct {
	method    string
	pattern   *regexp.Regexp
	operation string
}

// The five operation classes requiring two-person approval (CL-11).
var sensitiveRoutes = []sensitiveRoute{
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/users/status$`), "system.user.status"},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/promote$`), "system.admin.grant"},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/revoke$`), "system.admin.revoke"},
	{http.MethodPost, regexp.MustCompile(`^/api/v1/system/admin/auditors/set$`), "system.auditor.set"},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/tenants/[^/]+/members/[^/]+$`), "tenant.member.role"},
	{http.MethodPut, regexp.MustCompile(`^/api/v1/knowledge-bases/[^/]+$`), "kb.visibility"},
	{http.MethodPatch, regexp.MustCompile(`^/api/v1/knowledge-bases/[^/]+$`), "kb.visibility"},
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

// DualApprovalMiddleware blocks sensitive operations unless a valid, unexpired
// X-Approval-ID token bound to the same operation is present.
func DualApprovalMiddleware() gin.HandlerFunc {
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
		if _, err := VerifyApproval(token, operation); err != nil {
			logger.Warnf(c.Request.Context(), "[auditguard] invalid approval for %s: %v", operation, err)
			c.JSON(http.StatusLocked, gin.H{"error": "Invalid or expired approval", "operation": operation})
			c.Abort()
			return
		}
		c.Next()
	}
}
