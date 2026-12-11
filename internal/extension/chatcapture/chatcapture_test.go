package chatcapture

import (
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type fakeKnowledge struct {
	interfaces.KnowledgeService
	mu        sync.Mutex
	calls     int
	kbIDs     []string
	fileNames []string
	liveDocs  map[string]string
	deleted   []string
}

func (f *fakeKnowledge) CreateKnowledgeFromFile(_ context.Context, kbID string, _ *multipart.FileHeader,
	_ map[string]string, _ *bool, customFileName string, _ []string, _ string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	id := fmt.Sprintf("knowledge-test-%d", f.calls)
	f.kbIDs = append(f.kbIDs, kbID)
	f.fileNames = append(f.fileNames, customFileName)
	if f.liveDocs == nil {
		f.liveDocs = make(map[string]string)
	}
	f.liveDocs[id] = customFileName
	return &types.Knowledge{ID: id}, nil
}

func (f *fakeKnowledge) DeleteKnowledge(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, id)
	delete(f.liveDocs, id)
	return nil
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
	calls       int
	periodCalls int
	level       types.SensitivityLevel
}

func (f *fakeSummarizer) Summarize(_ context.Context, _ uint64, groupName string, level types.SensitivityLevel, messages []Candidate) (string, error) {
	f.calls++
	f.level = level
	return fmt.Sprintf("## 群聊纪要：%s\n- 共整理消息 %d 条", groupName, len(messages)), nil
}

