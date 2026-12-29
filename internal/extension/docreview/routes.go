package docreview

import "github.com/gin-gonic/gin"

type guards interface {
	Viewer() gin.HandlerFunc
	Admin() gin.HandlerFunc
	Contributor() gin.HandlerFunc
}

// RegisterRoutes 将文档生命周期与文件夹审核接口挂载到 /api/v1/ext/doc。
func RegisterRoutes(r *gin.RouterGroup, h *Handler, g guards) {
	if h == nil {
		return
	}
	// 文件夹规则只读查询与审核队列放开至 Viewer+（普通员工被设为文件夹管理员或授权编辑员后需访问，handler 内严格按身份裁决）
	vgrp := r.Group("/ext/doc", g.Viewer())
	{
		vgrp.GET("/folder-managers", h.ListFolderManagers)
		vgrp.GET("/approvals", h.ListApprovals)
		vgrp.POST("/approvals/batch-decide", h.BatchDecideApprovals)
		vgrp.POST("/approvals/:id/decide", h.DecideApproval)
	}
	grp := r.Group("/ext/doc", g.Contributor())
	{
		grp.GET("/ledger", h.Ledger)
		grp.GET("/folder-owners", h.ListFolderOwners)
		grp.GET("/:knowledge_id", h.Get)
		grp.POST("/:knowledge_id/transition", h.Transition)
	}
	// 文件夹管理员与文档 Owner 规则写操作收归管理员，防止普通协作者篡改/清空审批防线。
	agrp := r.Group("/ext/doc", g.Admin())
	{
		agrp.PUT("/folder-managers", h.UpsertFolderManager)
		agrp.DELETE("/folder-managers", h.DeleteFolderManager)
		agrp.POST("/owners/batch", h.BatchAssignOwner)
		agrp.POST("/owners/by-folder", h.AssignFolderOwner)
		agrp.PUT("/:knowledge_id/owner", h.AssignOwner)
	}
}
