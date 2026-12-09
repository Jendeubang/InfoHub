package chatcapture

import (
	"context"
	"errors"
	"mime/multipart"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type fakeKnowledge struct {
	interfaces.KnowledgeService
	calls int
	kbIDs []string
}

func (f *fakeKnowledge) CreateKnowledgeFromFile(_ context.Context, kbID string, _ *multipart.FileHeader,
	_ map[string]string, _ *bool, _ string, _ []string, _ string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	f.calls++
	f.kbIDs = append(f.kbIDs, kbID)
	return &types.Knowledge{ID: "knowledge-test"}, nil
}

type sourceFunc func(context.Context, uint64, string, int) ([]Candidate, error)

func (f sourceFunc) Fetch(ctx context.Context, tenant uint64, group string, hours int) ([]Candidate, error) {
	return f(ctx, tenant, group, hours)
}

func newTestService(t *testing.T, source SourceProvider) (*Service, *Store, *fakeKnowledge) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)
	knowledge := &fakeKnowledge{}
	cfg := Config{KBID: DefaultKnowledgeBaseID, AllowedGroups: map[string]struct{}{"group-1": {}}}
	return NewService(store, knowledge, source, cfg), store, knowledge
}

func TestImportDedupeAndControlledBlock(t *testing.T) {
	svc, store, _ := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{
			{GroupID: group, MsgID: "m1", MessageType: MessageText, Text: "hello"},
			{GroupID: group, MsgID: "m1", MessageType: MessageText, Text: "hello"},
			{GroupID: group, MsgID: "m2", MessageType: MessageText, Text: "[CONTROLLED] secret"},
		}, nil
	}))
	ctx := context.Background()
	n, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1", Hours: 24})
	if err != nil || n != 2 {
		t.Fatalf("first import n=%d err=%v", n, err)
	}
	n, err = svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1", Hours: 24})
	if err != nil || n != 0 {
		t.Fatalf("duplicate import n=%d err=%v", n, err)
	}
	items, err := store.List(ctx, DefaultTenantID, "", "", 0)
	if err != nil || len(items) != 2 {
		t.Fatalf("candidates=%d err=%v", len(items), err)
	}
	var blocked int
	for _, item := range items {
		if item.Status == CandidateBlocked {
			blocked++
		}
	}
	if blocked != 1 {
		t.Fatalf("blocked=%d want 1", blocked)
	}
}

func TestReviewRejectDoesNotPublish(t *testing.T) {
	svc, _, knowledge := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{{GroupID: group, MsgID: "m1", MessageType: MessageText, Text: "hello"}}, nil
	}))
	ctx := context.Background()
	if _, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1"}); err != nil {
		t.Fatal(err)
	}
	items, _ := svc.store.List(ctx, DefaultTenantID, "", "", 0)
	_, err := svc.Review(ctx, DefaultTenantID, ReviewRequest{
		CandidateIDs: []string{items[0].ID}, Decision: DecisionReject, Reviewer: "qa",
	})
	if err != nil || knowledge.calls != 0 {
		t.Fatalf("reject err=%v publish_calls=%d", err, knowledge.calls)
	}
}

func TestReviewApprovePublishesToPinnedKB(t *testing.T) {
	svc, _, knowledge := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{
			{GroupID: group, MsgID: "m1", MessageType: MessageText, Text: "hello"},
			{GroupID: group, MsgID: "m2", MessageType: MessageVoice, ASRText: "voice transcript"},
		}, nil
	}))
	ctx := context.Background()
	if _, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1"}); err != nil {
		t.Fatal(err)
	}
	items, _ := svc.store.List(ctx, DefaultTenantID, "", "", 0)
	ids := []string{items[0].ID, items[1].ID}
	title, err := svc.Review(ctx, DefaultTenantID, ReviewRequest{CandidateIDs: ids, Decision: DecisionApprove, Reviewer: "qa"})
	if err != nil || title == "" || knowledge.calls != 1 {
		t.Fatalf("approve title=%q err=%v calls=%d", title, err, knowledge.calls)
	}
	if knowledge.kbIDs[0] != DefaultKnowledgeBaseID {
		t.Fatalf("published to %q, want pinned KB", knowledge.kbIDs[0])
	}
}

func TestReviewVoiceWithoutASRIsBlocked(t *testing.T) {
	svc, _, knowledge := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{{GroupID: group, MsgID: "m1", MessageType: MessageVoice}}, nil
	}))
	ctx := context.Background()
	_, _ = svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1"})
	items, _ := svc.store.List(ctx, DefaultTenantID, "", "", 0)
	_, err := svc.Review(ctx, DefaultTenantID, ReviewRequest{CandidateIDs: []string{items[0].ID}, Decision: DecisionApprove, Reviewer: "qa"})
	if !errors.Is(err, ErrASRPending) || knowledge.calls != 0 {
		t.Fatalf("err=%v calls=%d", err, knowledge.calls)
	}
}

func autoConfig() Config {
	return Config{
		KBID:               DefaultKnowledgeBaseID,
		AllowedGroups:      map[string]struct{}{"group-1": {}},
		AutoPublishGroups:  map[string]struct{}{"group-1": {}},
		AutoPublishEnabled: true,
	}
}

