package wecomsync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// WorkspaceProvider 抽象企微会议纪要与微盘文件拉取来源。
type WorkspaceProvider interface {
	FetchMeetings(ctx context.Context, lookbackHours int) ([]WorkspaceDocument, error)
	FetchWeDriveFiles(ctx context.Context, spaceID, folderID string, maxFiles int) ([]WorkspaceDocument, error)
}

// DefaultProviderFromEnv 当配置了 WEKNORA_WECOM_SIDECAR_URL 时接入容器化 wecom-cli Sidecar；
// 未配置时回退安全 FixtureProvider（不发起任何外部请求）。
func DefaultProviderFromEnv() WorkspaceProvider {
	sidecarURL := strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_URL"))
	if sidecarURL != "" {
		token := strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_TOKEN"))
		if token == "" {
			token = strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN"))
		}
		return NewSidecarProvider(sidecarURL, token)
	}
	return NewFixtureProvider()
}

// SidecarProvider 通过 Bearer 鉴权调用容器化 wecom-cli Sidecar 的标准 HTTP 接口。
type SidecarProvider struct {
	baseURL string
	token   string
	client  *http.Client
}

func NewSidecarProvider(baseURL, token string) *SidecarProvider {
	return &SidecarProvider{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  &http.Client{Timeout: 120 * time.Second},
	}
}

func (p *SidecarProvider) FetchMeetings(ctx context.Context, lookbackHours int) ([]WorkspaceDocument, error) {
	if lookbackHours <= 0 || lookbackHours > 720 {
		lookbackHours = 72
	}
	return p.postFetch(ctx, "/meetings/fetch", map[string]any{
		"hours": lookbackHours,
	}, SourceTypeMeeting)
}

func (p *SidecarProvider) FetchWeDriveFiles(ctx context.Context, spaceID, folderID string, maxFiles int) ([]WorkspaceDocument, error) {
	if maxFiles <= 0 || maxFiles > 100 {
		maxFiles = 50
	}
	return p.postFetch(ctx, "/wedrive/fetch", map[string]any{
		"space_id":  strings.TrimSpace(spaceID),
		"folder_id": strings.TrimSpace(folderID),
		"max_files": maxFiles,
	}, SourceTypeWeDrive)
}

func (p *SidecarProvider) postFetch(ctx context.Context, path string, body map[string]any, defaultType string) ([]WorkspaceDocument, error) {
	rawReq, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+path, bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wecom sidecar %s failed: %w", path, err)
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wecom sidecar %s status %d: %s", path, resp.StatusCode, string(respBytes[:minInt(len(respBytes), 300)]))
	}
	var payload struct {
		OK        bool                `json:"ok"`
		Error     string              `json:"error"`
		Documents []WorkspaceDocument `json:"documents"`
	}
	if err := json.Unmarshal(respBytes, &payload); err != nil {
		return nil, fmt.Errorf("decode sidecar response: %w", err)
	}
	if !payload.OK {
		return nil, fmt.Errorf("wecom sidecar error: %s", payload.Error)
	}
	for i := range payload.Documents {
		if payload.Documents[i].SourceType == "" {
			payload.Documents[i].SourceType = defaultType
		}
		if len(payload.Documents[i].Content) == 0 {
			if payload.Documents[i].ContentB64 != "" {
				if decoded, decErr := base64.StdEncoding.DecodeString(payload.Documents[i].ContentB64); decErr == nil {
					payload.Documents[i].Content = decoded
				}
			} else if payload.Documents[i].Text != "" {
				payload.Documents[i].Content = []byte(payload.Documents[i].Text)
			}
		}
	}
	return payload.Documents, nil
}

// FixtureProvider 在未连接真实 Sidecar 时返回安全演练数据，便于演示与自动化测试。
type FixtureProvider struct{}

func NewFixtureProvider() WorkspaceProvider { return FixtureProvider{} }

func (FixtureProvider) FetchMeetings(_ context.Context, _ int) ([]WorkspaceDocument, error) {
	return []WorkspaceDocument{
		{
			ExternalID: "meeting-fixture-001",
			SourceType: SourceTypeMeeting,
			Title:      "质量工艺周例会纪要",
			FileName:   "质量工艺周例会纪要.md",
			Content: []byte("# 质量工艺周例会纪要\n\n- 结论：注塑件 A 级面飞边检验标准维持 <= 0.05mm。\n- 待办：工程部周五前更新 WI-QA-012。\n"),
			Metadata: map[string]string{
				"source_system": "wecom_meeting",
				"meeting_id":    "meeting-fixture-001",
			},
		},
	}, nil
}

func (FixtureProvider) FetchWeDriveFiles(_ context.Context, spaceID, folderID string, _ int) ([]WorkspaceDocument, error) {
	return []WorkspaceDocument{
		{
			ExternalID: "wedrive-fixture-001",
			SourceType: SourceTypeWeDrive,
			Title:      "微盘受控作业指导书示例",
			FileName:   "微盘受控作业指导书示例.md",
			Content: []byte("# 微盘受控作业指导书示例\n\n本文件来自企微微盘自动增量同步演练。\n"),
			Metadata: map[string]string{
				"source_system": "wecom_wedrive",
				"space_id":      spaceID,
				"folder_id":     folderID,
			},
		},
	}, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
