package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	// ErrMCPBoundUserNotFound 绑定员工不存在或已删除。
	ErrMCPBoundUserNotFound = errors.New("bound mcp user not found")
	// ErrMCPBoundUserDisabled 绑定员工已被禁用或已从企微离职。
	ErrMCPBoundUserDisabled = errors.New("bound mcp user is disabled or offboarded")
)

// MCPEndpointUserResolver 根据 MCPEndpoint.BoundUserID（支持本地 users.id / email / 企微 userid）
// 解析并核验绑定的真实员工账号，离职或禁用状态直接拦截（fail-closed）。
type MCPEndpointUserResolver interface {
	ResolveBoundUser(ctx context.Context, tenantID uint64, identifier string) (*types.User, error)
}

// SQLMCPEndpointUserResolver 基于数据库核验 MCP 端点绑定的员工状态与企微在职状态。
type SQLMCPEndpointUserResolver struct {
	db *gorm.DB
}

// NewSQLMCPEndpointUserResolver 构造基于数据库的 MCP 绑定员工解析器。
func NewSQLMCPEndpointUserResolver(db *gorm.DB) *SQLMCPEndpointUserResolver {
	return &SQLMCPEndpointUserResolver{db: db}
}

func (r *SQLMCPEndpointUserResolver) ResolveBoundUser(ctx context.Context, tenantID uint64, identifier string) (*types.User, error) {
	ident := strings.TrimSpace(identifier)
	if ident == "" || r == nil || r.db == nil {
		return nil, ErrMCPBoundUserNotFound
	}
	var user types.User
	err := r.db.WithContext(ctx).
		Where("(id = ? OR email = ?) AND deleted_at IS NULL", ident, ident).
		First(&user).Error
	if err == nil && user.ID != "" {
		if !user.IsActive || strings.EqualFold(string(user.Status), string(types.UserStatusDisabled)) {
			return nil, ErrMCPBoundUserDisabled
		}
		if tenantID > 0 {
			if r.db.Migrator().HasTable("tenant_members") {
				var memberCnt int64
				if mErr := r.db.WithContext(ctx).Table("tenant_members").
					Where("tenant_id = ? AND user_id = ? AND deleted_at IS NULL", tenantID, user.ID).
					Count(&memberCnt).Error; mErr != nil {
					return nil, mErr
				}
				if memberCnt == 0 && user.TenantID != tenantID {
					return nil, ErrMCPBoundUserNotFound
				}
			} else if user.TenantID != 0 && user.TenantID != tenantID {
				return nil, ErrMCPBoundUserNotFound
			}
		}
		if r.db.Migrator().HasTable("wecom_user") {
			var disabledCnt int64
			if wcErr := r.db.WithContext(ctx).Table("wecom_user").
				Where("local_user_id = ? AND status != ? AND deleted_at IS NULL", user.ID, "active").
				Count(&disabledCnt).Error; wcErr != nil {
				return nil, wcErr
			}
			if disabledCnt > 0 {
				return nil, ErrMCPBoundUserDisabled
			}
		}
		return &user, nil
	}

	// 回退：支持直接填写企微 userid，解析其绑定的本地用户并核验在职状态。
	if r.db.Migrator().HasTable("wecom_user") {
		var wcUser struct {
			LocalUserID string `gorm:"column:local_user_id"`
			UserID      string `gorm:"column:userid"`
			Name        string `gorm:"column:name"`
			Status      string `gorm:"column:status"`
		}
		if wErr := r.db.WithContext(ctx).Table("wecom_user").
			Select("local_user_id, userid, name, status").
			Where("userid = ? AND deleted_at IS NULL", ident).
			First(&wcUser).Error; wErr == nil && wcUser.UserID != "" {
			if !strings.EqualFold(wcUser.Status, "active") {
				return nil, ErrMCPBoundUserDisabled
			}
			if strings.TrimSpace(wcUser.LocalUserID) != "" {
				var linked types.User
				if uErr := r.db.WithContext(ctx).
					Where("id = ? AND deleted_at IS NULL", wcUser.LocalUserID).
					First(&linked).Error; uErr == nil && linked.ID != "" {
					if !linked.IsActive || strings.EqualFold(string(linked.Status), string(types.UserStatusDisabled)) {
						return nil, ErrMCPBoundUserDisabled
					}
					return &linked, nil
				}
			}
			return &types.User{
				ID:       wcUser.UserID,
				Username: wcUser.Name,
				TenantID: tenantID,
				IsActive: true,
			}, nil
		}
	}
	return nil, ErrMCPBoundUserNotFound
}

// MCPEndpointAuth authenticates calls on the workspace MCP server surface
// (/mcp/:endpoint_id) without a bound-user resolver (legacy/unit-test compatibility).
func MCPEndpointAuth(svc interfaces.MCPEndpointService, tenantSvc interfaces.TenantService) gin.HandlerFunc {
	return MCPEndpointAuthWithResolver(svc, tenantSvc, nil)
}

