package chatcapture

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type stubGalleryFileSvc struct {
	interfaces.FileService
	files map[string][]byte
	seq   int
}

func (f *stubGalleryFileSvc) SaveBytes(_ context.Context, data []byte, _ uint64, fileName string, _ bool) (string, error) {
	if f.files == nil {
		f.files = make(map[string][]byte)
	}
	f.seq++
	ref := "resource://img-" + strings.TrimSuffix(fileName, ".png")
	if strings.HasSuffix(fileName, ".jpg") {
		ref = "resource://img-" + strings.TrimSuffix(fileName, ".jpg")
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	f.files[ref] = cp
	return ref, nil
}

func (f *stubGalleryFileSvc) GetFile(_ context.Context, filePath string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(f.files[filePath])), nil
}

type stubGalleryCatalog struct {
	interfaces.ResourceCatalog
	bindings []string
}

func (c *stubGalleryCatalog) Bind(_ context.Context, ref, ownerType, ownerID, relation string) error {
	c.bindings = append(c.bindings, ref+"|"+ownerType+"|"+ownerID+"|"+relation)
	return nil
}

func TestExtractChatImageMarkdown(t *testing.T) {
	pngBytes := makePNG(t, 32, 32)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	md := "# 群聊图片-小智蜂内部工作群-20261223-171555-叶振邦\n\n" +
		"- **来源群聊**：小智蜂内部工作群\n" +
		"- **发送人**：叶振邦\n" +
		"- **发送时间**：2026-12-23 17:15:55\n\n" +
		"![shot.png](data:image/png;base64," + b64 + ")\n\n" +
		"## 图片文字（OCR 识别）\n\n设备稼动率 92%\n"

	gotBytes, ext, caption, ocr, ok := extractChatImageMarkdown(md, "fallback.md")
	if !ok {
		t.Fatal("expected extractChatImageMarkdown ok=true")
	}
	if !bytes.Equal(gotBytes, pngBytes) || ext != ".png" {
		t.Fatalf("unexpected decoded image: len=%d ext=%s", len(gotBytes), ext)
	}
	if caption != "小智蜂内部工作群 · 叶振邦 · 2026-12-23 17:15" {
		t.Fatalf("unexpected caption: %q", caption)
	}
	if ocr != "设备稼动率 92%" {
		t.Fatalf("unexpected ocr: %q", ocr)
	}

	// 空 OCR 占位提示应过滤为空串
	mdEmpty := strings.Replace(md, "设备稼动率 92%", "> 未识别到明显文字（可能是照片）", 1)
	_, _, _, ocrEmpty, ok2 := extractChatImageMarkdown(mdEmpty, "fallback.md")
	if !ok2 || ocrEmpty != "" {
		t.Fatalf("expected placeholder OCR filtered empty, got ok=%v ocr=%q", ok2, ocrEmpty)
	}
}

func TestSaveAttachmentToKB_PersistsGalleryMetaAndBinding(t *testing.T) {
	big := makePNG(t, 400, 300)
	src := &mediaSource{files: map[string][]byte{"mid-1": big}}
	svc, store, _ := newTestService(t, src)
	svc.SetTextExtractor(fakeOCR{})
	fs := &stubGalleryFileSvc{files: make(map[string][]byte)}
	cat := &stubGalleryCatalog{}
	svc.SetGalleryStorage(fs, cat)

	ctx := context.Background()
	res, err := svc.SaveAttachmentToKB(ctx, SaveAttachmentRequest{
		TenantID:   10000,
		ChatID:     "wr-dev",
		GroupName:  "AI技术开发",
		TargetKBID: "kb-dev",
		Ref: ChatMediaRef{
			MsgID:     "m-img-1",
			Kind:      "image",
			FileName:  "看板.png",
			MediaID:   "mid-1",
			Sender:    "叶振邦",
			CreatedAt: time.Now(),
		},
	})
	if err != nil || res.Status != AttachmentSaved {
		t.Fatalf("save attachment failed: res=%+v err=%v", res, err)
	}
	if len(fs.files) != 1 {
		t.Fatalf("expected 1 gallery image saved via SaveBytes, got %d", len(fs.files))
	}
	if len(cat.bindings) != 1 || !strings.Contains(cat.bindings[0], "|knowledge|"+res.KnowledgeID+"|extracted_image") {
		t.Fatalf("expected ResourceBinding created, got %v", cat.bindings)
	}
	_ = store
}

