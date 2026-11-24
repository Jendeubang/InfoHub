package im

// ReplyRendererHook is the optional outbound renderer. Defined in package im
// so both the service and extension layers can reference it without a cycle
// (extension/imreply implements it; container wires it in).
type ReplyRendererHook interface {
	RenderCitations(s string) string
	ChunkLimit() int
}

var globalReplyRenderer ReplyRendererHook

// SetReplyRenderer registers the outbound renderer. Pass nil to restore
// upstream default behavior (citation tags stripped, no splitting).
func SetReplyRenderer(r ReplyRendererHook) {
	globalReplyRenderer = r
}

// GetReplyRenderer returns the registered renderer, or nil.
func GetReplyRenderer() ReplyRendererHook {
	return globalReplyRenderer
}
