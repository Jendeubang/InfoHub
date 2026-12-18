package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

type stubBoundUserResolver struct {
	users map[string]*types.User
	errs  map[string]error
}

func (s *stubBoundUserResolver) ResolveBoundUser(_ context.Context, _ uint64, identifier string) (*types.User, error) {
	if err, ok := s.errs[identifier]; ok {
		return nil, err
	}
	if u, ok := s.users[identifier]; ok {
		return u, nil
	}
	return nil, ErrMCPBoundUserNotFound
}

func TestMCPEndpointAuthBoundUserInjectsRealIdentityAndStripsAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ep := &types.MCPEndpoint{
		ID:          "ep-fin",
		TenantID:    42,
		Enabled:     true,
		BoundUserID: "zhangsan",
		Tools:       types.StringArray{types.MCPEndpointToolSearchKnowledge},
	}
	svc := &fakeMCPEndpointService{ep: ep, token: "mcp_fin_token"}
	tenantSvc := &fakeTenantService{tenant: &types.Tenant{ID: 42, Status: "active"}}
	resolver := &stubBoundUserResolver{
		users: map[string]*types.User{
			"zhangsan": {ID: "uid-zhangsan", Username: "张三", Email: "zs@corp.com", TenantID: 42, IsActive: true},
		},
	}

	var gotUserID, gotBoundID string
	var gotSysAdmin bool
	r := gin.New()
	r.POST("/mcp/:endpoint_id", MCPEndpointAuthWithResolver(svc, tenantSvc, resolver), func(c *gin.Context) {
		ctx := c.Request.Context()
		gotUserID, _ = types.UserIDFromContext(ctx)
		gotBoundID, _ = types.BoundLocalUserIDFromContext(ctx)
		gotSysAdmin = types.IsSystemAdminFromContext(ctx)
		c.Status(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/mcp/ep-fin", nil)
	req.Header.Set("Authorization", "Bearer mcp_fin_token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d body=%s", w.Code, w.Body.String())
	}
	if gotUserID != "uid-zhangsan" || gotBoundID != "uid-zhangsan" {
		t.Fatalf("expected real bound user uid-zhangsan, got user=%q bound=%q", gotUserID, gotBoundID)
	}
	if gotSysAdmin {
		t.Fatalf("SystemAdmin must be forced false on bound MCP endpoints")
	}
}

func TestMCPEndpointAuthBoundUserRejectsOffboardedAndMissingResolver(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ep := &types.MCPEndpoint{
		ID:          "ep-offboard",
		TenantID:    42,
		Enabled:     true,
		BoundUserID: "lisi",
		Tools:       types.StringArray{types.MCPEndpointToolSearchKnowledge},
	}
	svc := &fakeMCPEndpointService{ep: ep, token: "mcp_lisi_token"}
	tenantSvc := &fakeTenantService{tenant: &types.Tenant{ID: 42, Status: "active"}}

	// 1) 离职/禁用员工必须 403 拦截
	resDisabled := &stubBoundUserResolver{
		errs: map[string]error{"lisi": ErrMCPBoundUserDisabled},
	}
	r1 := gin.New()
	r1.POST("/mcp/:endpoint_id", MCPEndpointAuthWithResolver(svc, tenantSvc, resDisabled), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	req1 := httptest.NewRequest(http.MethodPost, "/mcp/ep-offboard", nil)
	req1.Header.Set("Authorization", "Bearer mcp_lisi_token")
	w1 := httptest.NewRecorder()
	r1.ServeHTTP(w1, req1)
	if w1.Code != http.StatusForbidden {
		t.Fatalf("offboarded user must be rejected with 403, got %d", w1.Code)
	}

	// 2) 未装配 resolver 时有 bound_user_id 必须 fail-closed 403，绝不退化为合成用户
	r2 := gin.New()
	r2.POST("/mcp/:endpoint_id", MCPEndpointAuthWithResolver(svc, tenantSvc, nil), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	req2 := httptest.NewRequest(http.MethodPost, "/mcp/ep-offboard", nil)
	req2.Header.Set("Authorization", "Bearer mcp_lisi_token")
	w2 := httptest.NewRecorder()
	r2.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("missing resolver for bound endpoint must fail closed with 403, got %d", w2.Code)
	}
}
