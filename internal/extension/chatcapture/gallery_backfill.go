package chatcapture

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

var (
	chatDataImageRE = regexp.MustCompile(`data:(image/[a-zA-Z0-9.+-]+);base64,([A-Za-z0-9+/=\r\n]+)`)
	chatMDFieldRE   = map[string]*regexp.Regexp{
		"group":  regexp.MustCompile(`(?m)^-\s*\*\*来源群聊\*\*：(.+)$`),
		"sender": regexp.MustCompile(`(?m)^-\s*\*\*发送人\*\*：(.+)$`),
		"time":   regexp.MustCompile(`(?m)^-\s*\*\*发送时间\*\*：(.+)$`),
	}
	chatMDH1RE = regexp.MustCompile(`(?m)^#\s+(.+)$`)
)

// GalleryBackfillStats 汇总存量群聊图片回填至画廊（chunk_images）的执行统计。
type GalleryBackfillStats struct {
	Scanned int `json:"scanned"`
	Updated int `json:"updated"`
	Skipped int `json:"skipped"`
	Failed  int `json:"failed"`
}

func safeImageExt(rawExt, mimeType string) string {
	ext := strings.ToLower(strings.TrimSpace(rawExt))
	if ext != "" && !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		if ext == ".jpeg" {
			return ".jpg"
		}
		return ext
	}
	m := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.Contains(m, "jpeg"), strings.Contains(m, "jpg"):
		return ".jpg"
	case strings.Contains(m, "webp"):
		return ".webp"
	case strings.Contains(m, "gif"):
		return ".gif"
	case strings.Contains(m, "bmp"):
		return ".bmp"
	default:
		return ".png"
	}
}

func buildChatImageCaption(groupName, sender, sentAtText, fallbackTitle string) string {
	parts := make([]string, 0, 3)
	if g := strings.TrimSpace(groupName); g != "" {
		parts = append(parts, g)
	}
	if u := strings.TrimSpace(sender); u != "" {
		parts = append(parts, u)
	}
	if ts := strings.TrimSpace(sentAtText); ts != "" {
		if len(ts) >= 16 {
			ts = ts[:16]
		}
		parts = append(parts, ts)
	}
	if len(parts) > 0 {
		return strings.Join(parts, " · ")
	}
	return strings.TrimSpace(strings.TrimSuffix(fallbackTitle, ".md"))
}

// extractChatImageMarkdown 从群聊图片归档 Markdown 中解析内嵌 Base64 原图、画廊标题与 OCR 文本。
func extractChatImageMarkdown(mdText, fallbackTitle string) (imgBytes []byte, ext, caption, ocrText string, ok bool) {
	m := chatDataImageRE.FindStringSubmatch(mdText)
	if len(m) < 3 {
		return nil, "", "", "", false
	}
	mimeType := strings.TrimSpace(m[1])
	rawB64 := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(m[2])
	decoded, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil || len(decoded) == 0 {
		return nil, "", "", "", false
	}
	ext = safeImageExt("", mimeType)

	field := func(key string) string {
		if re := chatMDFieldRE[key]; re != nil {
			if fm := re.FindStringSubmatch(mdText); len(fm) >= 2 {
				return strings.TrimSpace(fm[1])
			}
		}
		return ""
	}
	title := strings.TrimSpace(fallbackTitle)
	if hm := chatMDH1RE.FindStringSubmatch(mdText); len(hm) >= 2 {
		title = strings.TrimSpace(hm[1])
	}
	caption = buildChatImageCaption(field("group"), field("sender"), field("time"), title)

	const ocrHeading = "## 图片文字（OCR 识别）"
	if idx := strings.Index(mdText, ocrHeading); idx >= 0 {
		sec := strings.TrimSpace(mdText[idx+len(ocrHeading):])
		if !strings.HasPrefix(sec, "> 未识别到明显文字") {
			ocrText = sec
			if r := []rune(ocrText); len(r) > attachmentOCRMaxRunes {
				ocrText = string(r[:attachmentOCRMaxRunes])
			}
		}
	}
	return decoded, ext, caption, ocrText, true
}

