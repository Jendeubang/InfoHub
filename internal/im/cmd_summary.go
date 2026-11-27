package im

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	summaryHoursPattern   = regexp.MustCompile(`最近\s*(\d+)\s*天`)
	summaryWeeksPattern   = regexp.MustCompile(`最近\s*(\d+)\s*(?:周|星期)`)
	summaryChineseDays    = regexp.MustCompile(`最近\s*([一二两三四五六七八九十]+)\s*天`)
	summaryChineseNumbers = map[string]int{
		"一": 1, "二": 2, "两": 2, "三": 3, "四": 4,
		"五": 5, "六": 6, "七": 7, "八": 8, "九": 9, "十": 10,
	}
	summaryTimeTokens = []*regexp.Regexp{
		// Remove the whole phrase first, e.g. "最近3天", "最近一周", "最近 2 周".
		regexp.MustCompile(`最近\s*(?:\d+|[一二两三四五六七八九十]+)\s*(?:天|周|星期)`),
		regexp.MustCompile(`最近\s*(?:一天|一周|一星期|半个月|一个月)`),
		regexp.MustCompile(`今天|昨日|昨天|本周|这周|一周|一星期`),
		// Stray "最近" left after a partial match must not pollute the group name.
		regexp.MustCompile(`最近`),
	}
)

// SummaryCommand implements the natural-language command "总结群聊".
//
// It is intentionally registered as a Command rather than a QueryIntent: the
// summary has nothing to do with knowledge-base retrieval and must bypass the
// QA pipeline and the zero-citation fallback entirely.
type SummaryCommand struct{}

func newSummaryCommand() *SummaryCommand { return &SummaryCommand{} }

func (c *SummaryCommand) Name() string { return "summary" }

func (c *SummaryCommand) Description() string {
	return "总结群聊消息；群里直接用，单聊需指定群名，例如：@小邦 总结群聊 邦邦技术有限公司 最近3天"
}

// NaturalNames lets WeCom users type Chinese instead of a slash command.
func (c *SummaryCommand) NaturalNames() []string {
	return []string{"总结群聊", "群聊摘要", "总结本群", "总结聊天记录"}
}

func (c *SummaryCommand) Execute(ctx context.Context, cmdCtx *CommandContext, args []string) (*CommandResult, error) {
	summarizer := GetGroupSummarizer()
	if summarizer == nil {
		return &CommandResult{Content: "群聊总结能力未配置，请联系管理员。"}, nil
	}

	groupName, hours := parseSummaryArgs(args)
	chatID := cmdCtx.Incoming.ChatID
	if cmdCtx.Incoming.ChatType == ChatTypeGroup {
		if chatID == "" {
			return &CommandResult{Content: "当前群聊缺少会话标识，无法总结。"}, nil
		}
		// In-group commands always summarize the current group; extra words
		// are not interpreted as another group name.
		groupName = ""
	} else {
		if groupName == "" {
			return &CommandResult{Content: "单聊总结需要指定群名，例如：@小邦 总结群聊 邦邦技术有限公司"}, nil
		}
		chatID = ""
	}

	// WeCom long-connection events carry the userid in both UserID and
	// UserName. The digest bridge resolves departments by userid (display
	// names may collide), so prefer the stable identifier here.
	sender := cmdCtx.Incoming.UserID
	if sender == "" {
		sender = cmdCtx.Incoming.UserName
	}
	summary, err := summarizer.Summarize(ctx, chatID, groupName, sender, hours)
	if err != nil {
		return nil, fmt.Errorf("summarize group chat: %w", err)
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return &CommandResult{Content: "最近没有可总结的消息。"}, nil
	}
	return &CommandResult{Content: summary}, nil
}

// parseSummaryArgs splits "群名 最近3天" into the target group name and the
// lookback hours. Time expressions are removed before the group name is read.
func parseSummaryArgs(args []string) (string, int) {
	query := strings.Join(args, " ")
	hours := parseSummaryHours(query)
	for _, pattern := range summaryTimeTokens {
		query = pattern.ReplaceAllString(query, " ")
	}
	return strings.Join(strings.Fields(query), " "), hours
}

func parseSummaryHours(query string) int {
	if strings.Contains(query, "今天") || strings.Contains(query, "昨日") || strings.Contains(query, "昨天") {
		return 24
	}
	if strings.Contains(query, "本周") || strings.Contains(query, "这周") ||
		strings.Contains(query, "一周") || strings.Contains(query, "一星期") {
		return 168
	}
	if m := summaryHoursPattern.FindStringSubmatch(query); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return minSummaryHours(n * 24)
		}
	}
	if m := summaryWeeksPattern.FindStringSubmatch(query); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return minSummaryHours(n * 7 * 24)
		}
	}
	if m := summaryChineseDays.FindStringSubmatch(query); len(m) == 2 {
		if n := summaryChineseNumbers[m[1]]; n > 0 {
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
