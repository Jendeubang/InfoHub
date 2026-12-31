// Package mcpserver hosts WeKnora's own MCP server surface: the Streamable
// HTTP endpoint that external MCP clients (Claude Desktop, Cursor, VS Code
// Copilot, ...) connect to. Every request is authenticated by
// middleware.MCPEndpointAuth against a workspace MCPEndpoint row, and the
// endpoint's tool allowlist and knowledge-base scope decide what the client
// can see and call.
//
// A single mcp-go server instance is registered with the full tool catalog;
// per-endpoint visibility is applied through a tool filter (tools/list) and a
// handler middleware (tools/call), both keyed off the endpoint on the request
// context. The transport runs stateless so any replica can answer any call.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/extension/chatcapture"
	"github.com/Tencent/WeKnora/internal/extension/experience"
	"github.com/Tencent/WeKnora/internal/extension/observability"
	"github.com/Tencent/WeKnora/internal/extension/qafeedback"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/extension/semantic"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/ratelimit"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	serverName    = "weknora"
	serverVersion = "1.0.0"

	rateLimitKeyPrefix = "mcp:endpoint:ratelimit:"
	lastUsedTouchEvery = time.Minute
)

var errNoEndpoint = errors.New("mcp endpoint missing from request context")

// Server wires the tool catalog onto an mcp-go server and exposes it as an
// http.Handler.
type Server struct {
	kbService        interfaces.KnowledgeBaseService
	knowledgeService interfaces.KnowledgeService
	chunkService     interfaces.ChunkService
	wikiService      interfaces.WikiPageService
	sessionService   interfaces.SessionService
	messageService   interfaces.MessageService
	agentService     interfaces.CustomAgentService
	kbShareService   interfaces.KBShareService
	tenantService    interfaces.TenantService
	resourceCatalog  interfaces.ResourceCatalog
	fileService      interfaces.FileService
	storageResolver  interfaces.StorageBackendResolver
	endpointRepo     interfaces.MCPEndpointRepository
	auditService     interfaces.AuditLogService
	chatCaptureSvc   *chatcapture.Service
	documentReader   interfaces.DocumentReader
	obsStore         *observability.Store
	feedbackStore    *qafeedback.Store
	semanticStore    *semantic.Store
	experienceStore  *experience.Store
	db               *gorm.DB
	cfg              *config.Config

	limiter             *ratelimit.Limiter
	lastTouch           sync.Map // endpoint id -> time.Time of the last last_used_at write
	groupLiveSyncRecord sync.Map // tenant|chat -> liveSyncEntry (15s cooldown per group)
	attachmentMsgCache  sync.Map // tenant|chat|msgid|file -> cachedAttachmentDownload (30m TTL)

	mcp     *server.MCPServer
	handler http.Handler
}

// NewServer builds the MCP server and its Streamable HTTP transport.
func NewServer(
	kbService interfaces.KnowledgeBaseService,
	knowledgeService interfaces.KnowledgeService,
	chunkService interfaces.ChunkService,
	wikiService interfaces.WikiPageService,
	sessionService interfaces.SessionService,
	messageService interfaces.MessageService,
	agentService interfaces.CustomAgentService,
	kbShareService interfaces.KBShareService,
	tenantService interfaces.TenantService,
	endpointRepo interfaces.MCPEndpointRepository,
	db *gorm.DB,
	cfg *config.Config,
	redisClient *redis.Client,
	resourceCatalog interfaces.ResourceCatalog,
	fileService interfaces.FileService,
	storageResolver interfaces.StorageBackendResolver,
) *Server {
	s := &Server{
		kbService:        kbService,
		knowledgeService: knowledgeService,
		chunkService:     chunkService,
		wikiService:      wikiService,
		sessionService:   sessionService,
		messageService:   messageService,
		agentService:     agentService,
		kbShareService:   kbShareService,
		tenantService:    tenantService,
		endpointRepo:     endpointRepo,
		db:               db,
		cfg:              cfg,
		resourceCatalog:  resourceCatalog,
		fileService:      fileService,
		storageResolver:  storageResolver,
		limiter:          ratelimit.New(redisClient, rateLimitKeyPrefix, time.Minute, ""),
	}
	// The local fallback map only grows without periodic eviction; the server
	// lives for the whole process so the cleanup goroutine never stops.
	go s.limiter.StartCleanup(make(chan struct{}))
	s.mcp = server.NewMCPServer(
		serverName,
		serverVersion,
		server.WithToolCapabilities(false),
		server.WithRecovery(),
		server.WithToolFilter(s.filterTools),
		server.WithToolHandlerMiddleware(s.guardTool),
		server.WithInstructions(serverInstructions),
	)
	s.mcp.AddTools(s.toolCatalog()...)
	s.handler = server.NewStreamableHTTPServer(
		s.mcp,
		server.WithStateLess(true),
	)
	return s
}

