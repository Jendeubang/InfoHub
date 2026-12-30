package mcpserver

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/chatcapture"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	chatQueryDefaultDays        = 7
	chatQueryMaxDays            = 365
	chatQueryDefaultMaxMessages = 200
	chatQueryMaxRawMessages     = 400
	chatQueryAutoRawMaxDays     = 14
	chatQueryLiveSyncTimeout    = 12 * time.Second
)

var shanghaiLoc = loadShanghaiLocation()

func loadShanghaiLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

func listChatGroupsTool() mcp.Tool {
	return mcp.NewTool(types.MCPEndpointToolListChatGroups,
		mcp.WithDescription("List enterprise WeChat groups enabled for chat capture that this endpoint is "+
			"authorized to read, together with each group's chat_id, name, target knowledge base, total captured "+
			"message count, and earliest/latest captured timestamps. Call this first when asked to summarize "+
			"a WeChat group chat so you know the exact group name and available history span."),
		mcp.WithString("keyword", mcp.Description("Optional substring to filter group names (case-insensitive)")),
		readOnlyEndpointAnnotations(),
	)
}

func getGroupChatHistoryTool() mcp.Tool {
	return mcp.NewTool(types.MCPEndpointToolGetGroupChatHistory,
		mcp.WithDescription("Retrieve enterprise WeChat group chat records for an exact time window "+
			"(1 day, 3 days, 7 days, 30 days, or custom start_date/end_date) for accurate summarization. "+
			"Supports live incremental sync from WeCom for recent windows (<=7 days) plus unlimited historical "+
			"records stored in the database. For short windows (<=14 days and <=200 messages) returns exact "+
			"chronological raw messages (text + voice ASR); for long windows (e.g. 30 days) automatically returns "+
			"layered daily summaries plus the latest unarchived messages so nothing is missed."),
		mcp.WithString("group",
			mcp.Description("Optional group name (exact or fuzzy, e.g. 'AI技术开发') or exact chat_id. "+
				"OMIT or pass 'current' when the user asks in a group without naming another group — the server "+
				"automatically detects the currently active group and newly joined groups.")),
		mcp.WithNumber("days",
			mcp.Description("Relative lookback window in days (e.g. 1, 3, 7, 30; max 365). Default 7 when "+
				"hours, start_date, and end_date are all omitted.")),
		mcp.WithNumber("hours",
			mcp.Description("Optional relative lookback window in hours (e.g. 6, 12, 24, 72). Takes precedence "+
				"over days when supplied.")),
		mcp.WithString("start_date",
			mcp.Description("Optional inclusive start date/time in Asia/Shanghai (YYYY-MM-DD or RFC3339). "+
				"Overrides days/hours when supplied.")),
		mcp.WithString("end_date",
			mcp.Description("Optional inclusive end date/time in Asia/Shanghai (YYYY-MM-DD or RFC3339). "+
				"Defaults to current time if start_date is supplied without end_date.")),
		mcp.WithString("mode",
			mcp.Description("Output granularity: 'auto' (default: raw messages for short windows, layered daily "+
				"summaries + recent raw messages for long/heavy windows), 'raw' (force chronological messages), "+
				"or 'summary' (force daily/weekly archive summaries)."),
			mcp.Enum("auto", "raw", "summary")),
		mcp.WithBoolean("live_sync",
			mcp.Description("When true (default) and the queried window touches the last 7 days, pull latest "+
				"delta messages from WeCom before reading so brand-new messages are included.")),
		mcp.WithNumber("max_messages",
			mcp.Description("Maximum raw messages to return in raw/auto mode (default 200, max 400).")),
		readOnlyEndpointAnnotations(),
	)
}

type chatGroupSummary struct {
	ChatID             string `json:"chat_id"`
	GroupName          string `json:"group_name"`
	TargetKBID         string `json:"target_kb_id"`
	TargetKBName       string `json:"target_kb_name,omitempty"`
	SensitivityLevel   string `json:"sensitivity_level,omitempty"`
	MessageCount       int64  `json:"message_count"`
	EarliestMessageAt  string `json:"earliest_message_at,omitempty"`
	LatestMessageAt    string `json:"latest_message_at,omitempty"`
	LastActiveAt       string `json:"last_active_at,omitempty"`
	IsMostRecentActive bool   `json:"is_most_recent_active,omitempty"`
}