func (f *fakeSummarizer) SummarizePeriod(
	_ context.Context, _ uint64, groupName, periodType, periodLabel string, level types.SensitivityLevel, children []PeriodArchive,
) (string, error) {
	f.periodCalls++
	f.level = level
	return fmt.Sprintf("## %s 周期总结（%s · %s）\n- 合并 %d 份日报", groupName, periodType, periodLabel, len(children)), nil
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
	if err != nil || n != 3 { // 1 日报 + 1 周报 + 1 月报
		t.Fatalf("summary auto rollup import n=%d err=%v want 3", n, err)
	}
	if sum.calls != 1 || sum.periodCalls != 2 || sum.level != types.SensitivitySensitive {
		t.Fatalf("summarizer calls=%d periodCalls=%d level=%s", sum.calls, sum.periodCalls, sum.level)
	}
	if knowledge.calls != 3 || knowledge.kbIDs[0] != "kb-quality-01" {
		t.Fatalf("expected 3 hierarchical archive docs to kb-quality-01, calls=%d kbs=%v", knowledge.calls, knowledge.kbIDs)
	}
	// 免审核模式下待审队列应为空
	pending, _ := store.List(ctx, DefaultTenantID, CandidatePending, "group-summary", 0)
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending candidates in auto rollup mode, got %d", len(pending))
	}
	archives, err := store.ListPeriodArchives(ctx, DefaultTenantID, "group-summary", "", 10)
	if err != nil || len(archives) != 3 {
		t.Fatalf("expected 3 period archives (daily/weekly/monthly), got %d err=%v", len(archives), err)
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

func TestHierarchicalRollupIdempotencyAndInPlaceReplacement(t *testing.T) {
	loc := archiveLocation()
	day1Morning := time.Date(2026, 12, 8, 9, 30, 0, 0, loc)    // 2026-W50 周二
	day1Afternoon := time.Date(2026, 12, 8, 15, 10, 0, 0, loc) // 同一天下午
	day2Morning := time.Date(2026, 12, 9, 10, 0, 0, 0, loc)    // 2026-W50 周三（同周同月）

	var batch []Candidate
	svc, store, knowledge := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, _ string, _ int) ([]Candidate, error) {
		return batch, nil
	}))
	sum := &fakeSummarizer{}
	svc.SetSummarizer(sum)
	ctx := context.Background()

	if err := store.UpsertGroupConfig(ctx, &GroupConfig{
		ChatID:           "wrlcnbRQAA-demo",
		TenantID:         DefaultTenantID,
		GroupName:        "邦邦技术有限公司",
		TargetKBID:       "kb-bangbang",
		CaptureMode:      CaptureModeSummary,
		PublishMode:      PublishModeAuto,
		SensitivityLevel: types.SensitivityInternal,
		Enabled:          true,
	}); err != nil {
		t.Fatalf("upsert group config: %v", err)
	}

	// Round 1: Day 1 上午新增 1 条消息 -> 生成 1 日报 + 1 周报 + 1 月报
	batch = []Candidate{
		{GroupID: "wrlcnbRQAA-demo", MsgID: "d1-m1", Sender: "张三", MessageType: MessageText, Text: "企微知识中台第一期已完成混合部署验收。", CreatedAt: day1Morning},
	}
	n1, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "wrlcnbRQAA-demo", Hours: 24})
	if err != nil || n1 != 3 {
		t.Fatalf("round1 n=%d err=%v want 3", n1, err)
	}
	if len(knowledge.liveDocs) != 3 || len(knowledge.deleted) != 0 {
		t.Fatalf("round1 live=%d deleted=%d want 3,0", len(knowledge.liveDocs), len(knowledge.deleted))
	}
	var hasDailyTitle, hasWeeklyTitle, hasMonthlyTitle bool
	for _, fn := range knowledge.liveDocs {
		if strings.Contains(fn, "【群聊日报】邦邦技术有限公司-2026-12-08") {
			hasDailyTitle = true
		}
		if strings.Contains(fn, "【群聊周报】邦邦技术有限公司-2026年第50周(12.07~12.13)") {
			hasWeeklyTitle = true
		}
		if strings.Contains(fn, "【群聊月报】邦邦技术有限公司-2026年12月") {
			hasMonthlyTitle = true
		}
	}
	if !hasDailyTitle || !hasWeeklyTitle || !hasMonthlyTitle {
		t.Fatalf("unexpected archive filenames: %+v", knowledge.liveDocs)
	}

	// Round 2: 重复拉取同一批消息 -> 100% 哈希幂等跳过（0 新文档、0 删除、0 新增 LLM 调用）
	prevCalls, prevSum := knowledge.calls, sum.calls
	n2, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "wrlcnbRQAA-demo", Hours: 24})
	if err != nil || n2 != 0 {
		t.Fatalf("round2 idempotent n=%d err=%v want 0", n2, err)
	}
	if knowledge.calls != prevCalls || sum.calls != prevSum || len(knowledge.deleted) != 0 {
		t.Fatalf("round2 should skip completely: kbCalls=%d->%d sumCalls=%d->%d deleted=%d",
			prevCalls, knowledge.calls, prevSum, sum.calls, len(knowledge.deleted))
	}

	// Round 3: Day 1 下午新增 1 条语音转写 -> 同天日报/本周周报/本月月报原位替换更新，旧 3 份文档被自动删除，KB 仍严格只有 3 份活文档
	batch = append(batch, Candidate{
		GroupID: "wrlcnbRQAA-demo", MsgID: "d1-v2", Sender: "李四", MessageType: MessageVoice,
		ASRText: "下周一上午十点安排全体部门培训知识库检索用法。", CreatedAt: day1Afternoon,
	})
	n3, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "wrlcnbRQAA-demo", Hours: 24})
	if err != nil || n3 != 3 {
		t.Fatalf("round3 in-place replace n=%d err=%v want 3", n3, err)
	}
	if len(knowledge.liveDocs) != 3 || len(knowledge.deleted) != 3 {
		t.Fatalf("round3 live=%d deleted=%d want 3,3 (zero fragments)", len(knowledge.liveDocs), len(knowledge.deleted))
	}

	// Round 4: Day 2（同周同月）新增消息 -> 新增 Day 2 日报，并覆盖更新本周周报与本月月报，KB 严格为 4 份活文档（2日报+1周报+1月报）
	batch = []Candidate{
		{GroupID: "wrlcnbRQAA-demo", MsgID: "d2-m1", Sender: "王五", MessageType: MessageText, Text: "生产环境 Whisper ASR 容器已上线，语音转写耗时小于 2 秒。", CreatedAt: day2Morning},
	}
	n4, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "wrlcnbRQAA-demo", Hours: 24})
	if err != nil || n4 != 3 { // 1 新日报 + 1 更新周报 + 1 更新月报
		t.Fatalf("round4 day2 rollup n=%d err=%v want 3", n4, err)
	}
	if len(knowledge.liveDocs) != 4 || len(knowledge.deleted) != 5 { // 旧周报+旧月报再删 2 份
		t.Fatalf("round4 live=%d deleted=%d want 4,5", len(knowledge.liveDocs), len(knowledge.deleted))
	}
	weeklyArchive, err := store.GetPeriodArchive(ctx, DefaultTenantID, "wrlcnbRQAA-demo", PeriodWeekly, "2026-W50")
	if err != nil || weeklyArchive == nil || weeklyArchive.SourceCount != 3 {
		t.Fatalf("expected weekly archive source_count=3, got %+v err=%v", weeklyArchive, err)
	}
}

