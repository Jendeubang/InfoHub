package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/chatcapture"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type chatTestKBService struct {
	interfaces.KnowledgeBaseService
	kbs []*types.KnowledgeBase
}

func (f *chatTestKBService) ListKnowledgeBases(_ context.Context) ([]*types.KnowledgeBase, error) {
	return f.kbs, nil
}

func (f *chatTestKBService) GetKnowledgeBaseByIDOnly(_ context.Context, id string) (*types.KnowledgeBase, error) {
	for _, kb := range f.kbs {
		if kb.ID == id {
			return kb, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

type fakeChatSource struct {
	items []chatcapture.Candidate
	calls int
	media map[string]struct {
		name string
		mime string
		data []byte
	}
}

func (f *fakeChatSource) Fetch(_ context.Context, _ uint64, _ string, _ int) ([]chatcapture.Candidate, error) {
	f.calls++
	return f.items, nil
}

func (f *fakeChatSource) DownloadMedia(_ context.Context, mediaID, fileName string) (string, string, []byte, error) {
	if f.media != nil {
		if m, ok := f.media[mediaID]; ok {
			return m.name, m.mime, m.data, nil
		}
	}
	return fileName, "application/octet-stream", nil, gorm.ErrRecordNotFound
}

type fakeDocReader struct {
	interfaces.DocumentReader
	results     map[string]string
	fullResults map[string]*types.ReadResult
}

func (f *fakeDocReader) Read(_ context.Context, req *types.ReadRequest) (*types.ReadResult, error) {
	if f.fullResults != nil {
		if r, ok := f.fullResults[req.FileName]; ok {
			return r, nil
		}
	}
	if f.results != nil {
		if txt, ok := f.results[req.FileName]; ok {
			return &types.ReadResult{MarkdownContent: txt}, nil
		}
	}
	return &types.ReadResult{MarkdownContent: "parsed:" + req.FileName}, nil
}

func setupChatMCPTest(t *testing.T, allowedKBIDs []string, liveItems []chatcapture.Candidate) (*gin.Engine, *chatcapture.Store, *fakeChatSource) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	store := chatcapture.NewStore(db)
	src := &fakeChatSource{items: liveItems}
	cfg := chatcapture.DefaultConfig()
	cfg.AllowedGroups = map[string]struct{}{
		"wr-ai-dev":  {},
		"wr-finance": {},
	}
	chatSvc := chatcapture.NewService(store, nil, src, cfg)

	const tenantID uint64 = 10000
	ctx := context.Background()
	if err := store.UpsertGroupConfig(ctx, &chatcapture.GroupConfig{
		ChatID:           "wr-ai-dev",
		TenantID:         tenantID,
		GroupName:        "AI技术开发",
		TargetKBID:       "kb-dev",
		SensitivityLevel: types.SensitivityInternal,
		CaptureMode:      chatcapture.CaptureModeSummary,
		PublishMode:      chatcapture.PublishModeAuto,
		Enabled:          true,
	}); err != nil {
		t.Fatalf("upsert ai-dev config: %v", err)
	}
	if err := store.UpsertGroupConfig(ctx, &chatcapture.GroupConfig{
		ChatID:           "wr-finance",
		TenantID:         tenantID,
		GroupName:        "财务保密群",
		TargetKBID:       "kb-fin",
		SensitivityLevel: types.SensitivityRestricted,
		CaptureMode:      chatcapture.CaptureModeSummary,
		PublishMode:      chatcapture.PublishModeAuto,
		Enabled:          true,
	}); err != nil {
		t.Fatalf("upsert finance config: %v", err)
	}

	now := time.Now().In(shanghaiLoc)
	seed := []chatcapture.Candidate{
		{
			GroupID:     "wr-ai-dev",
			MsgID:       "m-20d",
			Sender:      "王文锋",
			MessageType: chatcapture.MessageText,
			Text:        "20天前我们讨论了知识库权限分级方案",
			Status:      chatcapture.CandidateApproved,
			CreatedAt:   now.Add(-20 * 24 * time.Hour),
		},
		{
			GroupID:     "wr-ai-dev",
			MsgID:       "m-5d",
			Sender:      "何麟",
			MessageType: chatcapture.MessageText,
			Text:        "5天前完成了企微 OAuth 登录联调",
			Status:      chatcapture.CandidateApproved,
			CreatedAt:   now.Add(-5 * 24 * time.Hour),
		},
		{
			GroupID:     "wr-ai-dev",
			MsgID:       "m-2d",
			Sender:      "张育玮",
			MessageType: chatcapture.MessageVoice,
			ASRText:     "两天前语音反馈群聊归档文档需要支持任意时间段总结",
			Status:      chatcapture.CandidateApproved,
			CreatedAt:   now.Add(-40 * time.Hour),
		},
		{
			GroupID:     "wr-ai-dev",
			MsgID:       "m-today",
			Sender:      "叶振邦",
			MessageType: chatcapture.MessageText,
			Text:        "今天早上决定把大智 MCP 切到腾讯云 24 小时在线运行",
			Status:      chatcapture.CandidateApproved,
			CreatedAt:   now.Add(-2 * time.Hour),
		},
	}
	if _, _, err := store.UpsertCandidates(ctx, tenantID, "kb-dev", seed); err != nil {
		t.Fatalf("seed candidates: %v", err)
	}

	// Seed a daily PeriodArchive for the 20-day-ago bucket to verify layered summary mode.
	oldDay := now.Add(-20 * 24 * time.Hour).Format("2006-01-02")
	if err := store.UpsertPeriodArchive(ctx, &chatcapture.PeriodArchive{
		TenantID:        tenantID,
		ChatID:          "wr-ai-dev",
		GroupName:       "AI技术开发",
		PeriodType:      chatcapture.PeriodDaily,
		PeriodKey:       oldDay,
		TargetKBID:      "kb-dev",
		ContentHash:     "hash-old",
		SummaryMarkdown: "### 核心结论\n- 确定知识库三层目录权限模型",
		SourceCount:     1,
	}); err != nil {
		t.Fatalf("seed archive: %v", err)
	}

	kbSvc := &chatTestKBService{
		kbs: []*types.KnowledgeBase{
			{ID: "kb-dev", Name: "技术开发部", TenantID: tenantID},
			{ID: "kb-fin", Name: "财务部", TenantID: tenantID},
		},
	}
	repo := &recordingEndpointRepo{touched: make(chan string, 16)}
	srv := NewServer(kbSvc, nil, nil, nil, nil, nil, nil, nil, nil, repo, nil, nil, nil, nil, nil, nil)
	srv.SetChatCaptureService(chatSvc)
	srv.SetDocumentReader(&fakeDocReader{
		results: map[string]string{
			"20261221_分享原文.docx": "这是 Word 文档正文：本周五前完成 ERP 接口联调与知识库权限验收。",
			"screenshot.png":     "OCR识别：趋势区间切换与订单漏斗字体颜色待优化",
			"page_1.png":         "东莞市筠州科技有限公司 线体改造 V1.0",
			"page_2.png":         "设备布局：1.直角转弯原链条改成皮带 2.不锈钢滚筒改成包胶滚筒 3.22-26滚筒线改成皮带线",
		},
		fullResults: map[string]*types.ReadResult{
			"线体改造方案.pdf": {
				MarkdownContent: "![page_1.png](images/page_1.png)\n\n![page_2.png](images/page_2.png)",
				ImageRefs: []types.ImageRef{
					{Filename: "page_1.png", ImageData: []byte("fake-page1-png")},
					{Filename: "page_2.png", ImageData: []byte("fake-page2-png")},
				},
			},
		},
	})

	ep := &types.MCPEndpoint{
		ID:               "ep-chat-1",
		TenantID:         tenantID,
		Name:             "WorkBuddy-Cloud",
		KnowledgeBaseIDs: types.StringArray(allowedKBIDs),
		Tools: types.StringArray{
			types.MCPEndpointToolListChatGroups,
			types.MCPEndpointToolGetGroupChatHistory,
			types.MCPEndpointToolReadGroupChatAttachment,
		},
		RateLimitPerMinute: 60,
		Enabled:            true,
	}

	r := gin.New()
	r.POST("/mcp/:endpoint_id", func(c *gin.Context) {
		ctx := context.WithValue(c.Request.Context(), types.MCPEndpointContextKey, ep)
		ctx = context.WithValue(ctx, types.TenantIDContextKey, tenantID)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}, gin.WrapH(srv.Handler()))
	return r, store, src
}

func extractToolText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	result, _ := resp["result"].(map[string]any)
	isErr, _ := result["isError"].(bool)
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		return "", isErr
	}
	first, _ := content[0].(map[string]any)
	txt, _ := first["text"].(string)
	return txt, isErr
}