func newAutoTestService(t *testing.T, source SourceProvider) (*Service, *fakeKnowledge) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	knowledge := &fakeKnowledge{}
	return NewService(NewStore(db), knowledge, source, autoConfig()), knowledge
}

func TestImportAutoPublishesTextAndTranscribedVoice(t *testing.T) {
	svc, knowledge := newAutoTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{
			{GroupID: group, MsgID: "auto-text", MessageType: MessageText, Text: "auto text"},
			{GroupID: group, MsgID: "auto-voice", MessageType: MessageVoice, ASRText: "auto voice transcript"},
		}, nil
	}))
	ctx := context.Background()
	n, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1"})
	if err != nil || n != 2 || knowledge.calls != 1 {
		t.Fatalf("auto publish n=%d calls=%d err=%v", n, knowledge.calls, err)
	}
	items, _ := svc.store.List(ctx, DefaultTenantID, "", "", 0)
	for _, item := range items {
		if item.Status != CandidateApproved || item.Reviewer != "system:auto_publish" {
			t.Fatalf("candidate status=%s reviewer=%s", item.Status, item.Reviewer)
		}
	}
}

func TestImportAutoSkipsVoiceWithoutASR(t *testing.T) {
	svc, knowledge := newAutoTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{
			{GroupID: group, MsgID: "auto-text", MessageType: MessageText, Text: "auto text"},
			{GroupID: group, MsgID: "pending-voice", MessageType: MessageVoice},
		}, nil
	}))
	ctx := context.Background()
	_, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1"})
	if err != nil || knowledge.calls != 1 {
		t.Fatalf("calls=%d err=%v", knowledge.calls, err)
	}
	voice, err := svc.store.List(ctx, DefaultTenantID, CandidatePending, "group-1", 0)
	if err != nil || len(voice) != 1 || voice[0].MsgID != "pending-voice" {
		t.Fatalf("pending voice=%+v err=%v", voice, err)
	}
}

func TestImportNonAutoGroupStaysPending(t *testing.T) {
	svc, knowledge := newAutoTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{{GroupID: group, MsgID: "manual", MessageType: MessageText, Text: "manual"}}, nil
	}))
	svc.config.AutoPublishGroups = map[string]struct{}{"other-group": {}}
	ctx := context.Background()
	_, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1"})
	if err != nil || knowledge.calls != 0 {
		t.Fatalf("calls=%d err=%v", knowledge.calls, err)
	}
}

type fakeSummarizer struct {
	calls int
	level types.SensitivityLevel
}

func (f *fakeSummarizer) Summarize(_ context.Context, _ uint64, groupName string, level types.SensitivityLevel, messages []Candidate) (string, error) {
	f.calls++
	f.level = level
	return "## 群聊纪要：" + groupName + "\n- 共整理消息若干条", nil
}

func TestNormalizeMsgIDContentHashDedup(t *testing.T) {
	// 同一条群消息在两次滑动窗口采集中，末尾的顺序号 idx 从 1 漂移为 4，必须命中同一去重键。
	first := Candidate{
		GroupID:     "wr-group-hash",
		MsgID:       "wr-group-hash-2026-12-09 10:00:00-1",
		Sender:      "alice",
		MessageType: MessageText,
		Text:        "注塑压力维持 85MPa，保压时间调整为 12 秒。",
	}
	second := first
	second.MsgID = "wr-group-hash-2026-12-09 10:00:00-4"

	id1 := NormalizeMsgID(first)
	id2 := NormalizeMsgID(second)
	if id1 != id2 {
		t.Fatalf("synthetic msgid drift not deduplicated: id1=%q id2=%q", id1, id2)
	}

	var round int
	svc, store, _ := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		round++
		if round == 1 {
			c := first
			c.GroupID = group
			return []Candidate{c}, nil
		}
		c := second
		c.GroupID = group
		return []Candidate{c}, nil
	}))
	ctx := context.Background()
	n1, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1", Hours: 24})
	if err != nil || n1 != 1 {
		t.Fatalf("round1 n=%d err=%v", n1, err)
	}
	n2, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1", Hours: 24})
	if err != nil || n2 != 0 {
		t.Fatalf("round2 expected dedupe n=0, got n=%d err=%v", n2, err)
	}
	items, _ := store.List(ctx, DefaultTenantID, "", "group-1", 0)
	if len(items) != 1 {
		t.Fatalf("expected 1 deduplicated candidate, got %d", len(items))
	}
}

