package mcpserver

import (
	"context"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/experience"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
)

func recallDecisionExperiencesTool() mcp.Tool {
	return mcp.NewTool(types.MCPEndpointToolRecallDecisionExperiences,
		mcp.WithDescription("Recall both proven SUCCESS solutions and PITFALL warnings from the enterprise decision "+
			"experience loop before generating scheduling plans or business recommendations. Supports strict isolation "+
			"between finite_capacity (有限排产) and order_driven (按订单需求排产)."),
		mcp.WithString("query", mcp.Required(),
			mcp.Description("Current anomaly, bottleneck, urgent order, or decision context to match")),
		mcp.WithString("scheduling_mode",
			mcp.Enum(experience.ModeFiniteCapacity, experience.ModeOrderDriven, experience.ModeCockpit, experience.ModeGeneral),
			mcp.Description("Optional mode filter: finite_capacity, order_driven, cockpit, or general")),
		mcp.WithString("scenario_type",
			mcp.Description("Optional scenario type, e.g. bottleneck_overload, changeover_opt, machine_fault, urgent_insert_order, material_shortage")),
		mcp.WithNumber("success_limit",
			mcp.Description("Max number of success cases to return (default 3)")),
		mcp.WithNumber("pitfall_limit",
			mcp.Description("Max number of pitfall counter-examples to return (default 2)")),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
	)
}

func recordDecisionExperienceTool() mcp.Tool {
	return mcp.NewTool(types.MCPEndpointToolRecordDecisionExperience,
		mcp.WithDescription("Record a human-confirmed scheduling or business decision experience (success solution or pitfall "+
			"lesson) into the InfoHub decision experience loop for future reuse. Only call after explicit human confirmation."),
		mcp.WithString("title", mcp.Required(),
			mcp.Description("Short descriptive title for the decision case")),
		mcp.WithString("scheduling_mode", mcp.Required(),
			mcp.Enum(experience.ModeFiniteCapacity, experience.ModeOrderDriven, experience.ModeCockpit, experience.ModeGeneral),
			mcp.Description("Mode: finite_capacity (有限排产), order_driven (按订单需求排产), cockpit, or general")),
		mcp.WithString("outcome", mcp.Required(),
			mcp.Enum(experience.OutcomeSuccess, experience.OutcomePitfall),
			mcp.Description("success for proven effective action; pitfall for counter-example to avoid")),
		mcp.WithString("scenario_type",
			mcp.Description("Scenario classification (e.g. bottleneck_overload, urgent_insert_order, material_shortage)")),
		mcp.WithString("context_summary",
			mcp.Description("Constraints and anomaly snapshot when the decision was made")),
		mcp.WithString("action_taken",
			mcp.Description("Exact action adopted or mistaken action taken")),
		mcp.WithString("lesson_learned",
			mcp.Description("Key reusable rule or pitfall warning for future scheduling/decisions")),
		mcp.WithString("external_id",
			mcp.Description("Optional idempotency key from upstream SCM/APS/Cockpit system")),
		mcp.WithString("classification",
			mcp.Enum(experience.ClassificationPublic, experience.ClassificationInternal, experience.ClassificationSensitive, experience.ClassificationRestricted),
			mcp.Description("Sensitivity level (default INTERNAL)")),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithOpenWorldHintAnnotation(false),
	)
}

func (s *Server) handleRecallDecisionExperiences(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ep, err := endpointFromContext(ctx)
	if err != nil {
		return mcp.NewToolResultError("unauthorized"), nil
	}
	if s.experienceStore == nil {
		return mcp.NewToolResultError("experience store is not configured on this server"), nil
	}
	resp, err := s.experienceStore.Recall(ctx, ep.TenantID, experience.RecallRequest{
		Query:          strings.TrimSpace(req.GetString("query", "")),
		SchedulingMode: strings.TrimSpace(req.GetString("scheduling_mode", "")),
		ScenarioType:   strings.TrimSpace(req.GetString("scenario_type", "")),
		SuccessLimit:   int(req.GetFloat("success_limit", 3)),
		PitfallLimit:   int(req.GetFloat("pitfall_limit", 2)),
	})
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to recall decision experiences", err), nil
	}
	return jsonResult(resp)
}

func (s *Server) handleRecordDecisionExperience(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ep, err := endpointFromContext(ctx)
	if err != nil {
		return mcp.NewToolResultError("unauthorized"), nil
	}
	if s.experienceStore == nil {
		return mcp.NewToolResultError("experience store is not configured on this server"), nil
	}
	title := strings.TrimSpace(req.GetString("title", ""))
	if title == "" {
		return mcp.NewToolResultError("title is required"), nil
	}
	actorID := resolveMCPActorID(ctx, ep)
	saved, err := s.experienceStore.Record(ctx, ep.TenantID, actorID, experience.DecisionExperience{
		ExternalID:     strings.TrimSpace(req.GetString("external_id", "")),
		SourceSystem:   "mcp",
		SchedulingMode: strings.TrimSpace(req.GetString("scheduling_mode", "")),
		ScenarioType:   strings.TrimSpace(req.GetString("scenario_type", "")),
		Outcome:        strings.TrimSpace(req.GetString("outcome", "")),
		Title:          truncateTextRunes(title, 160),
		ContextSummary: truncateTextRunes(strings.TrimSpace(req.GetString("context_summary", "")), 1000),
		ActionTaken:    truncateTextRunes(strings.TrimSpace(req.GetString("action_taken", "")), 1000),
		LessonLearned:  truncateTextRunes(strings.TrimSpace(req.GetString("lesson_learned", "")), 1000),
		ConfirmedBy:    actorID,
		Classification: strings.TrimSpace(req.GetString("classification", "")),
	})
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to record decision experience", err), nil
	}
	return jsonResult(map[string]any{
		"recorded": true,
		"data":     saved,
		"message":  "已沉淀至决策经验循环库，后续同模式排产与决策推演将自动召回参考。",
	})
}
