package router

import (
	"context"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"go.uber.org/dig"

	"github.com/Tencent/WeKnora/internal/agent/operations"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	uploadadm "github.com/Tencent/WeKnora/internal/extension/admission"
	"github.com/Tencent/WeKnora/internal/extension/artifacthub"
	"github.com/Tencent/WeKnora/internal/extension/auditguard"
	"github.com/Tencent/WeKnora/internal/extension/batchimport"
	"github.com/Tencent/WeKnora/internal/extension/bizsync"
	"github.com/Tencent/WeKnora/internal/extension/chatcapture"
	"github.com/Tencent/WeKnora/internal/extension/docreview"
	"github.com/Tencent/WeKnora/internal/extension/experience"
	"github.com/Tencent/WeKnora/internal/extension/lexiangsync"
	"github.com/Tencent/WeKnora/internal/extension/modelrouter"
	"github.com/Tencent/WeKnora/internal/extension/observability"
	"github.com/Tencent/WeKnora/internal/extension/openapi"
	"github.com/Tencent/WeKnora/internal/extension/pageacl"
	"github.com/Tencent/WeKnora/internal/extension/qafeedback"
	"github.com/Tencent/WeKnora/internal/extension/registry"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/extension/semantic"
	wecomdir "github.com/Tencent/WeKnora/internal/extension/wecom"
	"github.com/Tencent/WeKnora/internal/extension/wecomnotify"
	"github.com/Tencent/WeKnora/internal/extension/wecomsync"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/handler/session"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/mcpserver"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/tracing/langfuse"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"

	_ "github.com/Tencent/WeKnora/docs" // swagger docs
)

