package mcpserver

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/extension/chatcapture"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	chatSaveDefaultCount     = 1
	chatSaveMaxCount         = 60
	chatSaveBatchConcurrency = 2
)

func saveGroupChatAttachmentTool() mcp.Tool {
	return mcp.NewTool(types.MCPEndpointToolSaveGroupChatAttachment,
		mcp.WithDescription("Permanently save images/screenshots/photos or documents sent in an authorized enterprise "+
			"WeChat group chat into a knowledge base. Supports filtering by exact date/time window (start_date/end_date, "+
			"e.g. '只存昨天的图片' or '存昨天下午5点的图'), hours, days, sender name ('只存钟维发的图'), kind, file_name, or count. "+
			"Images are stored as original picture + OCR text (previewable and searchable); documents are stored as "+
			"original files. Duplicates are skipped automatically."),
		mcp.WithString("group",
			mcp.Description("Optional group name (exact or fuzzy, e.g. 'AI技术开发') or exact chat_id. "+
				"OMIT or pass 'current' when the user asks in a group without naming another group — the server "+
				"automatically detects the currently active group.")),
		mcp.WithNumber("count",
			mcp.Description("Max number of matching attachments to save (max 60). Defaults to 1 when no time/sender filter "+
				"is given (e.g. '把刚才这张图存进去'); defaults to all matching (up to 60) when start_date/end_date/hours/sender is specified.")),
		mcp.WithString("kind",
			mcp.Description("Which attachments to save: 'image' (default when user says 图/图片/截图/照片), 'file', or 'any'."),
			mcp.Enum("any", "file", "image")),
		mcp.WithString("sender",
			mcp.Description("Optional sender name substring filter (e.g. '钟维' or '叶振邦') to only save attachments sent by that person.")),
		mcp.WithString("file_name",
			mcp.Description("Optional substring to match a specific file name.")),
		mcp.WithString("media_id",
			mcp.Description("Optional exact media_id from get_group_chat_history.")),
		mcp.WithString("start_date",
			mcp.Description("Optional inclusive start date/time in Asia/Shanghai (YYYY-MM-DD, 'YYYY-MM-DD HH:MM', or RFC3339). "+
				"For '昨天的图片', pass yesterday's YYYY-MM-DD for both start_date and end_date.")),
		mcp.WithString("end_date",
			mcp.Description("Optional inclusive end date/time in Asia/Shanghai (YYYY-MM-DD, 'YYYY-MM-DD HH:MM', or RFC3339).")),
		mcp.WithNumber("hours",
			mcp.Description("Optional relative lookback window in hours (e.g. 2, 6, 12).")),
		mcp.WithNumber("days",
			mcp.Description("How many recent days to search when start_date/end_date/hours are omitted (default 7, max 90).")),
		mcp.WithBoolean("filter_small",
			mcp.Description("When true, skip tiny emoji/sticker images (<15KB or <160x160px). Defaults to false for single saves, "+
				"and true automatically when batch-saving a date/time window with >=5 images.")),
		mcp.WithString("knowledge_base_id",
			mcp.Description("Optional target knowledge base id or exact name. Defaults to the group's bound knowledge base.")),
		mcp.WithString("folder",
			mcp.Description("Optional folder path inside the knowledge base, e.g. '现场照片/12月'. "+
				"Defaults to '群聊图片/<群名>' or '群聊文件/<群名>'.")),
		mcp.WithString("title",
			mcp.Description("Optional custom title when saving images (e.g. '订单系统架构图').")),
		mcp.WithString("note",
			mcp.Description("Optional note recorded with the saved image (e.g. what the picture is about).")),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
	)
}

