package handler

import (
	"net/http"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/registry"
	"github.com/Tencent/WeKnora/internal/sandbox"
	"github.com/gin-gonic/gin"
)

// DeploymentCapabilityKeys is the canonical capability key list shared with
// frontend/src/config/deploymentCapabilities.ts — keep both in sync.
var DeploymentCapabilityKeys = []string{
	"organizations",
	"agents",
	"integrations.im",
	"integrations.embed",
	"integrations.api",
	"integrations.mcpserver",
	"settings.mcp",
	"settings.websearch",
	"settings.vectorstore",
	"settings.storage",
	"settings.sandbox",
	"settings.sandbox.docker",
	"settings.sandbox.host",
	"settings.sandbox.remote",
	"settings.sandbox.user_allocation",
	"extension.doc_governance",
	"extension.chat_capture",
	"extension.observability",
	"extension.hybrid_routing",
	"extension.batch_import",
	"extension.open_api",
	"extension.wecom_workspace",
	"extension.lexiang_sync",
	"extension.image_search",
}

// DeploymentCapability describes whether a deployment exposes a feature route.
type DeploymentCapability struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

// DeploymentCapabilitiesData is returned by GET /system/capabilities.
type DeploymentCapabilitiesData struct {
	Edition        string                          `json:"edition"`
	DeploymentMode string                          `json:"deployment_mode,omitempty"`
	Capabilities   map[string]DeploymentCapability `json:"capabilities"`
}

// DeploymentFeatureAvailability mirrors injected backend handlers/services.
type DeploymentFeatureAvailability struct {
	Organizations         bool
	Agents                bool
	IM                    bool
	Embed                 bool
	API                   bool
	MCPServer             bool
	MCP                   bool
	WebSearch             bool
	VectorStore           bool
	Storage               bool
	Sandbox               bool
	SandboxDocker         bool
	SandboxHost           bool
	SandboxRemote         bool
	SandboxUserAllocation bool
	DocGovernance         bool
	ChatCapture           bool
	Observability         bool
	HybridRouting         bool
	BatchImport           bool
	OpenAPI               bool
	WecomWorkspace        bool
	LexiangSync           bool
	ImageSearch           bool
}

func supportedDeploymentCapability(supported bool) DeploymentCapability {
	if supported {
		return DeploymentCapability{Supported: true}
	}
	return DeploymentCapability{Supported: false, Reason: "route_not_registered"}
}

// BuildDeploymentCapabilities derives the deployment capability snapshot.
func BuildDeploymentCapabilities(
	edition string,
	available DeploymentFeatureAvailability,
) DeploymentCapabilitiesData {
	isLite := strings.EqualFold(strings.TrimSpace(edition), "lite")
	organizations := supportedDeploymentCapability(available.Organizations && !isLite)
	if isLite {
		organizations.Reason = "not_supported_in_lite"
	}

	sandboxDocker := DeploymentCapability{
		Supported: available.Sandbox && available.SandboxDocker,
	}
	if available.Sandbox && !available.SandboxDocker {
		sandboxDocker.Reason = "docker_backend_disabled"
	} else if !available.Sandbox {
		sandboxDocker.Reason = "route_not_registered"
	}

	sandboxHost := DeploymentCapability{
		Supported: available.Sandbox && available.SandboxHost,
	}
	if available.Sandbox && !available.SandboxHost {
		// The platform has no OS-enforced backend (Windows/Linux today).
		sandboxHost.Reason = "platform_unsupported"
	} else if !available.Sandbox {
		sandboxHost.Reason = "route_not_registered"
	}

	sandboxRemote := DeploymentCapability{Supported: available.Sandbox && available.SandboxRemote}
	if available.Sandbox && !available.SandboxRemote {
		sandboxRemote.Reason = "not_supported_in_lite"
	} else if !available.Sandbox {
		sandboxRemote.Reason = "route_not_registered"
	}

	sandboxUserAllocation := DeploymentCapability{
		Supported: sandboxRemote.Supported && available.SandboxUserAllocation,
	}
	if !sandboxUserAllocation.Supported {
		sandboxUserAllocation.Reason = "deployment_gate_off"
		if !sandboxRemote.Supported {
			sandboxUserAllocation.Reason = sandboxRemote.Reason
		}
	}

	featureGatedCapability := func(enabled bool) DeploymentCapability {
		if enabled {
			return DeploymentCapability{Supported: true}
		}
		return DeploymentCapability{Supported: false, Reason: "feature_flag_off"}
	}

	return DeploymentCapabilitiesData{
		Edition:        edition,
		DeploymentMode: edition,
		Capabilities: map[string]DeploymentCapability{
			"organizations":                    organizations,
			"agents":                           supportedDeploymentCapability(available.Agents),
			"integrations.im":                  supportedDeploymentCapability(available.IM),
			"integrations.embed":               supportedDeploymentCapability(available.Embed),
			"integrations.api":                 supportedDeploymentCapability(available.API),
			"integrations.mcpserver":           supportedDeploymentCapability(available.MCPServer),
			"settings.mcp":                     supportedDeploymentCapability(available.MCP),
			"settings.websearch":               supportedDeploymentCapability(available.WebSearch),
			"settings.vectorstore":             supportedDeploymentCapability(available.VectorStore),
			"settings.storage":                 supportedDeploymentCapability(available.Storage),
			"settings.sandbox":                 supportedDeploymentCapability(available.Sandbox),
			"settings.sandbox.docker":          sandboxDocker,
			"settings.sandbox.host":            sandboxHost,
			"settings.sandbox.remote":          sandboxRemote,
			"settings.sandbox.user_allocation": sandboxUserAllocation,
			"extension.doc_governance":         featureGatedCapability(available.DocGovernance),
			"extension.chat_capture":           featureGatedCapability(available.ChatCapture),
			"extension.observability":          featureGatedCapability(available.Observability),
			"extension.hybrid_routing":         featureGatedCapability(available.HybridRouting),
			"extension.batch_import":           featureGatedCapability(available.BatchImport),
			"extension.open_api":               featureGatedCapability(available.OpenAPI),
			"extension.wecom_workspace":        featureGatedCapability(available.WecomWorkspace),
			"extension.lexiang_sync":           featureGatedCapability(available.LexiangSync),
			"extension.image_search":           featureGatedCapability(available.ImageSearch),
		},
	}
}

