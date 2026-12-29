package qafeedback

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Store 封装 qa_feedback_records 持久化、消息原文补全与知识盲区统计查询。
type Store struct {
	db *gorm.DB
}

var globalStore atomic.Pointer[Store]

// SetGlobalStore 注册全局反馈 Store，供企微 IM 快捷反馈指令调用。
func SetGlobalStore(s *Store) {
	globalStore.Store(s)
}

func NewStore(db *gorm.DB) *Store {
	if db == nil {
		return nil
	}
	return &Store{db: db}
}

// UpsertFeedback 记录或切换用户的点赞/点踩评价；同一用户对同一消息重复评价自动更新。
func (s *Store) UpsertFeedback(ctx context.Context, rec *FeedbackRecord) (*FeedbackRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("qa feedback store unavailable")
	}
	if rec.TenantID == 0 {
		return nil, fmt.Errorf("tenant_id is required")
	}
	rating := strings.ToLower(strings.TrimSpace(rec.Rating))
	if rating != RatingUp && rating != RatingDown {
		return nil, fmt.Errorf("invalid rating %q (want up or down)", rec.Rating)
	}
	rec.Rating = rating
	if strings.TrimSpace(rec.Channel) == "" {
		rec.Channel = ChannelWeb
	}
	if strings.TrimSpace(rec.UserName) == "" && strings.TrimSpace(rec.UserID) != "" {
		rec.UserName = s.resolveUserDisplayName(ctx, strings.TrimSpace(rec.UserID))
	}

	// 若未携带完整提问/回答正文，尝试从 messages 表回填最近一轮问答。
	if (strings.TrimSpace(rec.QueryText) == "" || strings.TrimSpace(rec.AnswerText) == "") &&
		(strings.TrimSpace(rec.MessageID) != "" || strings.TrimSpace(rec.SessionID) != "") {
		qText, aText, msgID := s.hydrateQAFromMessages(ctx, rec.TenantID, strings.TrimSpace(rec.UserID), rec.SessionID, rec.MessageID)
		if strings.TrimSpace(rec.QueryText) == "" {
			rec.QueryText = qText
		}
		if strings.TrimSpace(rec.AnswerText) == "" {
			rec.AnswerText = aText
		}
		if strings.TrimSpace(rec.MessageID) == "" {
			rec.MessageID = msgID
		}
	}

	now := time.Now().UTC()
	if strings.TrimSpace(rec.MessageID) != "" && strings.TrimSpace(rec.UserID) != "" {
		var existing FeedbackRecord
		err := s.db.WithContext(ctx).
			Where("tenant_id = ? AND message_id = ? AND user_id = ?", rec.TenantID, rec.MessageID, rec.UserID).
			First(&existing).Error
		if err == nil {
			existing.Rating = rec.Rating
			existing.ReasonCategory = strings.TrimSpace(rec.ReasonCategory)
			existing.Comment = strings.TrimSpace(rec.Comment)
			if strings.TrimSpace(rec.QueryText) != "" {
				existing.QueryText = rec.QueryText
			}
			if strings.TrimSpace(rec.AnswerText) != "" {
				existing.AnswerText = rec.AnswerText
			}
			if rec.Rating == RatingDown && existing.Status != StatusResolvedFAQ {
				existing.Status = StatusOpen
			} else if rec.Rating == RatingUp && existing.Status == StatusOpen {
				existing.Status = StatusPositive
			}
			existing.UpdatedAt = now
			if uErr := s.db.WithContext(ctx).Save(&existing).Error; uErr != nil {
				return nil, uErr
			}
			return &existing, nil
		}
	}

	if strings.TrimSpace(rec.ID) == "" {
		rec.ID = uuid.New().String()
	}
	if rec.Rating == RatingDown {
		rec.Status = StatusOpen
	} else {
		rec.Status = StatusPositive
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now
	if err := s.db.WithContext(ctx).Create(rec).Error; err != nil {
		return nil, err
	}
	return rec, nil
}

