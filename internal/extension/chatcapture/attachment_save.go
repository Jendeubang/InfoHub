package chatcapture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // 注册 GIF 尺寸解码
	_ "image/jpeg" // 注册 JPEG 尺寸解码
	_ "image/png"  // 注册 PNG 尺寸解码
	"mime/multipart"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

// 群聊附件转存结果状态。
const (
	AttachmentSaved        = "saved"         // 新入库
	AttachmentDuplicate    = "duplicate"     // 已存在（同一条消息或同内容已入库）
	AttachmentSkippedSmall = "skipped_small" // 小表情包/图标，按阈值过滤
	AttachmentUnsupported  = "unsupported"   // 文件类型不支持入库
	AttachmentFailed       = "failed"

	attachmentImageFolder   = "群聊图片"
	attachmentFileFolder    = "群聊文件"
	minStickerSidePixels    = 160 // 宽高均小于 160px 视为表情/图标
	autoSaveMaxPerRound     = 20  // 每轮轮询每群最多转存条数，防止突发刷屏拖垮 OCR
	attachmentOCRMaxRunes   = 20000
	attachmentDownloadLimit = 90 * time.Second
)

var chatMediaRefRE = regexp.MustCompile(`(?:\[(文件|图片)\]\s*([^(\n]*?)\s*)?\(media_id:([A-Za-z0-9_\-=+/]+)\)`)

// AttachmentTextExtractor 由 MCP Server 注入，复用 DocReader + 离线 PP-OCR 识别图片文字。
type AttachmentTextExtractor interface {
	ExtractChatAttachmentText(ctx context.Context, data []byte, fileName string, isImage bool) (string, error)
}

// SetTextExtractor 注入图片 OCR / 文档正文提取能力（可选；未注入时图片仅保存原图）。
func (s *Service) SetTextExtractor(ex AttachmentTextExtractor) {
	s.textExtractor = ex
}

// ChatMediaRef 是从群消息中解析出的一个文件/图片附件引用。
type ChatMediaRef struct {
	MsgID     string
	Kind      string // file | image
	FileName  string
	MediaID   string
	Sender    string
	CreatedAt time.Time
}

// ExtractChatMediaRefs 从一条群消息中解析全部附件引用。
func ExtractChatMediaRefs(c Candidate) []ChatMediaRef {
	matches := chatMediaRefRE.FindAllStringSubmatch(c.Text, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]ChatMediaRef, 0, len(matches))
	for _, m := range matches {
		mid := strings.TrimSpace(m[3])
		if mid == "" {
			continue
		}
		kind := "file"
		if strings.TrimSpace(m[1]) == "图片" || (strings.TrimSpace(m[1]) == "" && c.MessageType == MessageImage) {
			kind = "image"
		}
		out = append(out, ChatMediaRef{
			MsgID:     strings.TrimSpace(c.MsgID),
			Kind:      kind,
			FileName:  strings.TrimSpace(m[2]),
			MediaID:   mid,
			Sender:    strings.TrimSpace(c.Sender),
			CreatedAt: c.CreatedAt,
		})
	}
	return out
}

// SaveAttachmentRequest 描述一次群附件转存到知识库的请求。
type SaveAttachmentRequest struct {
	TenantID          uint64
	ChatID            string
	GroupName         string
	Ref               ChatMediaRef
	TargetKBID        string
	FolderPath        string // 可选：自定义知识库内文件夹；为空时按「群聊图片/群名」「群聊文件/群名」
	CustomTitle       string // 可选：自定义图片归档标题
	Sensitivity       types.SensitivityLevel
	FilterSmallImages bool   // true 时过滤小表情包/小尺寸图标（自动沉淀开启，手动指令关闭）
	MinImageBytes     int    // FilterSmallImages 为 true 且 >0 时生效
	SavedBy           string // system:auto_save 或 MCP 端点绑定用户
	Note              string // 可选：保存时附加说明（如 @大智 指令原话）
}

