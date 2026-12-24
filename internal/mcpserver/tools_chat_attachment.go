package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/common"
	"github.com/Tencent/WeKnora/internal/extension/chatcapture"
	"github.com/Tencent/WeKnora/internal/extension/retrieval"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	chatAttachmentDefaultMaxChars = 16000
	chatAttachmentMaxChars        = 36000
	chatAttachmentMaxImageBytes   = 4 << 20 // 4 MiB cap for inline MCP image content
	chatAttachmentParseTimeout    = 120 * time.Second
	chatAttachmentMaxOCRPages     = 20
	chatAttachmentOCRConcurrency  = 2
	chatAttachmentCacheTTL        = 30 * time.Minute
	chatLiveSyncCooldown          = 15 * time.Second
)

var (
	mediaRefRE          = regexp.MustCompile(`(?:\[(文件|图片)\]\s*([^(\n]*?)\s*)?\(media_id:([A-Za-z0-9_\-=+/]+)\)`)
	mdImageTagRE        = regexp.MustCompile(`!\[[^\]]*\]\([^)]+\)`)
	htmlScriptRE        = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	htmlTagRE           = regexp.MustCompile(`<[^>]+>`)
	multiSpaceRE    = regexp.MustCompile(`[ \t]{2,}`)
	multiNewlineRE  = regexp.MustCompile(`\n{3,}`)
	attachmentCache sync.Map // sha256(bytes)+"|"+ext -> cachedAttachmentText
)

type liveSyncEntry struct {
	at        time.Time
	pullHours int
}

type cachedAttachmentDownload struct {
	fileName  string
	mimeType  string
	ext       string
	isImage   bool
	sizeBytes int
	extracted string
	method    string
	imageData []byte
	expiresAt time.Time
}

func (s *Server) shouldRunLiveSync(tenantID uint64, chatID string, wantHours int) bool {
	key := fmt.Sprintf("%d|%s", tenantID, chatID)
	v, ok := s.groupLiveSyncRecord.Load(key)
	if !ok {
		return true
	}
	entry := v.(liveSyncEntry)
	if time.Since(entry.at) > chatLiveSyncCooldown {
		return true
	}
	return wantHours > entry.pullHours
}

func (s *Server) markLiveSyncDone(tenantID uint64, chatID string, pullHours int) {
	key := fmt.Sprintf("%d|%s", tenantID, chatID)
	s.groupLiveSyncRecord.Store(key, liveSyncEntry{at: time.Now(), pullHours: pullHours})
}

type cachedAttachmentText struct {
	text      string
	method    string
	expiresAt time.Time
}

type chatMediaRef struct {
	MsgID     string
	Kind      string // "file" or "image"
	FileName  string
	MediaID   string
	Sender    string
	CreatedAt time.Time
}

func readGroupChatAttachmentTool() mcp.Tool {
	return mcp.NewTool(types.MCPEndpointToolReadGroupChatAttachment,
		mcp.WithDescription("Download and read the content of a document (Word .docx/.doc, PowerPoint .pptx/.ppt, "+
			"Excel .xlsx/.xls, PDF, Markdown, HTML, CSV, TXT) or an image/screenshot (.png/.jpg/.webp, via OCR + "+
			"inline image) sent in an authorized enterprise WeChat group chat. If media_id and file_name are both "+
			"omitted, reads the most recent file/image in that group (with live sync so brand-new uploads work "+
			"immediately)."),
		mcp.WithString("group",
			mcp.Description("Optional group name (exact or fuzzy, e.g. 'AI技术开发') or exact chat_id. "+
				"OMIT or pass 'current' when asked inside a group without naming another group.")),
		mcp.WithString("media_id",
			mcp.Description("Optional exact media_id from get_group_chat_history. Must belong to the specified group.")),
		mcp.WithString("file_name",
			mcp.Description("Optional substring to match a file name in the group (e.g. '分享原文.docx' or 'PPT'). "+
				"Picks the most recent matching file.")),
		mcp.WithString("kind",
			mcp.Description("Optional filter when selecting by recency: 'any' (default), 'file', or 'image'."),
			mcp.Enum("any", "file", "image")),
		mcp.WithNumber("days",
			mcp.Description("How many recent days to search for the attachment (default 7, max 90).")),
		mcp.WithBoolean("live_sync",
			mcp.Description("When true (default), pull latest messages from WeCom first so files/images uploaded "+
				"seconds ago can be read immediately.")),
		mcp.WithNumber("max_chars",
			mcp.Description("Maximum characters of extracted text to return (default 16000, max 36000).")),
		readOnlyEndpointAnnotations(),
	)
}

