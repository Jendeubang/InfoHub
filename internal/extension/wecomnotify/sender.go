// Package wecomnotify 实现文档生命周期审批、到期预警与双人复核工单的企业微信主动推送通知。
//
// 所有推送均通过容器化 wecom-cli Sidecar 的 POST /notify/send 异步非阻塞投递，
// 附带超时保护、panic 恢复与收件人去重，绝不拖慢或阻断主审批事务。
package wecomnotify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Sender 抽象主动消息发送能力，默认对接容器化 wecom-cli Sidecar。
type Sender interface {
	SendMarkdown(ctx context.Context, chatID, markdown string) error
}

// SidecarSender 调用容器化 wecom-cli Sidecar 的 /notify/send 端点发送 Markdown 卡片。
type SidecarSender struct {
	baseURL string
	token   string
	client  *http.Client
}

func NewSidecarSender(baseURL, token string) *SidecarSender {
	return &SidecarSender{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  &http.Client{Timeout: 8 * time.Second},
	}
}

func (s *SidecarSender) SendMarkdown(ctx context.Context, chatID, markdown string) error {
	if s.baseURL == "" || strings.TrimSpace(chatID) == "" || strings.TrimSpace(markdown) == "" {
		return nil
	}
	payload, _ := json.Marshal(map[string]string{
		"chat_id":  strings.TrimSpace(chatID),
		"msg_type": "markdown",
		"content":  markdown,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/notify/send", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("wecom sidecar notify status %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err == nil && !out.OK {
		return fmt.Errorf("wecom sidecar notify error: %s", out.Error)
	}
	return nil
}
