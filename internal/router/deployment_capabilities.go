package router

import (
	"github.com/Tencent/WeKnora/internal/extension/registry"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/sandbox"
	"github.com/Tencent/WeKnora/internal/sandbox/allocation"
)

func deploymentCapabilitiesFromRouter(params RouterParams, extRegs ...*registry.Registry) handler.DeploymentCapabilitiesData {
	var extReg *registry.Registry
	if len(extRegs) > 0 {
		extReg = extRegs[0]
	}
	return handler.BuildDeploymentCapabilities(handler.Edition, handler.DeploymentFeatureAvailability{
		Organizations: params.OrganizationHandler != nil,
		Agents:        params.CustomAgentHandler != nil,
		IM:            params.IMHandler != nil,
		// Match RegisterEmbedChannelRoutes: management routes depend on handler only.
		Embed: params.EmbedChannelHandler != nil,
		// Match RegisterMCPEndpointRoutes / RegisterMCPServerRoutes.
		MCPServer: params.MCPEndpointHandler != nil && params.MCPServer != nil && params.MCPEndpointService != nil,
		API:       params.TenantHandler != nil && params.TenantAPIKeyService != nil,
		MCP: params.MCPServiceHandler != nil &&
			params.MCPCredentialsHandler != nil &&
			params.MCPOAuthHandler != nil,
		WebSearch: params.WebSearchHandler != nil &&
			params.WebSearchProviderHandler != nil &&
			params.WebSearchCredentialsHandler != nil,
		VectorStore:           params.VectorStoreHandler != nil,
		Storage:               params.StorageBackendHandler != nil,
		Sandbox:               params.SandboxConfigHandler != nil,
		SandboxDocker:         sandbox.DockerBackendEnabled(),
		SandboxHost:           params.HostSandbox.Manager != nil,
		SandboxRemote:         params.SandboxConfigHandler != nil && !params.HostSandbox.Desktop,
		SandboxUserAllocation: allocation.UserModeAvailable(),
		DocGovernance:         extReg.IsEnabled(registry.ModDocGovernance) && params.DocReviewHandler != nil,
		ChatCapture:           extReg.IsEnabled(registry.ModChatCapture) && params.ChatCaptureHandler != nil,
		Observability:         extReg.IsEnabled(registry.ModObservability) && params.ObservabilityHandler != nil,
		HybridRouting:         extReg.IsEnabled(registry.ModHybridRouting) && params.HybridRouterHandler != nil,
		BatchImport:           extReg.IsEnabled(registry.ModBatchImport) && params.BatchImportHandler != nil,
		OpenAPI:               extReg.IsEnabled(registry.ModOpenAPI),
		WecomWorkspace:        extReg.IsEnabled(registry.ModWecomWorkspace) && params.WecomWorkspaceHandler != nil,
		LexiangSync:           extReg.IsEnabled(registry.ModLexiangSync) && params.LexiangSyncHandler != nil,
		ImageSearch:           extReg.IsEnabled(registry.ModImageSearch),
	})
}
