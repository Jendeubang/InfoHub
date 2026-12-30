package pageacl

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestRolePagePoliciesSaveAndEffectiveResolution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	h := NewHandler(db)

	r := gin.New()
	r.PUT("/policies", func(c *gin.Context) {
		ctx := types.WithCaller(context.Background(), types.Caller{TenantID: 1, UserID: "admin-1", Role: types.TenantRoleAdmin})
		c.Request = c.Request.WithContext(ctx)
		h.SavePolicies(c)
	})
	r.GET("/effective", func(c *gin.Context) {
		role := types.TenantRole(c.GetHeader("X-Role"))
		ctx := types.WithCaller(context.Background(), types.Caller{TenantID: 1, UserID: "u-1", Role: role})
		if c.GetHeader("X-SysAdmin") == "true" {
			ctx = context.WithValue(ctx, types.SystemAdminContextKey, true)
		}
		c.Request = c.Request.WithContext(ctx)
		h.GetEffective(c)
	})

	// 1. 默认情况下普通成员只有 4 个清爽页面（含产物，无自动化/工具箱）
	req := httptest.NewRequest(http.MethodGet, "/effective", nil)
	req.Header.Set("X-Role", "viewer")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get default effective failed: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			AllowedPages []string `json:"allowed_pages"`
			DefaultHome  string   `json:"default_home"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Data.AllowedPages) != 4 {
		t.Fatalf("expected 4 default viewer pages, got %v", resp.Data.AllowedPages)
	}

	// 2. 管理员将普通成员配置为仅看「新建对话」和「产物」
	saveBody, _ := json.Marshal(map[string]any{
		"policies": map[string][]string{
			"viewer": {"creatChat", "artifacts", "nonexistent-page"},
			"admin":  {"creatChat"}, // 应自动保底保留 doc-governance 和 settings
		},
	})
	req = httptest.NewRequest(http.MethodPut, "/policies", bytes.NewReader(saveBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("save policies failed: %d %s", w.Code, w.Body.String())
	}

	// 3. 普通成员生效结果：仅 creatChat + artifacts，且默认首页自动切到 /platform/creatChat
	req = httptest.NewRequest(http.MethodGet, "/effective", nil)
	req.Header.Set("X-Role", "viewer")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Data.AllowedPages) != 2 || resp.Data.DefaultHome != "/platform/creatChat" {
		t.Fatalf("expected [creatChat artifacts] & /platform/creatChat, got pages=%v home=%s",
			resp.Data.AllowedPages, resp.Data.DefaultHome)
	}

	// 4. 空间管理员不会把自己锁死：自动包含 doc-governance 与 settings
	req = httptest.NewRequest(http.MethodGet, "/effective", nil)
	req.Header.Set("X-Role", "admin")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	hasDocGov := false
	for _, p := range resp.Data.AllowedPages {
		if p == "doc-governance" {
			hasDocGov = true
		}
	}
	if !hasDocGov {
		t.Fatalf("admin should never be locked out of doc-governance: %v", resp.Data.AllowedPages)
	}

	// 5. 未关闭全空间模块时，系统管理员默认拥有全部 15 个页面
	req = httptest.NewRequest(http.MethodGet, "/effective", nil)
	req.Header.Set("X-Role", "viewer")
	req.Header.Set("X-SysAdmin", "true")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Data.AllowedPages) != len(AllPages) {
		t.Fatalf("system admin should have all %d pages, got %d", len(AllPages), len(resp.Data.AllowedPages))
	}

	// 6. 配置「全公司统一模块开关」仅保留 creatChat + knowledge-bases，系统自动保底 doc-governance + settings
	globalBody, _ := json.Marshal(map[string]any{
		"global_modules": []string{"creatChat", "knowledge-bases"},
	})
	req = httptest.NewRequest(http.MethodPut, "/policies", bytes.NewReader(globalBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("save global modules failed: %d %s", w.Code, w.Body.String())
	}

	// 系统管理员/所有者侧边栏同步精简为 4 项（creatChat + knowledge-bases + 保底 doc-governance + settings）
	req = httptest.NewRequest(http.MethodGet, "/effective", nil)
	req.Header.Set("X-Role", "owner")
	req.Header.Set("X-SysAdmin", "true")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Data.AllowedPages) != 4 {
		t.Fatalf("expected 4 global enabled pages for owner/sysadmin, got %v", resp.Data.AllowedPages)
	}

	// 普通成员与全空间开关取交集：原策略 [creatChat, artifacts] -> artifacts 被全局关闭后仅剩 [creatChat]
	req = httptest.NewRequest(http.MethodGet, "/effective", nil)
	req.Header.Set("X-Role", "viewer")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Data.AllowedPages) != 1 || resp.Data.AllowedPages[0] != "creatChat" {
		t.Fatalf("expected viewer intersected to [creatChat], got %v", resp.Data.AllowedPages)
	}
}

func TestRequirePageAccessMiddlewareEnforcesMatrixAndSysAdminBypass(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	h := NewHandler(db)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		role := types.TenantRole(c.GetHeader("X-Role"))
		if role == "" {
			role = types.TenantRoleAdmin
		}
		ctx := types.WithCaller(context.Background(), types.Caller{TenantID: 1, UserID: "u-1", Role: role})
		if c.GetHeader("X-SysAdmin") == "true" {
			ctx = context.WithValue(ctx, types.SystemAdminContextKey, true)
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.PUT("/policies", h.SavePolicies)
	r.GET("/obs", RequirePageAccess(h, "observability"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// 1. 默认 admin 拥有 observability 权限 -> 200
	req := httptest.NewRequest(http.MethodGet, "/obs", nil)
	req.Header.Set("X-Role", "admin")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected default admin 200, got %d %s", w.Code, w.Body.String())
	}

	// 2. 策略移除 admin 的 observability 权限 -> 后端真鉴权返回 403
	body, _ := json.Marshal(map[string]any{
		"policies": map[string][]string{
			"admin": {"creatChat", "doc-governance", "settings"},
		},
	})
	req = httptest.NewRequest(http.MethodPut, "/policies", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("save policy failed: %d %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/obs", nil)
	req.Header.Set("X-Role", "admin")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected admin denied with 403 after removing page, got %d %s", w.Code, w.Body.String())
	}

	// 3. 系统管理员不受角色页面矩阵误锁 -> 放行 200
	req = httptest.NewRequest(http.MethodGet, "/obs", nil)
	req.Header.Set("X-Role", "admin")
	req.Header.Set("X-SysAdmin", "true")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected system admin bypass 200, got %d %s", w.Code, w.Body.String())
	}
}

func TestRequireAnyPageAccessMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	h := NewHandler(db)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := types.WithCaller(context.Background(), types.Caller{TenantID: 1, UserID: "u-1", Role: types.TenantRoleViewer})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.GET("/any-allow", RequireAnyPageAccess(h, "observability", "creatChat"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.GET("/any-deny", RequireAnyPageAccess(h, "observability", "audit-console"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	wAllow := httptest.NewRecorder()
	r.ServeHTTP(wAllow, httptest.NewRequest(http.MethodGet, "/any-allow", nil))
	if wAllow.Code != http.StatusOK {
		t.Fatalf("expected 200 when any page allowed, got %d %s", wAllow.Code, wAllow.Body.String())
	}

	wDeny := httptest.NewRecorder()
	r.ServeHTTP(wDeny, httptest.NewRequest(http.MethodGet, "/any-deny", nil))
	if wDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when no page allowed, got %d %s", wDeny.Code, wDeny.Body.String())
	}
}
