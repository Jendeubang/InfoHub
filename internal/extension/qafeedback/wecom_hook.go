package qafeedback

import (
	"context"
	"strings"
)

// ParseWecomFeedbackCommand 识别企微机器人中的快捷纠偏/点踩指令，避免误入知识库检索浪费 Token。
// 支持前缀：反馈：/ 反馈: / 点踩：/ 点踩: / 纠偏：/ 纠偏: / /反馈 / /纠偏
func ParseWecomFeedbackCommand(content string) (comment string, ok bool) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return "", false
	}
	prefixes := []string{
		"反馈：", "反馈:", "点踩：", "点踩:", "纠偏：", "纠偏:",
		"/反馈 ", "/反馈：", "/反馈:", "/纠偏 ", "/纠偏：", "/纠偏:",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(trimmed, p) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, p)), true
		}
	}
	if trimmed == "点踩" || trimmed == "/反馈" || trimmed == "/纠偏" {
		return "用户在企业微信端标记上一条回答不准确", true
	}
	return "", false
}

// TryHandleWecomFeedback 若企微消息为快捷反馈指令，自动关联该会话最近一轮问答并登记至知识盲区台账。
func TryHandleWecomFeedback(ctx context.Context, tenantID uint64, sessionID, userID, userName, content string) (reply string, handled bool) {
	comment, ok := ParseWecomFeedbackCommand(content)
	if !ok {
		return "", false
	}
	store := globalStore.Load()
	if store == nil {
		return "反馈功能暂未初始化，请联系管理员。", true
	}
	if comment == "" {
		comment = "用户在企业微信端标记上一条回答不准确"
	}
	_, err := store.UpsertFeedback(ctx, &FeedbackRecord{
		TenantID:       tenantID,
		SessionID:      sessionID,
		UserID:         userID,
		UserName:       userName,
		Channel:        ChannelWecom,
		Rating:         RatingDown,
		ReasonCategory: "inaccurate",
		Comment:        comment,
	})
	if err != nil {
		return "纠偏反馈记录失败，请稍后重试。", true
	}
	return "已收到您的纠偏反馈，系统已自动关联上一轮问答并登记至「系统监控 → 问答反馈与知识盲区」台账，管理员核实后将一键补充为标准 FAQ。", true
}