func isCurrentGroupSelector(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "current", "auto", "this", "当前群", "本群", "这个群", "此群", "当前群聊":
		return true
	}
	return false
}

func pickDefaultPublicKBID(allowedKBs map[string]*types.KnowledgeBase) string {
	if len(allowedKBs) == 0 {
		return ""
	}
	// 优先选择名称包含「公开/公共/public」的知识库（例如「小智蜂公开文件夹」）
	ids := make([]string, 0, len(allowedKBs))
	for id := range allowedKBs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		kb := allowedKBs[id]
		if kb == nil {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(kb.Name))
		if strings.Contains(kb.Name, "公开") || strings.Contains(kb.Name, "公共") || strings.Contains(lower, "public") {
			return kb.ID
		}
	}
	return ids[0]
}

func parseSessionLastMsgTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, raw, shanghaiLoc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// detectAmbiguousActiveGroups 在多群几乎同时活跃时返回歧义群名，防止自动锁定 sessions[0] 造成跨群串话。
func detectAmbiguousActiveGroups(
	sessions []chatcapture.ActiveGroupSession,
	allConfigs []chatcapture.GroupConfig,
	allowedKBs map[string]*types.KnowledgeBase,
	window time.Duration,
) []string {
	if len(sessions) < 2 || window <= 0 {
		return nil
	}
	cfgByChat := make(map[string]chatcapture.GroupConfig, len(allConfigs))
	for _, cfg := range allConfigs {
		cfgByChat[cfg.ChatID] = cfg
	}
	type activeItem struct {
		name string
		at   time.Time
		ok   bool
	}
	active := make([]activeItem, 0, 3)
	for _, sess := range sessions {
		cfg, ok := cfgByChat[sess.ChatID]
		if !ok {
			continue
		}
		if _, allowed := allowedKBs[cfg.TargetKBID]; !allowed {
			continue
		}
		t, parsed := parseSessionLastMsgTime(sess.LastMsgTime)
		active = append(active, activeItem{
			name: firstNonEmpty(cfg.GroupName, sess.GroupName, sess.ChatID),
			at:   t,
			ok:   parsed,
		})
		if len(active) == 3 {
			break
		}
	}
	if len(active) < 2 || !active[0].ok || !active[1].ok {
		return nil
	}
	diff := active[0].at.Sub(active[1].at)
	if diff < 0 {
		diff = -diff
	}
	if diff > window {
		return nil
	}
	names := make([]string, 0, len(active))
	for _, it := range active {
		if it.ok {
			d := active[0].at.Sub(it.at)
			if d < 0 {
				d = -d
			}
			if d <= window {
				names = append(names, it.name)
			}
		}
	}
	if len(names) < 2 {
		return nil
	}
	return names
}

// resolveOrDiscoverChatGroup 先同步大智最新加入的群（新群自动默认绑定公开知识库），
// 再根据 groupQuery 解析目标群；当 groupQuery 为空或为 "current/当前群" 时，自动锁定最近活跃群聊。
// 若 60 秒内存在多个已授权群并发活跃，则返回明确歧义错误要求调用方显式指定 group，避免串群。
func (s *Server) resolveOrDiscoverChatGroup(
	ctx context.Context,
	ep *types.MCPEndpoint,
	allowedKBs map[string]*types.KnowledgeBase,
	groupQuery string,
) (matched *chatcapture.GroupConfig, permDeniedKB string, allConfigs []chatcapture.GroupConfig, err error) {
	discCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	sessions, _, _ := s.chatCaptureSvc.DiscoverAndEnsureGroups(discCtx, ep.TenantID, pickDefaultPublicKBID(allowedKBs))
	cancel()

	allConfigs, err = s.chatCaptureSvc.Store().ListGroupConfigs(ctx, ep.TenantID, true)
	if err != nil {
		return nil, "", nil, err
	}

	if isCurrentGroupSelector(groupQuery) {
		if ambiguous := detectAmbiguousActiveGroups(sessions, allConfigs, allowedKBs, 60*time.Second); len(ambiguous) >= 2 {
			return nil, "", allConfigs, fmt.Errorf("检测到最近 60 秒内多个群聊并发活跃（%s），为避免串群请显式指定 group 参数", strings.Join(ambiguous, "、"))
		}
		if len(sessions) > 0 {
			m, denied := resolveChatGroup(allConfigs, allowedKBs, sessions[0].ChatID)
			return m, denied, allConfigs, nil
		}
		return nil, "", allConfigs, nil
	}

	m, denied := resolveChatGroup(allConfigs, allowedKBs, groupQuery)
	return m, denied, allConfigs, nil
}

