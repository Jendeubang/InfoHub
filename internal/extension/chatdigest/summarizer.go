// Package chatdigest adapts the host-side WeCom chat digest bridge into the
// IM command layer. It follows ADR-006: all implementation lives under
// internal/extension and is registered through a global hook.
package chatdigest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const defaultBridgeURL = "http://host.docker.internal:8765"

// Summarizer calls the host-side HTTP bridge that owns wecom-cli and Python.
type Summarizer struct {
	bridgeURL string
	client    *http.Client
}

// New creates a Summarizer. The bridge URL is configurable so tests can point
// at a local stub without changing compiled defaults.
func New() *Summarizer {
	url := strings.TrimSpace(os.Getenv("WECOM_CHAT_DIGEST_BRIDGE_URL"))
	if url == "" {
		url = defaultBridgeURL
	}
	return &Summarizer{
		bridgeURL: strings.TrimRight(url, "/"),
		client:    &http.Client{Timeout: 10 * time.Minute},
	}
}

type summarizeRequest struct {
	ChatID    string `json:"chat_id"`
	GroupName string `json:"group_name"`
	Sender    string `json:"sender"`
	Hours     int    `json:"hours"`
}

type summarizeResponse struct {
	OK      bool   `json:"ok"`
	Summary string `json:"summary"`
	Error   string `json:"error"`
	Detail  string `json:"detail"`
}

// Summarize implements im.GroupSummarizer.
func (s *Summarizer) Summarize(ctx context.Context, chatID, groupName, sender string, hours int) (string, error) {
	if strings.TrimSpace(chatID) == "" && strings.TrimSpace(groupName) == "" {
		return "", fmt.Errorf("empty chat id and group name")
	}
	if hours <= 0 || hours > 168 {
		hours = 24
	}
	body, err := json.Marshal(summarizeRequest{
		ChatID:    chatID,
		GroupName: groupName,
		Sender:    sender,
		Hours:     hours,
	})
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.bridgeURL+"/summarize", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("call digest bridge: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("read digest response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("digest bridge status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out summarizeResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("decode digest response: %w", err)
	}
	if !out.OK {
		switch out.Error {
		case "sender_not_allowed":
			return "你没有权限总结该群聊。", nil
		case "chat_not_visible":
			return "当前群聊不在摘要服务可见范围内。", nil
		case "group_not_allowed":
			return "该群不在允许总结的群列表中。", nil
		case "group_not_found":
			return "未找到该群，或机器人不在该群的可见范围内。", nil
		case "no_allowed_messages":
			return "最近没有符合部门权限的消息可总结。", nil
		default:
			return "", fmt.Errorf("digest failed: %s %s", out.Error, out.Detail)
		}
	}
	return strings.TrimSpace(out.Summary), nil
}