func hasAttachmentMessages(msgs []chatcapture.Candidate) bool {
	for _, m := range msgs {
		if m.MessageType == chatcapture.MessageFile || m.MessageType == chatcapture.MessageImage || strings.Contains(m.Text, "(media_id:") {
			return true
		}
	}
	return false
}

func extractMediaRefs(c chatcapture.Candidate) []chatMediaRef {
	matches := mediaRefRE.FindAllStringSubmatch(c.Text, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]chatMediaRef, 0, len(matches))
	for _, m := range matches {
		kindTag := strings.TrimSpace(m[1])
		fname := strings.TrimSpace(m[2])
		mid := strings.TrimSpace(m[3])
		if mid == "" {
			continue
		}
		kind := "file"
		if kindTag == "图片" || (kindTag == "" && c.MessageType == chatcapture.MessageImage) {
			kind = "image"
		}
		out = append(out, chatMediaRef{
			MsgID:     strings.TrimSpace(c.MsgID),
			Kind:      kind,
			FileName:  fname,
			MediaID:   mid,
			Sender:    strings.TrimSpace(c.Sender),
			CreatedAt: c.CreatedAt,
		})
	}
	return out
}

func (s *Server) handleReadGroupChatAttachment(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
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

	days := req.GetInt("days", 7)
	if days <= 0 {
		days = 7
	}
	if days > 90 {
		days = 90
	}
	liveSync := true
	if _, supplied := req.GetArguments()["live_sync"]; supplied {
		liveSync = req.GetBool("live_sync", true)
	}
	if liveSync {
		pullHours := days * 24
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

	now := time.Now().In(shanghaiLoc)
	start := now.Add(-time.Duration(days) * 24 * time.Hour)
	msgs, _, err := s.chatCaptureSvc.Store().ListGroupMessagesBetween(ctx, ep.TenantID, matched.ChatID, start, now.Add(time.Minute), 1000)
	if err != nil {
		return mcp.NewToolResultErrorFromErr("failed to scan group chat attachments", err), nil
	}

	// Collect all attachment refs in chronological order, then search newest-first.
	allRefs := make([]chatMediaRef, 0)
	for _, m := range msgs {
		allRefs = append(allRefs, extractMediaRefs(m)...)
	}
	if len(allRefs) == 0 {
		return mcp.NewToolResultErrorf("群聊「%s」近 %d 天内未找到可读取的文件或图片附件。", firstNonEmpty(matched.GroupName, matched.ChatID), days), nil
	}

	wantMediaID := strings.TrimSpace(req.GetString("media_id", ""))
	wantFileName := strings.ToLower(strings.TrimSpace(req.GetString("file_name", "")))
	wantKind := strings.ToLower(strings.TrimSpace(req.GetString("kind", "any")))
	if wantKind == "" {
		wantKind = "any"
	}

	var target *chatMediaRef
	for i := len(allRefs) - 1; i >= 0; i-- {
		ref := allRefs[i]
		if wantMediaID != "" {
			if ref.MediaID == wantMediaID {
				cp := ref
				target = &cp
				break
			}
			continue
		}
		if wantKind != "any" && ref.Kind != wantKind {
			continue
		}
		if wantFileName != "" {
			if strings.Contains(strings.ToLower(ref.FileName), wantFileName) {
				cp := ref
				target = &cp
				break
			}
			continue
		}
		cp := ref
		target = &cp
		break
	}
	if target == nil {
		if wantMediaID != "" {
			return mcp.NewToolResultErrorf("未在群聊「%s」近 %d 天的记录中找到 media_id=%s（仅允许读取本群已收录附件）。",
				firstNonEmpty(matched.GroupName, matched.ChatID), days, wantMediaID), nil
		}
		return mcp.NewToolResultErrorf("未在群聊「%s」近 %d 天内找到匹配（file_name=%q, kind=%s）的附件。",
			firstNonEmpty(matched.GroupName, matched.ChatID), days, wantFileName, wantKind), nil
	}

	maxChars := req.GetInt("max_chars", chatAttachmentDefaultMaxChars)
	if maxChars <= 0 {
		maxChars = chatAttachmentDefaultMaxChars
	}
	if maxChars > chatAttachmentMaxChars {
		maxChars = chatAttachmentMaxChars
	}

	var (
		resolvedName string
		mimeType     string
		ext          string
		isImage      bool
		sizeBytes    int
		extracted    string
		parseMethod  string
		parseErr     error
		data         []byte
	)

	msgCacheKey := ""
	if target.MsgID != "" {
		msgCacheKey = fmt.Sprintf("%d|%s|%s|%s", ep.TenantID, matched.ChatID, target.MsgID, target.FileName)
	}
	cacheHit := false
	if msgCacheKey != "" {
		if v, ok := s.attachmentMsgCache.Load(msgCacheKey); ok {
			ent := v.(cachedAttachmentDownload)
			if time.Now().Before(ent.expiresAt) {
				resolvedName = ent.fileName
				mimeType = ent.mimeType
				ext = ent.ext
				isImage = ent.isImage
				sizeBytes = ent.sizeBytes
				extracted = ent.extracted
				parseMethod = ent.method + " (cached)"
				data = ent.imageData
				cacheHit = true
			} else {
				s.attachmentMsgCache.Delete(msgCacheKey)
			}
		}
	}

	if !cacheHit {
		dlCtx, dlCancel := context.WithTimeout(ctx, chatAttachmentParseTimeout)
		defer dlCancel()
		resolvedName, mimeType, data, err = s.chatCaptureSvc.DownloadMedia(dlCtx, target.MediaID, target.FileName)
		if err != nil {
			return mcp.NewToolResultErrorf("下载群聊附件失败（%s）：%v", firstNonEmpty(target.FileName, target.MediaID), err), nil
		}
		if resolvedName == "" {
			resolvedName = firstNonEmpty(target.FileName, "attachment")
		}
		sizeBytes = len(data)
		ext = strings.ToLower(filepath.Ext(resolvedName))
		isImage = isImageAttachment(ext, mimeType, target.Kind)
		if isImage && mimeType == "" {
			mimeType = mimeFromImageExt(ext)
		}
		extracted, parseMethod, parseErr = s.extractAttachmentText(dlCtx, data, resolvedName, ext, isImage)
		extracted = strings.TrimSpace(common.CleanInvalidUTF8(extracted))
		if msgCacheKey != "" && parseErr == nil && (extracted != "" || isImage) {
			var cachedImg []byte
			if isImage && len(data) <= chatAttachmentMaxImageBytes {
				cachedImg = data
			}
			s.attachmentMsgCache.Store(msgCacheKey, cachedAttachmentDownload{
				fileName:  resolvedName,
				mimeType:  mimeType,
				ext:       ext,
				isImage:   isImage,
				sizeBytes: sizeBytes,
				extracted: extracted,
				method:    parseMethod,
				imageData: cachedImg,
				expiresAt: time.Now().Add(chatAttachmentCacheTTL),
			})
		}
	}

	truncated := false
	if utf8.RuneCountInString(extracted) > maxChars {
		runes := []rune(extracted)
		extracted = string(runes[:maxChars])
		truncated = true
	}

	var b strings.Builder
	groupName := firstNonEmpty(matched.GroupName, matched.ChatID)
	fmt.Fprintf(&b, "# 群聊附件内容：%s\n", resolvedName)
	fmt.Fprintf(&b, "- **所属群聊**：%s（`%s`）\n", groupName, matched.ChatID)
	if target.Sender != "" {
		fmt.Fprintf(&b, "- **发送人**：%s\n", target.Sender)
	}
	if !target.CreatedAt.IsZero() {
		fmt.Fprintf(&b, "- **发送时间**：%s\n", target.CreatedAt.In(shanghaiLoc).Format("2006-01-02 15:04:05"))
	}
	fmt.Fprintf(&b, "- **文件类型**：%s（%.1f KB，解析方式：%s）\n", firstNonEmpty(ext, mimeType, "unknown"), float64(sizeBytes)/1024.0, parseMethod)
	if truncated {
		fmt.Fprintf(&b, "- **内容提示**：文档较长，已按上限截取前 %d 字，请基于已提取内容做结构化总结。\n", maxChars)
	}
	b.WriteString("\n")
	if parseErr != nil && extracted == "" {
		fmt.Fprintf(&b, "> 解析说明：%v\n", parseErr)
	} else if extracted == "" {
		if isImage {
			b.WriteString("> 图片 OCR 未识别到明显文字（可能是纯图形/界面截图）；已同时附带原始图片内容供视觉理解。\n")
		} else {
			b.WriteString("> 文档解析完成，但未提取到可读文本内容（可能是空白文档或纯扫描图片）。\n")
		}
	} else {
		b.WriteString("## 提取正文 / OCR 文字\n")
		b.WriteString(extracted)
		b.WriteString("\n")
	}

	if isImage && len(data) > 0 && len(data) <= chatAttachmentMaxImageBytes {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				mcp.NewTextContent(b.String()),
				mcp.NewImageContent(base64.StdEncoding.EncodeToString(data), firstNonEmpty(mimeType, "image/png")),
			},
		}, nil
	}
	return mcp.NewToolResultText(b.String()), nil
}

