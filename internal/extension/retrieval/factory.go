package retrieval

import (
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/extension/docreview"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// DecorateKBService 是 dig.Decorate 函数：dig 把原始的
// interfaces.KnowledgeBaseService 作为第一个参数传入，并替换为
// 带守卫的版本。在容器接线处注册（ADR-006）。
// 
// 提供真实 LifecycleRule（T-23/T-24）时替换空实现；nil 则保留
// T-15 行为（适用于没有 doc_lifecycle 的构建）。
func DecorateKBService(
	inner interfaces.KnowledgeBaseService,
	db *gorm.DB,
	audit interfaces.AuditLogService,
	lifecycle *docreview.LifecycleRule,
) interfaces.KnowledgeBaseService {
	lookups := NewDBLookups(db)
	scope := NewScopeGuard(lookups, lookups)
	guard := NewGuardService(inner, scope, audit)
	if lifecycle != nil {
		guard.SetLifecycleRule(lifecycle)
	}
	return guard
}
