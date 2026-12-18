package lexiangsync

import "github.com/gin-gonic/gin"

// guards is satisfied by router.rbacGuards without importing the router
// package (which would create an import cycle).
type guards interface {
	Admin() gin.HandlerFunc
	Viewer() gin.HandlerFunc
}

// RegisterRoutes mounts /api/v1/sync. Trigger is Admin-only; status is
// Viewer-or-above. API keys are default-denied because no policy is declared
// for these routes, which is the safe behaviour for an outbound sync.
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	grp := r.Group("/sync")
	grp.POST("/trigger", g.Admin(), h.Trigger)
	grp.GET("/status", g.Viewer(), h.Status)
	grp.GET("/mapping", g.Viewer(), h.Mapping)
	grp.GET("/jobs", g.Viewer(), h.Jobs)
	grp.GET("/deadletter", g.Viewer(), h.DeadLetters)
	grp.GET("/blocked", g.Viewer(), h.Blocked)
	// Operator write actions are explicit and Admin-only.
	grp.POST("/mapping", g.Admin(), h.UpsertMapping)
	grp.POST("/deadletter/replay", g.Admin(), h.ReplayDeadLetters)
	grp.POST("/blocked/decide", g.Admin(), h.DecideBlocked)
	// Retry is an explicit operator action: Admin only, never Viewer.
	grp.POST("/retry", g.Admin(), h.Retry)
	// Dual-track KB overview, automatic Lexiang folder provisioning, and remote revocation.
	grp.GET("/kbs", g.Viewer(), h.ListKnowledgeBases)
	grp.POST("/provision-folder", g.Admin(), h.ProvisionFolder)
	grp.POST("/revoke", g.Admin(), h.Revoke)
}
