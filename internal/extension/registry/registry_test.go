package registry

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestEditionPresetsAndEnvOverride(t *testing.T) {
	// Standard 档位：仅开启 open_api，企业治理包默认关闭。
	t.Setenv("WEKNORA_EDITION", "standard")
	t.Setenv("FEATURE_DOC_GOVERNANCE_ENABLED", "")
	t.Setenv("FEATURE_CHAT_CAPTURE_ENABLED", "")
	t.Setenv("FEATURE_OPEN_API_ENABLED", "")
	t.Setenv("FEATURE_LEXIANG_SYNC_ENABLED", "")

	if ResolveEdition() != EditionStandard {
		t.Fatalf("edition = %q, want standard", ResolveEdition())
	}
	if ModuleEnabled(ModDocGovernance) || ModuleEnabled(ModChatCapture) || ModuleEnabled(ModLexiangSync) {
		t.Fatal("standard edition should disable enterprise & phase-2 modules by default")
	}
	if !ModuleEnabled(ModOpenAPI) {
		t.Fatal("standard edition should keep open_api enabled by default")
	}

	// 单模块环境变量覆盖优先于档位预设。
	t.Setenv("FEATURE_CHAT_CAPTURE_ENABLED", "true")
	if !ModuleEnabled(ModChatCapture) {
		t.Fatal("explicit FEATURE_CHAT_CAPTURE_ENABLED=true must override standard preset")
	}

	// Enterprise 档位：开启企业治理包，仍默认关闭二期能力。
	t.Setenv("WEKNORA_EDITION", "enterprise")
	t.Setenv("FEATURE_CHAT_CAPTURE_ENABLED", "")
	if !ModuleEnabled(ModDocGovernance) || !ModuleEnabled(ModHybridRouting) || !ModuleEnabled(ModBatchImport) {
		t.Fatal("enterprise edition must enable enterprise modules")
	}
	if ModuleEnabled(ModLexiangSync) || ModuleEnabled(ModImageSearch) {
		t.Fatal("enterprise edition must keep phase-2 modules off by default")
	}
}

func TestRegistryOnlyRegistersEnabledModuleRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	v1 := engine.Group("/api/v1")

	reg := NewRegistry(
		FuncModule{
			ModuleName: "enabled_mod",
			Capability: "extension.enabled",
			IsEnabled:  true,
			RouteRegistrar: func(g *gin.RouterGroup) {
				g.GET("/ext/enabled/ping", func(c *gin.Context) { c.String(http.StatusOK, "pong") })
			},
		},
		FuncModule{
			ModuleName: "disabled_mod",
			Capability: "extension.disabled",
			IsEnabled:  false,
			RouteRegistrar: func(g *gin.RouterGroup) {
				g.GET("/ext/disabled/ping", func(c *gin.Context) { c.String(http.StatusOK, "should-not-exist") })
			},
		},
	)
	reg.RegisterAllRoutes(v1)

	w1 := httptest.NewRecorder()
	engine.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/v1/ext/enabled/ping", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("enabled module status = %d, want 200", w1.Code)
	}

	w2 := httptest.NewRecorder()
	engine.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/api/v1/ext/disabled/ping", nil))
	if w2.Code != http.StatusNotFound {
		t.Fatalf("disabled module must not register routes, got status = %d", w2.Code)
	}
}