// RecordZeroHitGap 在知识检索零命中时自动登记一条待处理知识盲区。
// 同一租户下若已存在相同提问的未处理盲区（status=open），仅刷新 updated_at 避免重复刷屏。
func (s *Store) RecordZeroHitGap(
	ctx context.Context,
	tenantID uint64,
	userID, userName, kbID, query, channel string,
) (*FeedbackRecord, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("qa feedback store unavailable")
	}
	if tenantID == 0 {
		return nil, fmt.Errorf("tenant_id is required")
	}
	q := strings.TrimSpace(query)
	if utf8.RuneCountInString(q) < 2 {
		return nil, nil
	}
	if utf8.RuneCountInString(q) > 500 {
		q = string([]rune(q)[:500])
	}
	uid := strings.TrimSpace(userID)
	uname := strings.TrimSpace(userName)
	if uname == "" && uid != "" {
		uname = s.resolveUserDisplayName(ctx, uid)
	}
	ch := strings.TrimSpace(channel)
	if ch == "" {
		ch = ChannelWecom
	}

	now := time.Now().UTC()
	var existing FeedbackRecord
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND rating = ? AND status = ? AND LOWER(TRIM(query_text)) = LOWER(?)",
			tenantID, RatingDown, StatusOpen, q).
		Order("created_at DESC").
		First(&existing).Error
	if err == nil {
		updates := map[string]any{"updated_at": now}
		if strings.TrimSpace(existing.UserName) == "" && uname != "" {
			updates["user_name"] = uname
			existing.UserName = uname
		}
		if strings.TrimSpace(existing.KnowledgeBaseID) == "" && strings.TrimSpace(kbID) != "" {
			updates["knowledge_base_id"] = strings.TrimSpace(kbID)
			existing.KnowledgeBaseID = strings.TrimSpace(kbID)
		}
		existing.UpdatedAt = now
		_ = s.db.WithContext(ctx).Model(&FeedbackRecord{}).Where("id = ?", existing.ID).Updates(updates).Error
		return &existing, nil
	}

	rec := &FeedbackRecord{
		ID:              uuid.New().String(),
		TenantID:        tenantID,
		UserID:          uid,
		UserName:        uname,
		Channel:         ch,
		Rating:          RatingDown,
		ReasonCategory:  "missing_knowledge",
		Comment:         "企微大智检索未命中知识库文档（系统自动识别的知识盲区）",
		QueryText:       q,
		AnswerText:      "知识库未检索到匹配片段",
		KnowledgeBaseID: strings.TrimSpace(kbID),
		Status:          StatusOpen,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.db.WithContext(ctx).Create(rec).Error; err != nil {
		return nil, err
	}
	return rec, nil
}

func (s *Store) resolveUserDisplayName(ctx context.Context, userID string) string {
	if s == nil || s.db == nil || strings.TrimSpace(userID) == "" {
		return ""
	}
	if s.db.Migrator().HasTable("wecom_user") {
		var row struct {
			Name string `gorm:"column:name"`
		}
		if err := s.db.WithContext(ctx).Table("wecom_user").
			Select("name").
			Where("(local_user_id = ? OR userid = ?) AND deleted_at IS NULL", userID, userID).
			First(&row).Error; err == nil && strings.TrimSpace(row.Name) != "" {
			return strings.TrimSpace(row.Name)
		}
	}
	if s.db.Migrator().HasTable("users") {
		var row struct {
			Username string `gorm:"column:username"`
		}
		if err := s.db.WithContext(ctx).Table("users").
			Select("username").
			Where("id = ?", userID).
			First(&row).Error; err == nil && strings.TrimSpace(row.Username) != "" {
			return strings.TrimSpace(row.Username)
		}
	}
	return ""
}

