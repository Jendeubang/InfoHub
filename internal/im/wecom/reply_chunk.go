package wecom

import (
	"context"

	"github.com/Tencent/WeKnora/internal/im"
	"github.com/Tencent/WeKnora/internal/extension/imreply"
)

// sendChunkedReply splits an over-long reply into independent stream bubbles.
// Each call to LongConnClient.SendReply allocates a fresh streamID, so multiple
// calls render as consecutive messages in WeCom (replace semantics do not
// apply across different stream IDs).
func (a *WSAdapter) sendChunkedReply(
	ctx context.Context, incoming *im.IncomingMessage, reply *im.ReplyMessage, limit int,
) error {
	parts := imreply.SplitReply(reply.Content, limit)
	if len(parts) == 1 {
		return a.client.SendReply(ctx, incoming, reply)
	}
	for _, part := range parts {
		clone := *reply
		clone.Content = part
		clone.IsStreaming = false
		clone.IsFinal = true
		if err := a.client.SendReply(ctx, incoming, &clone); err != nil {
			return err
		}
	}
	return nil
}
