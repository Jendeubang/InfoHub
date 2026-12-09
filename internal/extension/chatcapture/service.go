package chatcapture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/google/uuid"
)

const channelChatCapture = "chat-capture"

var (
	ErrGroupNotAllowed = errors.New("chatcapture: group is not whitelisted")
	ErrControlled      = errors.New("chatcapture: controlled content blocked")
	ErrASRPending      = errors.New("chatcapture: voice candidate has no transcript")
)

// SourceProvider returns structured chat messages. The default fixture provider
// keeps the extension safe by default; the bridge provider can be enabled via
// configuration for non-controlled test groups only.
type SourceProvider interface {
	Fetch(ctx context.Context, tenantID uint64, groupID string, hours int) ([]Candidate, error)
}

type Service struct {
	store     *Store
	knowledge interfaces.KnowledgeService
	source    SourceProvider
	config    Config
}

func NewService(store *Store, knowledge interfaces.KnowledgeService, source SourceProvider, cfg Config) *Service {
	if source == nil {
		source = NewFixtureProvider()
	}
	s := &Service{store: store, knowledge: knowledge, source: source, config: cfg}
	if cfg.PollEnabled {
		go s.runPollLoop(context.Background(), DefaultTenantID)
	}
	return s
}

func (s *Service) runPollLoop(ctx context.Context, tenantID uint64) {
	interval := s.config.PollInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pollAutoGroups(ctx, tenantID)
		}
	}
}

func (s *Service) pollAutoGroups(ctx context.Context, tenantID uint64) {
	groups := make([]string, 0, len(s.config.AutoPublishGroups))
	for groupID := range s.config.AutoPublishGroups {
		if s.config.GroupAllowed(groupID) && !s.config.GroupControlled(groupID) {
			groups = append(groups, groupID)
		}
	}
	for _, groupID := range groups {
		if _, err := s.Import(ctx, tenantID, ImportRequest{GroupID: groupID, Hours: 24}); err != nil {
			logger.Warnf(ctx, "[ChatCapture] auto poll failed: group=%s err=%v", groupID, err)
		}
	}
}

// Import fetches messages, applies the fail-closed gate, and persists candidates.
func (s *Service) Import(ctx context.Context, tenantID uint64, req ImportRequest) (int, error) {
	groupID := strings.TrimSpace(req.GroupID)
	if groupID == "" {
		return 0, fmt.Errorf("group_id is required")
	}
	if !s.config.GroupAllowed(groupID) {
		return 0, ErrGroupNotAllowed
	}
	hours := req.Hours
	if hours <= 0 || hours > 168 {
		hours = 24
	}
	kbID := strings.TrimSpace(req.KBID)
	if kbID == "" {
		kbID = s.config.KBID
	}
	if err := validateTargetKB(kbID, tenantID); err != nil {
		return 0, err
	}
	items, err := s.source.Fetch(ctx, tenantID, groupID, hours)
	if err != nil {
		return 0, err
	}
	clean := make([]Candidate, 0, len(items))
	for _, item := range items {
		if item.GroupID == "" {
			item.GroupID = groupID
		}
		blob := item.Text + "\n" + item.ASRText
		if isControlled(blob) || s.config.GroupControlled(groupID) {
			item.Status = CandidateBlocked
			item.Blocked = true
			item.Reason = "controlled content blocked"
		} else {
			item.Status = CandidatePending
		}
		clean = append(clean, item)
	}
	if len(clean) == 0 {
		return 0, nil
	}
	created, createdIDs, err := s.store.UpsertCandidates(ctx, tenantID, kbID, clean)
	if err != nil {
		return 0, err
	}
	if created > 0 && s.config.AutoPublishAllowed(groupID) {
		publishable := make([]string, 0, len(createdIDs))
		rows, err := s.store.GetForReview(ctx, tenantID, createdIDs)
		if err != nil {
			return created, err
		}
		for _, row := range rows {
			if row.Blocked || row.Status == CandidateBlocked {
				continue
			}
			if row.MessageType == MessageVoice && strings.TrimSpace(row.ASRText) == "" {
				continue
			}
			if strings.TrimSpace(row.Text) == "" && strings.TrimSpace(row.ASRText) == "" {
				continue
			}
			publishable = append(publishable, row.ID)
		}
		if len(publishable) > 0 {
			_, err := s.Review(ctx, tenantID, ReviewRequest{
				CandidateIDs: publishable,
				Decision:     DecisionApprove,
				Reviewer:     "system:auto_publish",
				Reason:       "auto_publish",
			})
			if err != nil {
				return created, err
			}
		}
	}
	return created, nil
}

