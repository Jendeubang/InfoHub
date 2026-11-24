package retrieval

import (
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// DecorateKBService is a dig.Decorate function: dig supplies the original
// interfaces.KnowledgeBaseService as the first argument and replaces it with
// the guarded one. Registered at the container wiring point (ADR-006).
func DecorateKBService(
	inner interfaces.KnowledgeBaseService,
	db *gorm.DB,
	audit interfaces.AuditLogService,
) interfaces.KnowledgeBaseService {
	lookups := NewDBLookups(db)
	scope := NewScopeGuard(lookups, lookups)
	return NewGuardService(inner, scope, audit)
}