func TestBackfillGalleryImages_Idempotent(t *testing.T) {
	src := &mediaSource{}
	svc, store, _ := newTestService(t, src)
	db := store.db

	// 创建最小兼容表结构，模拟线上 PostgreSQL knowledges / chunks / chunk_images
	for _, ddl := range []string{
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id INTEGER, knowledge_base_id TEXT, title TEXT, file_path TEXT, file_type TEXT, folder_path TEXT, created_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE chunks (id TEXT PRIMARY KEY, tenant_id INTEGER, knowledge_id TEXT, chunk_type TEXT, chunk_index INTEGER, image_info TEXT, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE chunk_images (chunk_id TEXT, image_index INTEGER, knowledge_id TEXT, PRIMARY KEY (chunk_id, image_index))`,
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("ddl %s: %v", ddl, err)
		}
	}

	pngBytes := makePNG(t, 64, 64)
	md := "# 群聊图片-测试群\n\n- **来源群聊**：测试群\n- **发送人**：张三\n- **发送时间**：2026-12-25 10:00:00\n\n![x.png](data:image/png;base64," +
		base64.StdEncoding.EncodeToString(pngBytes) + ")\n\n## 图片文字（OCR 识别）\n\n产线良率 99.1%\n"
	fs := &stubGalleryFileSvc{files: map[string][]byte{"resource://md-1": []byte(md)}}
	cat := &stubGalleryCatalog{}
	svc.SetGalleryStorage(fs, cat)

	now := time.Now().UTC()
	_ = db.Exec(`INSERT INTO knowledges VALUES ('doc-1', 10000, 'kb-1', '群聊图片-测试群.md', 'resource://md-1', 'md', '群聊图片/测试群', ?, NULL)`, now).Error
	_ = db.Exec(`INSERT INTO chunks VALUES ('ch-1', 10000, 'doc-1', 'text', 0, '', ?, NULL)`, now).Error

	stats1, err := svc.BackfillGalleryImages(context.Background(), 10000)
	if err != nil {
		t.Fatalf("backfill 1 failed: %v", err)
	}
	if stats1.Scanned != 1 || stats1.Updated != 1 || stats1.Failed != 0 {
		t.Fatalf("unexpected backfill stats1: %+v", stats1)
	}
	if len(cat.bindings) != 1 || !strings.Contains(cat.bindings[0], "|knowledge|doc-1|extracted_image") {
		t.Fatalf("expected ResourceBinding for doc-1, got %v", cat.bindings)
	}
	var rawInfo string
	if err := db.Table("chunks").Select("image_info").Where("id = 'ch-1'").Scan(&rawInfo).Error; err != nil {
		t.Fatalf("read updated image_info: %v", err)
	}
	var infos []types.ImageInfo
	if err := json.Unmarshal([]byte(rawInfo), &infos); err != nil || len(infos) != 1 {
		t.Fatalf("expected 1 ImageInfo JSON, got %s err=%v", rawInfo, err)
	}
	if infos[0].OCRText != "产线良率 99.1%" || !strings.Contains(infos[0].Caption, "测试群 · 张三") {
		t.Fatalf("unexpected ImageInfo content: %+v", infos[0])
	}

	// 二次执行应幂等跳过
	stats2, err := svc.BackfillGalleryImages(context.Background(), 10000)
	if err != nil {
		t.Fatalf("backfill 2 failed: %v", err)
	}
	if stats2.Updated != 0 || stats2.Skipped != 1 {
		t.Fatalf("expected idempotent skip on second run, got %+v", stats2)
	}
}

func TestBackfillGalleryOCR_And_SearchGalleryByOCR(t *testing.T) {
	src := &mediaSource{}
	svc, store, _ := newTestService(t, src)
	db := store.db

	for _, ddl := range []string{
		`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, tenant_id INTEGER, name TEXT, deleted_at DATETIME)`,
		`CREATE TABLE knowledges (id TEXT PRIMARY KEY, tenant_id INTEGER, knowledge_base_id TEXT, title TEXT, file_path TEXT, file_type TEXT, folder_path TEXT, created_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE chunks (id TEXT PRIMARY KEY, tenant_id INTEGER, knowledge_id TEXT, chunk_type TEXT, chunk_index INTEGER, content TEXT, image_info TEXT, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE chunk_images (chunk_id TEXT, image_index INTEGER, tenant_id INTEGER, knowledge_base_id TEXT, knowledge_id TEXT, image_key TEXT, url TEXT, caption TEXT, ocr_text TEXT, updated_at DATETIME, PRIMARY KEY (chunk_id, image_index))`,
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("ddl %s: %v", ddl, err)
		}
	}

	pngBytes := makePNG(t, 64, 64)
	fs := &stubGalleryFileSvc{files: map[string][]byte{"local://shot-1.png": pngBytes}}
	svc.SetGalleryStorage(fs, &stubGalleryCatalog{})
	svc.SetTextExtractor(fakeOCR{})

	now := time.Now().UTC()
	emptyInfo, _ := json.Marshal([]types.ImageInfo{{URL: "local://shot-1.png", Caption: "车间白板", OCRText: ""}})
	_ = db.Exec(`INSERT INTO knowledge_bases VALUES ('kb-1', 10000, '生产知识库', NULL)`).Error
	_ = db.Exec(`INSERT INTO knowledge_bases VALUES ('kb-2', 20000, '他租户库', NULL)`).Error
	_ = db.Exec(`INSERT INTO knowledges VALUES ('doc-ocr', 10000, 'kb-1', '白板拍照.md', '', 'md', '群聊图片/车间', ?, NULL)`, now).Error
	_ = db.Exec(`INSERT INTO knowledges VALUES ('doc-other', 20000, 'kb-2', '机密图片.md', '', 'md', '群聊图片/他组', ?, NULL)`, now).Error
	_ = db.Exec(`INSERT INTO chunks VALUES ('ch-ocr', 10000, 'doc-ocr', 'text', 0, '原始说明', ?, ?, NULL)`, string(emptyInfo), now).Error
	_ = db.Exec(`INSERT INTO chunk_images VALUES ('ch-ocr', 0, 10000, 'kb-1', 'doc-ocr', 'key-1', 'local://shot-1.png', '车间白板', '', ?)`, now).Error
	_ = db.Exec(`INSERT INTO chunk_images VALUES ('ch-other', 0, 20000, 'kb-2', 'doc-other', 'key-2', 'local://other.png', '机密', '订单报价单 9999', ?)`, now).Error

	stats, err := svc.BackfillGalleryOCR(context.Background(), 10000, 10)
	if err != nil {
		t.Fatalf("BackfillGalleryOCR failed: %v", err)
	}
	if stats.Scanned != 1 || stats.Updated != 1 || stats.Failed != 0 {
		t.Fatalf("unexpected OCR backfill stats: %+v", stats)
	}
	var rawInfo, updatedContent string
	_ = db.Table("chunks").Select("image_info").Where("id = 'ch-ocr'").Scan(&rawInfo).Error
	_ = db.Table("chunks").Select("content").Where("id = 'ch-ocr'").Scan(&updatedContent).Error
	if !strings.Contains(rawInfo, "OEE 看板 85%") || !strings.Contains(updatedContent, "## 图片文字（OCR 识别）") {
		t.Fatalf("expected OCR text synced to image_info and content, got info=%s content=%s", rawInfo, updatedContent)
	}

	// 模拟触发器已将 ocr_text 同步进 chunk_images
	_ = db.Exec(`UPDATE chunk_images SET ocr_text = '订单进度 良率 99.5% 换模优化' WHERE chunk_id = 'ch-ocr'`).Error

	res, err := svc.SearchGalleryByOCR(context.Background(), 10000, []string{"kb-1"}, "良率 换模", 20, 0)
	if err != nil {
		t.Fatalf("SearchGalleryByOCR failed: %v", err)
	}
	if res.Total != 1 || res.WithOCRTotal != 1 || len(res.Items) != 1 || res.Items[0].KnowledgeID != "doc-ocr" {
		t.Fatalf("unexpected OCR search result: %+v", res)
	}
	// 租户与 KB 隔离校验
	resEmpty, err := svc.SearchGalleryByOCR(context.Background(), 10000, []string{"kb-2"}, "报价单", 20, 0)
	if err != nil || resEmpty.Total != 0 {
		t.Fatalf("expected cross-tenant isolation, got res=%+v err=%v", resEmpty, err)
	}
}