func TestListChatGroupsRespectsKBScope(t *testing.T) {
	r, _, _ := setupChatMCPTest(t, []string{"kb-dev"}, nil)
	resp := rpc(t, r, "tools/call", map[string]any{
		"name":      types.MCPEndpointToolListChatGroups,
		"arguments": map[string]any{},
	})
	txt, isErr := extractToolText(t, resp)
	if isErr {
		t.Fatalf("unexpected error: %s", txt)
	}
	if !strings.Contains(txt, "AI技术开发") || !strings.Contains(txt, "wr-ai-dev") {
		t.Fatalf("expected AI技术开发 in output: %s", txt)
	}
	if strings.Contains(txt, "财务保密群") {
		t.Fatalf("unauthorized group leaked into list_chat_groups: %s", txt)
	}
}

func TestGetGroupChatHistoryArbitraryWindowsAndLiveSync(t *testing.T) {
	now := time.Now().In(shanghaiLoc)
	liveMsg := []chatcapture.Candidate{
		{
			GroupID:     "wr-ai-dev",
			MsgID:       "m-live-just-now",
			Sender:      "黄彦",
			MessageType: chatcapture.MessageText,
			Text:        "刚刚一分钟前压测通过，延迟不到 200ms",
			CreatedAt:   now.Add(-1 * time.Minute),
		},
	}
	r, _, src := setupChatMCPTest(t, []string{"kb-dev"}, liveMsg)

	// 1. 1-day query with fuzzy group name ("AI技术开发群") + live sync
	resp1 := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolGetGroupChatHistory,
		"arguments": map[string]any{
			"group": "AI技术开发群",
			"days":  1,
		},
	})
	txt1, isErr := extractToolText(t, resp1)
	if isErr {
		t.Fatalf("1-day query failed: %s", txt1)
	}
	if src.calls == 0 {
		t.Fatalf("expected live_sync to call source provider")
	}
	if !strings.Contains(txt1, "刚刚一分钟前压测通过") || !strings.Contains(txt1, "大智 MCP 切到腾讯云") {
		t.Fatalf("expected today + live messages in 1-day output:\n%s", txt1)
	}
	if strings.Contains(txt1, "5天前完成了企微") {
		t.Fatalf("5-day-old message must not appear in 1-day window:\n%s", txt1)
	}

	// 2. 3-day query includes voice ASR message from 40h ago, excludes 5-day-old message
	resp3 := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolGetGroupChatHistory,
		"arguments": map[string]any{
			"group":     "AI技术开发",
			"days":      3,
			"live_sync": false,
		},
	})
	txt3, isErr := extractToolText(t, resp3)
	if isErr {
		t.Fatalf("3-day query failed: %s", txt3)
	}
	if !strings.Contains(txt3, "[语音转写] 两天前语音反馈") {
		t.Fatalf("expected voice ASR message in 3-day window:\n%s", txt3)
	}
	if strings.Contains(txt3, "5天前完成了企微") {
		t.Fatalf("5-day-old message must not appear in 3-day window:\n%s", txt3)
	}

	// 3. 30-day query automatically uses layered daily summaries + tail raw messages
	resp30 := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolGetGroupChatHistory,
		"arguments": map[string]any{
			"group":     "AI技术开发",
			"days":      30,
			"live_sync": false,
		},
	})
	txt30, isErr := extractToolText(t, resp30)
	if isErr {
		t.Fatalf("30-day query failed: %s", txt30)
	}
	if !strings.Contains(txt30, "分层汇总") || !strings.Contains(txt30, "确定知识库三层目录权限模型") {
		t.Fatalf("expected layered daily archive in 30-day window:\n%s", txt30)
	}
	if !strings.Contains(txt30, "最新未归档消息") || !strings.Contains(txt30, "大智 MCP 切到腾讯云") {
		t.Fatalf("expected tail raw messages in 30-day window:\n%s", txt30)
	}

	// 4. Custom start_date / end_date exact range
	day5 := now.Add(-5 * 24 * time.Hour).Format("2006-01-02")
	respCustom := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolGetGroupChatHistory,
		"arguments": map[string]any{
			"group":      "AI技术开发",
			"start_date": day5,
			"end_date":   day5,
			"live_sync":  false,
		},
	})
	txtC, isErr := extractToolText(t, respCustom)
	if isErr {
		t.Fatalf("custom date query failed: %s", txtC)
	}
	if !strings.Contains(txtC, "5天前完成了企微 OAuth") {
		t.Fatalf("expected 5-day-ago message in exact date query:\n%s", txtC)
	}
	if strings.Contains(txtC, "大智 MCP 切到腾讯云") {
		t.Fatalf("today message must not leak into %s query:\n%s", day5, txtC)
	}

	// 5. Permission denied on unauthorized group
	respDenied := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolGetGroupChatHistory,
		"arguments": map[string]any{
			"group": "财务保密群",
			"days":  7,
		},
	})
	txtD, isErr := extractToolText(t, respDenied)
	if !isErr || !strings.Contains(txtD, "permission denied") {
		t.Fatalf("expected permission denied for unauthorized group, got isErr=%v txt=%s", isErr, txtD)
	}
}

