package im

// ReplyRendererHook 是可选的出站渲染器。定义在 im 包，
// 使 service 与 extension 层都能引用而不产生循环依赖
// （extension/imreply 实现它；container 负责接线）。
type ReplyRendererHook interface {
	RenderCitations(s string) string
	ChunkLimit() int
}

var globalReplyRenderer ReplyRendererHook

// SetReplyRenderer 注册出站渲染器。传 nil 恢复上游默认行为
// （删除引用标签、不分片）。
func SetReplyRenderer(r ReplyRendererHook) {
	globalReplyRenderer = r
}

// GetReplyRenderer 返回已注册的渲染器，或 nil。
func GetReplyRenderer() ReplyRendererHook {
	return globalReplyRenderer
}