func TestRollupHandlesDelayedVoiceASRBackfill(t *testing.T) {
	loc := archiveLocation()
	ts := time.Date(2026, 12, 10, 11, 0, 0, 0, loc)
	var asrText string

	svc, store, knowledge := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, _ string, _ int) ([]Candidate, error) {
		return []Candidate{
			{GroupID: "group-asr", MsgID: "voice-delay-1", Sender: "赵六", MessageType: MessageVoice, ASRText: asrText, CreatedAt: ts},
		}, nil
	}))
	ctx := context.Background()
	_ = store.UpsertGroupConfig(ctx, &GroupConfig{
		ChatID: "group-asr", TenantID: DefaultTenantID, GroupName: "语音测试群", TargetKBID: "kb-asr",
		CaptureMode: CaptureModeSummary, PublishMode: PublishModeAuto, SensitivityLevel: types.SensitivitySensitive, Enabled: true,
	})

	// Round 1: 语音尚未完成转写 -> 暂不生成空归档
	n1, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-asr", Hours: 24})
	if err != nil || n1 != 0 || len(knowledge.liveDocs) != 0 {
		t.Fatalf("round1 pending voice n=%d live=%d err=%v", n1, len(knowledge.liveDocs), err)
	}

	// Round 2: ASR 转写文本回填 -> 自动翻转为已归档并触发日/周/月分层归档
	asrText = "研发例会决定本周五冻结发布分支并做全量回归。"
	n2, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-asr", Hours: 24})
	if err != nil || n2 != 3 || len(knowledge.liveDocs) != 3 {
		t.Fatalf("round2 backfilled voice n=%d live=%d err=%v", n2, len(knowledge.liveDocs), err)
	}
	pending, _ := store.List(ctx, DefaultTenantID, CandidatePending, "group-asr", 0)
	if len(pending) != 0 {
		t.Fatalf("expected 0 pending after ASR backfill, got %d", len(pending))
	}
}

func TestParseBridgeSendTimeFormats(t *testing.T) {
	loc := archiveLocation()
	cases := []struct {
		name string
		raw  any
		want string
	}{
		{"unix_sec_float", float64(1765260184), time.Unix(1765260184, 0).In(loc).Format("2006-01-02 15:04:05")},
		{"unix_ms_str", "1765260184000", time.Unix(1765260184, 0).In(loc).Format("2006-01-02 15:04:05")},
		{"cn_local_str", "2026-12-09 14:03:04", "2026-12-09 14:03:04"},
		{"rfc3339_utc", "2026-12-09T06:03:04Z", "2026-12-09 14:03:04"},
	}
	for _, tc := range cases {
		got, ok := parseBridgeSendTime(tc.raw)
		if !ok {
			t.Fatalf("%s: expected ok=true", tc.name)
		}
		if gotStr := got.In(loc).Format("2006-01-02 15:04:05"); gotStr != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, gotStr, tc.want)
		}
	}
}