func TestReadGroupChatAttachmentDocxImageAndGuards(t *testing.T) {
	now := time.Now().In(shanghaiLoc)
	live := []chatcapture.Candidate{
		{
			GroupID:     "wr-ai-dev",
			MsgID:       "file-m1",
			Sender:      "钟维",
			MessageType: chatcapture.MessageFile,
			Text:        "[文件] 20261221_分享原文.docx (media_id:mid_docx_001)",
			CreatedAt:   now.Add(-5 * time.Minute),
		},
		{
			GroupID:     "wr-ai-dev",
			MsgID:       "img-m1",
			Sender:      "何麟",
			MessageType: chatcapture.MessageImage,
			Text:        "[图片] (media_id:mid_img_002)",
			CreatedAt:   now.Add(-2 * time.Minute),
		},
		{
			GroupID:     "wr-ai-dev",
			MsgID:       "file-pdf1",
			Sender:      "钟维",
			MessageType: chatcapture.MessageFile,
			Text:        "[文件] 线体改造方案.pdf (media_id:mid_pdf_003)",
			CreatedAt:   now.Add(-1 * time.Minute),
		},
	}
	r, _, src := setupChatMCPTest(t, []string{"kb-dev"}, live)
	src.media = map[string]struct {
		name string
		mime string
		data []byte
	}{
		"mid_docx_001": {
			name: "20261221_分享原文.docx",
			mime: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
			data: []byte("fake-docx-bytes"),
		},
		"mid_img_002": {
			name: "screenshot.png",
			mime: "image/png",
			data: []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a},
		},
		"mid_pdf_003": {
			name: "线体改造方案.pdf",
			mime: "application/pdf",
			data: []byte("%PDF-1.4 fake-scanned-pdf"),
		},
	}

	// 0. Read scanned image-based PDF -> triggers page-by-page OCR over ImageRefs!
	respPDF := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolReadGroupChatAttachment,
		"arguments": map[string]any{
			"group":     "AI技术开发",
			"file_name": "线体改造方案",
		},
	})
	txtPDF, isErr := extractToolText(t, respPDF)
	if isErr || !strings.Contains(txtPDF, "直角转弯原链条改成皮带") || !strings.Contains(txtPDF, "docreader+page-ocr") {
		t.Fatalf("expected scanned PDF OCR text, isErr=%v txt=%s", isErr, txtPDF)
	}

	// 1. Read Word document by fuzzy file_name
	respDoc := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolReadGroupChatAttachment,
		"arguments": map[string]any{
			"group":     "AI技术开发",
			"file_name": "分享原文",
		},
	})
	txtDoc, isErr := extractToolText(t, respDoc)
	if isErr || !strings.Contains(txtDoc, "完成 ERP 接口联调") {
		t.Fatalf("expected docx text, isErr=%v txt=%s", isErr, txtDoc)
	}

	// 2. Read image by kind="image" -> returns BOTH OCR text AND inline image block
	respImg := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolReadGroupChatAttachment,
		"arguments": map[string]any{
			"group":     "AI技术开发",
			"kind":      "image",
			"live_sync": false,
		},
	})
	txtImg, isErr := extractToolText(t, respImg)
	if isErr || !strings.Contains(txtImg, "趋势区间切换") {
		t.Fatalf("expected OCR text for image, isErr=%v txt=%s", isErr, txtImg)
	}
	resultObj, _ := respImg["result"].(map[string]any)
	contentArr, _ := resultObj["content"].([]any)
	if len(contentArr) < 2 {
		t.Fatalf("expected both text and image content blocks, got %d", len(contentArr))
	}

	// 3. Reject unknown / cross-group media_id
	respForeign := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolReadGroupChatAttachment,
		"arguments": map[string]any{
			"group":     "AI技术开发",
			"media_id":  "mid_other_group_secret",
			"live_sync": false,
		},
	})
	txtF, isErr := extractToolText(t, respForeign)
	if !isErr || !strings.Contains(txtF, "仅允许读取本群已收录附件") {
		t.Fatalf("expected foreign media_id rejected, isErr=%v txt=%s", isErr, txtF)
	}

	// 4. Reject unauthorized group
	respFin := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolReadGroupChatAttachment,
		"arguments": map[string]any{
			"group": "财务保密群",
		},
	})
	txtFin, isErr := extractToolText(t, respFin)
	if !isErr || !strings.Contains(txtFin, "permission denied") {
		t.Fatalf("expected permission denied on finance group, isErr=%v txt=%s", isErr, txtFin)
	}
}