// BackfillGalleryImages 幂等扫描尚未投影到 chunk_images 的历史群聊图片 Markdown 文档，
// 提取内嵌原图落盘至 exports/、绑定 ResourceBinding 并写入主分块 chunks.image_info。
// tenantID 为 0 时扫描全部租户（用于启动自检）；非 0 时仅处理指定租户。
func (s *Service) BackfillGalleryImages(ctx context.Context, tenantID uint64) (GalleryBackfillStats, error) {
	var stats GalleryBackfillStats
	if s == nil || s.store == nil || s.store.db == nil || s.fileSvc == nil {
		return stats, nil
	}
	var rows []struct {
		ID              string `gorm:"column:id"`
		TenantID        uint64 `gorm:"column:tenant_id"`
		KnowledgeBaseID string `gorm:"column:knowledge_base_id"`
		Title           string `gorm:"column:title"`
		FilePath        string `gorm:"column:file_path"`
	}
	q := s.store.db.WithContext(ctx).Table("knowledges AS k").
		Select("k.id, k.tenant_id, k.knowledge_base_id, k.title, k.file_path").
		Where("k.deleted_at IS NULL AND k.file_type = ? AND k.folder_path LIKE ? AND k.file_path <> ''", "md", "群聊图片%").
		Where("NOT EXISTS (SELECT 1 FROM chunk_images ci WHERE ci.knowledge_id = k.id)")
	if tenantID > 0 {
		q = q.Where("k.tenant_id = ?", tenantID)
	}
	if err := q.Order("k.created_at ASC").Limit(500).Scan(&rows).Error; err != nil {
		return stats, fmt.Errorf("query chat image docs: %w", err)
	}

	stats.Scanned = len(rows)
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		if err := s.backfillOneChatImage(ctx, row.ID, row.TenantID, row.Title, row.FilePath); err != nil {
			if err == errSkipBackfill {
				stats.Skipped++
				continue
			}
			stats.Failed++
			logger.Warnf(ctx, "[ChatCapture] gallery backfill failed for doc=%s: %v", row.ID, err)
			continue
		}
		stats.Updated++
	}
	return stats, nil
}

var errSkipBackfill = fmt.Errorf("skip gallery backfill")

func (s *Service) backfillOneChatImage(ctx context.Context, knowledgeID string, tenantID uint64, title, filePath string) error {
	execCtx := types.WithExecutionTenant(ctx, tenantID)
	rc, err := s.fileSvc.GetFile(execCtx, filePath)
	if err != nil {
		return fmt.Errorf("read markdown %s: %w", filePath, err)
	}
	mdBytes, readErr := io.ReadAll(io.LimitReader(rc, 25<<20))
	_ = rc.Close()
	if readErr != nil {
		return fmt.Errorf("read body: %w", readErr)
	}

	imgBytes, ext, caption, ocrText, ok := extractChatImageMarkdown(string(mdBytes), title)
	if !ok {
		return errSkipBackfill
	}

	// 若历史 Markdown 中尚无 OCR 文字且已注入零费用本地 RapidOCR，则自动补识。
	if ocrText == "" && s.textExtractor != nil {
		ocrCtx, ocrCancel := context.WithTimeout(ctx, 45*time.Second)
		txt, oErr := s.textExtractor.ExtractChatAttachmentText(ocrCtx, imgBytes, "backfill"+ext, true)
		ocrCancel()
		if oErr != nil {
			logger.Warnf(ctx, "[InfoHub][ChatCapture] backfill OCR failed for doc=%s: %v", knowledgeID, oErr)
		} else {
			ocrText = strings.TrimSpace(txt)
			if r := []rune(ocrText); len(r) > attachmentOCRMaxRunes {
				ocrText = string(r[:attachmentOCRMaxRunes])
			}
		}
	}

	var chunk struct {
		ID        string `gorm:"column:id"`
		ImageInfo string `gorm:"column:image_info"`
	}
	if err := s.store.db.WithContext(ctx).Table("chunks").
		Select("id, image_info").
		Where("knowledge_id = ? AND tenant_id = ? AND deleted_at IS NULL", knowledgeID, tenantID).
		Order("CASE WHEN chunk_type = 'text' THEN 0 ELSE 1 END, chunk_index ASC").
		Limit(1).Scan(&chunk).Error; err != nil {
		return fmt.Errorf("query primary chunk: %w", err)
	}
	if chunk.ID == "" || strings.HasPrefix(strings.TrimSpace(chunk.ImageInfo), "[") {
		return errSkipBackfill
	}

	sum := sha256.Sum256(imgBytes)
	hashHex := hex.EncodeToString(sum[:])
	safeImgName := fmt.Sprintf("chatimg_%s%s", hashHex[:12], ext)
	imageRef, err := s.fileSvc.SaveBytes(execCtx, imgBytes, tenantID, safeImgName, false)
	if err != nil {
		return fmt.Errorf("save image bytes: %w", err)
	}
	imageRef = strings.TrimSpace(imageRef)
	if imageRef == "" {
		return fmt.Errorf("empty saved image reference")
	}

	if s.resourceCatalog != nil {
		if bErr := s.resourceCatalog.Bind(execCtx, imageRef, types.ResourceOwnerKnowledge, knowledgeID, types.ResourceRelationExtractedImage); bErr != nil {
			logger.Warnf(ctx, "[ChatCapture] backfill bind failed image=%s doc=%s: %v", imageRef, knowledgeID, bErr)
		}
	}

	infoBytes, err := json.Marshal([]types.ImageInfo{{
		SHA256:      hashHex,
		URL:         imageRef,
		OriginalURL: imageRef,
		Caption:     caption,
		OCRText:     ocrText,
	}})
	if err != nil {
		return fmt.Errorf("marshal image_info: %w", err)
	}
	if err := s.store.db.WithContext(ctx).Table("chunks").
		Where("id = ? AND tenant_id = ?", chunk.ID, tenantID).
		Updates(map[string]any{
			"image_info": string(infoBytes),
			"updated_at": time.Now().UTC(),
		}).Error; err != nil {
		return fmt.Errorf("update chunk image_info: %w", err)
	}
	return nil
}

