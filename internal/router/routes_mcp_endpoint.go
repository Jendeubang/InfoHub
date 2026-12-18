package router

import (
	"net/http"

	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/mcpserver"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// RegisterMCPEndpointRoutes registers the management API for workspace MCP
// endpoints. Endpoints are tenant-wide integration surfaces like embed
// channels: reads for every member, mutations for admins, and API keys need
// the manage_channels capability.
func RegisterMCPEndpointRoutes(r *gin.RouterGroup, h *handler.MCPEndpointHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	grp := g.apiKeyGroup(r.Group("/mcp-endpoints"), apiKeyManageChannels(apiKeyFullAccess()))
	grp.GET("", g.Viewer(), h.ListMCPEndpoints)
	grp.GET("/tools", g.Viewer(), h.ListToolCatalog)
	// 员工自助：每个已登录成员仅可查看/生成绑定自己个人身份的 WorkBuddy 纯检索 MCP 端点。
	grp.GET("/me", g.Viewer(), h.GetMyWorkBuddyEndpoint)
	grp.POST("/me/provision", g.Viewer(), h.ProvisionMyWorkBuddyEndpoint)
	grp.POST("", g.Admin(), h.CreateMCPEndpoint)
	grp.GET("/:endpoint_id", g.Viewer(), h.GetMCPEndpoint)
	grp.PUT("/:endpoint_id", g.Admin(), h.UpdateMCPEndpoint)
	grp.DELETE("/:endpoint_id", g.Admin(), h.DeleteMCPEndpoint)
	grp.POST("/:endpoint_id/rotate-token", g.Admin(), h.RotateMCPEndpointToken)
}

// RegisterMCPServerRoutes mounts the public MCP server surface at
// /mcp/:endpoint_id. It carries its own bearer-token auth and is registered
// before the global Auth middleware, like the embed public routes.
func RegisterMCPServerRoutes(
	r *gin.Engine,
	srv *mcpserver.Server,
	endpointService interfaces.MCPEndpointService,
	tenantService interfaces.TenantService,
	resolvers ...middleware.MCPEndpointUserResolver,
) {
	if srv == nil || endpointService == nil {
		return
	}
	h := gin.WrapH(srv.Handler())
	var resolver middleware.MCPEndpointUserResolver
	if len(resolvers) > 0 {
		resolver = resolvers[0]
	}
	auth := middleware.MCPEndpointAuthWithResolver(endpointService, tenantService, resolver)
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		r.Handle(method, handler.MCPEndpointPath+":endpoint_id", auth, h)
	}
}
