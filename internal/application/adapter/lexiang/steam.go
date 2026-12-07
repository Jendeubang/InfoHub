package lexiang

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// rpcMessage is the wire shape shared by JSON and SSE transports. Result and
// Error are raw so the caller can decide how deeply to unpack a tool payload.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcErrorWire   `json:"error,omitempty"`
}

type rpcErrorWire struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// decodeRPCBody handles both application/json and text/event-stream responses
// and returns the frame whose id matches wantID. wantID <= 0 accepts the first
// frame carrying a result or an error (used by id-less notifications).
func decodeRPCBody(contentType string, body []byte, wantID int64) (*rpcMessage, error) {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "text/event-stream") {
		return decodeSSE(body, wantID)
	}
	return decodeJSONRPC(body, wantID)
}

func decodeJSONRPC(body []byte, wantID int64) (*rpcMessage, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, fmt.Errorf("lexiang adapter: empty rpc response")
	}
	if body[0] == '[' {
		var batch []rpcMessage
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, fmt.Errorf("lexiang adapter: malformed rpc batch")
		}
		return pickMessage(batch, wantID)
	}
	var msg rpcMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		return nil, fmt.Errorf("lexiang adapter: malformed rpc response")
	}
	return &msg, nil
}

func pickMessage(batch []rpcMessage, wantID int64) (*rpcMessage, error) {
	var firstErr *rpcMessage
	for i := range batch {
		msg := &batch[i]
		if msg.Error != nil && firstErr == nil {
			firstErr = msg
		}
		if wantID > 0 && matchID(msg.ID, wantID) {
			return msg, nil
		}
		if wantID <= 0 && (len(msg.Result) > 0 || msg.Error != nil) {
			return msg, nil
		}
	}
	if firstErr != nil {
		return firstErr, nil
	}
	return nil, fmt.Errorf("lexiang adapter: no matching rpc frame")
}

// decodeSSE parses data: frames. Non-data lines (event:, id:, retry:) are
// deliberately ignored; a [DONE] sentinel terminates a frame stream.
func decodeSSE(body []byte, wantID int64) (*rpcMessage, error) {
	var batch []rpcMessage
	seen := false
	for _, rawLine := range strings.Split(string(body), "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal([]byte(payload), &msg); err != nil {
			// One malformed frame must not discard a later valid result.
			continue
		}
		batch = append(batch, msg)
		seen = true
	}
	if !seen {
		return nil, fmt.Errorf("lexiang adapter: sse response has no data frame")
	}
	return pickMessage(batch, wantID)
}

func matchID(raw json.RawMessage, want int64) bool {
	id := strings.TrimSpace(string(raw))
	id = strings.Trim(id, "\"'")
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n == want
}

func newID(n int64) json.RawMessage {
	return json.RawMessage(strconv.FormatInt(n, 10))
}
