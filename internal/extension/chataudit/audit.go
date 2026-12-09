// Package chataudit writes immutable chat audit snapshots (ADR-012 / T-38).
// It is deliberately a side-car: the QA pipeline never blocks on audit I/O.
package chataudit

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

var (
	mu      sync.RWMutex
	service interfaces.AuditLogService
)

// SetService wires the DI-provided audit service once at startup.
func SetService(svc interfaces.AuditLogService) { mu.Lock(); service = svc; mu.Unlock() }

func currentService() interfaces.AuditLogService { mu.RLock(); defer mu.RUnlock(); return service }

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

type citationView struct {
	Title string `json:"title,omitempty"`
	KBID  string `json:"knowledge_base_id,omitempty"`
	DocID string `json:"knowledge_id,omitempty"`
	Chunk string `json:"chunk_id,omitempty"`
}

// Emit writes one chat.asked row. All audited content is materialised into
// details at write time so later session/message deletion cannot erase it.
func Emit(ctx context.Context, question string, msg *types.Message, channel, clientIP string) {
	svc := currentService()
	if svc == nil || msg == nil {
		return
	}
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		return
	}
	actorID, _ := types.UserIDFromContext(ctx)
	if actorID == "" {
		if bound, ok := types.BoundLocalUserIDFromContext(ctx); ok {
			actorID = bound
		}
	}

	kbSet := map[string]struct{}{}
	citations := make([]citationView, 0, minInt(len(msg.KnowledgeReferences), 10))
	for _, ref := range msg.KnowledgeReferences {
		if ref == nil {
			continue
		}
		if ref.KnowledgeBaseID != "" {
			kbSet[ref.KnowledgeBaseID] = struct{}{}
		}
		if len(citations) < 10 {
			citations = append(citations, citationView{
				Title: truncate(ref.KnowledgeTitle, 120),
				KBID:  ref.KnowledgeBaseID,
				DocID: ref.KnowledgeID,
				Chunk: ref.ID,
			})
		}
	}
	kbIDs := make([]string, 0, len(kbSet))
	for id := range kbSet {
		kbIDs = append(kbIDs, id)
	}

	details := map[string]any{
		"question":          truncate(strings.TrimSpace(question), 1000),
		"answer_preview":    truncate(strings.TrimSpace(msg.Content), 1000),
		"citations":         citations,
		"knowledge_base_ids": kbIDs,
		"model":             msg.ModelID,
		"channel":           channel,
		"client_ip":         clientIP,
	}
	if principal, ok := types.PrincipalFromContext(ctx); ok {
		details["principal"] = truncate(string(principal.Type)+":"+principal.ID, 200)
	}
	detailsBytes, err := json.Marshal(details)
	if err != nil {
		logger.GetLogger(ctx).Warnf("[chataudit] marshal details failed: %v", err)
		return
	}
	snapshot, _ := json.Marshal(map[string]string{
		"user_id": actorID, "channel": channel, "client_ip": clientIP,
	})

	entry := &types.AuditLog{
		TenantID:     tenantID,
		ActorUserID:  actorID,
		Action:       types.AuditActionChatAsked,
		Outcome:      types.AuditOutcomeSuccess,
		TargetType:   "chat_message",
		TargetID:     msg.ID,
		SessionID:    msg.SessionID,
		RequestID:    msg.RequestID,
		Details:      types.JSON(detailsBytes),
		ActorSnapshot: types.JSON(snapshot),
	}
	if err := svc.Log(ctx, entry); err != nil {
		logger.GetLogger(ctx).Warnf("[chataudit] audit write failed: %v", err)
	}
}

// EmitEvent writes a generic bounded audit event via the same side-car
// service. Used for authentication events where no chat message exists.
func EmitEvent(ctx context.Context, action types.AuditAction, targetType, targetID string, details map[string]any) {
	svc := currentService()
	if svc == nil {
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	actorID, _ := types.UserIDFromContext(ctx)
	payload := []byte("{}")
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			payload = b
		}
	}
	outcome := types.AuditOutcomeSuccess
	actionStr := strings.ToLower(string(action))
	if strings.Contains(actionStr, "denied") {
		outcome = types.AuditOutcomeDenied
	} else if action == types.AuditActionUserLoginFailed || strings.Contains(actionStr, "failed") {
		outcome = types.AuditOutcomeFailed
	}
	entry := &types.AuditLog{
		TenantID: tenantID, ActorUserID: actorID, Action: action,
		TargetType: targetType, TargetID: targetID,
		Outcome: outcome, Details: types.JSON(payload),
	}
	if err := svc.Log(ctx, entry); err != nil {
		logger.GetLogger(ctx).Warnf("[chataudit] %s audit write failed: %v", action, err)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