// ExtractChatAttachmentText 实现 chatcapture.AttachmentTextExtractor，供群图片自动转存复用 OCR。
func (s *Server) ExtractChatAttachmentText(ctx context.Context, data []byte, fileName string, isImage bool) (string, error) {
	ext := strings.ToLower(filepath.Ext(fileName))
	txt, _, err := s.extractAttachmentText(ctx, data, fileName, ext, isImage)
	return strings.TrimSpace(common.CleanInvalidUTF8(txt)), err
}

func (s *Server) extractAttachmentText(
	ctx context.Context, data []byte, fileName, ext string, isImage bool,
) (string, string, error) {
	switch ext {
	case ".txt", ".md", ".markdown", ".csv", ".json", ".yaml", ".yml", ".xml", ".log":
		return string(data), "plain-text", nil
	case ".html", ".htm":
		return stripHTMLToText(string(data)), "html-text", nil
	}

	sum := sha256.Sum256(data)
	cacheKey := hex.EncodeToString(sum[:]) + "|" + ext
	if cached, ok := attachmentCache.Load(cacheKey); ok {
		entry := cached.(cachedAttachmentText)
		if time.Now().Before(entry.expiresAt) {
			return entry.text, entry.method + " (cached)", nil
		}
		attachmentCache.Delete(cacheKey)
	}

	if s.documentReader == nil {
		if isImage {
			return "", "image-inline-only", fmt.Errorf("未配置 DocReader OCR 服务，仅附带原始图片")
		}
		return "", "unavailable", fmt.Errorf("后端未连接 DocReader 文档解析服务，暂无法解析 %s 文件", ext)
	}

	fileType := strings.TrimPrefix(ext, ".")
	if fileType == "" && isImage {
		fileType = "png"
	}
	readReq := &types.ReadRequest{
		FileContent: data,
		FileName:    fileName,
		FileType:    fileType,
	}
	if isImage {
		readReq.ParserEngineOverrides = map[string]string{"image_ocr": "true"}
	}
	res, err := s.documentReader.Read(ctx, readReq)
	if err != nil {
		if isImage {
			return "", "docreader-ocr-fallback", err
		}
		return "", "docreader-failed", err
	}
	if res == nil {
		return "", "docreader-empty", nil
	}

	if isImage {
		content := strings.TrimSpace(res.MarkdownContent)
		if isOnlyImageMarkdown(content) {
			content = ""
		}
		if content != "" {
			attachmentCache.Store(cacheKey, cachedAttachmentText{
				text: content, method: "docreader-ocr+image", expiresAt: time.Now().Add(chatAttachmentCacheTTL),
			})
		}
		return content, "docreader-ocr+image", nil
	}

	// 对于扫描件 PDF、图片型 PPT/Word 等文档：DocReader 提取的文字极少但返回了逐页/内嵌图像 (ImageRefs)，
	// 自动调用内置离线 RapidOCR 逐页识字并合并正文，避免只返回 `![page_1.png](...)` 占位符。
	plainText := stripImageMarkdown(res.MarkdownContent)
	if len(res.ImageRefs) > 0 && needsImageRefOCR(plainText, len(res.ImageRefs)) {
		ocrSections := s.ocrDocumentImageRefs(ctx, res.ImageRefs)
		if len(ocrSections) > 0 {
			var combined strings.Builder
			if plainText != "" {
				combined.WriteString(plainText)
				combined.WriteString("\n\n")
			}
			combined.WriteString(strings.Join(ocrSections, "\n\n"))
			if len(res.ImageRefs) > chatAttachmentMaxOCRPages {
				fmt.Fprintf(&combined, "\n\n> 注：文档共含 %d 页图像，已自动识别前 %d 页内容。", len(res.ImageRefs), chatAttachmentMaxOCRPages)
			}
			finalText := strings.TrimSpace(combined.String())
			attachmentCache.Store(cacheKey, cachedAttachmentText{
				text: finalText, method: "docreader+page-ocr", expiresAt: time.Now().Add(chatAttachmentCacheTTL),
			})
			return finalText, "docreader+page-ocr", nil
		}
	}

	finalText := strings.TrimSpace(res.MarkdownContent)
	if finalText != "" {
		attachmentCache.Store(cacheKey, cachedAttachmentText{
			text: finalText, method: "docreader", expiresAt: time.Now().Add(chatAttachmentCacheTTL),
		})
	}
	return finalText, "docreader", nil
}