// RouterParams 路由参数
type RouterParams struct {
	dig.In

	Config                       *config.Config
	WecomHandler                 *wecomdir.Handler
	WecomVisibilityHandler       *wecomdir.VisibilityHandler
	WecomOAuthHandler            *wecomdir.OAuthHandler
	WecomDepartmentsHandler      *wecomdir.DepartmentsHandler
	WecomGrantHandler            *wecomdir.GrantHandler
	WecomWhitelistHandler        *wecomdir.WhitelistHandler
	DocReviewHandler             *docreview.Handler
	LexiangSyncHandler           *lexiangsync.Handler
	ObservabilityHandler         *observability.Handler
	BatchImportHandler           *batchimport.Handler
	ChatCaptureHandler           *chatcapture.Handler
	AdmissionHandler             *uploadadm.Handler
	AuditGuardStore              *auditguard.Store    `optional:"true"`
	HybridRouterHandler          *modelrouter.Handler `optional:"true"`
	OpenAPIHandler               *openapi.Handler        `optional:"true"`
	WecomWorkspaceHandler        *wecomsync.Handler      `optional:"true"`
	OpsAlertHandler              *wecomnotify.OpsHandler `optional:"true"`
	QAFeedbackHandler            *qafeedback.Handler     `optional:"true"`
	SemanticHandler              *semantic.Handler       `optional:"true"`
	ExperienceHandler            *experience.Handler     `optional:"true"`
	BizSyncHandler               *bizsync.Handler        `optional:"true"`
	PageACLHandler               *pageacl.Handler        `optional:"true"`
	ArtifactHubHandler           *artifacthub.Handler    `optional:"true"`
	FileService                  interfaces.FileService
	UserService                  interfaces.UserService
	KBService                    interfaces.KnowledgeBaseService
	KnowledgeService             interfaces.KnowledgeService
	ChunkService                 interfaces.ChunkService
	SessionService               interfaces.SessionService
	MessageService               interfaces.MessageService
	ModelService                 interfaces.ModelService
	EvaluationService            interfaces.EvaluationService
	KBShareService               interfaces.KBShareService
	AgentShareService            interfaces.AgentShareService
	KBHandler                    *handler.KnowledgeBaseHandler
	GraphSearchHandler           *handler.GraphSearchHandler
	KnowledgeHandler             *handler.KnowledgeHandler
	TenantHandler                *handler.TenantHandler
	TenantService                interfaces.TenantService
	TenantAPIKeyService          interfaces.TenantAPIKeyService
	TenantMemberService          interfaces.TenantMemberService
	TenantMemberHandler          *handler.TenantMemberHandler
	TenantInvitationHandler      *handler.TenantInvitationHandler
	AuditLogHandler              *handler.AuditLogHandler
	AuditLogService              interfaces.AuditLogService
	ChunkHandler                 *handler.ChunkHandler
	SessionHandler               *session.Handler
	MessageHandler               *handler.MessageHandler
	MessageSuggestionHandler     *handler.MessageSuggestionHandler
	ModelHandler                 *handler.ModelHandler
	ModelCredentialsHandler      *handler.ModelCredentialsHandler
	SandboxConfigHandler         *handler.SandboxConfigHandler
	SandboxSkillHandler          *handler.SandboxSkillHandler
	MeEnvVarHandler              *handler.MeEnvVarHandler
	CredentialVaultHandler       *handler.CredentialVaultHandler
	EvaluationHandler            *handler.EvaluationHandler
	AuthHandler                  *handler.AuthHandler
	InitializationHandler        *handler.InitializationHandler
	SystemHandler                *handler.SystemHandler
	MCPServiceHandler            *handler.MCPServiceHandler
	MCPCredentialsHandler        *handler.MCPCredentialsHandler
	MCPOAuthHandler              *handler.MCPOAuthHandler
	WebSearchHandler             *handler.WebSearchHandler
	WebSearchProviderHandler     *handler.WebSearchProviderHandler
	WebSearchCredentialsHandler  *handler.WebSearchProviderCredentialsHandler
	VectorStoreHandler           *handler.VectorStoreHandler
	StorageBackendHandler        *handler.StorageBackendHandler
	StorageBackendResolver       interfaces.StorageBackendResolver
	ResourceCatalog              interfaces.ResourceCatalog
	FAQHandler                   *handler.FAQHandler
	TagHandler                   *handler.TagHandler
	CustomAgentHandler           *handler.CustomAgentHandler
	UserFavoriteHandler          *handler.UserResourceFavoriteHandler
	SkillHandler                 *handler.SkillHandler
	OrganizationHandler          *handler.OrganizationHandler
	IMHandler                    *handler.IMHandler
	EmbedChannelHandler          *handler.EmbedChannelHandler
	EmbedChannelService          interfaces.EmbedChannelService
	MCPEndpointHandler           *handler.MCPEndpointHandler
	MCPEndpointService           interfaces.MCPEndpointService
	MCPEndpointUserResolver      middleware.MCPEndpointUserResolver `optional:"true"`
	MCPServer                    *mcpserver.Server
	RedisClient                  *redis.Client
	DataSourceHandler            *handler.DataSourceHandler
	DataSourceCredentialsHandler *handler.DataSourceCredentialsHandler
	WeKnoraCloudHandler          *handler.WeKnoraCloudHandler
	WikiPageHandler              *handler.WikiPageHandler
	MemoryHandler                *handler.MemoryHandler
	AutomationHandler            *handler.AutomationHandler
	HostSandbox                  service.HostSandboxManager
	OperationDispatcher          *operations.HandlerDispatcher
}