func (s *Server) allowedKnowledgeBaseMap(ctx context.Context, ep *types.MCPEndpoint) (map[string]*types.KnowledgeBase, error) {
	kbs, err := s.allowedKnowledgeBases(ctx, ep)
	if err != nil {
		return nil, err
	}
	m := make(map[string]*types.KnowledgeBase, len(kbs))
	for _, kb := range kbs {
		if kb != nil {
			m[kb.ID] = kb
		}
	}
	return m, nil
}

func (s *Server) handleListChatGroups(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ep, err := endpointFromContext(ctx)
	if err != nil {
		return mcp.NewToolResultError("unauthorized"), nil
	}
	if s.chatCaptureSvc == nil || s.chatCaptureSvc.Store() == nil {
		return mcp.NewToolResultError("chat capture service is not enabled on this server"), nil
	}
	allowedKBs, err := s.allowedKnowledgeBaseMap(ctx, ep)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to resolve allowed knowledge bases", err), nil
	}
	discCtx, discCancel := context.WithTimeout(ctx, 10*time.Second)
	sessions, _, _ := s.chatCaptureSvc.DiscoverAndEnsureGroups(discCtx, ep.TenantID, pickDefaultPublicKBID(allowedKBs))
	discCancel()
	activeOrder := make(map[string]int, len(sessions))
	activeTime := make(map[string]string, len(sessions))
	for i, sess := range sessions {
		activeOrder[sess.ChatID] = i
		activeTime[sess.ChatID] = sess.LastMsgTime
	}

	configs, err := s.chatCaptureSvc.Store().ListGroupConfigs(ctx, ep.TenantID, true)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to list chat groups", err), nil
	}

	keyword := normalizeGroupToken(req.GetString("keyword", ""))
	visible := make([]chatcapture.GroupConfig, 0, len(configs))
	chatIDs := make([]string, 0, len(configs))
	for _, cfg := range configs {
		if _, ok := allowedKBs[cfg.TargetKBID]; !ok {
			continue
		}
		if keyword != "" &&
			!strings.Contains(normalizeGroupToken(cfg.GroupName), keyword) &&
			!strings.Contains(strings.ToLower(cfg.ChatID), keyword) {
			continue
		}
		visible = append(visible, cfg)
		chatIDs = append(chatIDs, cfg.ChatID)
	}

	stats, err := s.chatCaptureSvc.Store().GetGroupMessageStats(ctx, ep.TenantID, chatIDs)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to load group message stats", err), nil
	}

	out := make([]chatGroupSummary, 0, len(visible))
	for _, cfg := range visible {
		item := chatGroupSummary{
			ChatID:           cfg.ChatID,
			GroupName:        firstNonEmpty(cfg.GroupName, cfg.ChatID),
			TargetKBID:       cfg.TargetKBID,
			SensitivityLevel: string(cfg.SensitivityLevel),
		}
		if kb := allowedKBs[cfg.TargetKBID]; kb != nil {
			item.TargetKBName = kb.Name
		}
		if st, ok := stats[cfg.ChatID]; ok {
			item.MessageCount = st.MessageCount
			if !st.EarliestAt.IsZero() {
				item.EarliestMessageAt = st.EarliestAt.In(shanghaiLoc).Format("2006-01-02 15:04:05")
			}
			if !st.LatestAt.IsZero() {
				item.LatestMessageAt = st.LatestAt.In(shanghaiLoc).Format("2006-01-02 15:04:05")
			}
		}
		if t, ok := activeTime[cfg.ChatID]; ok && t != "" {
			item.LastActiveAt = t
		}
		if ord, ok := activeOrder[cfg.ChatID]; ok && ord == 0 {
			item.IsMostRecentActive = true
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsMostRecentActive != out[j].IsMostRecentActive {
			return out[i].IsMostRecentActive
		}
		oi, oki := activeOrder[out[i].ChatID]
		oj, okj := activeOrder[out[j].ChatID]
		if oki != okj {
			return oki
		}
		if oki && okj && oi != oj {
			return oi < oj
		}
		if out[i].MessageCount != out[j].MessageCount {
			return out[i].MessageCount > out[j].MessageCount
		}
		return out[i].GroupName < out[j].GroupName
	})

	return jsonResult(map[string]any{
		"groups": out,
		"total":  len(out),
		"hint":   "When the user asks inside a group without naming another group, OMIT group (or pass group='current') to automatically target the most recently active group.",
	})
}