// Handler returns the http.Handler to mount under /mcp/:endpoint_id. The
// caller must run MCPEndpointAuth first; the handler trusts the context.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// SetAuditService attaches an AuditLogService so every MCP tool call records
// structured actor/endpoint/permission-denial audit trails.
func (s *Server) SetAuditService(svc interfaces.AuditLogService) {
	s.auditService = svc
}

// SetChatCaptureService attaches the WeCom group-chat capture service so MCP
// clients can list authorized groups and read exact time-range chat history.
func (s *Server) SetChatCaptureService(svc *chatcapture.Service) {
	s.chatCaptureSvc = svc
}

// SetDocumentReader attaches the DocumentReader (DocReader gRPC / OCR) so MCP
// clients can read and summarize files and images shared inside WeCom groups.
func (s *Server) SetDocumentReader(reader interfaces.DocumentReader) {
	s.documentReader = reader
}

// SetObservabilityStore attaches the observability trace store so WorkBuddy MCP
// Q&A calls populate the Boss ROI dashboard and trace/cost monitoring.
func (s *Server) SetObservabilityStore(store *observability.Store) {
	s.obsStore = store
}

// SetFeedbackStore attaches the QA feedback store so zero-hit MCP knowledge
// searches automatically register deduplicated knowledge gaps.
func (s *Server) SetFeedbackStore(store *qafeedback.Store) {
	s.feedbackStore = store
}

// SetSemanticStore attaches the business semantic/metric catalog store.
func (s *Server) SetSemanticStore(store *semantic.Store) {
	s.semanticStore = store
}

// SetExperienceStore attaches the scheduling/cockpit decision experience store.
func (s *Server) SetExperienceStore(store *experience.Store) {
	s.experienceStore = store
}

const serverInstructions = "WeKnora knowledge workspace. Start with list_knowledge_bases to see what is in scope, " +
	"then use search_knowledge for semantic questions, grep_chunks for exact keywords, read_document to read " +
	"a whole document, and ask to get a synthesized answer with citations. For enterprise WeChat group chat " +
	"summaries over any time window (1 day, 3 days, 7 days, 1 month, or custom start_date/end_date), ALWAYS " +
	"call list_chat_groups and get_group_chat_history instead of semantic search so no messages are missed. " +
	"get_group_chat_history already appends the strictly group-isolated list of documents and images archived from that group; NEVER call list_documents across other knowledge bases to mix other groups' data into a single-group summary. " +
	"When users ask to read or summarize files (Word/PPT/Excel/PDF/HTML/Markdown) or images/screenshots " +
	"shared in a WeChat group chat, ALWAYS call read_group_chat_attachment (with group and optional file_name " +
	"or media_id) to extract full document text or OCR text and summarize it accurately. " +
	"When users ask to save/store/keep images, screenshots, photos or files from a WeChat group into the knowledge " +
	"base (e.g. '把这张图存到知识库'), call save_group_chat_attachment (count/kind/knowledge_base_id/folder). " +
	"When users give feedback on a previous answer (e.g. '点赞', '回答很好', '纠偏：...', '回答错了', '点踩', '记为盲区'), " +
	"call submit_qa_feedback with rating ('up' or 'down'), the previous question, answer summary, and user comment. " +
	"CRITICAL: When a user asks in a group chat without naming a specific group (e.g. '把上面的图片存到知识库' or '总结今天聊了什么'), " +
	"OMIT the group parameter (or pass group='current') so the server automatically locks onto the currently active group — NEVER guess a different group. " +
	"Wiki tools browse the generated wiki when a knowledge base has one. Write tools (add/update/delete_document) " +
	"exist only on endpoints that enabled them."