// NewRouter 创建新的路由
func NewRouter(params RouterParams) *gin.Engine {
	r := gin.New()
	r.ContextWithFallback = true
	// 清理 FormFile/MultipartForm 解析产生的 multipart 临时文件，避免容器 /tmp 持续增长。
	r.Use(middleware.MultipartFormCleanup())

	// Trusted proxies: gin defaults to trusting ALL proxies, which makes
	// c.ClientIP() honor a client-supplied X-Forwarded-For. Public, unauthed
	// embed endpoints rate-limit per (channel, ClientIP), so a spoofed XFF would
	// trivially bypass the limiter. Restrict to the fronting proxy network so
	// only the real client IP (appended by nginx) is returned. Configurable via
	// WEKNORA_TRUSTED_PROXIES (comma-separated CIDRs/IPs).
	if err := r.SetTrustedProxies(trustedProxies()); err != nil {
		logger.Errorf(context.Background(), "[Router] failed to set trusted proxies: %v", err)
	}

	// Resolve the client IP once per request so every audit write can stamp it
	// without depending on a gin.Context being available in the service layer.
	r.Use(func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.ClientIPContextKey, c.ClientIP())
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})

	// CORS 中间件：严禁 AllowOrigins: ["*"] 与 AllowCredentials: true 组合。
	// - 非 /mcp/ 路径（含 /api/v1/*）：受控白名单 Origin + AllowCredentials: true。
	// - /mcp/ 路径：仅使用 Authorization / API Key（不依赖 Cookie），允许跨域且强制 AllowCredentials: false。
	corsAllowedOrigins := parseCORSAllowedOrigins()
	sharedAllowMethods := []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	sharedAllowHeaders := []string{
		"Origin", "Content-Type", "Accept", "Authorization", "X-API-Key", "X-Request-ID", "X-Tenant-ID", "X-Approval-ID",
		"X-Acting-User-ID", "X-Idempotency-Key",
		"X-Embed-Session", "X-External-User-ID", "X-External-User-Token", "X-WeKnora-Desktop-Token",
		// Streamable HTTP MCP clients running in a browser send these on
		// the /mcp/:endpoint_id surface.
		"MCP-Protocol-Version", "Mcp-Method", "Mcp-Name", "Mcp-Session-Id", "Last-Event-ID",
	}
	sharedExposeHeaders := []string{"Content-Length", "Access-Control-Allow-Origin", "Mcp-Session-Id"}
	apiCORS := cors.New(cors.Config{
		AllowOriginFunc: func(origin string) bool {
			return isAllowedCORSOrigin(origin, corsAllowedOrigins)
		},
		AllowMethods:     sharedAllowMethods,
		AllowHeaders:     sharedAllowHeaders,
		ExposeHeaders:    sharedExposeHeaders,
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	})
	mcpCORS := cors.New(cors.Config{
		AllowAllOrigins:  true,
		AllowMethods:     sharedAllowMethods,
		AllowHeaders:     sharedAllowHeaders,
		ExposeHeaders:    sharedExposeHeaders,
		AllowCredentials: false,
		MaxAge:           12 * time.Hour,
	})
	r.Use(func(c *gin.Context) {
		// 浏览器向同源站点发起 POST/PUT/DELETE 等请求时会自动携带 Origin 头，
		// 先识别同源请求直接放行，避免反代场景下被 CORS 白名单误拦为 403。
		if origin := c.GetHeader("Origin"); origin != "" && isSameOriginRequest(c, origin) {
			c.Next()
			return
		}
		if strings.HasPrefix(c.Request.URL.Path, "/mcp/") {
			mcpCORS(c)
			return
		}
		apiCORS(c)
	})

	// 基础中间件（不需要认证）
	r.Use(middleware.RequestID())
	r.Use(func(c *gin.Context) {
		ctx := retrieval.WithPermissionState(c.Request.Context())
		c.Request = c.Request.WithContext(ctx)
		c.Next()
		observability.FinishRequest(ctx)
	})
	r.Use(middleware.Language())
	r.Use(middleware.Logger())
	r.Use(middleware.Recovery())
	r.Use(middleware.ErrorHandler())

	// 健康检查（不需要认证）
	r.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok"})
	})

	// Swagger API 文档（仅在非生产环境下启用）
	// 通过 GIN_MODE 环境变量判断：release 模式下禁用 Swagger
	if gin.Mode() != gin.ReleaseMode {
		r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler,
			ginSwagger.DefaultModelsExpandDepth(-1), // 默认折叠 Models
			ginSwagger.DocExpansion("list"),         // 展开模式: "list"(展开标签), "full"(全部展开), "none"(全部折叠)
			ginSwagger.DeepLinking(true),            // 启用深度链接
			ginSwagger.PersistAuthorization(true),   // 持久化认证信息
		))
	}

	// Embed page framing policy: emit a per-channel `frame-ancestors` CSP so the
	// embed SPA page (/embed/:channelId) can only be iframed by the channel's
	// allowed origins. This is the page-level counterpart to the API Origin
	// allowlist enforced in EmbedAuth. Registered before the static handler so
	// it runs for the embed HTML response.
	if params.EmbedChannelService != nil {
		r.Use(embedFrameAncestorsMiddleware(params.EmbedChannelService))
	}

	// Lite bundles the frontend; other editions can explicitly opt in.
	if handler.Edition == "lite" || strings.TrimSpace(os.Getenv("WEKNORA_WEB_DIR")) != "" {
		serveFrontendStatic(r)
	}

	// IM 回调路由（在认证中间件之前注册，使用各平台自身的签名验证）
	RegisterIMRoutes(r, params.IMHandler)

	// Web embed 公开路由（使用 publish token 鉴权，不走全局 Auth）
	RegisterEmbedPublicRoutes(
		r,
		params.EmbedChannelHandler,
		params.EmbedChannelService,
		params.TenantService,
		params.RedisClient,
		params.FileService,
		params.StorageBackendResolver,
		params.ResourceCatalog,
	)

	// Workspace MCP server surface (/mcp/:endpoint_id): bearer-token auth per
	// endpoint, so it must precede the global Auth middleware.
	RegisterMCPServerRoutes(r, params.MCPServer, params.MCPEndpointService, params.TenantService, params.MCPEndpointUserResolver)

	// Short-lived capability URLs for IM and other clients that cannot attach
	// WeKnora authentication headers.
	serveResourceGrants(r, params.ResourceCatalog, params.TenantService, params.FileService, params.StorageBackendResolver)

	// Sandbox terminal WebSocket (self-authenticated via a short-lived
	// query ticket — see RegisterSandboxTerminalRoutes; browsers cannot set
	// auth headers on the WS handshake, so this must precede the global Auth
	// middleware). The ticket is minted by an authenticated POST.
	RegisterSandboxTerminalRoutes(r, params.SessionHandler)
	RegisterSandboxDesktopRoutes(r, params.SessionHandler)
	r.GET("/api/v1/local-browser/extension", params.SessionHandler.BrowserSkillExtension)
	r.POST("/api/v1/local-browser/extension/authorize", params.SessionHandler.BrowserSkillAuthorize)
	r.POST("/api/v1/local-browser/internal", params.SessionHandler.BrowserSkillInternal)

	// 运行时白标配置（公开只读端点，登录前即可拉取，不经 Auth/APIKeyGate）。
	if params.SystemHandler != nil {
		r.GET("/api/v1/system/branding", params.SystemHandler.GetBranding)
	}

	// 认证中间件
	r.Use(middleware.Auth(params.TenantService, params.UserService, params.TenantMemberService, params.TenantAPIKeyService, params.Config))
	// ADR-012 / CL-11: two-person approval for sensitive operations.
	r.Use(auditguard.DualApprovalMiddleware(params.AuditGuardStore))

	// 文件服务：统一代理本地/MinIO/COS/TOS存储后端（需要认证）
	serveFilesWithResources(r, params.FileService, params.StorageBackendResolver, params.ResourceCatalog)

	// Presigned file access: no auth required, signature-verified.
	servePresignedFiles(r, params.TenantService, params.StorageBackendResolver)

	// Diagnostic preview of presigned URLs (Admin only, behind auth middleware).
	servePresignedPreview(r, params.Config, params.StorageBackendResolver, params.ResourceCatalog)

	// Langfuse observability — only active when LANGFUSE_* env vars are set.
	// The middleware is registered unconditionally; when disabled it's a no-op.
	r.Use(langfuse.GinMiddleware())

	// Audit log injection — middleware/rbac.go's reject paths and the
	// admin-only /tenants/:id/audit-log endpoint pull the service out
	// of the gin context. Provider is a no-op when AuditLogService is
	// nil (e.g. lite mode without DB), so the rbac path degrades to
	// "log to stderr only" instead of crashing.
	r.Use(middleware.AuditServiceProvider(params.AuditLogService))

	// 需要认证的API路由
	v1 := r.Group("/api/v1")
	{
		// rbacGuards bundles the role-gating middleware factories so each
		// Register* function below can attach the right guard without
		// taking a *config.Config dependency directly. The guards honour
		// cfg.Tenant.EnableRBAC: when false, they log but pass through,
		// preserving today's behaviour during the rollout window.
		rbacGuards := newRBACGuards(
			params.Config,
			params.KBHandler,
			params.CustomAgentHandler,
			params.KnowledgeHandler,
			params.ChunkHandler,
			params.WikiPageHandler,
			params.KBService,
			params.KnowledgeService,
			params.ChunkService,
			params.KBShareService,
			params.AgentShareService,
		)

		// API-key gate: single authority for X-API-Key principals. Runs
		// first on every /api/v1 route (JWT sessions pass straight
		// through) and denies any route not explicitly declared via the
		// apiKeyGroup helpers. Must be attached BEFORE the Register* calls
		// so that sub-groups inherit it.
		v1.Use(rbacGuards.apiKeyAuthorizer.Middleware())

		RegisterAuthRoutes(v1, params.AuthHandler, rbacGuards)
		RegisterTenantRoutes(v1, params.TenantHandler, params.TenantMemberHandler, params.TenantInvitationHandler, params.AuditLogHandler, rbacGuards)
		RegisterMyInvitationRoutes(v1, params.TenantInvitationHandler)
		RegisterKnowledgeBaseRoutes(v1, params.KBHandler, rbacGuards)
		RegisterImageAttrRoutes(v1, params.KBHandler, rbacGuards)
		RegisterKnowledgeBaseActivityRoutes(v1, params.AuditLogHandler, rbacGuards)
		// KB-scoped image proxy: lets tenants render images embedded in
		// org-shared / agent-visible KB content, which the tenant-scoped
		// /files route cannot serve because it enforces same-tenant paths.
		serveKBScopedFiles(
			v1,
			rbacGuards,
			params.TenantService,
			params.FileService,
			params.StorageBackendResolver,
			params.ResourceCatalog,
		)
		// Message-scoped image proxy: shared-agent replies belong to the
		// caller's session but may reference resources stored in the agent's
		// source workspace. Authorization is derived from the persisted message,
		// never from a client-provided workspace ID. Replies produced by the
		// caller's own agent over an org-shared KB fall back to the KB share
		// relation instead (#3022).
		serveMessageScopedFiles(
			v1,
			rbacGuards,
			params.MessageService,
			params.AgentShareService,
			params.TenantService,
			params.FileService,
			params.StorageBackendResolver,
			params.ResourceCatalog,
			params.KBShareService,
			params.KBService,
			params.KnowledgeService,
		)
		RegisterKnowledgeTagRoutes(v1, params.TagHandler, rbacGuards)
		RegisterKnowledgeRoutes(v1, params.KnowledgeHandler, rbacGuards)
		RegisterGraphSearchRoutes(v1, params.GraphSearchHandler, rbacGuards)
		RegisterFAQRoutes(v1, params.FAQHandler, rbacGuards)
		RegisterChunkRoutes(v1, params.ChunkHandler, rbacGuards)
		RegisterSessionRoutes(v1, params.SessionHandler, params.MessageSuggestionHandler, rbacGuards)
		RegisterChatRoutes(v1, params.SessionHandler, rbacGuards)
		RegisterMessageRoutes(v1, params.MessageHandler, rbacGuards)
		RegisterModelRoutes(v1, params.ModelHandler, params.ModelCredentialsHandler, rbacGuards)
		// 无隔离沙箱部署下自动熔断自定义技能包上传/安装，避免上传可执行脚本面。
		skillSandboxGuard := handler.RequireSandboxEnabled(func() bool {
			return handler.AnySandboxBackendEnabled(deploymentCapabilitiesFromRouter(params))
		})
		RegisterSandboxConfigRoutes(v1, params.SandboxConfigHandler, params.SandboxSkillHandler, rbacGuards, skillSandboxGuard)
		RegisterMyEnvVarRoutes(v1, params.MeEnvVarHandler)
		RegisterMyCredentialVaultRoutes(v1, params.CredentialVaultHandler)
		v1.GET("/me/browser", params.SessionHandler.BrowserSkillAccount)
		v1.GET("/me/browser/extension", params.SessionHandler.BrowserSkillDownload)
		v1.POST("/me/browser", params.SessionHandler.BrowserSkillAccount)
		RegisterEvaluationRoutes(v1, params.EvaluationHandler, rbacGuards)
		RegisterInitializationRoutes(v1, params.InitializationHandler, rbacGuards)
		// 可插拔扩展模块统一装配：由 WEKNORA_EDITION 档位 + FEATURE_*_ENABLED 开关共同驱动，
		// 未启用的模块不注册路由，并与 GET /api/v1/system/capabilities 严格保持一致。
		extRegistry := registry.NewRegistry(
			registry.FuncModule{
				ModuleName: registry.ModDocGovernance,
				Capability: "extension.doc_governance",
				IsEnabled:  registry.ModuleEnabled(registry.ModDocGovernance),
				RouteRegistrar: func(g *gin.RouterGroup) {
					docGroup := g.Group("", pageacl.RequireAnyPageAccess(params.PageACLHandler, "doc-governance", "knowledge-bases"))
					docreview.RegisterRoutes(docGroup, params.DocReviewHandler, rbacGuards)
					uploadadm.RegisterRoutes(docGroup, params.AdmissionHandler, rbacGuards)
				},
			},
			registry.FuncModule{
				ModuleName: registry.ModObservability,
				Capability: "extension.observability",
				IsEnabled:  registry.ModuleEnabled(registry.ModObservability),
				RouteRegistrar: func(g *gin.RouterGroup) {
					observability.RegisterRoutes(
						g.Group("", pageacl.RequirePageAccess(params.PageACLHandler, "observability")),
						params.ObservabilityHandler,
						rbacGuards,
					)
				},
			},
			registry.FuncModule{
				ModuleName: registry.ModHybridRouting,
				Capability: "extension.hybrid_routing",
				IsEnabled:  registry.ModuleEnabled(registry.ModHybridRouting),
				RouteRegistrar: func(g *gin.RouterGroup) {
					modelrouter.RegisterRoutes(
						g.Group("", pageacl.RequirePageAccess(params.PageACLHandler, "hybrid-routing")),
						params.HybridRouterHandler,
						rbacGuards,
					)
				},
			},
			registry.FuncModule{
				ModuleName: registry.ModBatchImport,
				Capability: "extension.batch_import",
				IsEnabled:  registry.ModuleEnabled(registry.ModBatchImport),
				RouteRegistrar: func(g *gin.RouterGroup) {
					batchimport.RegisterRoutes(
						g.Group("", pageacl.RequireAnyPageAccess(params.PageACLHandler, "knowledge-bases", "doc-governance")),
						params.BatchImportHandler,
						rbacGuards,
					)
				},
			},
			registry.FuncModule{
				ModuleName: registry.ModChatCapture,
				Capability: "extension.chat_capture",
				IsEnabled:  registry.ModuleEnabled(registry.ModChatCapture),
				RouteRegistrar: func(g *gin.RouterGroup) {
					chatcapture.RegisterRoutes(
						g.Group("", pageacl.RequirePageAccess(params.PageACLHandler, "chat-capture")),
						params.ChatCaptureHandler,
						rbacGuards,
					)
					chatcapture.RegisterImageSearchRoutes(
						v1,
						params.ChatCaptureHandler,
						pageacl.RequireAnyPageAccess(params.PageACLHandler, "image-search", "chat-capture", "knowledge-bases"),
					)
				},
			},
			registry.FuncModule{
				ModuleName: registry.ModWecomWorkspace,
				Capability: "extension.wecom_workspace",
				IsEnabled:  registry.ModuleEnabled(registry.ModWecomWorkspace) && params.WecomWorkspaceHandler != nil,
				RouteRegistrar: func(g *gin.RouterGroup) {
					wecomsync.RegisterRoutes(
						g,
						params.WecomWorkspaceHandler,
						rbacGuards,
						pageacl.RequirePageAccess(params.PageACLHandler, "wecom-workspace"),
					)
				},
			},
			registry.FuncModule{
				ModuleName: registry.ModLexiangSync,
				Capability: "extension.lexiang_sync",
				IsEnabled:  registry.ModuleEnabled(registry.ModLexiangSync) && params.LexiangSyncHandler != nil,
				RouteRegistrar: func(g *gin.RouterGroup) {
					lexiangsync.RegisterRoutes(
						g.Group("", pageacl.RequirePageAccess(params.PageACLHandler, "lexiang-sync")),
						params.LexiangSyncHandler,
						rbacGuards,
					)
				},
			},
			registry.FuncModule{
				ModuleName: registry.ModImageSearch,
				Capability: "extension.image_search",
				IsEnabled:  registry.ModuleEnabled(registry.ModImageSearch),
			},
			registry.FuncModule{
				ModuleName: registry.ModOpenAPI,
				Capability: "extension.open_api",
				IsEnabled:  registry.ModuleEnabled(registry.ModOpenAPI) && params.OpenAPIHandler != nil,
			},
		)

		params.SystemHandler.BindDeploymentCapabilities(deploymentCapabilitiesFromRouter(params, extRegistry))
		RegisterSystemRoutes(v1, params.SystemHandler, rbacGuards)
		RegisterSystemAdminRoutes(v1, params.SystemHandler, params.AuditLogHandler, rbacGuards)
		RegisterMCPServiceRoutes(v1, params.MCPServiceHandler, params.MCPCredentialsHandler, params.MCPOAuthHandler, rbacGuards)
		RegisterWebSearchRoutes(v1, params.WebSearchHandler, rbacGuards)
		RegisterWebSearchProviderRoutes(v1, params.WebSearchProviderHandler, params.WebSearchCredentialsHandler, rbacGuards)
		RegisterVectorStoreRoutes(v1, params.VectorStoreHandler, rbacGuards)
		RegisterStorageBackendRoutes(v1, params.StorageBackendHandler, rbacGuards)
		RegisterCustomAgentRoutes(v1, params.CustomAgentHandler, rbacGuards)
		RegisterUserFavoriteRoutes(v1, params.UserFavoriteHandler, rbacGuards)
		RegisterSkillRoutes(v1, params.SkillHandler, rbacGuards, skillSandboxGuard)
		RegisterOrganizationRoutes(v1, params.OrganizationHandler, rbacGuards)
		RegisterIMChannelRoutes(v1, params.IMHandler, rbacGuards)
		RegisterEmbedChannelRoutes(v1, params.EmbedChannelHandler, rbacGuards)
		RegisterMCPEndpointRoutes(v1, params.MCPEndpointHandler, rbacGuards)
		RegisterDataSourceRoutes(v1, params.DataSourceHandler, params.DataSourceCredentialsHandler, rbacGuards)
		RegisterWeKnoraCloudRoutes(v1, params.WeKnoraCloudHandler, rbacGuards)
		RegisterWikiPageRoutes(v1, params.WikiPageHandler, rbacGuards)
		RegisterMemoryRoutes(v1, params.MemoryHandler, rbacGuards)
		RegisterAutomationRoutes(v1, params.AutomationHandler, rbacGuards)
		wecomdir.RegisterRoutes(
			v1,
			params.WecomHandler,
			params.WecomVisibilityHandler,
			params.WecomOAuthHandler,
			params.WecomDepartmentsHandler,
			params.WecomGrantHandler,
			params.WecomWhitelistHandler,
			rbacGuards,
			pageacl.RequireAnyPageAccess(params.PageACLHandler, "doc-governance", "wecom-workspace", "hybrid-routing", "chat-capture", "settings"),
		)
		auditguard.RegisterRoutes(
			v1.Group("", pageacl.RequirePageAccess(params.PageACLHandler, "audit-console")),
			rbacGuards,
			params.AuditGuardStore,
			params.UserService,
			params.AuditLogService,
		)
		wecomnotify.RegisterOpsRoutes(
			v1,
			params.OpsAlertHandler,
			rbacGuards,
			pageacl.RequirePageAccess(params.PageACLHandler, "observability"),
		)
		qafeedback.RegisterRoutes(
			v1.Group("", pageacl.RequireAnyPageAccess(params.PageACLHandler, "creatChat", "observability")),
			params.QAFeedbackHandler,
			rbacGuards,
			pageacl.RequirePageAccess(params.PageACLHandler, "observability"),
		)
		semantic.RegisterRoutes(
			v1,
			params.SemanticHandler,
			rbacGuards,
			pageacl.RequirePageAccess(params.PageACLHandler, "observability"),
		)
		experience.RegisterRoutes(
			v1,
			params.ExperienceHandler,
			rbacGuards,
			pageacl.RequirePageAccess(params.PageACLHandler, "observability"),
		)
		bizsync.RegisterRoutes(
			v1,
			params.BizSyncHandler,
			rbacGuards,
			pageacl.RequirePageAccess(params.PageACLHandler, "observability"),
		)
		pageacl.RegisterRoutes(v1, params.PageACLHandler, rbacGuards)
		artifacthub.RegisterRoutes(
			v1.Group("", pageacl.RequirePageAccess(params.PageACLHandler, "artifacts")),
			params.ArtifactHubHandler,
			rbacGuards,
		)
		extRegistry.RegisterAllRoutes(v1)
		RegisterChunkerDebugRoutes(v1, rbacGuards)

		// 独立版本化数据中台开放网关 /api/open/v1/*（复用全局 Auth，不走 /api/v1 的内部前端契约）。
		if extRegistry.IsEnabled(registry.ModOpenAPI) {
			openapi.RegisterRoutes(r, params.OpenAPIHandler)
		}

		// Fail fast if any declared API-key policy points at a route
		// template that does not actually exist (typo / path drift). A
		// stale template would silently 403 every API key on that route,
		// so we panic at startup instead of shipping a dead policy.
		rbacGuards.assertAPIKeyPoliciesMatchRoutes(r)
	}

	if params.OperationDispatcher != nil {
		assertOperationRoutesExist(r, operations.Builtin())
		params.OperationDispatcher.Bind(r)
	}

	return r
}