func (s *Server) handleGetGroupChatHistory(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ep, err := endpointFromContext(ctx)
	if err != nil {
		return mcp.NewToolResultError("unauthorized"), nil
	}
	if s.chatCaptureSvc == nil || s.chatCaptureSvc.Store() == nil {
		return mcp.NewToolResultError("chat capture service is not enabled on this server"), nil
	}
	groupQuery := strings.TrimSpace(req.GetString("group", ""))

	allowedKBs, err := s.allowedKnowledgeBaseMap(ctx, ep)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to resolve allowed knowledge bases", err), nil
	}
	matched, permDeniedKB, allConfigs, err := s.resolveOrDiscoverChatGroup(ctx, ep, allowedKBs, groupQuery)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to list chat groups", err), nil
	}
	if permDeniedKB != "" {
		retrieval.MarkPermissionDenied(ctx, permDeniedKB)
		return mcp.NewToolResultError("permission denied: 当前账号无权访问该群聊所属涉密知识库，请联系部门管理员授权"), nil
	}
	if matched == nil {
		names := make([]string, 0, len(allConfigs))
		for _, cfg := range allConfigs {
			if _, ok := allowedKBs[cfg.TargetKBID]; ok {
				names = append(names, firstNonEmpty(cfg.GroupName, cfg.ChatID))
			}
		}
		if isCurrentGroupSelector(groupQuery) {
			if len(names) == 0 {
				return mcp.NewToolResultError("未能自动识别当前群聊，且当前账号下暂无可用群聊沉淀配置"), nil
			}
			return mcp.NewToolResultErrorf("未能自动识别当前群聊，请指定群名称。当前可查群聊：%s", strings.Join(names, "、")), nil
		}
		if len(names) == 0 {
			return mcp.NewToolResultErrorf("未找到名为 %q 的已接入群聊，且当前账号下暂无可用群聊沉淀配置", groupQuery), nil
		}
		return mcp.NewToolResultErrorf("未找到名为 %q 的群聊。当前可查群聊：%s", groupQuery, strings.Join(names, "、")), nil
	}

	now := time.Now().In(shanghaiLoc)
	startTime, endTime, rangeLabel, err := resolveChatTimeRange(req, now)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	mode := strings.ToLower(strings.TrimSpace(req.GetString("mode", "auto")))
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "raw" && mode != "summary" {
		return mcp.NewToolResultErrorf("invalid mode %q: must be auto, raw, or summary", mode), nil
	}

	maxMessages := req.GetInt("max_messages", chatQueryDefaultMaxMessages)
	if maxMessages <= 0 {
		maxMessages = chatQueryDefaultMaxMessages
	}
	if maxMessages > chatQueryMaxRawMessages {
		maxMessages = chatQueryMaxRawMessages
	}

	liveSync := true
	if _, supplied := req.GetArguments()["live_sync"]; supplied {
		liveSync = req.GetBool("live_sync", true)
	}

	liveSyncStatus := "skipped"
	if liveSync && endTime.After(now.Add(-7*24*time.Hour)) {
		pullHours := int(math.Ceil(now.Sub(startTime).Hours())) + 1
		if pullHours < 2 {
			pullHours = 2
		}
		if pullHours > 160 {
			pullHours = 160
		}
		if s.shouldRunLiveSync(ep.TenantID, matched.ChatID, pullHours) {
			syncCtx, cancel := context.WithTimeout(ctx, chatQueryLiveSyncTimeout)
			created, syncErr := s.chatCaptureSvc.SyncGroupLive(syncCtx, ep.TenantID, matched.ChatID, pullHours)
			cancel()
			if syncErr != nil {
				liveSyncStatus = "fallback_db_only (" + syncErr.Error() + ")"
			} else {
				s.markLiveSyncDone(ep.TenantID, matched.ChatID, pullHours)
				liveSyncStatus = fmt.Sprintf("synced (+%d new)", created)
			}
		} else {
			liveSyncStatus = "recent_cache_hit"
		}
	} else if !liveSync {
		liveSyncStatus = "disabled_by_caller"
	} else {
		liveSyncStatus = "skipped_historical_range"
	}

	store := s.chatCaptureSvc.Store()
	statsMap, _ := store.GetGroupMessageStats(ctx, ep.TenantID, []string{matched.ChatID})
	stats := statsMap[matched.ChatID]

	spanDays := endTime.Sub(startTime).Hours() / 24.0
	rawMsgs, totalInRange, err := store.ListGroupMessagesBetween(ctx, ep.TenantID, matched.ChatID, startTime, endTime, maxMessages)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to query group chat messages", err), nil
	}

	useLayeredSummary := false
	switch mode {
	case "summary":
		useLayeredSummary = true
	case "raw":
		useLayeredSummary = false
	default: // auto
		if spanDays > chatQueryAutoRawMaxDays || totalInRange > int64(maxMessages) {
			useLayeredSummary = true
		}
	}

	groupName := firstNonEmpty(matched.GroupName, matched.ChatID)
	var b strings.Builder
	fmt.Fprintf(&b, "# 群聊记录：%s\n", groupName)
	fmt.Fprintf(&b, "- **群 ID**：`%s`\n", matched.ChatID)
	fmt.Fprintf(&b, "- **查询时间段**：%s ~ %s（%s）\n",
		startTime.In(shanghaiLoc).Format("2006-01-02 15:04"),
		endTime.In(shanghaiLoc).Format("2006-01-02 15:04"),
		rangeLabel)
	fmt.Fprintf(&b, "- **实时增量同步**：%s\n", liveSyncStatus)
	fmt.Fprintf(&b, "- **区间有效消息数**：%d 条\n", totalInRange)
	if stats.MessageCount > 0 {
		fmt.Fprintf(&b, "- **数据库已收录覆盖范围**：%s ~ %s（累计 %d 条）\n",
			stats.EarliestAt.In(shanghaiLoc).Format("2006-01-02 15:04"),
			stats.LatestAt.In(shanghaiLoc).Format("2006-01-02 15:04"),
			stats.MessageCount)
		if startTime.Before(stats.EarliestAt.Add(-time.Hour)) {
			fmt.Fprintf(&b, "- **覆盖边界提醒**：系统自 %s 开始收录该群记录，此前日期暂无历史存档；总结时请如实说明实际覆盖日期，切勿臆造。\n",
				stats.EarliestAt.In(shanghaiLoc).Format("2006-01-02"))
		}
	}

	if totalInRange == 0 {
		b.WriteString("\n该时间段内暂无有效群聊记录（系统已自动过滤「收到/好的/OK」等无实质内容水聊）。\n")
		s.writeGroupArchivedAssetsSection(&b, ctx, store, ep.TenantID, matched, allowedKBs, startTime, endTime)
		return mcp.NewToolResultText(b.String()), nil
	}

	if useLayeredSummary {
		startKey := startTime.In(shanghaiLoc).Format("2006-01-02")
		endKey := endTime.In(shanghaiLoc).Format("2006-01-02")
		archives, archErr := store.ListPeriodArchivesBetween(ctx, ep.TenantID, matched.ChatID, chatcapture.PeriodDaily, startKey, endKey)
		if archErr == nil && len(archives) > 0 {
			fmt.Fprintf(&b, "- **返回模式**：分层汇总（共 %d 篇按日归档摘要 + 最新未归档原文）\n\n", len(archives))
			latestArchivedDay := ""
			for _, arch := range archives {
				if arch.PeriodKey > latestArchivedDay {
					latestArchivedDay = arch.PeriodKey
				}
				fmt.Fprintf(&b, "## [%s] 日报摘要（%d 条消息）\n%s\n\n", arch.PeriodKey, arch.SourceCount, strings.TrimSpace(arch.SummaryMarkdown))
			}
			// 补上最新归档日之后（或当天归档更新之后）可能新产生的未归档原文消息。
			var tailSince time.Time
			if latestArchivedDay != "" {
				if parsed, pErr := time.ParseInLocation("2006-01-02", latestArchivedDay, shanghaiLoc); pErr == nil {
					tailSince = parsed.Add(24 * time.Hour)
				}
			}
			if !tailSince.IsZero() && tailSince.Before(endTime) {
				tailMsgs, _, tErr := store.ListGroupMessagesBetween(ctx, ep.TenantID, matched.ChatID, tailSince, endTime, 100)
				if tErr == nil && len(tailMsgs) > 0 {
					fmt.Fprintf(&b, "## 最新未归档消息（%d 条）\n", len(tailMsgs))
					writeRawMessages(&b, tailMsgs)
				}
			}
			s.writeGroupArchivedAssetsSection(&b, ctx, store, ep.TenantID, matched, allowedKBs, startTime, endTime)
			return mcp.NewToolResultText(b.String()), nil
		}
		// 若无按日归档，则优雅降级返回原始消息列表（受 maxMessages 保护）。
	}

	participants := collectParticipants(rawMsgs)
	if len(participants) > 0 {
		fmt.Fprintf(&b, "- **主要参与人**：%s\n", strings.Join(participants, "、"))
	}
	fmt.Fprintf(&b, "- **返回模式**：精确逐条原始记录（展示 %d / %d 条）\n\n", len(rawMsgs), totalInRange)
	if totalInRange > int64(len(rawMsgs)) {
		fmt.Fprintf(&b, "> 提示：该时间段共有 %d 条消息，当前按时间顺序展示前 %d 条。如需完整长周期回顾，可改用 `mode=\"summary\"` 或缩小时间段分段查询。\n\n",
			totalInRange, len(rawMsgs))
	}
	b.WriteString("## 聊天记录明细（按时间升序）\n")
	writeRawMessages(&b, rawMsgs)
	if hasAttachmentMessages(rawMsgs) {
		b.WriteString("\n> 提示：以上记录包含群聊文件或图片（带有 `media_id:`）。如需读取并总结具体文档或图片内容，请调用 `read_group_chat_attachment(group=..., media_id=...)` 或传入 `file_name`。\n")
	}
	s.writeGroupArchivedAssetsSection(&b, ctx, store, ep.TenantID, matched, allowedKBs, startTime, endTime)
	return mcp.NewToolResultText(b.String()), nil
}