func TestRollupSelfHealsFailedArchiveDocument(t *testing.T) {
	loc := archiveLocation()
	ts := time.Date(2026, 12, 9, 14, 0, 0, 0, loc)
	svc, store, knowledge := newTestService(t, sourceFunc(func(_ context.Context, _ uint64, _ string, _ int) ([]Candidate, error) {
		return []Candidate{
			{GroupID: "group-heal", MsgID: "m-1", Sender: "张三", MessageType: MessageText, Text: "重要公告：本周五升级产线质检模板。", CreatedAt: ts},
		}, nil
	}))
	if err := store.db.Exec(`CREATE TABLE knowledges (
		id TEXT PRIMARY KEY,
		tenant_id INTEGER,
		parse_status TEXT,
		error_message TEXT,
		updated_at DATETIME,
		deleted_at DATETIME
	)`).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	gcfg := &GroupConfig{
		ChatID: "group-heal", TenantID: DefaultTenantID, GroupName: "自愈测试群", TargetKBID: "kb-heal",
		CaptureMode: CaptureModeSummary, PublishMode: PublishModeAuto, SensitivityLevel: types.SensitivityInternal, Enabled: true,
	}
	_ = store.UpsertGroupConfig(ctx, gcfg)

	if _, err := svc.Import(ctx, DefaultTenantID, ImportRequest{GroupID: "group-heal", Hours: 24}); err != nil {
		t.Fatal(err)
	}
	archives, err := store.ListPeriodArchives(ctx, DefaultTenantID, "group-heal", PeriodDaily, 10)
	if err != nil || len(archives) != 1 {
		t.Fatalf("expected 1 daily archive, got %d err=%v", len(archives), err)
	}
	oldDailyID := archives[0].KnowledgeID

	// 标记日报对应文档解析失败（超过 15 分钟冷却期），其余周/月报正常完成
	allArch, _ := store.ListPeriodArchives(ctx, DefaultTenantID, "group-heal", "", 10)
	for _, a := range allArch {
		st, errMsg := "completed", ""
		updAt := time.Now().UTC()
		if a.KnowledgeID == oldDailyID {
			st, errMsg = "failed", "dashscope EOF"
			updAt = time.Now().UTC().Add(-20 * time.Minute)
		}
		_ = store.db.Exec(
			`INSERT INTO knowledges (id, tenant_id, parse_status, error_message, updated_at) VALUES (?, ?, ?, ?, ?)`,
			a.KnowledgeID, DefaultTenantID, st, errMsg, updAt,
		).Error
	}

	// ListPeriodArchives 应透出实时 parse_status
	checked, _ := store.ListPeriodArchives(ctx, DefaultTenantID, "group-heal", PeriodDaily, 10)
	if len(checked) != 1 || checked[0].ParseStatus != "failed" || checked[0].ParseError != "dashscope EOF" {
		t.Fatalf("expected failed parse status populated, got %+v", checked)
	}

	// 再次 Rollup：内容哈希未变，但日报已失败且过冷却期 -> 仅重建日报并删除旧失败文档，周/月报跳过
	res, err := svc.RollupGroupArchives(ctx, DefaultTenantID, gcfg, ts.Add(-time.Hour))
	if err != nil || res.DailyUpdated != 1 || res.WeeklyUpdated != 0 || res.MonthlyUpdated != 0 {
		t.Fatalf("expected only daily self-healed, got %+v err=%v", res, err)
	}
	if _, stillLive := knowledge.liveDocs[oldDailyID]; stillLive {
		t.Fatalf("expected failed daily knowledge %s to be deleted after self-heal", oldDailyID)
	}
}