func (s *Server) handleSaveGroupChatAttachment(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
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
	matched, permDeniedKB, _, err := s.resolveOrDiscoverChatGroup(ctx, ep, allowedKBs, groupQuery)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to list chat groups", err), nil
	}
	if permDeniedKB != "" {
		retrieval.MarkPermissionDenied(ctx, permDeniedKB)
		return mcp.NewToolResultError("permission denied: 当前账号无权访问该群聊所属涉密知识库，请联系部门管理员授权"), nil
	}
	if matched == nil {
		if isCurrentGroupSelector(groupQuery) {
			return mcp.NewToolResultError("未能自动识别当前群聊，请指定群名称或先调用 list_chat_groups 查看可用群聊"), nil
		}
		return mcp.NewToolResultErrorf("未找到名为 %q 的可访问群聊，请先调用 list_chat_groups 查看可用群聊", groupQuery), nil
	}

	// 目标知识库：默认群绑定知识库，可显式指定；必须具备编辑写入权限。
	kbSelector := strings.TrimSpace(req.GetString("knowledge_base_id", ""))
	if kbSelector == "" {
		kbSelector = matched.TargetKBID
	}
	if kbSelector == "" {
		return mcp.NewToolResultError("该群未绑定知识库，请通过 knowledge_base_id 指定要保存到的知识库"), nil
	}
	kbs, err := s.selectKnowledgeBases(ctx, ep, []string{kbSelector})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	kb := kbs[0]
	writeCtx, err := s.scopedKBContext(ctx, kb, types.OrgRoleEditor)
	if err != nil {
		retrieval.MarkPermissionDenied(ctx, kb.ID)
		return mcp.NewToolResultError("permission denied: 当前账号对知识库「" + kb.Name + "」没有写入权限，无法保存"), nil
	}
	if err := access.RequireKBWrite(writeCtx, kb); err != nil {
		retrieval.MarkPermissionDenied(ctx, kb.ID)
		return mcp.NewToolResultError("permission denied: 当前账号对知识库「" + kb.Name + "」没有写入权限，无法保存"), nil
	}

	now := time.Now().In(shanghaiLoc)
	startTime, endTime, rangeLabel, err := resolveChatTimeRange(req, now)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	argsMap := req.GetArguments()
	_, hasStartDate := argsMap["start_date"]
	_, hasEndDate := argsMap["end_date"]
	_, hasHours := argsMap["hours"]
	_, hasCount := argsMap["count"]
	wantSender := strings.TrimSpace(req.GetString("sender", ""))
	wantSenderLower := strings.ToLower(wantSender)

	hasRangeOrSenderFilter := hasStartDate || hasEndDate || hasHours || wantSender != ""
	defaultCount := chatSaveDefaultCount
	if hasRangeOrSenderFilter {
		defaultCount = chatSaveMaxCount
	}
	count := req.GetInt("count", defaultCount)
	if !hasCount {
		count = defaultCount
	}
	if count <= 0 {
		count = defaultCount
	}
	if count > chatSaveMaxCount {
		count = chatSaveMaxCount
	}
	wantKind := strings.ToLower(strings.TrimSpace(req.GetString("kind", "any")))
	if wantKind == "" {
		wantKind = "any"
	}
	wantMediaID := strings.TrimSpace(req.GetString("media_id", ""))
	wantFileName := strings.ToLower(strings.TrimSpace(req.GetString("file_name", "")))

	// 实时同步一次（当查询区间触及最近 7 天时，共享 15s 冷却）。
	if endTime.After(now.Add(-7 * 24 * time.Hour)) {
		pullHours := int(math.Ceil(now.Sub(startTime).Hours())) + 1
		if pullHours < 2 {
			pullHours = 2
		}
		if pullHours > 160 {
			pullHours = 160
		}
		if s.shouldRunLiveSync(ep.TenantID, matched.ChatID, pullHours) {
			syncCtx, cancel := context.WithTimeout(ctx, chatQueryLiveSyncTimeout)
			if _, sErr := s.chatCaptureSvc.SyncGroupLive(syncCtx, ep.TenantID, matched.ChatID, pullHours); sErr == nil {
				s.markLiveSyncDone(ep.TenantID, matched.ChatID, pullHours)
			}
			cancel()
		}
	}

	msgs, _, err := s.chatCaptureSvc.Store().ListGroupMessagesBetween(ctx, ep.TenantID, matched.ChatID,
		startTime, endTime.Add(time.Second), 1000)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to scan group chat attachments", err), nil
	}
	allRefs := make([]chatcapture.ChatMediaRef, 0)
	for _, m := range msgs {
		allRefs = append(allRefs, chatcapture.ExtractChatMediaRefs(m)...)
	}
	groupName := firstNonEmpty(matched.GroupName, matched.ChatID)
	matchedRefs := make([]chatcapture.ChatMediaRef, 0, len(allRefs))
	for _, ref := range allRefs {
		if wantMediaID != "" {
			if ref.MediaID == wantMediaID {
				matchedRefs = append(matchedRefs, ref)
				break
			}
			continue
		}
		if wantKind != "any" && ref.Kind != wantKind {
			continue
		}
		if wantSenderLower != "" && !strings.Contains(strings.ToLower(ref.Sender), wantSenderLower) {
			continue
		}
		if wantFileName != "" && !strings.Contains(strings.ToLower(ref.FileName), wantFileName) {
			continue
		}
		matchedRefs = append(matchedRefs, ref)
	}
	if len(matchedRefs) == 0 {
		return mcp.NewToolResultErrorf("未在群聊「%s」时间段 %s ~ %s 内找到匹配（kind=%s, sender=%q, file_name=%q）的附件。",
			groupName, startTime.Format("2006-01-02 15:04"), endTime.Format("2006-01-02 15:04"), wantKind, wantSender, wantFileName), nil
	}

	totalMatched := len(matchedRefs)
	// 取时间最近的 count 条，并保持时间正序保存。
	selected := matchedRefs
	if len(selected) > count {
		selected = selected[len(selected)-count:]
	}

	filterSmall := false
	if _, supplied := argsMap["filter_small"]; supplied {
		filterSmall = req.GetBool("filter_small", false)
	} else if hasRangeOrSenderFilter && len(selected) >= 5 && wantMediaID == "" && wantFileName == "" {
		filterSmall = true
	}

	sensitivity := types.SensitivitySensitive
	if matched.SensitivityLevel != "" {
		sensitivity, _ = types.FailClosedSensitivityLevel(string(matched.SensitivityLevel))
	}
	savedBy := "mcp:" + firstNonEmpty(ep.BoundUserID, ep.ID)
	folder := strings.TrimSpace(req.GetString("folder", ""))
	customTitle := strings.TrimSpace(req.GetString("title", ""))
	note := strings.TrimSpace(req.GetString("note", ""))

	results := make([]*chatcapture.SaveAttachmentResult, len(selected))
	if len(selected) <= 1 {
		for idx, ref := range selected {
			itemTitle := customTitle
			r, sErr := s.chatCaptureSvc.SaveAttachmentToKB(writeCtx, chatcapture.SaveAttachmentRequest{
				TenantID:          ep.TenantID,
				ChatID:            matched.ChatID,
				GroupName:         groupName,
				Ref:               ref,
				TargetKBID:        kb.ID,
				FolderPath:        folder,
				CustomTitle:       itemTitle,
				Sensitivity:       sensitivity,
				FilterSmallImages: filterSmall,
				MinImageBytes:     chatcapture.DefaultMinImageBytes,
				SavedBy:           savedBy,
				Note:              note,
			})
			if sErr != nil {
				r = &chatcapture.SaveAttachmentResult{
					Status: chatcapture.AttachmentFailed, FileName: ref.FileName, Kind: ref.Kind, Reason: sErr.Error(),
				}
			}
			results[idx] = r
		}
	} else {
		sem := make(chan struct{}, chatSaveBatchConcurrency)
		var wg sync.WaitGroup
		for idx, ref := range selected {
			wg.Add(1)
			go func(i int, item chatcapture.ChatMediaRef) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				itemTitle := ""
				if customTitle != "" {
					itemTitle = fmt.Sprintf("%s-%d", customTitle, i+1)
				}
				r, sErr := s.chatCaptureSvc.SaveAttachmentToKB(writeCtx, chatcapture.SaveAttachmentRequest{
					TenantID:          ep.TenantID,
					ChatID:            matched.ChatID,
					GroupName:         groupName,
					Ref:               item,
					TargetKBID:        kb.ID,
					FolderPath:        folder,
					CustomTitle:       itemTitle,
					Sensitivity:       sensitivity,
					FilterSmallImages: filterSmall,
					MinImageBytes:     chatcapture.DefaultMinImageBytes,
					SavedBy:           savedBy,
					Note:              note,
				})
				if sErr != nil {
					r = &chatcapture.SaveAttachmentResult{
						Status: chatcapture.AttachmentFailed, FileName: item.FileName, Kind: item.Kind, Reason: sErr.Error(),
					}
				}
				results[i] = r
			}(idx, ref)
		}
		wg.Wait()
	}

	stats := map[string]int{}
	for _, r := range results {
		if r != nil {
			stats[r.Status]++
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# 群聊附件保存结果\n- **群聊**：%s\n- **目标知识库**：%s\n", groupName, kb.Name)
	fmt.Fprintf(&b, "- **筛选时间段**：%s ~ %s（%s）\n", startTime.Format("2006-01-02 15:04"), endTime.Format("2006-01-02 15:04"), rangeLabel)
	if wantSender != "" {
		fmt.Fprintf(&b, "- **发送人筛选**：%s\n", wantSender)
	}
	if totalMatched > len(selected) {
		fmt.Fprintf(&b, "- **匹配数量**：共匹配 %d 项，本次按上限处理最近 %d 项\n", totalMatched, len(selected))
	}
	fmt.Fprintf(&b, "- **统计**：新保存 %d，已存在 %d，跳过 %d，失败 %d\n\n",
		stats[chatcapture.AttachmentSaved], stats[chatcapture.AttachmentDuplicate],
		stats[chatcapture.AttachmentSkippedSmall]+stats[chatcapture.AttachmentUnsupported], stats[chatcapture.AttachmentFailed])
	for i, r := range results {
		label := map[string]string{
			chatcapture.AttachmentSaved:        "✅ 已保存",
			chatcapture.AttachmentDuplicate:    "♻️ 已存在",
			chatcapture.AttachmentSkippedSmall: "⏭️ 已跳过",
			chatcapture.AttachmentUnsupported:  "⏭️ 不支持",
			chatcapture.AttachmentFailed:       "❌ 失败",
		}[r.Status]
		kindLabel := "文件"
		if r.Kind == "image" {
			kindLabel = "图片"
		}
		fmt.Fprintf(&b, "%d. %s %s「%s」", i+1, label, kindLabel, r.FileName)
		if r.FolderPath != "" {
			fmt.Fprintf(&b, " → 文件夹 `%s`", r.FolderPath)
		}
		if r.Kind == "image" && r.Status == chatcapture.AttachmentSaved {
			fmt.Fprintf(&b, "（OCR 识别 %d 字）", r.OCRChars)
		}
		if r.Reason != "" && r.Status != chatcapture.AttachmentSaved {
			fmt.Fprintf(&b, "：%s", r.Reason)
		}
		b.WriteString("\n")
	}
	if stats[chatcapture.AttachmentSaved] > 0 {
		b.WriteString("\n> 知识库正在后台解析建立索引，通常 1 分钟内即可在网页端预览原图并按图中文字检索。\n")
	}
	if stats[chatcapture.AttachmentSaved]+stats[chatcapture.AttachmentDuplicate] == 0 {
		return mcp.NewToolResultError(b.String()), nil
	}
	return mcp.NewToolResultText(b.String()), nil
}
