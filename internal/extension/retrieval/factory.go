package retrieval

import (
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/extension/docreview"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// DecorateKBService is a dig.Decorate function: dig supplies the original
// interfaces.KnowledgeBaseService as the first argument and replaces it with
// the guarded one. Registered at the container wiring point (ADR-006).
//
// A real LifecycleRule (T-23/T-24) replaces the no-op when provided; nil keeps
// the T-15 behavior for builds without doc_lifecycle.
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
