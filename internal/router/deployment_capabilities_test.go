package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/sandbox"
	"github.com/gin-gonic/gin"
)

func allDeploymentFeaturesAvailable() handler.DeploymentFeatureAvailability {
	return handler.DeploymentFeatureAvailability{
		Organizations: true,
		Agents:        true,
		IM:            true,
		Embed:         true,
		API:           true,
		MCP:           true,
		WebSearch:     true,
		VectorStore:   true,
		Storage:       true,
		Sandbox:       true,
	}
}

func TestBuildDeploymentCapabilitiesHidesOrganizationsInLite(t *testing.T) {
	result := handler.BuildDeploymentCapabilities("lite", allDeploymentFeaturesAvailable())

	organization := result.Capabilities["organizations"]
	if organization.Supported {
		t.Fatal("organizations should be unsupported in lite edition")
	}
	if organization.Reason != "not_supported_in_lite" {
		t.Fatalf("organization reason = %q, want not_supported_in_lite", organization.Reason)
	}
	if !result.Capabilities["agents"].Supported {
		t.Fatal("agents should remain supported in lite edition")
	}
}

func TestBuildDeploymentCapabilitiesHidesDockerUnlessOptedIn(t *testing.T) {
	result := handler.BuildDeploymentCapabilities("standard", allDeploymentFeaturesAvailable())
	docker := result.Capabilities["settings.sandbox.docker"]
	if docker.Supported {
		t.Fatal("docker sandbox must stay disabled until the deployment opts in")
	}
	if docker.Reason != "docker_backend_disabled" {
		t.Fatalf("docker reason = %q, want docker_backend_disabled", docker.Reason)
	}

	available := allDeploymentFeaturesAvailable()
	available.SandboxDocker = true
	enabled := handler.BuildDeploymentCapabilities("standard", available)
	if !enabled.Capabilities["settings.sandbox.docker"].Supported {
		t.Fatal("SandboxDocker true must expose the docker backend")
	}
}

func TestBuildDeploymentCapabilitiesReflectsMissingRoutes(t *testing.T) {
	available := allDeploymentFeaturesAvailable()
	available.Embed = false
	available.MCP = false

	result := handler.BuildDeploymentCapabilities("standard", available)

	for _, key := range []string{"integrations.embed", "settings.mcp"} {
		capability := result.Capabilities[key]
		if capability.Supported {
			t.Fatalf("%s should be unsupported", key)
		}
		if capability.Reason != "route_not_registered" {
			t.Fatalf("%s reason = %q, want route_not_registered", key, capability.Reason)
		}
	}
	if !result.Capabilities["settings.storage"].Supported {
		t.Fatal("an available route should remain supported")
	}
}

func TestDeploymentCapabilitiesExposeHostWhenManagerPresent(t *testing.T) {
	params := RouterParams{SandboxConfigHandler: &handler.SandboxConfigHandler{}}
	hostOff := deploymentCapabilitiesFromRouter(params).Capabilities["settings.sandbox.host"]
	if hostOff.Supported {
		t.Fatal("host capability must stay off when no host manager is provided")
	}

	params.HostSandbox = service.HostSandboxManager{Manager: stubHostCapabilityManager{}}
	hostOn := deploymentCapabilitiesFromRouter(params).Capabilities["settings.sandbox.host"]
	if !hostOn.Supported {
		t.Fatal("host capability must be on when the host manager is non-nil")
	}
}

type stubHostCapabilityManager struct{}

func (stubHostCapabilityManager) Execute(context.Context, *sandbox.ExecuteConfig) (*sandbox.ExecuteResult, error) {
	return nil, nil
}
func (stubHostCapabilityManager) Cleanup(context.Context) error { return nil }
func (stubHostCapabilityManager) GetSandbox() sandbox.Sandbox   { return nil }
func (stubHostCapabilityManager) GetType() sandbox.SandboxType  { return sandbox.SandboxTypeHost }

func TestGetDeploymentCapabilitiesHandlerReturnsSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	want := handler.BuildDeploymentCapabilities("standard", allDeploymentFeaturesAvailable())
	systemHandler := &handler.SystemHandler{}
	systemHandler.BindDeploymentCapabilities(want)
	engine.GET("/capabilities", systemHandler.GetDeploymentCapabilities)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/capabilities", nil)
	engine.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	var body struct {
		Code int                                `json:"code"`
		Data handler.DeploymentCapabilitiesData `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Code != 0 || body.Data.Edition != "enterprise" || body.Data.DeploymentMode != "standard" {
		t.Fatalf("response = %#v", body)
	}
	if !body.Data.Capabilities["integrations.embed"].Supported {
		t.Fatal("embed capability should be returned")
	}
}

func TestSkillSandboxGuardRejectsWhenAllBackendsDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	g := &rbacGuards{}
	engine := gin.New()
	v1 := engine.Group("/api/v1")

	disabledGuard := handler.RequireSandboxEnabled(func() bool { return false })
	RegisterSkillRoutes(v1, &handler.SkillHandler{}, g, disabledGuard)
	RegisterSandboxConfigRoutes(v1, &handler.SandboxConfigHandler{}, &handler.SandboxSkillHandler{}, g, disabledGuard)

	for _, path := range []string{"/api/v1/skills/catalog", "/api/v1/sandbox-configs/cfg-1/skills"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("POST %s without sandbox: got %d, want 403 (%s)", path, w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["code"] != "SANDBOX_DISABLED" {
			t.Fatalf("POST %s body = %s, want SANDBOX_DISABLED", path, w.Body.String())
		}
	}

	// 开启沙箱时放行至真实 handler
	enabledEngine := gin.New()
	enabledV1 := enabledEngine.Group("/api/v1")
	enabledGuard := handler.RequireSandboxEnabled(func() bool { return true })
	enabledCalled := false
	enabledV1.POST("/skills/catalog", enabledGuard, func(c *gin.Context) {
		enabledCalled = true
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	w := httptest.NewRecorder()
	enabledEngine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/skills/catalog", nil))
	if w.Code != http.StatusOK || !enabledCalled {
		t.Fatalf("enabled guard should pass through, got %d called=%v", w.Code, enabledCalled)
	}
}
