package service

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type stubCreateTenantRepo struct {
	interfaces.TenantRepository
	tenant *types.Tenant
	called int
}

func (r *stubCreateTenantRepo) GetTenantByID(_ context.Context, _ uint64) (*types.Tenant, error) {
	r.called++
	return r.tenant, nil
}

func TestResolveTenantInfoForCreation_BackfillsFromRepoWhenBackgroundCtxMissingTenantInfo(t *testing.T) {
	repo := &stubCreateTenantRepo{
		tenant: &types.Tenant{ID: 10000, StorageQuota: 1024 * 1024},
	}
	svc := &knowledgeService{tenantRepo: repo}

	// 模拟后台定时同步协程：仅注入 TenantIDContextKey，未注入 TenantInfoContextKey
	bgCtx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(10000))
	tenantInfo, outCtx, err := svc.resolveTenantInfoForCreation(bgCtx, 10000)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tenantInfo == nil || tenantInfo.ID != 10000 || tenantInfo.StorageQuota != 1024*1024 {
		t.Fatalf("unexpected tenant info: %+v", tenantInfo)
	}
	if repo.called != 1 {
		t.Fatalf("expected tenantRepo.GetTenantByID called once, got %d", repo.called)
	}
	ctxTenant, ok := outCtx.Value(types.TenantInfoContextKey).(*types.Tenant)
	if !ok || ctxTenant == nil || ctxTenant.ID != 10000 {
		t.Fatalf("expected TenantInfoContextKey populated on returned context")
	}
}
