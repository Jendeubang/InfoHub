package glossary

import (
	"context"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestTenantGlossaryStore_CRUDAndBoostIsolation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	store := NewStore(db)
	ctx := context.Background()

	// Add tenant 1001 custom term.
	rec, err := store.Upsert(ctx, 1001, "", "报销标准", []string{"差旅上限", "住酒店额度"})
	if err != nil {
		t.Fatalf("upsert term: %v", err)
	}
	if rec.Builtin || rec.Canonical != "报销标准" || len(rec.Aliases) != 2 {
		t.Fatalf("unexpected term record: %+v", rec)
	}

	// Upserting same canonical term overrides idempotently.
	rec2, err := store.Upsert(ctx, 1001, "", "报销标准", []string{"差旅上限", "住宿补贴", "报销标准"})
	if err != nil {
		t.Fatalf("upsert override: %v", err)
	}
	if rec2.ID != rec.ID || len(rec2.Aliases) != 2 {
		t.Fatalf("expected idempotent override without canonical self-alias, got %+v", rec2)
	}

	exp := NewTenantExpander(store)
	ctx1001 := context.WithValue(ctx, types.TenantIDContextKey, uint64(1001))
	ctx2002 := context.WithValue(ctx, types.TenantIDContextKey, uint64(2002))

	boosted1 := exp.BoostKeywordsContext(ctx1001, "差旅上限是多少")
	if !strings.Contains(boosted1, "报销标准") || !strings.Contains(boosted1, "住宿补贴") {
		t.Fatalf("expected tenant 1001 synonym expansion, got %q", boosted1)
	}

	// Tenant 2002 must NOT see tenant 1001's custom term.
	boosted2 := exp.BoostKeywordsContext(ctx2002, "差旅上限是多少")
	if strings.Contains(boosted2, "报销标准") {
		t.Fatalf("expected tenant isolation, tenant 2002 got %q", boosted2)
	}

	// Built-in dictionary works for all tenants.
	builtinBoost := exp.BoostKeywordsContext(ctx2002, "老板看板在哪看")
	if !strings.Contains(builtinBoost, "经营驾驶舱") {
		t.Fatalf("expected built-in dictionary expansion, got %q", builtinBoost)
	}

	// Delete removes custom term and invalidates cache.
	if err := store.Delete(ctx, 1001, rec.ID); err != nil {
		t.Fatalf("delete term: %v", err)
	}
	boostedAfter := exp.BoostKeywordsContext(ctx1001, "差旅上限是多少")
	if strings.Contains(boostedAfter, "报销标准") {
		t.Fatalf("expected cache invalidated after delete, got %q", boostedAfter)
	}
}

func TestExtractSynonymTokens_NoDuplicatesOrExistingTerms(t *testing.T) {
	extra := ExtractSynonymTokens("经营驾驶舱和老板看板", DefaultDictionary, 8)
	for _, tok := range extra {
		if tok == "经营驾驶舱" || tok == "老板看板" {
			t.Fatalf("expected existing query terms excluded from boost tokens, got %v", extra)
		}
	}
	if len(extra) == 0 {
		t.Fatalf("expected non-empty synonym tokens for 经营驾驶舱")
	}
}

func TestTenantGlossaryStore_DeleteBuiltinTermTenantIsolatedAndReEnable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	store := NewStore(db)
	exp := NewTenantExpander(store)
	ctx := context.Background()
	ctx1001 := context.WithValue(ctx, types.TenantIDContextKey, uint64(1001))
	ctx2002 := context.WithValue(ctx, types.TenantIDContextKey, uint64(2002))

	// 1. 租户 1001 删除 builtin-1（飞边）
	if err := store.Delete(ctx, 1001, "builtin-1"); err != nil {
		t.Fatalf("delete builtin-1: %v", err)
	}
	eff1001, err := store.ListEffective(ctx, 1001)
	if err != nil {
		t.Fatalf("list effective 1001: %v", err)
	}
	for _, item := range eff1001 {
		if item.Canonical == "飞边" {
			t.Fatalf("expected 飞边 removed for tenant 1001, still found: %+v", item)
		}
	}
	if boosted := exp.BoostKeywordsContext(ctx1001, "毛刺怎么处理"); strings.Contains(boosted, "飞边") {
		t.Fatalf("expected 飞边 suppressed in search boost for tenant 1001, got %q", boosted)
	}

	// 2. 租户 2002 不受影响
	eff2002, err := store.ListEffective(ctx, 2002)
	if err != nil {
		t.Fatalf("list effective 2002: %v", err)
	}
	found2002 := false
	for _, item := range eff2002 {
		if item.Canonical == "飞边" && item.Builtin {
			found2002 = true
		}
	}
	if !found2002 {
		t.Fatalf("expected 飞边 untouched for tenant 2002")
	}

	// 3. 覆盖 builtin-2（点检）后再删除自定义行，不应复活内置点检
	ov, err := store.Upsert(ctx, 1001, "", "点检", []string{"开机检查"})
	if err != nil {
		t.Fatalf("override builtin-2: %v", err)
	}
	if err := store.Delete(ctx, 1001, ov.ID); err != nil {
		t.Fatalf("delete overridden builtin-2: %v", err)
	}
	eff1001After, err := store.ListEffective(ctx, 1001)
	if err != nil {
		t.Fatalf("list effective after override delete: %v", err)
	}
	for _, item := range eff1001After {
		if item.Canonical == "点检" {
			t.Fatalf("expected overridden 点检 suppressed after delete, still found: %+v", item)
		}
	}

	// 4. 重新新增同名「飞边」自动恢复生效
	if _, err := store.Upsert(ctx, 1001, "", "飞边", []string{"毛刺", "溢胶"}); err != nil {
		t.Fatalf("re-enable 飞边: %v", err)
	}
	effRe, err := store.ListEffective(ctx, 1001)
	if err != nil {
		t.Fatalf("list effective after re-enable: %v", err)
	}
	foundRe := false
	for _, item := range effRe {
		if item.Canonical == "飞边" && !item.Builtin {
			foundRe = true
		}
	}
	if !foundRe {
		t.Fatalf("expected 飞边 restored after re-upsert")
	}
	if boosted := exp.BoostKeywordsContext(ctx2002, "毛刺怎么处理"); !strings.Contains(boosted, "飞边") {
		t.Fatalf("expected tenant 2002 still expands 飞边, got %q", boosted)
	}
}