// trustedProxies returns the proxy CIDRs/IPs whose X-Forwarded-For headers
// gin should trust when resolving the client IP. Defaults to loopback and
// private ranges (covers the bundled nginx in a container network); override
// with WEKNORA_TRUSTED_PROXIES (comma-separated). An explicit empty value
// disables proxy trust entirely so ClientIP() returns the direct peer.
func trustedProxies() []string {
	raw, ok := os.LookupEnv("WEKNORA_TRUSTED_PROXIES")
	if !ok {
		return []string{
			"127.0.0.0/8",
			"::1/128",
			"10.0.0.0/8",
			"172.16.0.0/12",
			"192.168.0.0/16",
			"fc00::/7",
		}
	}
	proxies := make([]string, 0)
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			proxies = append(proxies, p)
		}
	}
	return proxies
}

func parseCORSAllowedOrigins() map[string]struct{} {
	allowed := make(map[string]struct{})
	raw := strings.TrimSpace(os.Getenv("WEKNORA_CORS_ALLOWED_ORIGINS"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("INFOHUB_CORS_ALLOWED_ORIGINS"))
	}
	for _, item := range strings.Split(raw, ",") {
		o := strings.TrimRight(strings.TrimSpace(item), "/")
		if o != "" && o != "*" {
			allowed[strings.ToLower(o)] = struct{}{}
		}
	}
	return allowed
}

