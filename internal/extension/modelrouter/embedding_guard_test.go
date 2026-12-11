package modelrouter

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

type fakeEmbStore struct {
	Store
	kbLevels map[string]types.SensitivityLevel
	kbEmbIDs map[string]string
}

func (f *fakeEmbStore) GetKBLevels(_ context.Context, kbIDs []string) (map[string]types.SensitivityLevel, error) {
	out := make(map[string]types.SensitivityLevel)
	for _, id := range kbIDs {
		if lv, ok := f.kbLevels[id]; ok {
			out[id] = lv
		}
	}
	return out, nil
}

func (f *fakeEmbStore) GetKBEmbeddingModelID(_ context.Context, kbID string) (string, error) {
	return f.kbEmbIDs[kbID], nil
}

func (f *fakeEmbStore) ListKBEmbeddingModelIDs(_ context.Context) (map[string]string, error) {
	return f.kbEmbIDs, nil
}

type fakeEmbModelCatalog struct {
	models map[string]*types.Model
}

func (f *fakeEmbModelCatalog) GetModelByID(_ context.Context, id string) (*types.Model, error) {
	if m, ok := f.models[id]; ok {
		return m, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeEmbModelCatalog) ListModels(_ context.Context) ([]*types.Model, error) {
	out := make([]*types.Model, 0, len(f.models))
	for _, m := range f.models {
		out = append(out, m)
	}
	return out, nil
}

func TestSensitiveKBBlocksCloudEmbeddingAndAllowsLocal(t *testing.T) {
	ctx := context.Background()
	catalog := &fakeEmbModelCatalog{
		models: map[string]*types.Model{
			"emb-cloud": {ID: "emb-cloud", Name: "qwen3.7-text-embedding", Type: types.ModelTypeEmbedding, Source: types.ModelSourceRemote},
			"emb-local": {ID: "emb-local", Name: "bge-m3:latest", Type: types.ModelTypeEmbedding, Source: types.ModelSourceLocal},
		},
	}
	st := &fakeEmbStore{
		kbLevels: map[string]types.SensitivityLevel{
			"kb-internal":   types.SensitivityInternal,
			"kb-sensitive":  types.SensitivitySensitive,
			"kb-restricted": types.SensitivityRestricted,
		},
		kbEmbIDs: map[string]string{
			"kb-internal": "emb-cloud",
			"kb-local-ok": "emb-local",
		},
	}
	r := NewRouter(st, nil)

	// 1. 内部普通知识库允许云端 Embedding
	if err := r.ValidateKBEmbeddingForSensitivity(ctx, catalog, "kb-internal", "emb-cloud"); err != nil {
		t.Fatalf("INTERNAL kb should allow cloud embedding, got err=%v", err)
	}

	// 2. 内部敏感 / 核心机密知识库禁止云端 Embedding
	for _, kbID := range []string{"kb-sensitive", "kb-restricted"} {
		err := r.ValidateKBEmbeddingForSensitivity(ctx, catalog, kbID, "emb-cloud")
		if !errors.Is(err, ErrCloudEmbeddingForbiddenForSensitiveKB) {
			t.Fatalf("%s with cloud embedding: got %v, want ErrCloudEmbeddingForbiddenForSensitiveKB", kbID, err)
		}
		// 使用本地 bge-m3 应放行
		if err := r.ValidateKBEmbeddingForSensitivity(ctx, catalog, kbID, "emb-local"); err != nil {
			t.Fatalf("%s with local embedding should pass, got err=%v", kbID, err)
		}
	}

	// 3. 绑定云端 Embedding 的知识库升级为 SENSITIVE 时必须被拦截
	err := r.ValidateKBUpgradeToLevel(ctx, catalog, "kb-internal", types.SensitivitySensitive)
	if !errors.Is(err, ErrCloudEmbeddingForbiddenForSensitiveKB) {
		t.Fatalf("upgrade cloud-embedding KB to SENSITIVE should fail, got %v", err)
	}

	// 4. 绑定本地 Embedding 的知识库升级为 RESTRICTED 应放行
	if err := r.ValidateKBUpgradeToLevel(ctx, catalog, "kb-local-ok", types.SensitivityRestricted); err != nil {
		t.Fatalf("upgrade local-embedding KB to RESTRICTED should pass, got %v", err)
	}
}
