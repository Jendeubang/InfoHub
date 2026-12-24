package observability

import (
	"context"
	"strings"
	"time"
)

// TraceDetail 是单条问答链路的富详情视图，用于点击 Trace ID 展示真实发了什么与 AI 回复了什么。
type TraceDetail struct {
	Trace           Trace             `json:"trace"`
	UserName        string            `json:"user_name,omitempty"`
	Channel         string            `json:"channel,omitempty"`
	UserQuery       string            `json:"user_query,omitempty"`
	RewriteQuery    string            `json:"rewrite_query,omitempty"`
	Intent          string            `json:"intent,omitempty"`
	AssistantAnswer string            `json:"assistant_answer,omitempty"`
	KBNames         map[string]string `json:"kb_names,omitempty"`
	ModelNames      map[string]string `json:"model_names,omitempty"`
}

// GetTraceDetailForTenant 按租户隔离读取单条 Trace，并关联 messages / users / knowledge_bases / models。
func (s *Store) GetTraceDetailForTenant(tenantID uint64, id string) (*TraceDetail, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, false
	}

	var (
		trace Trace
		found bool
	)
	s.mu.Lock()
	if t, ok := s.traces[id]; ok && t != nil {
		if tenantID == 0 || t.TenantID == tenantID {
			trace = cloneTrace(t)
			found = true
		}
	}
	s.mu.Unlock()

	if !found && s.db != nil {
		var row traceRow
		q := s.db.Model(&traceRow{}).Where("id = ?", id)
		if tenantID > 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		if err := q.Take(&row).Error; err == nil && row.ID != "" {
			trace = rowToTrace(row)
			found = true
		}
	}
	if !found {
		return nil, false
	}

	detail := &TraceDetail{
		Trace:      trace,
		KBNames:    map[string]string{},
		ModelNames: map[string]string{},
	}

	// 1. 先从链路事件中提取 query_preview / rewrite_query / intent 作为基础信息
	for _, ev := range trace.Events {
		if ev.Fields == nil {
			continue
		}
		if detail.UserQuery == "" {
			if q, ok := ev.Fields["query_preview"].(string); ok && strings.TrimSpace(q) != "" {
				detail.UserQuery = strings.TrimSpace(q)
			}
		}
		if detail.RewriteQuery == "" {
			if rq, ok := ev.Fields["rewrite_query"].(string); ok && strings.TrimSpace(rq) != "" {
				detail.RewriteQuery = strings.TrimSpace(rq)
			}
		}
		if detail.Intent == "" {
			if it, ok := ev.Fields["intent"].(string); ok && strings.TrimSpace(it) != "" {
				detail.Intent = strings.TrimSpace(it)
			}
		}
	}

	if s.db == nil {
		return detail, true
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// 2. 从 messages 表精准关联该轮次真实提问与 AI 回复
	type msgRow struct {
		Role      string    `gorm:"column:role"`
		Content   string    `gorm:"column:content"`
		Channel   string    `gorm:"column:channel"`
		CreatedAt time.Time `gorm:"column:created_at"`
	}
	var msgs []msgRow
	if strings.HasPrefix(trace.ID, "request-") {
		reqID := strings.TrimPrefix(trace.ID, "request-")
		if reqID != "" {
			_ = s.db.WithContext(ctx).Table("messages").
				Select("role, content, channel, created_at").
				Where("request_id = ? AND deleted_at IS NULL", reqID).
				Order("created_at ASC").
				Limit(6).
				Find(&msgs).Error
		}
	}
	if len(msgs) == 0 && strings.TrimSpace(trace.SessionID) != "" {
		winStart := trace.StartedAt.Add(-15 * time.Second)
		winEnd := trace.EndedAt
		if winEnd.IsZero() {
			winEnd = trace.StartedAt.Add(2 * time.Minute)
		} else {
			winEnd = winEnd.Add(30 * time.Second)
		}
		_ = s.db.WithContext(ctx).Table("messages").
			Select("role, content, channel, created_at").
			Where("session_id = ? AND deleted_at IS NULL AND created_at >= ? AND created_at <= ?",
				trace.SessionID, winStart, winEnd).
			Order("created_at ASC").
			Limit(6).
			Find(&msgs).Error
	}
	for _, m := range msgs {
		if detail.Channel == "" && strings.TrimSpace(m.Channel) != "" {
			detail.Channel = strings.TrimSpace(m.Channel)
		}
		switch strings.ToLower(strings.TrimSpace(m.Role)) {
		case "user":
			if strings.TrimSpace(m.Content) != "" {
				detail.UserQuery = strings.TrimSpace(m.Content)
			}
		case "assistant":
			if strings.TrimSpace(m.Content) != "" {
				detail.AssistantAnswer = strings.TrimSpace(m.Content)
			}
		}
	}

	// 3. 反查用户姓名、知识库名称与模型名称
	detail.UserName = s.resolveUserName(ctx, trace.UserID)
	detail.KBNames, detail.ModelNames = s.ResolveCatalogNames(trace.KBIDs, trace.Models)
	return detail, true
}