func TestNoiseMessagesFiltered(t *testing.T) {
	svc, store, _ := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{
			{GroupID: group, MsgID: "n1", MessageType: MessageText, Text: "收到"},
			{GroupID: group, MsgID: "n2", MessageType: MessageText, Text: "OK!"},
			{GroupID: group, MsgID: "n3", MessageType: MessageText, Text: "好的。"},
			{GroupID: group, MsgID: "n4", MessageType: MessageText, Text: "1"},
			{GroupID: group, MsgID: "v1", MessageType: MessageText, Text: "模具温控上限确认调整为 65 度。"},
			{GroupID: group, MsgID: "v2", MessageType: MessageVoice, ASRText: "明天上午九点评审新物料清单。"},
		}, nil
	}))
	n, err := svc.Import(context.Background(), DefaultTenantID, ImportRequest{GroupID: "group-1"})
	if err != nil || n != 2 {
		t.Fatalf("expected 2 non-noise candidates, got n=%d err=%v", n, err)
	}
	items, _ := store.List(context.Background(), DefaultTenantID, "", "group-1", 0)
	if len(items) != 2 {
		t.Fatalf("stored len=%d want 2", len(items))
	}
}

func TestDualModeSummaryAndBothWithGroupConfig(t *testing.T) {
	svc, store, knowledge := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{
			{GroupID: group, MsgID: "s1", Sender: "bob", MessageType: MessageText, Text: "工艺参数变更：烘料温度设定 90 度两小时。"},
			{GroupID: group, MsgID: "s2", Sender: "carol", MessageType: MessageVoice, ASRText: "已复核首件外观，飞边控制在 0.05mm 内。"},
		}, nil
	}))
	sum := &fakeSummarizer{}
	svc.SetSummarizer(sum)
	ctx := context.Background()

	// 1) 配置群策略：summary 模式 + 敏感级 + 自动入库
	if err := store.UpsertGroupConfig(ctx, &GroupConfig{
		ChatID:           "group-summary",
		TenantID:         DefaultTenantID,
		GroupName:        "质量工艺群",
		TargetKBID:       "kb-quality-01",
		CaptureMode:      CaptureModeSummary,
		PublishMode:      PublishModeAuto,
		SensitivityLevel: types.SensitivitySensitive,
		Enabled:          true,
	}); err != nil {
		t.Fatalf("upsert summary config: %v", err)
	}

	n, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-summary", Hours: 6})
	if err != nil || n != 1 {
		t.Fatalf("summary mode import n=%d err=%v", n, err)
	}
	if sum.calls != 1 || sum.level != types.SensitivitySensitive {
		t.Fatalf("summarizer calls=%d level=%s", sum.calls, sum.level)
	}
	if knowledge.calls != 1 || knowledge.kbIDs[0] != "kb-quality-01" {
		t.Fatalf("expected auto-publish summary to kb-quality-01, calls=%d kbs=%v", knowledge.calls, knowledge.kbIDs)
	}
	items, _ := store.List(ctx, DefaultTenantID, "", "group-summary", 0)
	if len(items) != 1 || items[0].RecordKind != RecordKindSummary || items[0].Status != CandidateApproved {
		t.Fatalf("unexpected summary candidate: %+v", items)
	}

	// 2) 配置群策略：both 双模式 + 人工审核（同时产生逐条记录 + 总结记录，均待审不自动发布）
	if err := store.UpsertGroupConfig(ctx, &GroupConfig{
		ChatID:           "group-both",
		TenantID:         DefaultTenantID,
		GroupName:        "项目联调群",
		TargetKBID:       "kb-project-02",
		CaptureMode:      CaptureModeBoth,
		PublishMode:      PublishModeManual,
		SensitivityLevel: types.SensitivityInternal,
		Enabled:          true,
	}); err != nil {
		t.Fatalf("upsert both config: %v", err)
	}
	nBoth, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-both", Hours: 6})
	if err != nil || nBoth != 3 { // 2 条原始消息 + 1 条总结
		t.Fatalf("both mode import n=%d err=%v want 3", nBoth, err)
	}
	bothItems, _ := store.List(ctx, DefaultTenantID, CandidatePending, "group-both", 0)
	var msgCount, sumCount int
	for _, it := range bothItems {
		if it.RecordKind == RecordKindSummary {
			sumCount++
		} else {
			msgCount++
		}
	}
	if msgCount != 2 || sumCount != 1 {
		t.Fatalf("both mode records msg=%d summary=%d want 2,1", msgCount, sumCount)
	}
}

func TestDuplicateApproveRejected(t *testing.T) {
	svc, store, knowledge := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, group string, _ int) ([]Candidate, error) {
		return []Candidate{{GroupID: group, MsgID: "dup-1", MessageType: MessageText, Text: "标准作业指导书已更新至 V3 版本。"}}, nil
	}))
	ctx := context.Background()
	if _, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-1"}); err != nil {
		t.Fatal(err)
	}
	items, _ := store.List(ctx, DefaultTenantID, "", "group-1", 0)
	if _, err := svc.Review(ctx, DefaultTenantID, ReviewRequest{
		CandidateIDs: []string{items[0].ID}, Decision: DecisionApprove, Reviewer: "admin",
	}); err != nil {
		t.Fatalf("first approve failed: %v", err)
	}
	_, err := svc.Review(ctx, DefaultTenantID, ReviewRequest{
		CandidateIDs: []string{items[0].ID}, Decision: DecisionApprove, Reviewer: "admin",
	})
	if !errors.Is(err, ErrAlreadyApproved) || knowledge.calls != 1 {
		t.Fatalf("second approve err=%v calls=%d want ErrAlreadyApproved, 1", err, knowledge.calls)
	}
}
