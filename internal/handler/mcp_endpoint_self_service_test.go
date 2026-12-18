package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

type fakeSelfServiceMCPEndpointSvc struct {
	interfaces.MCPEndpointService
	rows []*types.MCPEndpoint
}

func (f *fakeSelfServiceMCPEndpointSvc) List(_ context.Context, tenantID uint64) ([]*types.MCPEndpoint, error) {
	var out []*types.MCPEndpoint
	for _, r := range f.rows {
		if r.TenantID == tenantID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeSelfServiceMCPEndpointSvc) Create(_ context.Context, tenantID uint64, ep *types.MCPEndpoint) (*types.MCPEndpoint, string, error) {
	cp := *ep
	cp.ID = "ep-self-1"
	cp.TenantID = tenantID
	cp.TokenHint = "mcp_self1234"
	f.rows = append(f.rows, &cp)
	return &cp, "mcp_self1234_plaintext_once", nil
}

func (f *fakeSelfServiceMCPEndpointSvc) RotateToken(_ context.Context, _ uint64, id string) (*types.MCPEndpoint, string, error) {
	for _, r := range f.rows {
		if r.ID == id {
			r.TokenHint = "mcp_rot56789"
			return r, "mcp_rot56789_rotated_once", nil
		}
	}
	return nil, "", nil
}

func TestWorkBuddySelfServiceMCPEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &fakeSelfServiceMCPEndpointSvc{}
	h := NewMCPEndpointHandler(svc)

	mount := func(userID, username string) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			ctx := context.WithValue(c.Request.Context(), types.TenantIDContextKey, uint64(10))
			ctx = context.WithValue(ctx, types.UserIDContextKey, userID)
			ctx = context.WithValue(ctx, types.UserContextKey, &types.User{ID: userID, Username: username, TenantID: 10})
			c.Set(types.TenantIDContextKey.String(), uint64(10))
			c.Request = c.Request.WithContext(ctx)
			c.Next()
		})
		r.GET("/me", h.GetMyWorkBuddyEndpoint)
		r.POST("/me/provision", h.ProvisionMyWorkBuddyEndpoint)
		return r
	}

	// 1. 合成系统用户不允许自助生成
	rSys := mount("system-10", "system")
	wSys := httptest.NewRecorder()
	rSys.ServeHTTP(wSys, httptest.NewRequest(http.MethodPost, "/me/provision", nil))
	if wSys.Code != http.StatusForbidden {
		t.Fatalf("synthetic user must be forbidden, got %d", wSys.Code)
	}

	// 2. 真实普通员工首次查询为 null，随后一键生成绑定自身的纯检索端点
	rEmp := mount("emp-001", "张三")
	wGet := httptest.NewRecorder()
	rEmp.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/me", nil))
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET /me status=%d", wGet.Code)
	}

	wProv := httptest.NewRecorder()
	rEmp.ServeHTTP(wProv, httptest.NewRequest(http.MethodPost, "/me/provision", bytes.NewBufferString(`{"rotate":false}`)))
	if wProv.Code != http.StatusCreated {
		t.Fatalf("POST /me/provision status=%d body=%s", wProv.Code, wProv.Body.String())
	}
	var resp struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(wProv.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Data["bound_user_id"] != "emp-001" || resp.Data["token"] != "mcp_self1234_plaintext_once" {
		t.Fatalf("unexpected self-service endpoint: %+v", resp.Data)
	}
	// 确认只包含纯检索工具，绝不包含 ask 或写入工具
	rawTools, _ := json.Marshal(resp.Data["tools"])
	if bytes.Contains(rawTools, []byte(`"ask"`)) || bytes.Contains(rawTools, []byte(`"delete_document"`)) {
		t.Fatalf("self-service endpoint must be retrieve-only, got %s", string(rawTools))
	}

	// 3. 员工自助重置令牌
	wRot := httptest.NewRecorder()
	rEmp.ServeHTTP(wRot, httptest.NewRequest(http.MethodPost, "/me/provision", bytes.NewBufferString(`{"rotate":true}`)))
	if wRot.Code != http.StatusOK || !bytes.Contains(wRot.Body.Bytes(), []byte("mcp_rot56789_rotated_once")) {
		t.Fatalf("rotate failed: status=%d body=%s", wRot.Code, wRot.Body.String())
	}
}