// writeGroupArchivedAssetsSection 在 get_group_chat_history 结果末尾附带严格按 chat_id 隔离的
// 当前群已入库文档与图片/文件清单，防止大模型再去调用 list_documents 扫全库导致跨群串内容。
func (s *Server) writeGroupArchivedAssetsSection(
	b *strings.Builder,
	ctx context.Context,
	store *chatcapture.Store,
	tenantID uint64,
	matched *chatcapture.GroupConfig,
	allowedKBs map[string]*types.KnowledgeBase,
	startTime, endTime time.Time,
) {
	if store == nil || matched == nil {
		return
	}
	allowedIDSet := make(map[string]bool, len(allowedKBs))
	for id := range allowedKBs {
		allowedIDSet[id] = true
	}
	kbNameOf := func(kbID string) string {
		if kb := allowedKBs[kbID]; kb != nil && strings.TrimSpace(kb.Name) != "" {
			return kb.Name
		}
		return kbID
	}

	archives, attachments, err := store.ListGroupSavedAssets(ctx, tenantID, matched.ChatID, startTime, endTime, allowedIDSet)
	if err != nil {
		return
	}
	groupName := firstNonEmpty(matched.GroupName, matched.ChatID)
	fmt.Fprintf(b, "\n## 本群已沉淀到知识库的数据清单（仅限「%s」本群）\n", groupName)
	fmt.Fprintf(b, "- **本群默认绑定知识库**：%s\n", kbNameOf(matched.TargetKBID))

	if len(archives) == 0 {
		b.WriteString("- **本时间段群聊归档文档**：0 篇\n")
	} else {
		fmt.Fprintf(b, "- **本时间段群聊归档文档（共 %d 篇）**：\n", len(archives))
		periodLabel := func(kind string) string {
			switch kind {
			case "archive_daily":
				return "日报"
			case "archive_weekly":
				return "周报"
			case "archive_monthly":
				return "月报"
			default:
				return "归档"
			}
		}
		for _, a := range archives {
			fmt.Fprintf(b, "  - [%s] 《%s》（周期 %s，覆盖 %d 条消息，知识库：%s，更新：%s）\n",
				periodLabel(a.Kind), a.Title, a.PeriodKey, a.SourceCount, kbNameOf(a.TargetKBID),
				a.CreatedAt.In(shanghaiLoc).Format("2006-01-02 15:04"))
		}
	}

	if len(attachments) == 0 {
		b.WriteString("- **本时间段群聊沉淀图片/文件**：0 项\n")
	} else {
		imgCount, fileCount := 0, 0
		for _, a := range attachments {
			if a.Kind == "image" {
				imgCount++
			} else {
				fileCount++
			}
		}
		fmt.Fprintf(b, "- **本时间段群聊沉淀图片/文件（共 %d 项：图片 %d 张、文件 %d 份）**：\n",
			len(attachments), imgCount, fileCount)
		const maxDetailItems = 15
		showCount := len(attachments)
		if showCount > maxDetailItems {
			showCount = maxDetailItems
		}
		for i := 0; i < showCount; i++ {
			a := attachments[i]
			kindText := "文件"
			if a.Kind == "image" {
				kindText = "图片"
			}
			folderPart := ""
			if a.FolderPath != "" {
				folderPart = fmt.Sprintf("目录：%s，", a.FolderPath)
			}
			fmt.Fprintf(b, "  - [%s] 《%s》（%s知识库：%s，时间：%s）\n",
				kindText, a.Title, folderPart, kbNameOf(a.TargetKBID),
				a.CreatedAt.In(shanghaiLoc).Format("2006-01-02 15:04"))
		}
		if len(attachments) > maxDetailItems {
			fmt.Fprintf(b, "  - （其余 %d 项同属「%s」本群，此处略去重复明细）\n", len(attachments)-maxDetailItems, groupName)
		}
	}
	fmt.Fprintf(b, "\n> 严格防串群声明：以上清单已由服务端按当前群聊（`%s`）物理隔离，仅包含「%s」本群沉淀到知识库的全部有效数据。回答本群工作总结与入库沉淀数据时请直接依据以上清单，严禁再调用 `list_documents` 扫描或混入其他群聊的数据。\n",
		matched.ChatID, groupName)
}