// endpointFromContext returns the endpoint authenticated for this call.
func endpointFromContext(ctx context.Context) (*types.MCPEndpoint, error) {
	ep, ok := ctx.Value(types.MCPEndpointContextKey).(*types.MCPEndpoint)
	if !ok || ep == nil {
		return nil, errNoEndpoint
	}
	return ep, nil
}

// filterTools hides catalog entries the endpoint did not enable.
func (s *Server) filterTools(ctx context.Context, all []mcp.Tool) []mcp.Tool {
	ep, err := endpointFromContext(ctx)
	if err != nil {
		return nil
	}
	out := make([]mcp.Tool, 0, len(all))
	for _, t := range all {
		if ep.HasTool(t.Name) {
			out = append(out, t)
		}
	}
	return out
}

// guardTool enforces the allowlist, rate limit, and structured audit trail on
// every tools/call, so a client cannot invoke a hidden tool by name and every
// access (including permission denials) is traceable.
func (s *Server) guardTool(next server.ToolHandlerFunc) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		started := time.Now()
		ctx = retrieval.WithPermissionState(ctx)
		ctx, telState := withMCPTelemetryState(ctx)
		ep, err := endpointFromContext(ctx)
		if err != nil {
			return mcp.NewToolResultError("unauthorized"), nil
		}
		if !ep.HasTool(req.Params.Name) {
			s.recordToolAudit(ctx, ep, req.Params.Name, started, false, true, "tool not enabled on endpoint")
			return mcp.NewToolResultErrorf("tool %q is not enabled on this endpoint", req.Params.Name), nil
		}
		if !s.limiter.Allow(ctx, ep.ID, ep.RateLimitPerMinute) {
			s.recordToolAudit(ctx, ep, req.Params.Name, started, false, false, "rate limit exceeded")
			return mcp.NewToolResultError("rate limit exceeded for this endpoint, retry shortly"), nil
		}
		s.touchLastUsed(ctx, ep.ID)
		result, err := next(ctx, req)
		permDenied := retrieval.PermissionDenied(ctx)
		failed := err != nil || (result != nil && result.IsError) || permDenied
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		} else if permDenied {
			errMsg = "permission denied by department/whitelist guard"
		}
		s.recordToolAudit(ctx, ep, req.Params.Name, started, !failed, permDenied, errMsg)
		s.recordToolTrace(ctx, ep, req, started, result, err, permDenied, telState)
		if err != nil {
			return result, err
		}
		return s.rewriteResourceURLs(ctx, ep, result), nil
	}
}

func (s *Server) recordToolAudit(
	ctx context.Context,
	ep *types.MCPEndpoint,
	toolName string,
	started time.Time,
	ok bool,
	permDenied bool,
	errMsg string,
) {
	if s.auditService == nil || ep == nil {
		return
	}
	actorID, _ := types.BoundLocalUserIDFromContext(ctx)
	if actorID == "" {
		actorID, _ = types.UserIDFromContext(ctx)
	}
	if actorID == "" {
		actorID = "mcp-" + ep.ID
	}
	reqID, _ := types.RequestIDFromContext(ctx)
	detailsMap := map[string]any{
		"channel":           "workbuddy-mcp",
		"tool":              toolName,
		"endpoint_id":       ep.ID,
		"endpoint_name":     ep.Name,
		"bound_user_id":     ep.BoundUserID,
		"request_id":        reqID,
		"permission_denied": permDenied,
		"duration_ms":       time.Since(started).Milliseconds(),
	}
	if errMsg != "" {
		detailsMap["error"] = errMsg
	}
	details, _ := json.Marshal(detailsMap)
	outcome := types.AuditOutcome("success")
	if !ok {
		outcome = types.AuditOutcome("failure")
	}
	entry := &types.AuditLog{
		TenantID:    ep.TenantID,
		ActorUserID: actorID,
		Action:      types.AuditAction("mcp.tool." + toolName),
		ScopeType:   "mcp_endpoint",
		ScopeID:     ep.ID,
		Outcome:     outcome,
		Details:     types.JSON(details),
	}
	if logErr := s.auditService.Log(ctx, entry); logErr != nil {
		logger.Warnf(ctx, "[mcpserver] audit log failed for endpoint=%s tool=%s: %v", ep.ID, toolName, logErr)
	}
}