// GalleryOCRBackfillStats 汇总画廊缺失 OCR 文本图片批量补识结果。
type GalleryOCRBackfillStats struct {
	Scanned int `json:"scanned"`
	Updated int `json:"updated"`
	Empty   int `json:"empty"`
	Failed  int `json:"failed"`
}

// BackfillGalleryOCR 扫描当前租户 chunk_images 中尚无 ocr_text 的图片，
// 调用零费用本地 RapidOCR（通过已注入的 AttachmentTextExtractor）识别文字并回写
// chunks.image_info 与 chunks.content，使画廊检索与 RAG 问答双端均可命中图中文字。
func (s *Service) BackfillGalleryOCR(ctx context.Context, tenantID uint64, limit int) (GalleryOCRBackfillStats, error) {
	var stats GalleryOCRBackfillStats
	if s == nil || s.store == nil || s.store.db == nil || s.fileSvc == nil || s.textExtractor == nil {
		return stats, fmt.Errorf("OCR 补全服务未就绪（需连接 FileService 与 DocReader RapidOCR）")
	}
	if tenantID == 0 {
		return stats, fmt.Errorf("tenant_id is required")
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	var rows []struct {
		ChunkID    string `gorm:"column:chunk_id"`
		ImageIndex int    `gorm:"column:image_index"`
		URL        string `gorm:"column:url"`
	}
	if err := s.store.db.WithContext(ctx).Table("chunk_images AS i").
		Select("i.chunk_id, i.image_index, i.url").
		Joins("JOIN knowledges AS k ON k.id = i.knowledge_id AND k.tenant_id = i.tenant_id AND k.deleted_at IS NULL").
		Where("i.tenant_id = ? AND COALESCE(TRIM(i.ocr_text), '') = '' AND COALESCE(TRIM(i.url), '') <> ''", tenantID).
		Order("i.updated_at DESC").
		Limit(limit).
		Scan(&rows).Error; err != nil {
		return stats, err
	}

	stats.Scanned = len(rows)
	execCtx := types.WithExecutionTenant(ctx, tenantID)
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		rc, err := s.fileSvc.GetFile(execCtx, row.URL)
		if err != nil {
			stats.Failed++
			logger.Warnf(ctx, "[InfoHub][ChatCapture] read image for OCR failed chunk=%s err=%v", row.ChunkID, err)
			continue
		}
		data, rErr := io.ReadAll(io.LimitReader(rc, 20<<20))
		_ = rc.Close()
		if rErr != nil || len(data) == 0 {
			stats.Failed++
			continue
		}
		ocrCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		txt, oErr := s.textExtractor.ExtractChatAttachmentText(ocrCtx, data, "gallery"+safeImageExt("", ""), true)
		cancel()
		if oErr != nil {
			stats.Failed++
			logger.Warnf(ctx, "[InfoHub][ChatCapture] local OCR failed chunk=%s err=%v", row.ChunkID, oErr)
			continue
		}
		txt = strings.TrimSpace(txt)
		if txt == "" {
			stats.Empty++
			continue
		}
		if r := []rune(txt); len(r) > attachmentOCRMaxRunes {
			txt = string(r[:attachmentOCRMaxRunes])
		}

		var chunk struct {
			ImageInfo string `gorm:"column:image_info"`
			Content   string `gorm:"column:content"`
		}
		if err := s.store.db.WithContext(ctx).Table("chunks").
			Select("image_info, content").
			Where("id = ? AND tenant_id = ?", row.ChunkID, tenantID).
			Scan(&chunk).Error; err != nil {
			stats.Failed++
			continue
		}
		var infos []types.ImageInfo
		if err := json.Unmarshal([]byte(chunk.ImageInfo), &infos); err != nil || row.ImageIndex < 0 || row.ImageIndex >= len(infos) {
			stats.Failed++
			continue
		}
		infos[row.ImageIndex].OCRText = txt
		updatedJSON, err := json.Marshal(infos)
		if err != nil {
			stats.Failed++
			continue
		}
		updates := map[string]any{
			"image_info": string(updatedJSON),
			"updated_at": time.Now().UTC(),
		}
		if !strings.Contains(chunk.Content, txt) {
			newContent := strings.TrimSpace(chunk.Content)
			if newContent != "" {
				newContent += "\n\n"
			}
			newContent += "## 图片文字（OCR 识别）\n\n" + txt
			updates["content"] = newContent
		}
		if err := s.store.db.WithContext(ctx).Table("chunks").
			Where("id = ? AND tenant_id = ?", row.ChunkID, tenantID).
			Updates(updates).Error; err != nil {
			stats.Failed++
			continue
		}
		stats.Updated++
	}
	return stats, nil
}