// SaveAttachmentResult 返回单个附件的转存结果。
type SaveAttachmentResult struct {
	Status      string `json:"status"`
	FileName    string `json:"file_name"`
	Kind        string `json:"kind"`
	SizeBytes   int    `json:"size_bytes"`
	KnowledgeID string `json:"knowledge_id,omitempty"`
	FolderPath  string `json:"folder_path,omitempty"`
	OCRChars    int    `json:"ocr_chars,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// SaveAttachmentToKB 下载群聊图片/文件并永久保存进目标知识库：
//   - 图片：生成「原图 + OCR 文字」Markdown 文档，原图由知识库图片管线永久落盘，可预览、可按图中文字检索；
//   - 文件：原文件直接入库，由知识库解析管线完成正文切分与向量化；
//   - 同一条消息、或同一知识库内相同内容（SHA-256）严格幂等，不重复入库。
func (s *Service) SaveAttachmentToKB(ctx context.Context, req SaveAttachmentRequest) (*SaveAttachmentResult, error) {
	ref := req.Ref
	res := &SaveAttachmentResult{FileName: ref.FileName, Kind: ref.Kind}
	if s == nil || s.store == nil || s.knowledge == nil {
		return nil, fmt.Errorf("chatcapture service not initialized")
	}
	if req.TenantID == 0 || strings.TrimSpace(req.ChatID) == "" || strings.TrimSpace(req.TargetKBID) == "" {
		return nil, fmt.Errorf("tenant_id, chat_id and target_kb_id are required")
	}
	if strings.TrimSpace(ref.MediaID) == "" {
		return nil, fmt.Errorf("media_id is required")
	}
	msgKey := firstNonEmptyStr(ref.MsgID, "media:"+ref.MediaID)
	nameKey := firstNonEmptyStr(ref.FileName, ref.Kind)

	if existing, err := s.store.GetSavedAttachmentByMsg(ctx, req.TenantID, req.ChatID, msgKey, nameKey); err == nil &&
		existing != nil && strings.TrimSpace(existing.KnowledgeID) != "" && existing.TargetKBID == req.TargetKBID {
		res.Status = AttachmentDuplicate
		res.FileName = firstNonEmptyStr(res.FileName, existing.FileName, ref.Kind)
		res.KnowledgeID = existing.KnowledgeID
		res.FolderPath = existing.FolderPath
		res.Reason = "该消息附件此前已保存到知识库"
		return res, nil
	}

	dlCtx, cancel := context.WithTimeout(ctx, attachmentDownloadLimit)
	defer cancel()
	resolvedName, mimeType, data, err := s.DownloadMedia(dlCtx, ref.MediaID, ref.FileName)
	if err != nil {
		res.Status = AttachmentFailed
		res.Reason = fmt.Sprintf("下载附件失败：%v", err)
		return res, nil
	}
	if len(data) == 0 {
		res.Status = AttachmentFailed
		res.Reason = "附件内容为空"
		return res, nil
	}
	resolvedName = strings.TrimSpace(firstNonEmptyStr(resolvedName, ref.FileName))
	ext := strings.ToLower(filepath.Ext(resolvedName))
	isImage := ref.Kind == "image" || strings.HasPrefix(strings.ToLower(mimeType), "image/") || isImageExt(ext)
	if isImage && ext == "" {
		ext = extFromImageMime(mimeType, data)
		resolvedName = firstNonEmptyStr(resolvedName, "image") + ext
	}
	if resolvedName == "" {
		resolvedName = "attachment" + ext
	}
	res.FileName = resolvedName
	res.SizeBytes = len(data)
	if isImage {
		res.Kind = "image"
	} else {
		res.Kind = "file"
	}

	// 小表情包 / 装饰图标过滤（仅自动沉淀启用，字节阈值 + 像素阈值双重判断）。
	if isImage {
		if req.FilterSmallImages {
			if req.MinImageBytes > 0 && len(data) < req.MinImageBytes {
				res.Status = AttachmentSkippedSmall
				res.Reason = fmt.Sprintf("图片仅 %.1f KB，低于过滤阈值 %.1f KB（视为表情包）", float64(len(data))/1024, float64(req.MinImageBytes)/1024)
				return res, nil
			}
			if cfg, _, decErr := image.DecodeConfig(bytes.NewReader(data)); decErr == nil &&
				cfg.Width < minStickerSidePixels && cfg.Height < minStickerSidePixels {
				res.Status = AttachmentSkippedSmall
				res.Reason = fmt.Sprintf("图片尺寸仅 %dx%d，视为表情/图标", cfg.Width, cfg.Height)
				return res, nil
			}
		}
	} else if !secutils.IsSupportedImportExtension(ext) {
		res.Status = AttachmentUnsupported
		res.Reason = fmt.Sprintf("文件类型 %s 暂不支持入库", firstNonEmptyStr(ext, "未知"))
		return res, nil
	}

	sum := sha256.Sum256(data)
	contentHash := hex.EncodeToString(sum[:])
	groupLabel := sanitizeArchiveTitlePart(firstNonEmptyStr(req.GroupName, req.ChatID))
	folder := strings.Trim(strings.TrimSpace(req.FolderPath), "/")
	if folder == "" {
		if isImage {
			folder = attachmentImageFolder + "/" + groupLabel
		} else {
			folder = attachmentFileFolder + "/" + groupLabel
		}
	}
	res.FolderPath = folder

	record := &SavedAttachment{
		ID:            newID(),
		TenantID:      req.TenantID,
		ChatID:        req.ChatID,
		MsgID:         msgKey,
		MediaKind:     res.Kind,
		FileName:      nameKey,
		ContentSHA256: contentHash,
		SizeBytes:     int64(len(data)),
		TargetKBID:    req.TargetKBID,
		FolderPath:    folder,
		SavedBy:       firstNonEmptyStr(req.SavedBy, "system"),
	}

	if dup, err := s.store.GetSavedAttachmentByHash(ctx, req.TenantID, req.TargetKBID, contentHash); err == nil && dup != nil {
		record.KnowledgeID = dup.KnowledgeID
		record.FolderPath = dup.FolderPath
		_ = s.store.RecordSavedAttachment(ctx, record)
		res.Status = AttachmentDuplicate
		res.KnowledgeID = dup.KnowledgeID
		res.FolderPath = dup.FolderPath
		res.Reason = "相同内容的附件已在该知识库中"
		return res, nil
	}

	loc := archiveLocation()
	sentAt := ref.CreatedAt
	if sentAt.IsZero() {
		sentAt = time.Now()
	}
	meta := map[string]string{
		"source_system": "wecom_chat_attachment",
		"chat_id":       req.ChatID,
		"group_name":    req.GroupName,
		"sender":        ref.Sender,
		"msgid":         msgKey,
		"external_id":   fmt.Sprintf("chat-attachment:%s:%s", req.ChatID, contentHash[:16]),
	}

	var (
		uploadName string
		payload    []byte
		imageRef   string
	)
	if isImage {
		ocrText := ""
		if s.textExtractor != nil {
			ocrCtx, ocrCancel := context.WithTimeout(ctx, 60*time.Second)
			txt, oErr := s.textExtractor.ExtractChatAttachmentText(ocrCtx, data, resolvedName, true)
			ocrCancel()
			if oErr != nil {
				logger.Warnf(ctx, "[ChatCapture] OCR attachment %s failed: %v", resolvedName, oErr)
			}
			ocrText = strings.TrimSpace(txt)
			if r := []rune(ocrText); len(r) > attachmentOCRMaxRunes {
				ocrText = string(r[:attachmentOCRMaxRunes])
			}
		}
		res.OCRChars = len([]rune(ocrText))
		base := strings.TrimSuffix(resolvedName, filepath.Ext(resolvedName))
		title := strings.TrimSpace(req.CustomTitle)
		if title != "" {
			title = sanitizeArchiveTitlePart(title)
		} else {
			title = fmt.Sprintf("群聊图片-%s-%s-%s", groupLabel, sentAt.In(loc).Format("20060102-150405"),
				sanitizeArchiveTitlePart(firstNonEmptyStr(ref.Sender, "群成员")))
			if base != "" && !looksLikeOpaqueName(base) {
				title += "-" + sanitizeArchiveTitlePart(base)
			}
			title += "-" + contentHash[:6]
		}
		mimeOut := firstNonEmptyStr(mimeType, mimeFromExt(ext))
		if !strings.HasPrefix(mimeOut, "image/") {
			mimeOut = mimeFromExt(ext)
		}
		galleryCaption := buildChatImageCaption(req.GroupName, ref.Sender, sentAt.In(loc).Format("2006-01-02 15:04"), title)
		if s.fileSvc != nil {
			safeImgName := fmt.Sprintf("chatimg_%s%s", contentHash[:12], safeImageExt(ext, mimeOut))
			if savedRef, sErr := s.fileSvc.SaveBytes(ctx, data, req.TenantID, safeImgName, false); sErr != nil {
				logger.Warnf(ctx, "[ChatCapture] save gallery image %s failed: %v", safeImgName, sErr)
			} else if strings.TrimSpace(savedRef) != "" {
				imageRef = strings.TrimSpace(savedRef)
				meta["gallery_image_url"] = imageRef
				meta["gallery_image_sha256"] = contentHash
				meta["gallery_image_caption"] = galleryCaption
				meta["gallery_image_ocr_text"] = ocrText
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n", title)
		fmt.Fprintf(&b, "- **来源群聊**：%s\n", firstNonEmptyStr(req.GroupName, req.ChatID))
		fmt.Fprintf(&b, "- **发送人**：%s\n", firstNonEmptyStr(ref.Sender, "未知"))
		fmt.Fprintf(&b, "- **发送时间**：%s\n", sentAt.In(loc).Format("2006-01-02 15:04:05"))
		fmt.Fprintf(&b, "- **原始文件**：%s（%.1f KB）\n", resolvedName, float64(len(data))/1024)
		if strings.TrimSpace(req.Note) != "" {
			fmt.Fprintf(&b, "- **保存说明**：%s\n", strings.TrimSpace(req.Note))
		}
		fmt.Fprintf(&b, "\n![%s](data:%s;base64,%s)\n\n", sanitizeAlt(resolvedName), mimeOut, base64.StdEncoding.EncodeToString(data))
		b.WriteString("## 图片文字（OCR 识别）\n\n")
		if ocrText != "" {
			b.WriteString(ocrText)
			b.WriteString("\n")
		} else {
			b.WriteString("> 未识别到明显文字（可能是照片、纯图形或界面截图），已保留原图供预览。\n")
		}
		uploadName = folder + "/" + title + ".md"
		payload = []byte(b.String())
	} else {
		uploadName = folder + "/" + resolvedName
		payload = data
	}

	header, err := bytesFileHeader(filepath.Base(uploadName), payload)
	if err != nil {
		return nil, err
	}
	created, err := s.knowledge.CreateKnowledgeFromFile(ctx, req.TargetKBID, header, meta, nil, uploadName, nil, channelChatCapture, nil)
	if err != nil {
		var dupErr *types.DuplicateKnowledgeError
		if errors.As(err, &dupErr) && dupErr.Knowledge != nil {
			record.KnowledgeID = dupErr.Knowledge.ID
			_ = s.store.RecordSavedAttachment(ctx, record)
			res.Status = AttachmentDuplicate
			res.KnowledgeID = dupErr.Knowledge.ID
			res.Reason = "知识库中已存在相同文件"
			return res, nil
		}
		res.Status = AttachmentFailed
		res.Reason = fmt.Sprintf("写入知识库失败：%v", err)
		return res, nil
	}
	if created != nil {
		record.KnowledgeID = created.ID
		res.KnowledgeID = created.ID
		if imageRef != "" && s.resourceCatalog != nil {
			if bErr := s.resourceCatalog.Bind(ctx, imageRef, types.ResourceOwnerKnowledge, created.ID, types.ResourceRelationExtractedImage); bErr != nil {
				logger.Warnf(ctx, "[ChatCapture] bind gallery image %s -> %s failed: %v", imageRef, created.ID, bErr)
			}
		}
		if req.Sensitivity != "" {
			s.store.ApplyDocSensitivity(ctx, req.TenantID, created.ID, req.Sensitivity)
		}
	}
	if err := s.store.RecordSavedAttachment(ctx, record); err != nil {
		logger.Warnf(ctx, "[ChatCapture] record saved attachment %s failed: %v", resolvedName, err)
	}
	res.Status = AttachmentSaved
	return res, nil
}

// AutoSaveGroupAttachments 按群策略开关，把最近 hours 小时内新发的业务图片/文件自动转存到群绑定知识库。
func (s *Service) AutoSaveGroupAttachments(ctx context.Context, gcfg *GroupConfig, hours int) (int, error) {
	if s == nil || s.store == nil || gcfg == nil {
		return 0, nil
	}
	if !gcfg.AutoSaveImages && !gcfg.AutoSaveFiles {
		return 0, nil
	}
	if strings.TrimSpace(gcfg.TargetKBID) == "" {
		return 0, nil
	}
	if hours <= 0 {
		hours = 24
	}
	now := time.Now()
	msgs, _, err := s.store.ListGroupMessagesBetween(ctx, gcfg.TenantID, gcfg.ChatID,
		now.Add(-time.Duration(hours)*time.Hour), now.Add(time.Minute), 1000)
	if err != nil {
		return 0, err
	}
	sensitivity := types.SensitivitySensitive
	if gcfg.SensitivityLevel != "" {
		sensitivity, _ = types.FailClosedSensitivityLevel(string(gcfg.SensitivityLevel))
	}
	minBytes := gcfg.MinImageBytes
	if minBytes < 0 {
		minBytes = 0
	}
	saved, attempted := 0, 0
	for _, m := range msgs {
		if m.Blocked || m.Status == CandidateBlocked {
			continue
		}
		for _, ref := range ExtractChatMediaRefs(m) {
			if ref.Kind == "image" && !gcfg.AutoSaveImages {
				continue
			}
			if ref.Kind == "file" && !gcfg.AutoSaveFiles {
				continue
			}
			msgKey := firstNonEmptyStr(ref.MsgID, "media:"+ref.MediaID)
			nameKey := firstNonEmptyStr(ref.FileName, ref.Kind)
			if ex, _ := s.store.GetSavedAttachmentByMsg(ctx, gcfg.TenantID, gcfg.ChatID, msgKey, nameKey); ex != nil {
				continue
			}
			if attempted >= autoSaveMaxPerRound {
				return saved, nil
			}
			attempted++
			r, sErr := s.SaveAttachmentToKB(ctx, SaveAttachmentRequest{
				TenantID:          gcfg.TenantID,
				ChatID:            gcfg.ChatID,
				GroupName:         gcfg.GroupName,
				Ref:               ref,
				TargetKBID:        gcfg.TargetKBID,
				Sensitivity:       sensitivity,
				FilterSmallImages: true,
				MinImageBytes:     minBytes,
				SavedBy:           "system:auto_save",
			})
			if sErr != nil {
				logger.Warnf(ctx, "[ChatCapture] auto save attachment group=%s file=%s err=%v", gcfg.ChatID, ref.FileName, sErr)
				continue
			}
			switch r.Status {
			case AttachmentSaved:
				saved++
			case AttachmentSkippedSmall, AttachmentUnsupported:
				// 记录跳过，避免每轮重复下载判断同一张表情包。
				_ = s.store.RecordSavedAttachment(ctx, &SavedAttachment{
					ID: newID(), TenantID: gcfg.TenantID, ChatID: gcfg.ChatID, MsgID: msgKey,
					MediaKind: r.Kind, FileName: nameKey, SizeBytes: int64(r.SizeBytes),
					TargetKBID: gcfg.TargetKBID, SavedBy: "system:skipped:" + r.Status,
				})
			}
		}
	}
	return saved, nil
}

func bytesFileHeader(filename string, content []byte) (*multipart.FileHeader, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	r := multipart.NewReader(&body, w.Boundary())
	form, err := r.ReadForm(int64(len(content)) + 4096)
	if err != nil {
		return nil, err
	}
	if len(form.File["file"]) == 0 {
		return nil, fmt.Errorf("multipart file header construction failed")
	}
	return form.File["file"][0], nil
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func isImageExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	}
	return false
}

func mimeFromExt(ext string) string {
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

func extFromImageMime(mimeType string, data []byte) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	case "image/png":
		return ".png"
	}
	if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		switch format {
		case "jpeg":
			return ".jpg"
		case "gif":
			return ".gif"
		}
	}
	return ".png"
}

var opaqueNameRE = regexp.MustCompile(`^[A-Za-z0-9_\-]{16,}$`)

// looksLikeOpaqueName 判断企微自动生成的随机文件名（如 32 位哈希），避免标题冗长无意义。
func looksLikeOpaqueName(base string) bool {
	return opaqueNameRE.MatchString(strings.TrimSpace(base))
}

func sanitizeAlt(name string) string {
	r := strings.NewReplacer("[", "", "]", "", "(", "", ")", "", "\n", " ")
	return strings.TrimSpace(r.Replace(name))
}
