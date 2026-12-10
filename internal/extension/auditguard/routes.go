package auditguard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/wecomnotify"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

type createRequestBody struct {
	Operation string `json:"operation" binding:"required"`
	TargetRef string `json:"target_ref"`
	Reason    string `json:"reason"`
}

var allowedOperations = map[string]struct{}{
	"system.user.status":    {},
	"system.password.reset": {},
	"system.admin.grant":    {},
	"system.admin.revoke":   {},
	"system.auditor.set":    {},
	"audit.export":          {},
}

type userInfoProvider interface {
	GetUsersByIDs(ctx context.Context, ids []string) (map[string]*types.User, error)
}

type routeGuards interface {
	AuditReader() gin.HandlerFunc
	SystemAdmin() gin.HandlerFunc
}

func RegisterRoutes(v1 *gin.RouterGroup, g routeGuards, store *Store, users userInfoProvider, auditSvc interfaces.AuditLogService) {
	if store == nil {
		store = NewStore(nil)
	}
	group := v1.Group("/ext/auditguard")

	// 旧单人自签接口已废弃：双控必须由两位不同系统管理员使用本人登录态分别确认。
	group.POST("/approvals", g.AuditReader(), func(c *gin.Context) {
		c.JSON(http.StatusGone, gin.H{
			"error": "Direct self-issued dual approval is disabled. Create an approval request via POST /ext/auditguard/requests and obtain approvals from two distinct system admins.",
		})
	})

	// 1. 发起双人复核工单（系统管理员可发起全部受控操作；安全审计员仅可发起 audit.export）。
	group.POST("/requests", g.AuditReader(), func(c *gin.Context) {
		ctx := c.Request.Context()
		var body createRequestBody
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "detail": err.Error()})
			return
		}
		if _, ok := allowedOperations[body.Operation]; !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported operation", "operation": body.Operation})
			return
		}
		initiator, _ := types.UserIDFromContext(ctx)
		if initiator == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "authenticated user required"})
			return
		}
		if !types.IsSystemAdminFromContext(ctx) && body.Operation != "audit.export" {
			c.JSON(http.StatusForbidden, gin.H{"error": "only system administrators can initiate this operation"})
			return
		}
		tenantID, _ := types.TenantIDFromContext(ctx)
		req, err := store.CreateRequest(ctx, tenantID, body.Operation, strings.TrimSpace(body.TargetRef), strings.TrimSpace(body.Reason), initiator)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create approval request"})
			return
		}
		wecomnotify.NotifyDualControl(ctx, wecomnotify.DualControlEvent{
			TenantID:    tenantID,
			RequestID:   req.ID,
			Operation:   req.Operation,
			TargetRef:   req.TargetRef,
			Reason:      req.Reason,
			Stage:       "created",
			InitiatorID: initiator,
			ActorID:     initiator,
		})
		c.JSON(http.StatusCreated, gin.H{"success": true, "data": req})
	})

	// 2. 查看审批工单列表（系统管理员看全量待审工单，审计员仅看本人发起工单）。
	group.GET("/requests", g.AuditReader(), func(c *gin.Context) {
		ctx := c.Request.Context()
		initiator, _ := types.UserIDFromContext(ctx)
		includeAll := types.IsSystemAdminFromContext(ctx)
		status := strings.TrimSpace(c.Query("status"))
		rows, err := store.ListRequests(ctx, initiator, includeAll, status, 50)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list approval requests"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
	})

	// 3. 系统管理员以本人登录态审批工单（必须非发起人、非审计员、账号启用态）。
	group.POST("/requests/:id/approve", g.SystemAdmin(), func(c *gin.Context) {
		ctx := c.Request.Context()
		approverID, _ := types.UserIDFromContext(ctx)
		if approverID == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "authenticated user required"})
			return
		}
		if users != nil {
			found, err := users.GetUsersByIDs(ctx, []string{approverID})
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to verify approver"})
				return
			}
			u, ok := found[approverID]
			if !ok || !u.IsActive || u.Status == string(types.UserStatusDisabled) {
				c.JSON(http.StatusForbidden, gin.H{"error": "approver account is not active"})
				return
			}
			if u.IsSystemAuditor || !u.IsSystemAdmin {
				c.JSON(http.StatusForbidden, gin.H{"error": "only active system administrators (non-auditors) can approve"})
				return
			}
		}
		row, justApproved, err := store.Approve(ctx, c.Param("id"), approverID)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrRequestNotFound) {
				status = http.StatusNotFound
			} else if errors.Is(err, ErrApproverIsInitiator) || errors.Is(err, ErrDuplicateApprover) {
				status = http.StatusForbidden
			} else if errors.Is(err, ErrRequestNotPending) || errors.Is(err, ErrRequestExpired) {
				status = http.StatusConflict
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
		if justApproved && auditSvc != nil {
			approvalDetails, _ := json.Marshal(map[string]any{
				"request_id": row.ID,
				"operation":  row.Operation,
				"target":     row.TargetRef,
				"initiator":  row.InitiatorID,
				"approvers":  []string{row.Approver1ID, row.Approver2ID},
				"expires_at": row.ExpiresAt.Format(time.RFC3339),
			})
			digest := sha256.Sum256([]byte(row.TokenJTI))
			_ = auditSvc.Log(ctx, &types.AuditLog{
				TenantID:    row.TenantID,
				ActorUserID: approverID,
				Action:      types.AuditActionApprovalGranted,
				TargetType:  "approval",
				TargetID:    "approval-" + hex.EncodeToString(digest[:])[:32],
				Outcome:     types.AuditOutcomeSuccess,
				Details:     types.JSON(approvalDetails),
			})
		}
		stage := "approved_step1"
		if justApproved {
			stage = "approved_final"
		}
		wecomnotify.NotifyDualControl(ctx, wecomnotify.DualControlEvent{
			TenantID:    row.TenantID,
			RequestID:   row.ID,
			Operation:   row.Operation,
			TargetRef:   row.TargetRef,
			Reason:      row.Reason,
			Stage:       stage,
			InitiatorID: row.InitiatorID,
			ActorID:     approverID,
		})
		c.JSON(http.StatusOK, gin.H{"success": true, "data": row})
	})

	// 4. 驳回工单（仅系统管理员）。
	group.POST("/requests/:id/reject", g.SystemAdmin(), func(c *gin.Context) {
		ctx := c.Request.Context()
		actorID, _ := types.UserIDFromContext(ctx)
		row, err := store.Reject(ctx, c.Param("id"), actorID)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrRequestNotFound) {
				status = http.StatusNotFound
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
		wecomnotify.NotifyDualControl(ctx, wecomnotify.DualControlEvent{
			TenantID:    row.TenantID,
			RequestID:   row.ID,
			Operation:   row.Operation,
			TargetRef:   row.TargetRef,
			Stage:       "rejected",
			InitiatorID: row.InitiatorID,
			ActorID:     actorID,
		})
		c.JSON(http.StatusOK, gin.H{"success": true, "data": row})
	})

	// 5. 发起人领取单次消费审批令牌（仅工单达标 approved 且未过期时可领取）。
	group.POST("/requests/:id/token", g.AuditReader(), func(c *gin.Context) {
		ctx := c.Request.Context()
		callerID, _ := types.UserIDFromContext(ctx)
		row, err := store.GetRequest(ctx, c.Param("id"))
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, ErrRequestNotFound) {
				status = http.StatusNotFound
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
		if row.InitiatorID != callerID {
			c.JSON(http.StatusForbidden, gin.H{"error": ErrNotInitiator.Error()})
			return
		}
		if row.Status != RequestStatusApproved || time.Now().UTC().After(row.ExpiresAt) {
			c.JSON(http.StatusConflict, gin.H{"error": ErrRequestNotApproved.Error(), "status": row.Status})
			return
		}
		token, expires, err := IssueApprovalWithJTI(
			row.TokenJTI, row.Operation, row.TargetRef, row.InitiatorID,
			[]string{row.Approver1ID, row.Approver2ID}, row.ExpiresAt,
		)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"approval_id": token,
			"operation":   row.Operation,
			"expires_at":  expires.Format(time.RFC3339),
			"request_id":  row.ID,
		})
	})
}
