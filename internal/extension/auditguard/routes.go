package auditguard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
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
type userInfoProvider interface {
	GetUsersByIDs(ctx context.Context, ids []string) (map[string]*types.User, error)
}

func RegisterRoutes(v1 *gin.RouterGroup, guard gin.HandlerFunc, users userInfoProvider, auditSvc interfaces.AuditLogService) {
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
		// CL-11: auditors are read-only reviewers and must not serve as
		// dual-control approvers for privileged operations.
		approverUsers, err := users.GetUsersByIDs(ctx, req.Approvers)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to resolve approvers"})
			return
		}
		for _, id := range req.Approvers {
			u, ok := approverUsers[id]
			if !ok {
				c.JSON(http.StatusBadRequest, gin.H{"error": "approver not found", "user_id": id})
				return
			}
			if u.IsSystemAuditor {
				c.JSON(http.StatusForbidden, gin.H{"error": "system auditors cannot be approvers", "user_id": id})
				return
			}
		}
		token, expires, err := IssueApproval(req.Operation, req.TargetRef, initiator, req.Approvers)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		approvalDetails, _ := json.Marshal(map[string]any{
			"operation": req.Operation,
			"target":    req.TargetRef,
			"initiator": initiator,
			"approvers": req.Approvers,
			"expires_at": expires.Format(http.TimeFormat),
		})
		tenantID, _ := types.TenantIDFromContext(ctx)
		digest := sha256.Sum256([]byte(token))
		approvalRef := "approval-" + hex.EncodeToString(digest[:])[:32]
		if auditSvc != nil {
			_ = auditSvc.Log(ctx, &types.AuditLog{
				TenantID:    tenantID,
				ActorUserID: initiator,
				Action:      types.AuditActionApprovalGranted,
				TargetType:  "approval",
				TargetID:    approvalRef,
				Outcome:     types.AuditOutcomeSuccess,
				Details:     types.JSON(approvalDetails),
			})
		}
		c.JSON(http.StatusOK, gin.H{
			"success":    true,
			"approval_id": token,
			"expires_at": expires,
			"operation":  req.Operation,
		})
	})
}
