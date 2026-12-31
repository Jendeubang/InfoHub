package mcpserver

import (
	"context"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/semantic"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
)

func getSemanticContextTool() mcp.Tool {
	return mcp.NewTool(types.MCPEndpointToolGetSemanticContext,
		mcp.WithDescription("Fetch authoritative business metric formulas, synonym expansions, hot decision questions, "+
			"and structured answer templates (e.g. 5-layer cockpit template or APS scenario comparison template) to constrain "+
			"query rewriting and downstream reasoning."),
		mcp.WithString("query", mcp.Required(),
			mcp.Description("The user's raw or fuzzy business / scheduling question")),
		mcp.WithString("domain",
			mcp.Enum(semantic.DomainCockpit, semantic.DomainFiniteCapacity, semantic.DomainOrderDriven, semantic.DomainGeneral),
			mcp.Description("Optional business domain: cockpit, finite_capacity, order_driven, or general")),
		mcp.WithNumber("limit",
			mcp.Description("Maximum number of matched metric definitions to return (default 5)")),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
	)
}

func (s *Server) handleGetSemanticContext(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ep, err := endpointFromContext(ctx)
	if err != nil {
		return mcp.NewToolResultError("unauthorized"), nil
	}
	if s.semanticStore == nil {
		return mcp.NewToolResultError("semantic store is not configured on this server"), nil
	}
	query := strings.TrimSpace(req.GetString("query", ""))
	if query == "" {
		return mcp.NewToolResultError("query is required"), nil
	}
	domain := strings.TrimSpace(req.GetString("domain", ""))
	limit := int(req.GetFloat("limit", 5))
	resp, err := s.semanticStore.BuildRewriteContext(ctx, ep.TenantID, semantic.RewriteContextRequest{
		Query:  query,
		Domain: domain,
		Limit:  limit,
	})
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to build semantic context", err), nil
	}
	return jsonResult(resp)
}