func stripImageMarkdown(md string) string {
	cleaned := mdImageTagRE.ReplaceAllString(md, "")
	cleaned = multiNewlineRE.ReplaceAllString(cleaned, "\n\n")
	return strings.TrimSpace(cleaned)
}

func isOnlyImageMarkdown(md string) bool {
	return stripImageMarkdown(md) == ""
}

func needsImageRefOCR(plainText string, imgCount int) bool {
	if imgCount <= 0 {
		return false
	}
	runes := utf8.RuneCountInString(plainText)
	// 文字层几乎为空，或平均每页不足 40 字（典型图片型 PDF / 截图型 PPT）
	return runes < 120 || runes < imgCount*40
}

func (s *Server) ocrDocumentImageRefs(ctx context.Context, refs []types.ImageRef) []string {
	limit := len(refs)
	if limit > chatAttachmentMaxOCRPages {
		limit = chatAttachmentMaxOCRPages
	}
	results := make([]string, limit)
	sem := make(chan struct{}, chatAttachmentOCRConcurrency)
	var wg sync.WaitGroup
	for i := 0; i < limit; i++ {
		ref := refs[i]
		if len(ref.ImageData) == 0 {
			continue
		}
		wg.Add(1)
		go func(idx int, r types.ImageRef) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			fname := strings.TrimSpace(r.Filename)
			if fname == "" {
				fname = fmt.Sprintf("page_%d.png", idx+1)
			}
			ft := strings.TrimPrefix(strings.ToLower(filepath.Ext(fname)), ".")
			if ft == "" {
				ft = "png"
			}
			ocrRes, err := s.documentReader.Read(ctx, &types.ReadRequest{
				FileContent:           r.ImageData,
				FileName:              fname,
				FileType:              ft,
				ParserEngineOverrides: map[string]string{"image_ocr": "true"},
			})
			if err != nil || ocrRes == nil {
				return
			}
			txt := stripImageMarkdown(ocrRes.MarkdownContent)
			if txt != "" {
				results[idx] = fmt.Sprintf("### 第 %d 页（%s OCR 识别）\n%s", idx+1, fname, txt)
			}
		}(i, ref)
	}
	wg.Wait()
	out := make([]string, 0, limit)
	for _, item := range results {
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func stripHTMLToText(raw string) string {
	cleaned := htmlScriptRE.ReplaceAllString(raw, "\n")
	cleaned = htmlTagRE.ReplaceAllString(cleaned, " ")
	cleaned = html.UnescapeString(cleaned)
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = multiSpaceRE.ReplaceAllString(cleaned, " ")
	cleaned = multiNewlineRE.ReplaceAllString(cleaned, "\n\n")
	return strings.TrimSpace(cleaned)
}

func isImageAttachment(ext, mimeType, kind string) bool {
	if kind == "image" || strings.HasPrefix(strings.ToLower(mimeType), "image/") {
		return true
	}
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	}
	return false
}

func mimeFromImageExt(ext string) string {
	switch ext {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	default:
		return "image/png"
	}
}