func (s *Store) resolveUserName(ctx context.Context, userID string) string {
	uid := strings.TrimSpace(userID)
	if s.db == nil || uid == "" {
		return ""
	}
	var name string
	if err := s.db.WithContext(ctx).Table("wecom_user").
		Select("name").
		Where("(local_user_id = ? OR userid = ?) AND deleted_at IS NULL", uid, uid).
		Limit(1).
		Scan(&name).Error; err == nil && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	if err := s.db.WithContext(ctx).Table("users").
		Select("username").
		Where("id = ? AND deleted_at IS NULL", uid).
		Limit(1).
		Scan(&name).Error; err == nil && strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return ""
}

var mcpToolDisplayNames = map[string]string{
	"workbuddy-mcp:search_knowledge":           "企微大智 · 知识库检索",
	"workbuddy-mcp:grep_chunks":                "企微大智 · 关键词精准检索",
	"workbuddy-mcp:read_document":              "企微大智 · 文档精读",
	"workbuddy-mcp:ask":                        "企微大智 · 知识问答",
	"workbuddy-mcp:wiki_search":                "企微大智 · Wiki 检索",
	"workbuddy-mcp:wiki_read_page":             "企微大智 · Wiki 阅读",
	"workbuddy-mcp:get_group_chat_history":     "企微大智 · 群聊总结",
	"workbuddy-mcp:read_group_chat_attachment": "企微大智 · 群文档/图片阅读",
}

// ResolveCatalogNames 批量将知识库 ID 与模型 ID 翻译为直观名称，供系统监控列表与详情复用。
func (s *Store) ResolveCatalogNames(kbIDs, modelIDs []string) (map[string]string, map[string]string) {
	kbNames := make(map[string]string)
	modelNames := make(map[string]string)
	for _, id := range modelIDs {
		if label, ok := mcpToolDisplayNames[id]; ok {
			modelNames[id] = label
		}
	}
	if s.db == nil {
		return kbNames, modelNames
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if len(kbIDs) > 0 {
		var rows []struct {
			ID   string `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		if err := s.db.WithContext(ctx).Table("knowledge_bases").
			Select("id, name").
			Where("id IN ?", kbIDs).
			Find(&rows).Error; err == nil {
			for _, r := range rows {
				if r.ID != "" && r.Name != "" {
					kbNames[r.ID] = r.Name
				}
			}
		}
	}

	if len(modelIDs) > 0 {
		var rows []struct {
			ID   string `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		if err := s.db.WithContext(ctx).Table("models").
			Select("id, name").
			Where("id IN ?", modelIDs).
			Find(&rows).Error; err == nil {
			for _, r := range rows {
				if r.ID != "" && r.Name != "" {
					modelNames[r.ID] = r.Name
				}
			}
		}
	}
	return kbNames, modelNames
}