func writeRawMessages(b *strings.Builder, msgs []chatcapture.Candidate) {
	for _, m := range msgs {
		ts := m.CreatedAt.In(shanghaiLoc).Format("2006-01-02 15:04")
		sender := strings.TrimSpace(m.Sender)
		if sender == "" {
			sender = "未知成员"
		}
		content := strings.TrimSpace(m.Text)
		if m.MessageType == chatcapture.MessageVoice {
			asr := strings.TrimSpace(m.ASRText)
			if asr != "" {
				content = "[语音转写] " + asr
			} else if content == "" {
				content = "[语音消息（待转写）]"
			}
		}
		content = strings.ReplaceAll(content, "\r\n", "\n")
		content = strings.ReplaceAll(content, "\n", " / ")
		fmt.Fprintf(b, "- [%s] **%s**：%s\n", ts, sender, content)
	}
}

func collectParticipants(msgs []chatcapture.Candidate) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, 8)
	for _, m := range msgs {
		s := strings.TrimSpace(m.Sender)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func normalizeGroupToken(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.Trim(s, "「」『』\"'“”《》[]()（）")
	for _, suffix := range []string{"群聊", "微信群", "企微群", "群"} {
		if strings.HasSuffix(s, suffix) && len([]rune(s)) > len([]rune(suffix))+1 {
			s = strings.TrimSuffix(s, suffix)
			break
		}
	}
	return strings.TrimSpace(s)
}

// resolveChatGroup matches by exact chat_id, exact group_name, or normalized substring.
// If a matching group exists in the tenant but belongs to a KB outside allowedKBs,
// permDeniedKB is returned so callers get an explicit permission denial and audit entry.
func resolveChatGroup(
	all []chatcapture.GroupConfig,
	allowedKBs map[string]*types.KnowledgeBase,
	selector string,
) (matched *chatcapture.GroupConfig, permDeniedKB string) {
	raw := strings.TrimSpace(selector)
	norm := normalizeGroupToken(raw)

	matchPass := func(fn func(cfg chatcapture.GroupConfig) bool) (*chatcapture.GroupConfig, string) {
		var deniedKB string
		for i := range all {
			cfg := all[i]
			if !fn(cfg) {
				continue
			}
			if _, ok := allowedKBs[cfg.TargetKBID]; ok {
				cp := cfg
				return &cp, ""
			}
			if deniedKB == "" {
				deniedKB = cfg.TargetKBID
			}
		}
		return nil, deniedKB
	}

	// 1. Exact chat_id
	if m, d := matchPass(func(c chatcapture.GroupConfig) bool { return c.ChatID == raw }); m != nil || d != "" {
		return m, d
	}
	// 2. Exact normalized group name
	if norm != "" {
		if m, d := matchPass(func(c chatcapture.GroupConfig) bool { return normalizeGroupToken(c.GroupName) == norm }); m != nil || d != "" {
			return m, d
		}
		// 3. Substring match on normalized group name
		if m, d := matchPass(func(c chatcapture.GroupConfig) bool {
			gn := normalizeGroupToken(c.GroupName)
			return gn != "" && (strings.Contains(gn, norm) || strings.Contains(norm, gn))
		}); m != nil || d != "" {
			return m, d
		}
	}
	return nil, ""
}

func resolveChatTimeRange(req mcp.CallToolRequest, now time.Time) (time.Time, time.Time, string, error) {
	startStr := strings.TrimSpace(req.GetString("start_date", ""))
	endStr := strings.TrimSpace(req.GetString("end_date", ""))
	if startStr != "" || endStr != "" {
		var start, end time.Time
		var err error
		if startStr != "" {
			start, err = parseDateOrTime(startStr, false)
			if err != nil {
				return time.Time{}, time.Time{}, "", fmt.Errorf("invalid start_date %q (expected YYYY-MM-DD or RFC3339)", startStr)
			}
		}
		if endStr != "" {
			end, err = parseDateOrTime(endStr, true)
			if err != nil {
				return time.Time{}, time.Time{}, "", fmt.Errorf("invalid end_date %q (expected YYYY-MM-DD or RFC3339)", endStr)
			}
		} else {
			end = now
		}
		if start.IsZero() {
			start = end.Add(-chatQueryDefaultDays * 24 * time.Hour)
		}
		if end.Before(start) {
			return time.Time{}, time.Time{}, "", fmt.Errorf("end_date (%s) must not be before start_date (%s)", endStr, startStr)
		}
		if end.Sub(start) > chatQueryMaxDays*24*time.Hour {
			return time.Time{}, time.Time{}, "", fmt.Errorf("date range exceeds maximum %d days", chatQueryMaxDays)
		}
		return start, end, "自定义时间段", nil
	}

	if _, hasHours := req.GetArguments()["hours"]; hasHours {
		hours := req.GetFloat("hours", 0)
		if hours <= 0 || hours > chatQueryMaxDays*24 {
			return time.Time{}, time.Time{}, "", fmt.Errorf("hours must be between 1 and %d", chatQueryMaxDays*24)
		}
		dur := time.Duration(hours * float64(time.Hour))
		return now.Add(-dur), now, fmt.Sprintf("近 %.0f 小时", hours), nil
	}

	days := req.GetFloat("days", chatQueryDefaultDays)
	if days <= 0 || days > chatQueryMaxDays {
		return time.Time{}, time.Time{}, "", fmt.Errorf("days must be between 1 and %d", chatQueryMaxDays)
	}
	dur := time.Duration(days * 24 * float64(time.Hour))
	label := fmt.Sprintf("近 %.0f 天", days)
	if days != math.Trunc(days) {
		label = fmt.Sprintf("近 %.1f 天", days)
	}
	return now.Add(-dur), now, label, nil
}

func parseDateOrTime(raw string, endOfDay bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.In(shanghaiLoc), nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", raw, shanghaiLoc); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", raw, shanghaiLoc); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, shanghaiLoc); err == nil {
		if endOfDay {
			return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999999999, shanghaiLoc), nil
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("unrecognized date format")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
