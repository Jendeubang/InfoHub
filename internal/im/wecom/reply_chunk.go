package wecom

import (
	"context"

	"github.com/Tencent/WeKnora/internal/im"
	"github.com/Tencent/WeKnora/internal/extension/imreply"
)

// sendChunkedReply 把超长回复拆成多个独立 stream 气泡发送。
// 每次调用 LongConnClient.SendReply 都会分配新的 streamID，
// 因此多次调用在企微里显示为连续消息（replace 语义不跨 streamID）。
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
