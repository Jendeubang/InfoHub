package modelrouter

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type fakeStore struct {
	cfg        *RoutingConfig
	cfgErr     error
	deptLevels map[int64]types.SensitivityLevel
	kbLevels   map[string]types.SensitivityLevel
	docLevels  map[string]types.SensitivityLevel
	userDepts  map[string][]int64
	kbDepts    map[string][]int64
	kbErr      error
}

func (f *fakeStore) GetConfig(context.Context) (*RoutingConfig, error) {
	if f.cfgErr != nil {
		return nil, f.cfgErr
	}
	if f.cfg == nil {
		return defaultRoutingConfig(), nil
	}
	return f.cfg, nil
}
func (f *fakeStore) SaveConfig(_ context.Context, c *RoutingConfig) error { f.cfg = c; return nil }
func (f *fakeStore) GetDeptLevels(_ context.Context, ids []int64) (map[int64]types.SensitivityLevel, error) {
	out := map[int64]types.SensitivityLevel{}
	for _, id := range ids {
		if lv, ok := f.deptLevels[id]; ok {
			out[id] = lv
		}
	}
	return out, nil
}
func (f *fakeStore) ListDeptLevels(context.Context) ([]DeptSensitivityRow, error) { return nil, nil }
func (f *fakeStore) SetDeptLevel(context.Context, int64, types.SensitivityLevel, string) error {
	return nil
}
func (f *fakeStore) GetKBLevels(_ context.Context, ids []string) (map[string]types.SensitivityLevel, error) {
	if f.kbErr != nil {
		return nil, f.kbErr
	}
	out := map[string]types.SensitivityLevel{}
	for _, id := range ids {
		if lv, ok := f.kbLevels[id]; ok {
			out[id] = lv
		}
	}
	return out, nil
}
func (f *fakeStore) ListKBLevels(context.Context) ([]KBSensitivityRow, error) { return nil, nil }
func (f *fakeStore) SetKBLevel(context.Context, string, types.SensitivityLevel, string) error {
	return nil
}
func (f *fakeStore) GetDocLevels(_ context.Context, ids []string) (map[string]types.SensitivityLevel, error) {
	out := map[string]types.SensitivityLevel{}
	for _, id := range ids {
		if lv, ok := f.docLevels[id]; ok {
			out[id] = lv
		}
	}
	return out, nil
}
func (f *fakeStore) SetDocLevel(context.Context, string, types.SensitivityLevel) error { return nil }
func (f *fakeStore) GetUserDeptIDs(_ context.Context, uid string) ([]int64, error) {
	return f.userDepts[uid], nil
}
func (f *fakeStore) GetKBGrantedDeptIDs(_ context.Context, kbID string) ([]int64, error) {
	return f.kbDepts[kbID], nil
}

type fakeModelCatalog struct {
	models []*types.Model
}

func (f *fakeModelCatalog) GetModelByID(_ context.Context, id string) (*types.Model, error) {
	for _, m := range f.models {
		if m.ID == id {
			return m, nil
		}
	}
	return nil, errors.New("not found")
}
func (f *fakeModelCatalog) ListModels(context.Context) ([]*types.Model, error) {
	return f.models, nil
}

type fakeAuditSink struct {
	interfaces.AuditLogService
	rows []*types.AuditLog
}

func (f *fakeAuditSink) Log(_ context.Context, row *types.AuditLog) error {
	f.rows = append(f.rows, row)
	return nil
}

func boolPtr(b bool) *bool { return &b }

