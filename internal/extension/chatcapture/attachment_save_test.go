package chatcapture

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"
)

type mediaSource struct {
	files    map[string][]byte
	sessions []ActiveGroupSession
	calls    int
}

func (m *mediaSource) Fetch(context.Context, uint64, string, int) ([]Candidate, error) { return nil, nil }

func (m *mediaSource) ListActiveGroupSessions(context.Context) ([]ActiveGroupSession, error) {
	return m.sessions, nil
}

func (m *mediaSource) DownloadMedia(_ context.Context, mediaID, fileName string) (string, string, []byte, error) {
	m.calls++
	data := m.files[mediaID]
	mt := "application/octet-stream"
	if strings.HasSuffix(fileName, ".png") {
		mt = "image/png"
	}
	return fileName, mt, data, nil
}

type fakeOCR struct{}

func (fakeOCR) ExtractChatAttachmentText(context.Context, []byte, string, bool) (string, error) {
	return "OEE 看板 85%", nil
}

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var seed uint32 = 0x12345678
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			seed ^= seed << 13
			seed ^= seed >> 17
			seed ^= seed << 5
			img.Set(x, y, color.RGBA{uint8(seed), uint8(seed >> 8), uint8(seed >> 16), 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSaveAttachmentToKBImageDedupeAndStickerFilter(t *testing.T) {
	big := makePNG(t, 400, 300)
	sticker := makePNG(t, 64, 64)
	src := &mediaSource{files: map[string][]byte{"mid-big": big, "mid-big2": big, "mid-sticker": sticker, "mid-doc": []byte("# 方案\n内容")}}
	svc, store, knowledge := newTestService(t, src)
	svc.SetTextExtractor(fakeOCR{})
	ctx := context.Background()
	base := SaveAttachmentRequest{TenantID: DefaultTenantID, ChatID: "group-1", GroupName: "AI技术开发", TargetKBID: "kb-1"}

	req := base
	req.Ref = ChatMediaRef{MsgID: "m1", Kind: "image", FileName: "看板.png", MediaID: "mid-big", Sender: "黄彦", CreatedAt: time.Now()}
	r, err := svc.SaveAttachmentToKB(ctx, req)
	if err != nil || r.Status != AttachmentSaved || r.OCRChars == 0 {
		t.Fatalf("first save r=%+v err=%v", r, err)
	}
	if len(knowledge.fileNames) != 1 || !strings.HasPrefix(knowledge.fileNames[0], "群聊图片/AI技术开发/") || !strings.HasSuffix(knowledge.fileNames[0], ".md") {
		t.Fatalf("unexpected upload names %v", knowledge.fileNames)
	}

	// 同一消息再次保存 => duplicate，不下载
	callsBefore := src.calls
	r, _ = svc.SaveAttachmentToKB(ctx, req)
	if r.Status != AttachmentDuplicate || src.calls != callsBefore {
		t.Fatalf("same msg should be duplicate without download: %+v calls=%d", r, src.calls)
	}

	// 不同消息但相同内容 => 按哈希去重
	req2 := base
	req2.Ref = ChatMediaRef{MsgID: "m2", Kind: "image", FileName: "看板副本.png", MediaID: "mid-big2"}
	r, _ = svc.SaveAttachmentToKB(ctx, req2)
	if r.Status != AttachmentDuplicate || knowledge.calls != 1 {
		t.Fatalf("same content should dedupe: %+v calls=%d", r, knowledge.calls)
	}

	// 小表情包在自动沉淀模式下被过滤
	req3 := base
	req3.FilterSmallImages = true
	req3.MinImageBytes = DefaultMinImageBytes
	req3.Ref = ChatMediaRef{MsgID: "m3", Kind: "image", FileName: "emoji.png", MediaID: "mid-sticker"}
	r, _ = svc.SaveAttachmentToKB(ctx, req3)
	if r.Status != AttachmentSkippedSmall {
		t.Fatalf("sticker should be skipped in auto mode: %+v", r)
	}

	// 用户显式指令（FilterSmallImages=false）可强制保存小图
	req3Manual := base
	req3Manual.Ref = ChatMediaRef{MsgID: "m3", Kind: "image", FileName: "emoji.png", MediaID: "mid-sticker"}
	r, _ = svc.SaveAttachmentToKB(ctx, req3Manual)
	if r.Status != AttachmentSaved {
		t.Fatalf("manual save should allow small image: %+v", r)
	}

	// 文件按原文件入库
	req4 := base
	req4.Ref = ChatMediaRef{MsgID: "m4", Kind: "file", FileName: "方案.md", MediaID: "mid-doc"}
	r, _ = svc.SaveAttachmentToKB(ctx, req4)
	if r.Status != AttachmentSaved || knowledge.fileNames[len(knowledge.fileNames)-1] != "群聊文件/AI技术开发/方案.md" {
		t.Fatalf("file save r=%+v names=%v", r, knowledge.fileNames)
	}

	// 不支持的类型
	src.files["mid-exe"] = []byte("MZ")
	req5 := base
	req5.Ref = ChatMediaRef{MsgID: "m5", Kind: "file", FileName: "tool.exe", MediaID: "mid-exe"}
	r, _ = svc.SaveAttachmentToKB(ctx, req5)
	if r.Status != AttachmentUnsupported {
		t.Fatalf("exe should be unsupported: %+v", r)
	}
	_ = store
}

func TestAutoSaveGroupAttachmentsRespectsSwitches(t *testing.T) {
	big := makePNG(t, 400, 300)
	src := &mediaSource{files: map[string][]byte{"mid-a": big, "mid-f": []byte("hello report")}}
	svc, store, knowledge := newTestService(t, src)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, _, err := store.UpsertCandidates(ctx, DefaultTenantID, "kb-1", []Candidate{
		{GroupID: "group-1", MsgID: "img-1", MessageType: MessageImage, Text: "[图片] shot.png (media_id:mid-a)", CreatedAt: now, Status: CandidateApproved},
		{GroupID: "group-1", MsgID: "file-1", MessageType: MessageFile, Text: "[文件] 周报.txt (media_id:mid-f)", CreatedAt: now, Status: CandidateApproved},
	}); err != nil {
		t.Fatal(err)
	}
	cfg := &GroupConfig{ChatID: "group-1", TenantID: DefaultTenantID, GroupName: "测试群", TargetKBID: "kb-1",
		AutoSaveImages: true, MinImageBytes: DefaultMinImageBytes}
	n, err := svc.AutoSaveGroupAttachments(ctx, cfg, 24)
	if err != nil || n != 1 || knowledge.calls != 1 {
		t.Fatalf("images only: n=%d err=%v calls=%d", n, err, knowledge.calls)
	}
	cfg.AutoSaveFiles = true
	n, err = svc.AutoSaveGroupAttachments(ctx, cfg, 24)
	if err != nil || n != 1 || knowledge.calls != 2 {
		t.Fatalf("files enabled: n=%d err=%v calls=%d", n, err, knowledge.calls)
	}
	// 第三轮全部已存，不再重复入库
	n, _ = svc.AutoSaveGroupAttachments(ctx, cfg, 24)
	if n != 0 || knowledge.calls != 2 {
		t.Fatalf("idempotent round: n=%d calls=%d", n, knowledge.calls)
	}
}

func TestDiscoverAndEnsureGroupsAutoRegistersWithoutOverwritingExisting(t *testing.T) {
	src := &mediaSource{
		sessions: []ActiveGroupSession{
			{ChatID: "wr-new-work", GroupName: "小智蜂内部工作群", LastMsgTime: "2026-12-24 09:26:32"},
			{ChatID: "wr-existing-dept", GroupName: "AI技术开发", LastMsgTime: "2026-12-23 08:59:06"},
		},
	}
	svc, store, _ := newTestService(t, src)
	ctx := context.Background()

	// 预先存在一个绑定到技术部知识库的群（不得被自动发现覆盖目标知识库）
	if err := store.UpsertGroupConfig(ctx, &GroupConfig{
		ChatID: "wr-existing-dept", TenantID: DefaultTenantID, GroupName: "旧名", TargetKBID: "kb-tech", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	sessions, added, err := svc.DiscoverAndEnsureGroups(ctx, DefaultTenantID, "kb-public")
	if err != nil || len(sessions) != 2 || added != 1 {
		t.Fatalf("discover got sessions=%d added=%d err=%v", len(sessions), added, err)
	}
	newCfg, err := store.GetGroupConfig(ctx, DefaultTenantID, "wr-new-work")
	if err != nil || newCfg == nil || newCfg.TargetKBID != "kb-public" || !newCfg.Enabled {
		t.Fatalf("new group should bind to default public kb: %+v err=%v", newCfg, err)
	}
	deptCfg, err := store.GetGroupConfig(ctx, DefaultTenantID, "wr-existing-dept")
	if err != nil || deptCfg == nil || deptCfg.TargetKBID != "kb-tech" || deptCfg.GroupName != "AI技术开发" {
		t.Fatalf("existing dept group must keep kb-tech and refresh name: %+v err=%v", deptCfg, err)
	}
}
