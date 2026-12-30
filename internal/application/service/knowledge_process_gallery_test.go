package service

import (
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestAttachPreExtractedGalleryImage(t *testing.T) {
	metaJSON, _ := json.Marshal(map[string]string{
		"gallery_image_url":      "resource://chatimg-abc",
		"gallery_image_sha256":   "deadbeef",
		"gallery_image_caption":  "小智蜂内部工作群 · 叶振邦 · 2026-12-30 10:00",
		"gallery_image_ocr_text": "良率看板 98.5%",
	})
	k := &types.Knowledge{
		ID:       "k-1",
		Metadata: types.JSON(metaJSON),
	}
	chunks := []*types.Chunk{
		{ID: "parent-1", ChunkType: types.ChunkTypeParentText},
		{ID: "text-1", ChunkType: types.ChunkTypeText},
	}

	attachPreExtractedGalleryImage(k, chunks)

	if chunks[0].ImageInfo != "" {
		t.Fatalf("expected parent chunk untouched, got %s", chunks[0].ImageInfo)
	}
	var infos []types.ImageInfo
	if err := json.Unmarshal([]byte(chunks[1].ImageInfo), &infos); err != nil || len(infos) != 1 {
		t.Fatalf("expected 1 ImageInfo on primary text chunk, got %q err=%v", chunks[1].ImageInfo, err)
	}
	if infos[0].URL != "resource://chatimg-abc" || infos[0].OCRText != "良率看板 98.5%" || infos[0].SHA256 != "deadbeef" {
		t.Fatalf("unexpected ImageInfo: %+v", infos[0])
	}

	// 已有 image_info 时不覆盖
	existing := []*types.Chunk{{ID: "text-2", ChunkType: types.ChunkTypeText, ImageInfo: `[{"url":"resource://keep"}]`}}
	attachPreExtractedGalleryImage(k, existing)
	if existing[0].ImageInfo != `[{"url":"resource://keep"}]` {
		t.Fatalf("expected existing image_info preserved, got %s", existing[0].ImageInfo)
	}
}