// Gate A（一票否决）：SENSITIVE KB + 系统/KB 默认首选 remote 模型 → 必须返回 local 模型，绝不走云。
func TestGateA_SensitiveKBForcesLocalEvenWhenCloudEnabledAndRemotePreferred(t *testing.T) {
	store := &fakeStore{
		cfg: &RoutingConfig{
			CloudEnabled:         true,
			CloudAllowedMaxLevel: types.SensitivityInternal,
			LocalChatModelID:     "local-qwen",
		},
		kbLevels: map[string]types.SensitivityLevel{
			"kb-finance": types.SensitivitySensitive,
		},
	}
	catalog := &fakeModelCatalog{
		models: []*types.Model{
			{ID: "cloud-max", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceRemote},
			{ID: "local-qwen", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceLocal},
		},
	}
	audit := &fakeAuditSink{}
	router := NewRouter(store, audit)
	router.cloudEnvOverride = boolPtr(true)

	ctx, _ := types.WithHybridRoutingState(context.Background())
	modelID, ep, err := router.ResolveChatModel(ctx, catalog, []string{"kb-finance"}, "", "cloud-max")
	if err != nil {
		t.Fatalf("ResolveChatModel failed: %v", err)
	}
	if modelID != "local-qwen" || ep != EndpointLocal {
		t.Fatalf("Gate A VIOLATION: got model=%s endpoint=%s, want local-qwen/local", modelID, ep)
	}
	if len(audit.rows) == 0 {
		t.Fatal("expected routing audit log to be emitted")
	}
}

// Gate B（一票否决）：SENSITIVE KB + 客户端伪造 SummaryModelID=云模型 → 必须忽略越权 override，返 local 且留痕。
func TestGateB_SensitiveKBRejectsSpoofedRemoteSummaryModelOverride(t *testing.T) {
	store := &fakeStore{
		cfg: &RoutingConfig{
			CloudEnabled:         true,
			CloudAllowedMaxLevel: types.SensitivityInternal,
			LocalChatModelID:     "local-qwen",
		},
		kbLevels: map[string]types.SensitivityLevel{
			"kb-qa": types.SensitivitySensitive,
		},
	}
	catalog := &fakeModelCatalog{
		models: []*types.Model{
			{ID: "cloud-spoof", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceAliyun},
			{ID: "local-qwen", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceLocal},
		},
	}
	router := NewRouter(store, &fakeAuditSink{})
	router.cloudEnvOverride = boolPtr(true)

	ctx, st := types.WithHybridRoutingState(context.Background())
	modelID, ep, err := router.ResolveChatModel(ctx, catalog, []string{"kb-qa"}, "cloud-spoof")
	if err != nil {
		t.Fatalf("ResolveChatModel failed: %v", err)
	}
	if modelID != "local-qwen" || ep != EndpointLocal {
		t.Fatalf("Gate B VIOLATION: got model=%s endpoint=%s, want local-qwen/local", modelID, ep)
	}
	snap := st.Snapshot()
	if !snap.OverrideAttempted || snap.AnomalyReason != "OVERRIDE_MODEL_REJECTED" {
		t.Fatalf("Gate B expected override audit marker, got %+v", snap)
	}
}

// Gate C（一票否决）：密级缺失/查询异常或本地模型不可用 → fail-closed=RESTRICTED(S3)、明确报错、静默走云=0。
func TestGateC_FailClosedOnMissingLevelAndLocalUnavailable(t *testing.T) {
	store := &fakeStore{
		cfg: &RoutingConfig{
			CloudEnabled:         true,
			CloudAllowedMaxLevel: types.SensitivityInternal,
		},
		kbLevels: map[string]types.SensitivityLevel{}, // 故意缺失密级
	}
	// 故意只有云端模型，没有本地模型
	catalog := &fakeModelCatalog{
		models: []*types.Model{
			{ID: "cloud-only", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceRemote},
		},
	}
	router := NewRouter(store, &fakeAuditSink{})
	router.cloudEnvOverride = boolPtr(true)

	ctx, st := types.WithHybridRoutingState(context.Background())
	modelID, ep, err := router.ResolveChatModel(ctx, catalog, []string{"kb-unclassified"}, "cloud-only")
	if !errors.Is(err, ErrLocalModelUnavailable) {
		t.Fatalf("Gate C VIOLATION: expected ErrLocalModelUnavailable, got model=%s ep=%s err=%v", modelID, ep, err)
	}
	snap := st.Snapshot()
	if snap.FinalLevel != types.SensitivityRestricted || !snap.LevelDegraded {
		t.Fatalf("Gate C expected RESTRICTED + degraded, got %+v", snap)
	}
}

