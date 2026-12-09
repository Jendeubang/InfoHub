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