// MCPEndpointAuthWithResolver authenticates calls on /mcp/:endpoint_id.
// When the endpoint has BoundUserID set, the middleware verifies the employee's
// active & non-offboarded status and runs every downstream tool under that real
// employee's department/whitelist permissions (SystemAdmin forced to false).
func MCPEndpointAuthWithResolver(
	svc interfaces.MCPEndpointService,
	tenantSvc interfaces.TenantService,
	userResolver MCPEndpointUserResolver,
) gin.HandlerFunc {
	return func(c *gin.Context) {
		endpointID := strings.TrimSpace(c.Param("endpoint_id"))
		token := extractMCPEndpointToken(c)
		if endpointID == "" || token == "" {
			c.Header("WWW-Authenticate", `Bearer realm="weknora-mcp"`)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized: missing bearer token"})
			c.Abort()
			return
		}
		ep, err := svc.Authenticate(c.Request.Context(), endpointID, token)
		if err != nil {
			switch {
			case errors.Is(err, service.ErrMCPEndpointDisabled):
				c.JSON(http.StatusForbidden, gin.H{"error": "mcp endpoint disabled"})
			case errors.Is(err, service.ErrMCPEndpointTokenInvalid), errors.Is(err, service.ErrMCPEndpointNotFound):
				c.Header("WWW-Authenticate", `Bearer realm="weknora-mcp"`)
				c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized: invalid token"})
			default:
				logger.Warnf(c.Request.Context(), "[mcp-endpoint] auth lookup failed: %v", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "authentication unavailable"})
			}
			c.Abort()
			return
		}
		tenant, err := tenantSvc.GetTenantByID(c.Request.Context(), ep.TenantID)
		if err != nil || tenant == nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "workspace unavailable"})
			c.Abort()
			return
		}
		if strings.EqualFold(tenant.Status, "inactive") || strings.EqualFold(tenant.Status, "disabled") {
			c.JSON(http.StatusForbidden, gin.H{"error": "workspace inactive"})
			c.Abort()
			return
		}

		scope := types.MCPEndpointScope(ep)
		extra := map[types.ContextKey]any{
			types.MCPEndpointContextKey: ep,
		}
		var user *types.User
		if ep.IsUserBound() {
			if userResolver == nil {
				logger.Warnf(c.Request.Context(), "[mcp-endpoint] endpoint=%s has bound_user_id=%s but no user resolver configured", ep.ID, ep.BoundUserID)
				c.JSON(http.StatusForbidden, gin.H{"error": "bound user verification unavailable"})
				c.Abort()
				return
			}
			boundUser, uErr := userResolver.ResolveBoundUser(c.Request.Context(), ep.TenantID, ep.BoundUserID)
			if uErr != nil || boundUser == nil {
				status := http.StatusForbidden
				msg := "bound employee is disabled or offboarded"
				if errors.Is(uErr, ErrMCPBoundUserNotFound) {
					msg = "bound employee not found"
				}
				logger.Warnf(c.Request.Context(), "[mcp-endpoint] bound user rejected endpoint=%s bound=%s err=%v", ep.ID, ep.BoundUserID, uErr)
				c.JSON(status, gin.H{"error": msg})
				c.Abort()
				return
			}
			user = boundUser
			// 注入真实员工本地身份，供 retrieval.ScopeGuard 与 DocumentAccessGuard 执行企微部门与白名单隔离。
			extra[types.BoundLocalUserIDContextKey] = boundUser.ID
		} else {
			user = &types.User{
				ID:       fmt.Sprintf("mcp-%s", ep.ID),
				Username: fmt.Sprintf("mcp-%s", ep.ID),
				Email:    fmt.Sprintf("mcp-%s@mcp.local", ep.ID),
				TenantID: ep.TenantID,
				IsActive: true,
			}
		}
		applyAuthSession(c, authSession{
			User:        user,
			Principal:   types.MCPEndpointPrincipal(ep.TenantID, ep.ID),
			TenantID:    ep.TenantID,
			Tenant:      tenant,
			Role:        types.TenantRoleViewer,
			SystemAdmin: false, // 始终剥离超管豁免，强制走真实部门权限隔离
			APIKeyScope: &scope,
			Extra:       extra,
			AuthSource:  types.AuthSourceMCPEndpoint,
		})
		c.Request = c.Request.WithContext(retrieval.WithPermissionState(c.Request.Context()))
		c.Next()
	}
}

// extractMCPEndpointToken reads "Authorization: Bearer mcp_..." only. Query
// string tokens are rejected so they never land in access logs.
func extractMCPEndpointToken(c *gin.Context) string {
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

// MCPEndpointFromContext returns the endpoint authenticated for this request.
func MCPEndpointFromContext(ctx context.Context) (*types.MCPEndpoint, bool) {
	ep, ok := ctx.Value(types.MCPEndpointContextKey).(*types.MCPEndpoint)
	return ep, ok && ep != nil
}
