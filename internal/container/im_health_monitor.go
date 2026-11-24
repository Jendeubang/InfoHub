package container

import (
	"context"

	imPkg "github.com/Tencent/WeKnora/internal/im"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// startIMConnectionMonitor wires the T-04 connection health monitor.
// Additive: one Invoke at the container registration point.
func startIMConnectionMonitor(svc *imPkg.Service, audit interfaces.AuditLogService, cleaner interfaces.ResourceCleaner) {
	ctx := context.Background()
	monitor := imPkg.NewConnectionMonitor(svc, audit)
	monitor.Start(ctx)
	cleaner.RegisterWithName("IMConnectionMonitor", func() error {
		monitor.Stop(ctx)
		logger.Infof(ctx, "[IMHealth] monitor stopped")
		return nil
	})
}
