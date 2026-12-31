package chatcapture

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"
)

// GalleryOCRImageItem 描述一条命中的画廊图片文字检索结果。
type GalleryOCRImageItem struct {
	ChunkID         string    `json:"chunk_id"`
	KnowledgeID     string    `json:"knowledge_id"`
	KnowledgeBaseID string    `json:"knowledge_base_id"`
	KBName          string    `json:"kb_name"`
	KnowledgeTitle  string    `json:"knowledge_title"`
	URL             string    `json:"url"`
	Caption         string    `json:"caption"`
	OCRText         string    `json:"ocr_text"`
	Snippet         string    `json:"snippet"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// GalleryOCRSearchResult 为跨库「搜图里的文字」接口响应数据。
type GalleryOCRSearchResult struct {
	Query        string                `json:"query"`
	Total        int64                 `json:"total"`
	WithOCRTotal int64                 `json:"with_ocr_total"`
	Items        []GalleryOCRImageItem `json:"items"`
}

// SearchGalleryByOCR 在租户与当前用户授权知识库范围内按关键词搜索画廊图片 OCR 文本、标题与来源描述。
// 所有用户关键词均走参数化占位符（PostgreSQL 使用 ILIKE，SQLite 使用 LIKE），严禁字符串拼接 SQL。
func (s *Service) SearchGalleryByOCR(
	ctx context.Context,
	tenantID uint64,
	allowedKBIDs []string,
	query string,
	limit, offset int,
) (*GalleryOCRSearchResult, error) {
	result := &GalleryOCRSearchResult{
		Query: strings.TrimSpace(query),
		Items: []GalleryOCRImageItem{},
	}
	if s == nil || s.store == nil || s.store.db == nil || tenantID == 0 || len(allowedKBIDs) == 0 {
		return result, nil
	}
	if limit <= 0 {
		limit = 24
	}
	if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}

	db := s.store.db.WithContext(ctx)
	likeOp := "LIKE"
	if db.Dialector.Name() == "postgres" {
		likeOp = "ILIKE"
	}

	// 统计当前授权知识库范围内含 OCR 文本的图片总数
	var withOCRTotal int64
	_ = db.Table("chunk_images AS i").
		Joins("JOIN knowledges AS k ON k.id = i.knowledge_id AND k.tenant_id = i.tenant_id AND k.deleted_at IS NULL").
		Where("i.tenant_id = ? AND i.knowledge_base_id IN ? AND COALESCE(TRIM(i.ocr_text), '') <> ''", tenantID, allowedKBIDs).
		Count(&withOCRTotal).Error
	result.WithOCRTotal = withOCRTotal

	clauses := []string{
		"i.tenant_id = ?",
		"i.knowledge_base_id IN ?",
		"COALESCE(TRIM(i.ocr_text), '') <> ''",
	}
	args := []any{tenantID, allowedKBIDs}

	// 支持空格分隔多关键词 AND 匹配（每个关键词匹配 ocr_text / caption / knowledge_title）
	tokens := splitSearchTokens(result.Query)
	for _, tok := range tokens {
		pat := "%" + escapeSQLPattern(tok) + "%"
		clauses = append(clauses, "(i.ocr_text "+likeOp+" ? OR i.caption "+likeOp+" ? OR k.title "+likeOp+" ?)")
		args = append(args, pat, pat, pat)
	}

	whereSQL := strings.Join(clauses, " AND ")

	// 按 image_key 去重仅保留最新副本
	dedupFilter := "NOT EXISTS (SELECT 1 FROM chunk_images o " +
		"WHERE o.tenant_id = i.tenant_id AND o.knowledge_base_id = i.knowledge_base_id " +
		"AND o.image_key = i.image_key AND (o.updated_at > i.updated_at " +
		"OR (o.updated_at = i.updated_at AND (o.chunk_id < i.chunk_id " +
		"OR (o.chunk_id = i.chunk_id AND o.image_index < i.image_index)))))"

	fullWhere := whereSQL + " AND " + dedupFilter

	var total int64
	if err := db.Table("chunk_images AS i").
		Joins("JOIN knowledges AS k ON k.id = i.knowledge_id AND k.tenant_id = i.tenant_id AND k.deleted_at IS NULL").
		Where(fullWhere, args...).
		Count(&total).Error; err != nil {
		return nil, err
	}
	result.Total = total
	if total == 0 {
		return result, nil
	}

	var rows []struct {
		ChunkID         string    `gorm:"column:chunk_id"`
		KnowledgeID     string    `gorm:"column:knowledge_id"`
		KnowledgeBaseID string    `gorm:"column:knowledge_base_id"`
		KBName          string    `gorm:"column:kb_name"`
		KnowledgeTitle  string    `gorm:"column:knowledge_title"`
		URL             string    `gorm:"column:url"`
		Caption         string    `gorm:"column:caption"`
		OCRText         string    `gorm:"column:ocr_text"`
		UpdatedAt       time.Time `gorm:"column:updated_at"`
	}
	if err := db.Table("chunk_images AS i").
		Select("i.chunk_id, i.knowledge_id, i.knowledge_base_id, COALESCE(kb.name, '') AS kb_name, COALESCE(k.title, '') AS knowledge_title, i.url, COALESCE(i.caption, '') AS caption, COALESCE(i.ocr_text, '') AS ocr_text, i.updated_at").
		Joins("JOIN knowledges AS k ON k.id = i.knowledge_id AND k.tenant_id = i.tenant_id AND k.deleted_at IS NULL").
		Joins("LEFT JOIN knowledge_bases AS kb ON kb.id = i.knowledge_base_id AND kb.tenant_id = i.tenant_id AND kb.deleted_at IS NULL").
		Where(fullWhere, args...).
		Order("i.updated_at DESC, i.chunk_id DESC").
		Limit(limit).
		Offset(offset).
		Scan(&rows).Error; err != nil {
		return nil, err
	}

	items := make([]GalleryOCRImageItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, GalleryOCRImageItem{
			ChunkID:         r.ChunkID,
			KnowledgeID:     r.KnowledgeID,
			KnowledgeBaseID: r.KnowledgeBaseID,
			KBName:          r.KBName,
			KnowledgeTitle:  r.KnowledgeTitle,
			URL:             r.URL,
			Caption:         r.Caption,
			OCRText:         r.OCRText,
			Snippet:         buildOCRSnippet(r.OCRText, tokens, 160),
			UpdatedAt:       r.UpdatedAt,
		})
	}
	result.Items = items
	return result, nil
}

func splitSearchTokens(raw string) []string {
	fields := strings.Fields(strings.TrimSpace(raw))
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		low := strings.ToLower(f)
		if _, dup := seen[low]; dup {
			continue
		}
		seen[low] = struct{}{}
		out = append(out, f)
		if len(out) >= 6 {
			break
		}
	}
	return out
}

func escapeSQLPattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func buildOCRSnippet(text string, tokens []string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if cleaned == "" {
		return ""
	}
	if maxRunes <= 0 {
		maxRunes = 160
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	start := 0
	if len(tokens) > 0 {
		lowClean := strings.ToLower(cleaned)
		if byteIdx := strings.Index(lowClean, strings.ToLower(tokens[0])); byteIdx >= 0 {
			matchRune := utf8.RuneCountInString(lowClean[:byteIdx])
			if matchRune > 40 {
				start = matchRune - 40
			}
		}
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		if end-maxRunes > 0 {
			start = end - maxRunes
		} else {
			start = 0
		}
	}
	snippet := string(runes[start:end])
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet += "…"
	}
	return snippet
}
