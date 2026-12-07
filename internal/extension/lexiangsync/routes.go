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
}