func TestGetGroupChatHistoryStrictlyIsolatesGroupAssets(t *testing.T) {
	r, store, _ := setupChatMCPTest(t, []string{"kb-dev"}, nil)
	ctx := context.Background()
	const tenantID uint64 = 10000
	now := time.Now().In(shanghaiLoc)
	todayKey := now.Format("2006-01-02")

	// 写入本群（wr-ai-dev）与其他群（wr-other-group）同在 kb-dev 下的归档文档与图片附件
	_ = store.UpsertPeriodArchive(ctx, &chatcapture.PeriodArchive{
		TenantID:        tenantID,
		ChatID:          "wr-ai-dev",
		GroupName:       "AI技术开发",
		PeriodType:      chatcapture.PeriodDaily,
		PeriodKey:       todayKey,
		TargetKBID:      "kb-dev",
		KnowledgeID:     "kn-ai-daily-1",
		ContentHash:     "hash-ai-today",
		SummaryMarkdown: "AI技术开发今日归档",
		SourceCount:     12,
		UpdatedAt:       now,
	})
	_ = store.RecordSavedAttachment(ctx, &chatcapture.SavedAttachment{
		TenantID:      tenantID,
		ChatID:        "wr-ai-dev",
		MsgID:         "att-ai-1",
		MediaKind:     "image",
		FileName:      "群聊图片-AI技术开发-架构图.md",
		ContentSHA256: "sha-ai-1",
		TargetKBID:    "kb-dev",
		FolderPath:    "群聊图片/AI技术开发",
		KnowledgeID:   "kn-ai-img-1",
		CreatedAt:     now,
	})

	// 另一群的归档与图片（同属 kb-dev，验证必须被物理隔离不出现）
	_ = store.UpsertPeriodArchive(ctx, &chatcapture.PeriodArchive{
		TenantID:        tenantID,
		ChatID:          "wr-other-group",
		GroupName:       "小智蜂内部工作群",
		PeriodType:      chatcapture.PeriodDaily,
		PeriodKey:       todayKey,
		TargetKBID:      "kb-dev",
		KnowledgeID:     "kn-other-daily-1",
		ContentHash:     "hash-other-today",
		SummaryMarkdown: "小智蜂内部工作群今日归档",
		SourceCount:     8,
		UpdatedAt:       now,
	})
	_ = store.RecordSavedAttachment(ctx, &chatcapture.SavedAttachment{
		TenantID:      tenantID,
		ChatID:        "wr-other-group",
		MsgID:         "att-other-1",
		MediaKind:     "image",
		FileName:      "群聊图片-小智蜂内部工作群-光大PPT.md",
		ContentSHA256: "sha-other-1",
		TargetKBID:    "kb-dev",
		FolderPath:    "群聊图片/小智蜂内部工作群",
		KnowledgeID:   "kn-other-img-1",
		CreatedAt:     now,
	})

	resp := rpc(t, r, "tools/call", map[string]any{
		"name": types.MCPEndpointToolGetGroupChatHistory,
		"arguments": map[string]any{
			"group":     "AI技术开发",
			"days":      7,
			"live_sync": false,
		},
	})
	txt, isErr := extractToolText(t, resp)
	if isErr {
		t.Fatalf("unexpected error: %s", txt)
	}
	if !strings.Contains(txt, "本群已沉淀到知识库的数据清单（仅限「AI技术开发」本群）") {
		t.Fatalf("missing group assets section:\n%s", txt)
	}
	if !strings.Contains(txt, "群聊图片-AI技术开发-架构图.md") || !strings.Contains(txt, "AI技术开发-"+todayKey) {
		t.Fatalf("expected current group assets included:\n%s", txt)
	}
	if strings.Contains(txt, "小智蜂内部工作群") || strings.Contains(txt, "光大PPT") {
		t.Fatalf("foreign group assets leaked into current group response:\n%s", txt)
	}
}

