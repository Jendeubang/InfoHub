package wecomnotify

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestMCPRenewalReminder_InitTriggerAndNoDuplicate(t *testing.T) {
	db := newNotifyTestDB(t)
	ctx := context.Background()
	cfg, err := GetOrInitMCPRenewalReminder(ctx, db)
	if err != nil {
		t.Fatalf("init reminder: %v", err)
	}
	if !cfg.Enabled || cfg.IntervalDays != 6 || cfg.NotifyHour != 10 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// 设置接收人
	cfg, err = UpsertMCPRenewalReminder(ctx, db, UpdateMCPRenewalRequest{
		Enabled:       true,
		IntervalDays:  6,
		NotifyHour:    10,
		TargetChatIDs: "YeZhenBang",
	})
	if err != nil {
		t.Fatalf("upsert reminder: %v", err)
	}

	sender := &fakeSender{}
	svc := NewService(db, sender, "", 30)
	svc.syncDispatch = true

	// 未到期不得触发
	if svc.CheckMCPRenewalReminderOnce(ctx, cfg.NextRemindAt.Add(-time.Hour)) {
		t.Fatal("expected reminder NOT triggered before NextRemindAt")
	}
	if len(sender.msgs) != 0 {
		t.Fatalf("expected 0 sent messages, got %d", len(sender.msgs))
	}

	// 到期触发 1 次并滚动到下一个 6 天周期
	dueAt := cfg.NextRemindAt
	if !svc.CheckMCPRenewalReminderOnce(ctx, dueAt) {
		t.Fatal("expected reminder triggered at NextRemindAt")
	}
	if len(sender.msgs) != 1 || sender.msgs[0].ChatID != "YeZhenBang" || !strings.Contains(sender.msgs[0].Content, "续期提醒") {
		t.Fatalf("unexpected dispatched reminder: %+v", sender.msgs)
	}

	// 同一小时再次巡检不应重复发送
	if svc.CheckMCPRenewalReminderOnce(ctx, dueAt.Add(30*time.Minute)) {
		t.Fatal("expected reminder NOT duplicated within same cycle")
	}
	if len(sender.msgs) != 1 {
		t.Fatalf("expected still 1 message, got %d", len(sender.msgs))
	}

	// 重置倒计时后应推迟到新的 6 天后
	resetCfg, err := ResetMCPRenewalReminder(ctx, db)
	if err != nil {
		t.Fatalf("reset reminder: %v", err)
	}
	if resetCfg.NextRemindAt.Sub(resetCfg.LastAuthorizedAt) < 5*24*time.Hour {
		t.Fatalf("expected next remind >= 5 days after reset, got %+v", resetCfg)
	}
}

func TestValidateWecomWebhookURL_BlocksSSRF(t *testing.T) {
	bad := []string{
		"http://127.0.0.1:8080/hook",
		"http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc",
		"https://evil.example.com/cgi-bin/webhook/send?key=abc",
		"https://qyapi.weixin.qq.com/other/endpoint",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send-evil?key=abc",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send",
		"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=",
		"https://user:pass@qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc",
	}
	for _, u := range bad {
		if err := validateWecomWebhookURL(u); err == nil {
			t.Fatalf("expected SSRF URL rejected: %s", u)
		}
	}
	good := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test-key-123"
	if err := validateWecomWebhookURL(good); err != nil {
		t.Fatalf("expected valid wecom webhook accepted, got %v", err)
	}
	masked := MaskWecomWebhookURL("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abcdef1234567890")
	if strings.Contains(masked, "abcdef1234567890") || !strings.Contains(masked, "abcd****7890") {
		t.Fatalf("expected masked webhook key, got %s", masked)
	}
	if got := MaskWecomWebhookURL("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=short"); !strings.Contains(got, "key=%2A%2A%2A%2A") && !strings.Contains(got, "key=****") {
		t.Fatalf("expected short key fully masked, got %s", got)
	}
}

func TestSendMCPRenewalReminder_WebhookAndSidecar(t *testing.T) {
	origClient := webhookHTTPClient
	var hookCalled bool
	webhookHTTPClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			hookCalled = true
			if req.URL.Host != "qyapi.weixin.qq.com" {
				t.Fatalf("unexpected webhook host: %s", req.URL.Host)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"errcode":0,"errmsg":"ok"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	defer func() { webhookHTTPClient = origClient }()

	sender := &fakeSender{}
	svc := NewService(nil, sender, "", 30)
	now := time.Now().UTC()
	cfg := &PeriodicReminderConfig{
		ID:               MCPRenewalReminderID,
		Enabled:          true,
		IntervalDays:     6,
		NotifyHour:       10,
		TargetChatIDs:    "YeZhenBang",
		WebhookURL:       "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=test-key-123",
		LastAuthorizedAt: now,
		NextRemindAt:     computeNextRemindAt(now, 6, 10),
	}

	channels, err := SendMCPRenewalReminder(context.Background(), svc, cfg, true)
	if err != nil {
		t.Fatalf("send reminder failed: %v", err)
	}
	if !hookCalled || len(channels) != 2 || len(sender.msgs) != 1 || !strings.Contains(sender.msgs[0].Content, "测试提醒") {
		t.Fatalf("unexpected send result: channels=%v hookCalled=%v msgs=%+v", channels, hookCalled, sender.msgs)
	}
}
