package mcpserver

import (
	"context"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/qafeedback"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
)

func submitQAFeedbackTool() mcp.Tool {
	return mcp.NewTool(types.MCPEndpointToolSubmitQAFeedback,
		mcp.WithDescription("Record user feedback (thumbs up / thumbs down / correction / knowledge gap) for a previous "+
			"Q&A turn into the Enterprise Knowledge Hub 'QA Feedback & Knowledge Gaps' console. Call this whenever the "+
			"user praises an answer (e.g. '点赞', '回答很好', '很准确') or reports an error/correction/missing knowledge "+
			"(e.g. '纠偏：...', '回答错了', '点踩', '记为知识盲区')."),
		mcp.WithString("rating", mcp.Required(), mcp.Enum(qafeedback.RatingUp, qafeedback.RatingDown),
			mcp.Description("up for positive feedback/thumbs-up; down for negative feedback/correction/knowledge gap")),
		mcp.WithString("query", mcp.Required(),
			mcp.Description("The original user question from the previous Q&A turn")),
		mcp.WithString("answer",
			mcp.Description("Brief summary of the assistant answer being evaluated")),
		mcp.WithString("comment",
			mcp.Description("The user's correction, right answer, or feedback comment")),
		mcp.WithString("reason_category",
			mcp.Enum("inaccurate", "missing_knowledge", "outdated", "irrelevant", "permission_issue", "other"),
			mcp.Description("Optional reason category for negative feedback (defaults to inaccurate)")),
		mcp.WithString("knowledge_base_id",
			mcp.Description("Optional knowledge base ID or exact name related to this feedback")),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(false),
	)
}

func (s *Server) handleSubmitQAFeedback(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ep, err := endpointFromContext(ctx)
	if err != nil {
		return mcp.NewToolResultError("unauthorized"), nil
	}
	if s.feedbackStore == nil {
		return mcp.NewToolResultError("qa feedback store is not configured on this server"), nil
	}

	rating := strings.ToLower(strings.TrimSpace(req.GetString("rating", "")))
	if rating != qafeedback.RatingUp && rating != qafeedback.RatingDown {
		return mcp.NewToolResultError("rating must be 'up' or 'down'"), nil
	}
	query := strings.TrimSpace(req.GetString("query", ""))
	if query == "" {
		return mcp.NewToolResultError("query is required"), nil
	}
	answer := strings.TrimSpace(req.GetString("answer", ""))
	comment := strings.TrimSpace(req.GetString("comment", ""))
	reason := strings.TrimSpace(req.GetString("reason_category", ""))
	if rating == qafeedback.RatingDown && reason == "" {
		reason = "inaccurate"
	}

	kbID := ""
	if kbSelector := strings.TrimSpace(req.GetString("knowledge_base_id", "")); kbSelector != "" {
		if kbs, selErr := s.selectKnowledgeBases(ctx, ep, []string{kbSelector}); selErr == nil && len(kbs) > 0 {
			kbID = kbs[0].ID
		}
	}

	actorID := resolveMCPActorID(ctx, ep)
	rec, err := s.feedbackStore.UpsertFeedback(ctx, &qafeedback.FeedbackRecord{
		TenantID:        ep.TenantID,
		SessionID:       "mcp:" + ep.ID,
		UserID:          actorID,
		Channel:         qafeedback.ChannelWecom,
		Rating:          rating,
		ReasonCategory:  reason,
		Comment:         comment,
		QueryText:       truncateTextRunes(query, 500),
		AnswerText:      truncateTextRunes(answer, 1500),
		KnowledgeBaseID: kbID,
	})
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to record qa feedback", err), nil
	}

	msg := "已收到您的点赞反馈，已实时同步至中台满意度统计。"
	if rating == qafeedback.RatingDown {
		msg = "已记录您的纠偏/盲区反馈并同步至「系统监控 → 问答反馈与知识盲区」台账，管理员核实后可一键沉淀为标准 FAQ。"
	}
	return jsonResult(map[string]any{
		"id":              rec.ID,
		"rating":          rec.Rating,
		"status":          rec.Status,
		"reason_category": rec.ReasonCategory,
		"user_name":       rec.UserName,
		"channel":         rec.Channel,
		"message":         msg,
	})
}
