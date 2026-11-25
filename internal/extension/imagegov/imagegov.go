// Package imagegov 为 IM 图片入库提供“内容级去重 + 受控编号”能力（ADR-006 注册式扩展）。
//
// 企微群图每次下载都会重新压缩，文件字节不同（MD5 不同），走上游文件哈希去重无效。
// 本包把图片解码为像素后计算 SHA-256，作为跨次下载的稳定内容指纹；
// 同时为新入库图片分配 IMG-YYYYMMDD-<hash8> / A/0 的受控编号，写入 doc_lifecycle，
// 使图片在文档治理台有台账记录，引用不再只是原始文件名。
package imagegov

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const metadataKey = "image_content_hash"

// ContentHash 返回图片的视觉内容哈希（解码后像素），非图片返回空。
func ContentHash(data []byte) string {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	bounds := img.Bounds()
	h := sha256.New()
	_ = binary.Write(h, binary.LittleEndian, int32(bounds.Dx()))
	_ = binary.Write(h, binary.LittleEndian, int32(bounds.Dy()))
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			h.Write([]byte{byte(r >> 8), byte(g >> 8), byte(b >> 8), byte(a >> 8)})
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ControlledFileName 生成符合引用解析约定的受控文件名：
// IMG-YYYYMMDD-<hash8>_A0_YYYYMMDD.jpg → 引用显示“IMG-... A/0，YYYY-MM-DD”。
func ControlledFileName(hash, ext string) string {
	if len(hash) > 8 {
		hash = hash[:8]
	}
	day := time.Now().Format("20060102")
	return "IMG-" + day + "-" + strings.ToUpper(hash) + "_A0_" + day + "." + ext
}

// FindByContentHash 查找同知识库里已有相同视觉内容的图片知识 ID。
func FindByContentHash(db *gorm.DB, kbID, hash string) (string, error) {
	if db == nil || hash == "" {
		return "", nil
	}
	var id string
	err := db.Table("knowledges").
		Where("knowledge_base_id = ? AND deleted_at IS NULL", kbID).
		Where("metadata->>? = ?", metadataKey, hash).
		Order("created_at DESC").Limit(1).Scan(&id).Error
	return id, err
}

// Register 为新入库图片登记内容哈希和生命周期。
// doc_no 形如 IMG-20261125-A1B2C3D4，version A/0，生效当天。
func Register(db *gorm.DB, knowledgeID, kbID string, tenantID uint64, hash string) error {
	if db == nil || knowledgeID == "" || hash == "" {
		return nil
	}
	docNo := "IMG-" + time.Now().Format("20060102") + "-" + strings.ToUpper(hash[:8])
	effective := time.Now().Format("2006-01-02")
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("knowledges").Where("id = ?", knowledgeID).
			Update("metadata", gorm.Expr(
				"COALESCE(metadata, '{}'::jsonb) || ?::jsonb",
				fmt.Sprintf(`{"%s":"%s"}`, metadataKey, hash),
			)).Error; err != nil {
			return fmt.Errorf("update image metadata: %w", err)
		}
		var cnt int64
		if err := tx.Table("doc_lifecycle").Where("knowledge_id = ?", knowledgeID).Count(&cnt).Error; err != nil {
			return fmt.Errorf("check lifecycle: %w", err)
		}
		if cnt > 0 {
			return nil
		}
		now := time.Now()
		return tx.Table("doc_lifecycle").Create(&map[string]any{
			"id":                uuid.NewString(),
			"knowledge_id":      knowledgeID,
			"knowledge_base_id": kbID,
			"tenant_id":         tenantID,
			"doc_no":            docNo,
			"doc_version":       "A/0",
			"status":            "published",
			"effective_from":    effective,
			"created_at":        now,
			"updated_at":        now,
			"published_at":      now,
		}).Error
	})
}