// touchLastUsed records activity at most once a minute per endpoint.
func (s *Server) touchLastUsed(ctx context.Context, endpointID string) {
	if s.endpointRepo == nil {
		return
	}
	now := time.Now()
	if prev, ok := s.lastTouch.Load(endpointID); ok {
		if last, ok := prev.(time.Time); ok && now.Sub(last) < lastUsedTouchEvery {
			return
		}
	}
	s.lastTouch.Store(endpointID, now)
	go func() {
		bg, cancel := context.WithTimeout(logger.CloneContext(ctx), 5*time.Second)
		defer cancel()
		if err := s.endpointRepo.TouchLastUsed(bg, endpointID); err != nil {
			logger.Warnf(bg, "[mcpserver] touch last_used failed for %s: %v", endpointID, err)
		}
	}()
}

// toolCatalog lists every tool with its handler. Order matches the settings
// catalog so tools/list is stable.
func (s *Server) toolCatalog() []server.ServerTool {
	return []server.ServerTool{
		{Tool: listKnowledgeBasesTool(), Handler: s.handleListKnowledgeBases},
		{Tool: searchKnowledgeTool(), Handler: s.handleSearchKnowledge},
		{Tool: grepChunksTool(), Handler: s.handleGrepChunks},
		{Tool: listDocumentsTool(), Handler: s.handleListDocuments},
		{Tool: readDocumentTool(), Handler: s.handleReadDocument},
		{Tool: listChatGroupsTool(), Handler: s.handleListChatGroups},
		{Tool: getGroupChatHistoryTool(), Handler: s.handleGetGroupChatHistory},
		{Tool: readGroupChatAttachmentTool(), Handler: s.handleReadGroupChatAttachment},
		{Tool: askTool(), Handler: s.handleAsk},
		{Tool: submitQAFeedbackTool(), Handler: s.handleSubmitQAFeedback},
		{Tool: getSemanticContextTool(), Handler: s.handleGetSemanticContext},
		{Tool: recallDecisionExperiencesTool(), Handler: s.handleRecallDecisionExperiences},
		{Tool: wikiSearchTool(), Handler: s.handleWikiSearch},
		{Tool: wikiReadPageTool(), Handler: s.handleWikiReadPage},
		{Tool: wikiIndexTool(), Handler: s.handleWikiIndex},
		{Tool: addDocumentTool(), Handler: s.handleAddDocument},
		{Tool: updateDocumentTool(), Handler: s.handleUpdateDocument},
		{Tool: deleteDocumentTool(), Handler: s.handleDeleteDocument},
		{Tool: saveGroupChatAttachmentTool(), Handler: s.handleSaveGroupChatAttachment},
		{Tool: recordDecisionExperienceTool(), Handler: s.handleRecordDecisionExperience},
	}
}

// toolResultFromAgentTool converts an agent tool result into an MCP result.
// Agent tools already format their Output for a model reader, so the text
// is passed through; Data is attached as structured content when present.
func toolResultFromAgentTool(res *types.ToolResult, err error) *mcp.CallToolResult {
	if err != nil && (res == nil || res.Error == "") {
		return mcp.NewToolResultError(err.Error())
	}
	if res == nil {
		return mcp.NewToolResultError("tool returned no result")
	}
	if !res.Success {
		msg := res.Error
		if msg == "" {
			msg = res.Output
		}
		if msg == "" {
			msg = "tool failed"
		}
		return mcp.NewToolResultError(msg)
	}
	if len(res.Data) > 0 {
		return mcp.NewToolResultStructured(res.Data, res.Output)
	}
	return mcp.NewToolResultText(res.Output)
}