func isAllowedCORSOrigin(origin string, allowed map[string]struct{}) bool {
	o := strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
	if o == "" {
		return false
	}
	if _, ok := allowed[o]; ok {
		return true
	}
	for _, prefix := range []string{"http://localhost:", "https://localhost:", "http://127.0.0.1:", "https://127.0.0.1:"} {
		if strings.HasPrefix(o, prefix) {
			return true
		}
	}
	return o == "http://localhost" || o == "https://localhost" || o == "http://127.0.0.1" || o == "https://127.0.0.1"
}

func normalizeOriginHostPort(scheme, rawHost string) (host, port string, hasPort bool) {
	h := strings.ToLower(strings.TrimSpace(rawHost))
	if h == "" {
		return "", "", false
	}
	if parsedHost, parsedPort, err := net.SplitHostPort(h); err == nil {
		host = strings.Trim(parsedHost, "[]")
		port = parsedPort
		hasPort = port != ""
	} else {
		host = strings.Trim(h, "[]")
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
		hasPort = false
	}
	return host, port, hasPort
}

func isSameOriginRequest(c *gin.Context, origin string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return false
	}
	originHost, originPort, _ := normalizeOriginHostPort(scheme, u.Host)
	if originHost == "" {
		return false
	}

	candidates := []string{c.Request.Host}
	if xfh := strings.TrimSpace(c.GetHeader("X-Forwarded-Host")); xfh != "" {
		for _, part := range strings.Split(xfh, ",") {
			if p := strings.TrimSpace(part); p != "" {
				candidates = append(candidates, p)
				break
			}
		}
	}
	for _, cand := range candidates {
		candHost, candPort, candHasPort := normalizeOriginHostPort(scheme, cand)
		if candHost == "" {
			continue
		}
		if candHasPort {
			if originHost == candHost && originPort == candPort {
				return true
			}
			continue
		}
		// 兼容外层宿主机 Nginx 以 $host 省略非标端口（如 :8443）的反代场景：严格要求主机名全等。
		if originHost == candHost {
			return true
		}
	}
	return false
}
