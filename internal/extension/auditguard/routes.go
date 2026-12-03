package auditguard

import (
	"net/http"

	"github.com/Tencent/WeKnora/internal/extension/chataudit"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

var allowedOperations = map[string]struct{}{
	"system.user.status":   {},
	"system.admin.grant":   {},
	"system.admin.revoke":  {},
	"system.auditor.set":   {},
	"tenant.member.role":   {},
	"kb.visibility":        {},
	"audit.export":         {},
}

type issueApprovalRequest struct {
	Operation  string   `json:"operation" binding:"required"`
	TargetRef  string   `json:"target_ref"`
	Approvers  []string `json:"approver_ids" binding:"required,len=2"`
}

// RegisterRoutes mounts the approval-token issuer. All calls pass through the
// same AuditReader guard as the console, so only admins/auditors can mint
// dual-control approvals.
func RegisterRoutes(v1 *gin.RouterGroup, guard gin.HandlerFunc) {
	group := v1.Group("/ext/auditguard", guard)
	group.POST("/approvals", func(c *gin.Context) {
		ctx := c.Request.Context()
		var req issueApprovalRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "detail": err.Error()})
			return
		}
		if _, ok := allowedOperations[req.Operation]; !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported operation", "operation": req.Operation})
			return
		}
		initiator, _ := types.UserIDFromContext(ctx)
		if initiator == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "authenticated user required"})
			return
		}
		token, expires, err := IssueApproval(req.Operation, req.TargetRef, initiator, req.Approvers)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		chataudit.EmitEvent(ctx, types.AuditActionApprovalGranted, "approval", token, map[string]any{
			"operation": req.Operation,
			"target":    req.TargetRef,
			"initiator": initiator,
			"approvers": req.Approvers,
			"expires_at": expires.Format(http.TimeFormat),
		})
		c.JSON(http.StatusOK, gin.H{
			"success":    true,
			"approval_id": token,
			"expires_at": expires,
			"operation":  req.Operation,
		})
	})
}