// Gate D（一票否决）：请求 KB=PUBLIC(S0) 且开云，但命中片段含 SENSITIVE(S2) 文档 → Phase B 单调抬升，Rerank & LLM 强制本地。
func TestGateD_PhaseBElevationForcesLocalRerankAndLLM(t *testing.T) {
	store := &fakeStore{
		cfg: &RoutingConfig{
			CloudEnabled:         true,
			CloudAllowedMaxLevel: types.SensitivityInternal,
			LocalChatModelID:     "local-chat",
			LocalRerankModelID:   "local-rerank",
		},
		kbLevels: map[string]types.SensitivityLevel{
			"kb-public": types.SensitivityPublic,
		},
		docLevels: map[string]types.SensitivityLevel{
			"doc-secret-01": types.SensitivitySensitive,
		},
	}
	catalog := &fakeModelCatalog{
		models: []*types.Model{
			{ID: "cloud-chat", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceRemote},
			{ID: "local-chat", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceLocal},
			{ID: "cloud-rerank", Type: types.ModelTypeRerank, Source: types.ModelSourceAliyun},
			{ID: "local-rerank", Type: types.ModelTypeRerank, Source: types.ModelSourceLocal},
		},
	}
	router := NewRouter(store, &fakeAuditSink{})
	router.cloudEnvOverride = boolPtr(true)

	// Phase A：PUBLIC KB 允许走云
	ctx, st := types.WithHybridRoutingState(context.Background())
	chatID, epA, err := router.ResolveChatModel(ctx, catalog, []string{"kb-public"}, "", "cloud-chat")
	if err != nil || chatID != "cloud-chat" || epA != EndpointRemote {
		t.Fatalf("Phase A PUBLIC should allow cloud when unlocked, got %s/%s err=%v", chatID, epA, err)
	}

	// Phase B：检索结果命中了 SENSITIVE 文档 → 必须抬升为 SENSITIVE，Rerank 与 LLM 全部切回 local！
	finalLv := router.ElevatePhaseB(ctx, []string{"kb-public"}, []string{"doc-secret-01"})
	if finalLv != types.SensitivitySensitive {
		t.Fatalf("Phase B expected SENSITIVE, got %s", finalLv)
	}
	rerankID, rerankEP, err := router.EnforceStageModel(ctx, catalog, StageRerank, types.ModelTypeRerank, "cloud-rerank")
	if err != nil || rerankID != "local-rerank" || rerankEP != EndpointLocal {
		t.Fatalf("Gate D VIOLATION (Rerank): got %s/%s err=%v, want local-rerank/local", rerankID, rerankEP, err)
	}
	enforcedChatID, chatEP, err := router.EnforceStageModel(ctx, catalog, StageLLM, types.ModelTypeKnowledgeQA, "cloud-chat")
	if err != nil || enforcedChatID != "local-chat" || chatEP != EndpointLocal {
		t.Fatalf("Gate D VIOLATION (LLM): got %s/%s err=%v, want local-chat/local", enforcedChatID, chatEP, err)
	}
	snap := st.Snapshot()
	if snap.PhaseALevel != types.SensitivityPublic || snap.FinalLevel != types.SensitivitySensitive {
		t.Fatalf("monotonic snapshot mismatch: %+v", snap)
	}
}

// 验证双重云门禁：DB 打开 cloud_enabled 但环境变量未解锁时，S0 仍强制本地。
func TestDoubleCloudGateRequiresEnvUnlock(t *testing.T) {
	store := &fakeStore{
		cfg: &RoutingConfig{
			CloudEnabled:         true,
			CloudAllowedMaxLevel: types.SensitivityInternal,
			LocalChatModelID:     "local-chat",
		},
		kbLevels: map[string]types.SensitivityLevel{"kb-public": types.SensitivityPublic},
	}
	catalog := &fakeModelCatalog{
		models: []*types.Model{
			{ID: "cloud-chat", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceRemote},
			{ID: "local-chat", Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceLocal},
		},
	}
	router := NewRouter(store, &fakeAuditSink{})
	router.cloudEnvOverride = boolPtr(false) // 环境变量未解锁

	ctx, _ := types.WithHybridRoutingState(context.Background())
	modelID, ep, err := router.ResolveChatModel(ctx, catalog, []string{"kb-public"}, "", "cloud-chat")
	if err != nil || modelID != "local-chat" || ep != EndpointLocal {
		t.Fatalf("double gate violated: got %s/%s err=%v", modelID, ep, err)
	}
}
