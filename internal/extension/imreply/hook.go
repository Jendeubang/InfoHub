package imreply

// ReplyRenderer 是 IM 服务在出站内容上调用的可选能力。
// Render 必须幂等且轻量（每 300ms flush 都会调用）。
type ReplyRenderer interface {
	RenderCitations(s string) string
	ChunkLimit() int
}

// DefaultRenderer 按项目约定实现 ReplyRenderer。
type DefaultRenderer struct{}

func (DefaultRenderer) RenderCitations(s string) string {
	return NewRenderer().RenderCitations(s)
}

func (DefaultRenderer) ChunkLimit() int { return DefaultChunkBytes }

var _ ReplyRenderer = DefaultRenderer{}
