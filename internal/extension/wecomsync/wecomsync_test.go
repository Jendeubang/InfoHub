package wecomsync

import (
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type fakeKnowledge struct {
	interfaces.KnowledgeService
	created []string
	deleted []string
	seq     int
}

func (f *fakeKnowledge) CreateKnowledgeFromFile(
	_ context.Context, _ string, _ *multipart.FileHeader,
	_ map[string]string, _ *bool, customFileName string, _ []string, _ string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	f.seq++
	id := "k-" + string(rune('0'+f.seq))
	f.created = append(f.created, id)
	return &types.Knowledge{ID: id, Title: customFileName}, nil
}

func (f *fakeKnowledge) DeleteKnowledge(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return nil
}

type fakeProvider struct {
	meetings []WorkspaceDocument
	files    []WorkspaceDocument
}

func (f *fakeProvider) FetchMeetings(_ context.Context, _ int) ([]WorkspaceDocument, error) {
	return f.meetings, nil
}

func (f *fakeProvider) FetchWeDriveFiles(_ context.Context, _, _ string, _ int) ([]WorkspaceDocument, error) {
	return f.files, nil
}

func TestMeetingAndWeDriveIdempotentIncrementalSync(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Exec(`CREATE TABLE doc_lifecycle (tenant_id INTEGER, knowledge_id TEXT, sensitivity_level TEXT, owner_dept_id INTEGER, updated_at DATETIME)`).Error

	store := NewStore(db)
	kSvc := &fakeKnowledge{}
	prov := &fakeProvider{
		meetings: []WorkspaceDocument{
			{ExternalID: "mtg-101", Title: "研发周会", FileName: "研发周会.md", Text: "第一版会议纪要"},
		},
		files: []WorkspaceDocument{
			{ExternalID: "wd-201", Title: "质量检验SOP", FileName: "质量检验SOP.md", Text: "微盘文件正文 V1"},
		},
	}
	svc := NewService(store, kSvc, prov)
	ctx := context.Background()

	deptID := int64(42)
	mtgCfg := &SyncConfig{
		TenantID: 10000, Name: "每周研发会议", SourceType: SourceTypeMeeting,
		TargetKBID: "kb-rd", SensitivityLevel: types.SensitivitySensitive,
		OwnerDeptID: &deptID, LookbackHours: 48, SyncIntervalMinutes: 60, Enabled: true,
	}
	if err := store.UpsertConfig(ctx, mtgCfg); err != nil {
		t.Fatal(err)
	}

	// 1. 首次同步创建 1 篇
	res1, err := svc.SyncConfig(ctx, 10000, mtgCfg.ID)
	if err != nil || res1.Created != 1 || res1.Updated != 0 || res1.Skipped != 0 {
		t.Fatalf("first sync = %+v err=%v", res1, err)
	}

	// 2. 内容未变再次同步 -> 幂等跳过
	res2, err := svc.SyncConfig(ctx, 10000, mtgCfg.ID)
	if err != nil || res2.Skipped != 1 || len(kSvc.created) != 1 {
		t.Fatalf("second sync should skip: %+v created=%d err=%v", res2, len(kSvc.created), err)
	}

	// 3. 会议纪要修订后再次同步 -> 新建并删除旧文档
	prov.meetings[0].Text = "第二版补充了行动项的会议纪要"
	res3, err := svc.SyncConfig(ctx, 10000, mtgCfg.ID)
	if err != nil || res3.Updated != 1 || len(kSvc.deleted) != 1 || kSvc.deleted[0] != "k-1" {
		t.Fatalf("third sync should update and delete old doc: %+v deleted=%v err=%v", res3, kSvc.deleted, err)
	}

	// 4. 微盘目录同步
	wdCfg := &SyncConfig{
		TenantID: 10000, Name: "质量部微盘", SourceType: SourceTypeWeDrive,
		TargetKBID: "kb-qa", SensitivityLevel: types.SensitivityRestricted,
		SpaceID: "space-qa", FolderID: "folder-sop", Enabled: true,
	}
	if err := store.UpsertConfig(ctx, wdCfg); err != nil {
		t.Fatal(err)
	}
	resWD, err := svc.SyncConfig(ctx, 10000, wdCfg.ID)
	if err != nil || resWD.Created != 1 {
		t.Fatalf("wedrive sync = %+v err=%v", resWD, err)
	}
}

func TestSidecarProviderAuthAndDecode(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"documents": []map[string]any{
				{"external_id": "m-1", "title": "站会", "file_name": "站会.md", "text": "内容测试"},
			},
		})
	}))
	defer srv.Close()

	p := NewSidecarProvider(srv.URL, "secret-token")
	docs, err := p.FetchMeetings(context.Background(), 24)
	if err != nil || len(docs) != 1 || string(docs[0].Content) != "内容测试" {
		t.Fatalf("sidecar fetch docs=%+v err=%v", docs, err)
	}
	if gotAuth != "Bearer secret-token" {
		t.Fatalf("auth header = %q, want Bearer secret-token", gotAuth)
	}
}