func TestDetectAmbiguousActiveGroups(t *testing.T) {
	allowed := map[string]*types.KnowledgeBase{
		"kb-dev": {ID: "kb-dev", Name: "技术开发部"},
	}
	configs := []chatcapture.GroupConfig{
		{ChatID: "wr-a", GroupName: "群A", TargetKBID: "kb-dev", Enabled: true},
		{ChatID: "wr-b", GroupName: "群B", TargetKBID: "kb-dev", Enabled: true},
	}

	// 1. 两个已授权群在 60s 内并发活跃 -> 返回歧义列表，阻止猜测串群
	concurrent := []chatcapture.ActiveGroupSession{
		{ChatID: "wr-a", GroupName: "群A", LastMsgTime: "2026-12-30 09:10:40"},
		{ChatID: "wr-b", GroupName: "群B", LastMsgTime: "2026-12-30 09:10:15"},
	}
	if got := detectAmbiguousActiveGroups(concurrent, configs, allowed, 60*time.Second); len(got) != 2 || got[0] != "群A" || got[1] != "群B" {
		t.Fatalf("expected [群A 群B] ambiguity, got %v", got)
	}

	// 2. 时间差超过 60s -> 无歧义，维持自动锁定最近活跃群
	spaced := []chatcapture.ActiveGroupSession{
		{ChatID: "wr-a", GroupName: "群A", LastMsgTime: "2026-12-30 09:10:40"},
		{ChatID: "wr-b", GroupName: "群B", LastMsgTime: "2026-12-30 09:05:00"},
	}
	if got := detectAmbiguousActiveGroups(spaced, configs, allowed, 60*time.Second); len(got) != 0 {
		t.Fatalf("expected no ambiguity when >60s apart, got %v", got)
	}

	// 3. 只有一个群属于 allowedKBs -> 无歧义
	if got := detectAmbiguousActiveGroups(concurrent, configs[:1], allowed, 60*time.Second); len(got) != 0 {
		t.Fatalf("expected no ambiguity with single allowed group, got %v", got)
	}
}
