package imreply

// ReplyRenderer is the optional capability the IM service calls on outbound
// content. Render must be idempotent and cheap (called on every 300ms flush).
type ReplyRenderer interface {
	RenderCitations(s string) string
	ChunkLimit() int
}

// DefaultRenderer implements ReplyRenderer with the project's conventions.
type DefaultRenderer struct{}

func (DefaultRenderer) RenderCitations(s string) string {
	return NewRenderer().RenderCitations(s)
}

func (DefaultRenderer) ChunkLimit() int { return DefaultChunkBytes }

var _ ReplyRenderer = DefaultRenderer{}
