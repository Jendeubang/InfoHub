package im

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var summaryHoursPattern = regexp.MustCompile(`最近\s*(\d+)\s*天`)

// SummaryCommand implements the natural-language command "总结群聊".
//
// It is intentionally registered as a Command rather than a QueryIntent: the
// summary has nothing to do with knowledge-base retrieval and must bypass the
// QA pipeline and the zero-citation fallback entirely.
type SummaryCommand struct{}

func newSummaryCommand() *SummaryCommand { return &SummaryCommand{} }

func (c *SummaryCommand) Name() string { return "summary" }

func (c *SummaryCommand) Description() string {
	return "总结当前群聊最近消息，例如：@小邦 总结群聊、@小邦 总结群聊 最近3天"
}

// NaturalNames lets WeCom users type Chinese instead of a slash command.
func (c *SummaryCommand) NaturalNames() []string {
	return []string{"总结群聊", "群聊摘要", "总结本群", "总结聊天记录"}
}

func (c *SummaryCommand) Execute(ctx context.Context, cmdCtx *CommandContext, args []string) (*CommandResult, error) {
	if cmdCtx.Incoming.ChatType != ChatTypeGroup || cmdCtx.Incoming.ChatID == "" {
		return &CommandResult{Content: "群聊总结只能在群聊中使用。"}, nil
	}
	summarizer := GetGroupSummarizer()
	if summarizer == nil {
		return &CommandResult{Content: "群聊总结能力未配置，请联系管理员。"}, nil
	}

	query := strings.Join(args, " ")
	hours := parseSummaryHours(query)
	// WeCom long-connection events carry the userid in both UserID and
	// UserName. The digest bridge resolves departments by userid (display
	// names may collide), so prefer the stable identifier here.
	sender := cmdCtx.Incoming.UserID
	if sender == "" {
		sender = cmdCtx.Incoming.UserName
	}
	summary, err := summarizer.Summarize(ctx, cmdCtx.Incoming.ChatID, sender, hours)
	if err != nil {
		return nil, fmt.Errorf("summarize group chat: %w", err)
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return &CommandResult{Content: "最近没有可总结的消息。"}, nil
	}
	return &CommandResult{Content: summary}, nil
}

func parseSummaryHours(query string) int {
	if strings.Contains(query, "今天") || strings.Contains(query, "昨日") {
		return 24
	}
	if strings.Contains(query, "本周") || strings.Contains(query, "一周") {
		return 168
	}
	if m := summaryHoursPattern.FindStringSubmatch(query); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return minSummaryHours(n * 24)
		}
	}
	return 24
}

func minSummaryHours(hours int) int {
	if hours > 168 {
		return 168
	}
	return hours
}