// GetMineByMessageIDs 返回当前用户对一批消息 ID 的评价映射（message_id -> rating）。
func (s *Store) GetMineByMessageIDs(ctx context.Context, tenantID uint64, userID string, messageIDs []string) (map[string]string, error) {
	out := make(map[string]string)
	if s == nil || s.db == nil || tenantID == 0 || strings.TrimSpace(userID) == "" || len(messageIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		MessageID string `gorm:"column:message_id"`
		Rating    string `gorm:"column:rating"`
	}
	err := s.db.WithContext(ctx).Table("qa_feedback_records").
		Select("message_id, rating").
		Where("tenant_id = ? AND user_id = ? AND message_id IN ?", tenantID, userID, messageIDs).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.MessageID] = r.Rating
	}
	return out, nil
}

// ListGaps 查询坏例/反馈台账（默认按时间倒序，支持按 rating/status/reason_category 筛选）。
func (s *Store) ListGaps(ctx context.Context, tenantID uint64, rating, status, category string, limit int) ([]FeedbackRecord, SummaryStats, error) {
	var stats SummaryStats
	if s == nil || s.db == nil || tenantID == 0 {
		return nil, stats, fmt.Errorf("tenant_id is required")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	_ = s.db.WithContext(ctx).Table("qa_feedback_records").Where("tenant_id = ?", tenantID).Count(&stats.TotalCount).Error
	_ = s.db.WithContext(ctx).Table("qa_feedback_records").Where("tenant_id = ? AND rating = ?", tenantID, RatingUp).Count(&stats.UpCount).Error
	_ = s.db.WithContext(ctx).Table("qa_feedback_records").Where("tenant_id = ? AND rating = ?", tenantID, RatingDown).Count(&stats.DownCount).Error
	_ = s.db.WithContext(ctx).Table("qa_feedback_records").Where("tenant_id = ? AND rating = ? AND status = ?", tenantID, RatingDown, StatusOpen).Count(&stats.OpenGapCount).Error
	_ = s.db.WithContext(ctx).Table("qa_feedback_records").Where("tenant_id = ? AND status = ?", tenantID, StatusResolvedFAQ).Count(&stats.ResolvedFAQCount).Error
	if stats.TotalCount > 0 {
		stats.SatisfactionRate = float64(stats.UpCount) * 100 / float64(stats.TotalCount)
	}

	q := s.db.WithContext(ctx).Where("tenant_id = ?", tenantID)
	if r := strings.TrimSpace(rating); r != "" && r != "all" {
		q = q.Where("rating = ?", r)
	}
	if st := strings.TrimSpace(status); st != "" && st != "all" {
		q = q.Where("status = ?", st)
	}
	if cat := strings.TrimSpace(category); cat != "" && cat != "all" {
		q = q.Where("reason_category = ?", cat)
	}
	var items []FeedbackRecord
	if err := q.Order("created_at DESC").Limit(limit).Find(&items).Error; err != nil {
		return nil, stats, err
	}
	return items, stats, nil
}

// GetByID 按租户获取单条反馈记录。
func (s *Store) GetByID(ctx context.Context, tenantID uint64, id string) (*FeedbackRecord, error) {
	var rec FeedbackRecord
	if err := s.db.WithContext(ctx).Where("tenant_id = ? AND id = ?", tenantID, id).First(&rec).Error; err != nil {
		return nil, err
	}
	return &rec, nil
}

// MarkResolvedFAQ 将坏例标记为「已沉淀 FAQ」并记录目标知识文档 ID 与处理人。
func (s *Store) MarkResolvedFAQ(ctx context.Context, tenantID uint64, id, knowledgeID, kbID, actorID string) error {
	now := time.Now().UTC()
	res := s.db.WithContext(ctx).Model(&FeedbackRecord{}).
		Where("tenant_id = ? AND id = ?", tenantID, id).
		Updates(map[string]any{
			"status":                StatusResolvedFAQ,
			"resolved_knowledge_id": knowledgeID,
			"knowledge_base_id":     kbID,
			"resolved_by":           actorID,
			"resolved_at":           now,
			"updated_at":            now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// UpdateStatus 更新坏例处置状态（open / ignored）。
func (s *Store) UpdateStatus(ctx context.Context, tenantID uint64, id, status, actorID string) error {
	if status != StatusOpen && status != StatusIgnored {
		return fmt.Errorf("invalid status %q", status)
	}
	now := time.Now().UTC()
	res := s.db.WithContext(ctx).Model(&FeedbackRecord{}).
		Where("tenant_id = ? AND id = ?", tenantID, id).
		Updates(map[string]any{
			"status":      status,
			"resolved_by": actorID,
			"updated_at":  now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// ValidateKBOwnership 确认目标知识库归属当前租户且未删除。
func (s *Store) ValidateKBOwnership(ctx context.Context, tenantID uint64, kbID string) error {
	if !s.db.Migrator().HasTable("knowledge_bases") {
		return nil
	}
	var cnt int64
	if err := s.db.WithContext(ctx).Table("knowledge_bases").
		Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", kbID, tenantID).
		Count(&cnt).Error; err != nil {
		return err
	}
	if cnt == 0 {
		return fmt.Errorf("target knowledge base %s not found in tenant", kbID)
	}
	return nil
}

func (s *Store) hydrateQAFromMessages(ctx context.Context, tenantID uint64, userID, sessionID, messageID string) (string, string, string) {
	if !s.db.Migrator().HasTable("messages") {
		return "", "", messageID
	}
	hasSessions := s.db.Migrator().HasTable("sessions")
	hasSessionUserID := hasSessions && s.db.Migrator().HasColumn("sessions", "user_id")
	scopedMsgQuery := func() *gorm.DB {
		q := s.db.WithContext(ctx).Table("messages m").
			Select("m.id, m.session_id, m.request_id, m.role, m.content, m.created_at").
			Where("m.deleted_at IS NULL")
		if hasSessions {
			q = q.Joins("JOIN sessions s ON s.id = m.session_id").
				Where("s.tenant_id = ? AND s.deleted_at IS NULL", tenantID)
			if userID != "" && hasSessionUserID {
				q = q.Where("(s.user_id = '' OR s.user_id = ?)", userID)
			}
		} else if s.db.Migrator().HasColumn("messages", "tenant_id") {
			q = q.Where("m.tenant_id = ?", tenantID)
		}
		return q
	}
	type msgRow struct {
		ID        string    `gorm:"column:id"`
		SessionID string    `gorm:"column:session_id"`
		RequestID string    `gorm:"column:request_id"`
		Role      string    `gorm:"column:role"`
		Content   string    `gorm:"column:content"`
		CreatedAt time.Time `gorm:"column:created_at"`
	}

	var assistantMsg msgRow
	foundAssistant := false
	if messageID != "" {
		if err := scopedMsgQuery().
			Where("m.id = ?", messageID).
			First(&assistantMsg).Error; err == nil {
			foundAssistant = true
			if sessionID == "" {
				sessionID = assistantMsg.SessionID
			}
		}
	}
	if !foundAssistant && sessionID != "" {
		if err := scopedMsgQuery().
			Where("m.session_id = ? AND m.role = ?", sessionID, "assistant").
			Order("m.created_at DESC").
			First(&assistantMsg).Error; err == nil {
			foundAssistant = true
		}
	}
	if !foundAssistant {
		return "", "", messageID
	}

	var userMsg msgRow
	if assistantMsg.RequestID != "" {
		_ = scopedMsgQuery().
			Where("m.session_id = ? AND m.request_id = ? AND m.role = ?", assistantMsg.SessionID, assistantMsg.RequestID, "user").
			Order("m.created_at ASC").
			First(&userMsg).Error
	}
	if userMsg.Content == "" && sessionID != "" {
		_ = scopedMsgQuery().
			Where("m.session_id = ? AND m.role = ? AND m.created_at <= ?", sessionID, "user", assistantMsg.CreatedAt).
			Order("m.created_at DESC").
			First(&userMsg).Error
	}
	return strings.TrimSpace(userMsg.Content), strings.TrimSpace(assistantMsg.Content), assistantMsg.ID
}