// BindDeploymentCapabilities stores the startup snapshot used by GetDeploymentCapabilities.
func (h *SystemHandler) BindDeploymentCapabilities(data DeploymentCapabilitiesData) {
	h.deploymentCapabilities = data
}

// GetDeploymentCapabilities godoc
// @Summary      获取部署能力清单
// @Description  返回当前部署版本及实际注册的后端路由所对应的功能能力；仅 supported=false 表示入口应隐藏
// @Tags         系统
// @Produce      json
// @Success 200 {object} handler.GetDeploymentCapabilitiesResponse
// @Router       /system/capabilities [get]
func (h *SystemHandler) GetDeploymentCapabilities(c *gin.Context) {
	data := overlayLiveDockerSandboxCapability(h.deploymentCapabilities)
	if data.DeploymentMode == "" {
		data.DeploymentMode = data.Edition
	}
	if resolved := strings.TrimSpace(string(registry.ResolveEdition())); resolved != "" && resolved != "standard" {
		data.Edition = resolved
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"code":    0,
		"msg":     "success",
		"data":    data,
	})
}

// AnySandboxBackendEnabled 判断当前部署是否至少启用了一个隔离沙箱后端。
func AnySandboxBackendEnabled(data DeploymentCapabilitiesData) bool {
	live := overlayLiveDockerSandboxCapability(data)
	return live.Capabilities["settings.sandbox"].Supported
}

// RequireSandboxEnabled 返回无沙箱技能包上传/安装熔断中间件。
func RequireSandboxEnabled(enabled func() bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if enabled != nil && !enabled() {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"success": false,
				"code":    "SANDBOX_DISABLED",
				"error":   "当前部署未启用隔离沙箱，已禁用自定义技能包上传与安装",
			})
			return
		}
		c.Next()
	}
}

// overlayLiveDockerSandboxCapability replaces the startup snapshot's Docker
// flag with the live 3-tier value so a System Settings toggle is visible
// without restarting the process. When no sandbox backend is active, the
// top-level settings.sandbox capability is also closed to avoid exposing a
// dead settings shell.
func overlayLiveDockerSandboxCapability(data DeploymentCapabilitiesData) DeploymentCapabilitiesData {
	caps := make(map[string]DeploymentCapability, len(data.Capabilities))
	for key, capability := range data.Capabilities {
		caps[key] = capability
	}
	sandboxCap := caps["settings.sandbox"]
	docker := DeploymentCapability{
		Supported: sandboxCap.Supported && sandbox.DockerBackendEnabled(),
	}
	if sandboxCap.Supported && !docker.Supported {
		docker.Reason = "docker_backend_disabled"
	} else if !sandboxCap.Supported {
		docker.Reason = "route_not_registered"
	}
	caps["settings.sandbox.docker"] = docker

	hasAnyBackend := docker.Supported ||
		caps["settings.sandbox.host"].Supported ||
		caps["settings.sandbox.remote"].Supported
	if sandboxCap.Supported && !hasAnyBackend {
		caps["settings.sandbox"] = DeploymentCapability{
			Supported: false,
			Reason:    "no_sandbox_backend_enabled",
		}
	}
	data.Capabilities = caps
	return data
}