// Review approves or rejects candidates. Approval creates one Markdown document
// in the explicitly configured knowledge base; no KB is ever created here.
func (s *Service) Review(ctx context.Context, tenantID uint64, req ReviewRequest) (string, error) {
	items, err := s.store.GetForReview(ctx, tenantID, req.CandidateIDs)
	if err != nil {
		return "", err
	}
	approve := strings.EqualFold(req.Decision, DecisionApprove)
	for _, item := range items {
		if item.Blocked || item.Status == CandidateBlocked {
			return "", ErrControlled
		}
		if item.MessageType == MessageVoice && strings.TrimSpace(item.ASRText) == "" {
			return "", ErrASRPending
		}
		if item.TargetKBID == "" || item.TargetKBID != s.config.KBID {
			return "", fmt.Errorf("candidate target KB does not match configured KB")
		}
		if err := validateTargetKB(item.TargetKBID, tenantID); err != nil {
			return "", err
		}
	}
	if !approve {
		if err := s.store.MarkDecision(ctx, tenantID, req.CandidateIDs, CandidateRejected, req.Reviewer, req.Reason); err != nil {
			return "", err
		}
		return "", nil
	}
	title := fmt.Sprintf("群聊沉淀-%s-%s", items[0].GroupID, time.Now().Format("20060102-150405"))
	filename, header, err := markdownFileHeader(title, renderMarkdown(items, req.Reviewer))
	if err != nil {
		return "", err
	}
	if _, err := s.knowledge.CreateKnowledgeFromFile(ctx, s.config.KBID, header, nil, nil,
		filename, nil, channelChatCapture, nil); err != nil {
		return "", err
	}
	if err := s.store.MarkDecision(ctx, tenantID, req.CandidateIDs, CandidateApproved, req.Reviewer, req.Reason); err != nil {
		return "", err
	}
	return title, nil
}

func validateTargetKB(kbID string, tenantID uint64) error {
	if kbID == "" {
		return fmt.Errorf("kb_id is required")
	}
	if tenantID != DefaultTenantID {
		return fmt.Errorf("chatcapture is configured for tenant %d only", DefaultTenantID)
	}
	return nil
}

func isControlled(text string) bool {
	upper := strings.ToUpper(text)
	for _, marker := range []string{"[CONTROLLED]", "受控", "机密", "SECRET", "CL-02"} {
		if strings.Contains(upper, strings.ToUpper(marker)) {
			return true
		}
	}
	return false
}

func renderMarkdown(items []Candidate, reviewer string) string {
	var b strings.Builder
	b.WriteString("# 群聊沉淀候选\n\n")
	fmt.Fprintf(&b, "> 审核人：%s  \n", reviewer)
	fmt.Fprintf(&b, "> 候选数：%d  \n\n", len(items))
	for _, item := range items {
		fmt.Fprintf(&b, "## %s\n\n", item.MsgID)
		fmt.Fprintf(&b, "- 群：%s\n- 发言人：%s\n- 时间：%s\n- 类型：%s\n\n",
			item.GroupID, item.Sender, item.UpdatedAt.Format(time.RFC3339), item.MessageType)
		if strings.TrimSpace(item.Text) != "" {
			fmt.Fprintf(&b, "### 文字\n\n%s\n\n", item.Text)
		}
		if strings.TrimSpace(item.ASRText) != "" {
			fmt.Fprintf(&b, "### 语音转写\n\n%s\n\n", item.ASRText)
		}
	}
	return b.String()
}

func markdownFileHeader(title, content string) (string, *multipart.FileHeader, error) {
	filename := title + ".md"
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return "", nil, err
	}
	if _, err := part.Write([]byte(content)); err != nil {
		return "", nil, err
	}
	if err := w.Close(); err != nil {
		return "", nil, err
	}
	r := multipart.NewReader(&body, w.Boundary())
	form, err := r.ReadForm(int64(len(content)) + 4096)
	if err != nil {
		return "", nil, err
	}
	if len(form.File["file"]) == 0 {
		return "", nil, fmt.Errorf("multipart file header construction failed")
	}
	return filename, form.File["file"][0], nil
}

func newID() string { return uuid.NewString() }

// fixtureProvider is the safe default. It never reads real chats.
type fixtureProvider struct{}

func NewFixtureProvider() SourceProvider { return fixtureProvider{} }

func (fixtureProvider) Fetch(_ context.Context, _ uint64, groupID string, _ int) ([]Candidate, error) {
	now := time.Now().UTC()
	return []Candidate{
		{
			GroupID: groupID, MsgID: "fixture-text-1", Sender: "qa-tester",
			MessageType: MessageText, Text: "[QA-TEST] 群聊文字采集链路测试：请确认 C 级面外观要求。",
			Status: CandidatePending, CreatedAt: now, UpdatedAt: now,
		},
		{
			GroupID: groupID, MsgID: "fixture-voice-1", Sender: "qa-tester",
			MessageType: MessageVoice, Text: "", ASRText: "[QA-TEST] 语音转写链路测试：附件按 A/0 版本保存。",
			Status: CandidatePending, CreatedAt: now, UpdatedAt: now,
		},
	}, nil
}

// BridgeProvider option is intentionally not enabled by default. It is defined
// here so the wiring can switch to the audited wecom-cli bridge with a config
// flag instead of adding a second ingestion path later.
type BridgeProvider struct {
	BaseURL string
}

func NewBridgeProvider(baseURL string) SourceProvider { return &BridgeProvider{BaseURL: baseURL} }

func (p *BridgeProvider) Fetch(ctx context.Context, tenantID uint64, groupID string, hours int) ([]Candidate, error) {
	base := strings.TrimSpace(p.BaseURL)
	if base == "" {
		return nil, fmt.Errorf("chatcapture bridge URL is empty")
	}
	if hours <= 0 || hours > 168 {
		hours = 24
	}
	endpoint, err := url.Parse(strings.TrimRight(base, "/") + "/capture")
	if err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(map[string]any{"chat_id": groupID, "hours": hours})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token := strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN")); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("chatcapture bridge status %d: %s", resp.StatusCode, string(body[:min(len(body), 300)]))
	}
	var result struct {
		OK       bool        `json:"ok"`
		Error    string      `json:"error"`
		Messages []Candidate `json:"messages"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	if !result.OK {
		return nil, fmt.Errorf("chatcapture bridge: %s", result.Error)
	}
	return result.Messages, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
