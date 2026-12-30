package wecomnotify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/logger"
)

const (
	// MCPRenewalReminderID 是企业微信智能机器人「消息」MCP 7 天授权续期提醒的固定记录 ID。
	MCPRenewalReminderID          = "wecom_mcp_message_renewal"
	defaultMCPRenewalTitle        = "企业微信机器人「消息」MCP 授权续期提醒"
	defaultMCPRenewalIntervalDays = 6
	defaultMCPRenewalNotifyHour   = 10
	allowedWecomWebhookPrefix     = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send"
)

// PeriodicReminderConfig 保存周期性运维提醒配置（兼容 PostgreSQL 与 SQLite）。
type PeriodicReminderConfig struct {
	ID               string     `json:"id" gorm:"column:id;primaryKey"`
	Title            string     `json:"title" gorm:"column:title"`
	Enabled          bool       `json:"enabled" gorm:"column:enabled"`
	IntervalDays     int        `json:"interval_days" gorm:"column:interval_days"`
	NotifyHour       int        `json:"notify_hour" gorm:"column:notify_hour"`
	TargetChatIDs    string     `json:"target_chat_ids" gorm:"column:target_chat_ids"`
	WebhookURL       string     `json:"webhook_url" gorm:"column:webhook_url"`
	LastAuthorizedAt time.Time  `json:"last_authorized_at" gorm:"column:last_authorized_at"`
	LastRemindedAt   *time.Time `json:"last_reminded_at,omitempty" gorm:"column:last_reminded_at"`
	NextRemindAt     time.Time  `json:"next_remind_at" gorm:"column:next_remind_at"`
	UpdatedAt        time.Time  `json:"updated_at" gorm:"column:updated_at"`
}

func (PeriodicReminderConfig) TableName() string {
	return "ops_periodic_reminders"
}

// UpdateMCPRenewalRequest 表示管理台更新 6 天续期提醒配置的请求体。
type UpdateMCPRenewalRequest struct {
	Enabled       bool   `json:"enabled"`
	IntervalDays  int    `json:"interval_days"`
	NotifyHour    int    `json:"notify_hour"`
	TargetChatIDs string `json:"target_chat_ids"`
	WebhookURL    string `json:"webhook_url"`
}

var (
	periodicReminderTableMu   sync.Mutex
	periodicReminderTableOnce sync.Map
	mcpRenewalMu              sync.Mutex
	webhookHTTPClient         = &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

// GetGlobalNotifier 返回当前已注册的全局企微通知器，未启用时返回 nil。
func GetGlobalNotifier() *Service {
	return globalNotifier.Load()
}

// HasSender 判断当前通知器是否具备企微 Sidecar 推送能力（不暴露内部地址或 token）。
func (s *Service) HasSender() bool {
	return s != nil && s.sender != nil
}

func ensurePeriodicReminderTable(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return errors.New("database not configured")
	}
	if _, ok := periodicReminderTableOnce.Load(db); ok {
		return nil
	}
	periodicReminderTableMu.Lock()
	defer periodicReminderTableMu.Unlock()
	if _, ok := periodicReminderTableOnce.Load(db); ok {
		return nil
	}
	ddl := `CREATE TABLE IF NOT EXISTS ops_periodic_reminders (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL DEFAULT '',
		enabled BOOLEAN NOT NULL DEFAULT TRUE,
		interval_days INTEGER NOT NULL DEFAULT 6,
		notify_hour INTEGER NOT NULL DEFAULT 10,
		target_chat_ids TEXT NOT NULL DEFAULT '',
		webhook_url TEXT NOT NULL DEFAULT '',
		last_authorized_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		last_reminded_at TIMESTAMP NULL,
		next_remind_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`
	if err := db.WithContext(ctx).Exec(ddl).Error; err != nil {
		return fmt.Errorf("ensure ops_periodic_reminders: %w", err)
	}
	periodicReminderTableOnce.Store(db, true)
	return nil
}

func shanghaiLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

func computeNextRemindAt(base time.Time, intervalDays, notifyHour int) time.Time {
	if intervalDays <= 0 {
		intervalDays = defaultMCPRenewalIntervalDays
	}
	if notifyHour < 0 || notifyHour > 23 {
		notifyHour = defaultMCPRenewalNotifyHour
	}
	loc := shanghaiLocation()
	baseLocal := base.In(loc)
	candidate := time.Date(
		baseLocal.Year(), baseLocal.Month(), baseLocal.Day(),
		notifyHour, 0, 0, 0, loc,
	).AddDate(0, 0, intervalDays)
	if !candidate.After(baseLocal) {
		candidate = candidate.AddDate(0, 0, 1)
	}
	return candidate.UTC()
}

func validateWecomWebhookURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Host, "qyapi.weixin.qq.com") || u.User != nil {
		return errors.New("仅允许填写企业微信官方群机器人 Webhook（https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...）")
	}
	if u.Path != "/cgi-bin/webhook/send" || !strings.HasPrefix(trimmed, allowedWecomWebhookPrefix) {
		return errors.New("Webhook URL 必须精确指向 https://qyapi.weixin.qq.com/cgi-bin/webhook/send")
	}
	if strings.TrimSpace(u.Query().Get("key")) == "" {
		return errors.New("Webhook URL 缺少有效的 key 参数")
	}
	return nil
}

// MaskWecomWebhookURL 对企微群机器人 Webhook 的 key 参数做脱敏，避免管理台接口明文泄露密钥。
func MaskWecomWebhookURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "****"
	}
	q := u.Query()
	key := strings.TrimSpace(q.Get("key"))
	if key == "" {
		return trimmed
	}
	if len(key) <= 8 {
		q.Set("key", "****")
	} else {
		q.Set("key", key[:4]+"****"+key[len(key)-4:])
	}
	u.RawQuery = q.Encode()
	return strings.ReplaceAll(u.String(), "%2A%2A%2A%2A", "****")
}

func parseTargetChatIDs(raw string) []string {
	replacer := strings.NewReplacer("，", ",", "、", ",", ";", ",", "；", ",", "\n", ",", "\r", ",", " ", ",")
	parts := strings.Split(replacer.Replace(raw), ",")
	return dedupeNonEmpty(parts)
}

func normalizeTargetChatIDs(raw string) string {
	return strings.Join(parseTargetChatIDs(raw), ",")
}

// GetOrInitMCPRenewalReminder 读取或初始化默认的 6 天企微「消息」MCP 续期提醒配置。
func GetOrInitMCPRenewalReminder(ctx context.Context, db *gorm.DB) (*PeriodicReminderConfig, error) {
	if err := ensurePeriodicReminderTable(ctx, db); err != nil {
		return nil, err
	}
	var cfg PeriodicReminderConfig
	err := db.WithContext(ctx).Where("id = ?", MCPRenewalReminderID).First(&cfg).Error
	if err == nil {
		return &cfg, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	now := time.Now().UTC()
	cfg = PeriodicReminderConfig{
		ID:               MCPRenewalReminderID,
		Title:            defaultMCPRenewalTitle,
		Enabled:          true,
		IntervalDays:     defaultMCPRenewalIntervalDays,
		NotifyHour:       defaultMCPRenewalNotifyHour,
		TargetChatIDs:    normalizeTargetChatIDs(os.Getenv("INFOHUB_MCP_RENEWAL_TARGETS")),
		WebhookURL:       strings.TrimSpace(os.Getenv("INFOHUB_MCP_RENEWAL_WEBHOOK_URL")),
		LastAuthorizedAt: now,
		NextRemindAt:     computeNextRemindAt(now, defaultMCPRenewalIntervalDays, defaultMCPRenewalNotifyHour),
		UpdatedAt:        now,
	}
	if err := db.WithContext(ctx).Create(&cfg).Error; err != nil {
		// 并发初始化时回读已存在的记录
		var existing PeriodicReminderConfig
		if rErr := db.WithContext(ctx).Where("id = ?", MCPRenewalReminderID).First(&existing).Error; rErr == nil {
			return &existing, nil
		}
		return nil, err
	}
	return &cfg, nil
}

// UpsertMCPRenewalReminder 校验并更新续期提醒配置，基于上次确认授权时间重新计算下次提醒时刻。
func UpsertMCPRenewalReminder(ctx context.Context, db *gorm.DB, req UpdateMCPRenewalRequest) (*PeriodicReminderConfig, error) {
	if req.IntervalDays < 1 || req.IntervalDays > 30 {
		return nil, errors.New("提醒周期需在 1 至 30 天之间")
	}
	if req.NotifyHour < 0 || req.NotifyHour > 23 {
		return nil, errors.New("提醒时刻需在 0 至 23 点之间")
	}
	mcpRenewalMu.Lock()
	defer mcpRenewalMu.Unlock()
	cfg, err := GetOrInitMCPRenewalReminder(ctx, db)
	if err != nil {
		return nil, err
	}
	incomingHook := strings.TrimSpace(req.WebhookURL)
	// 前端回传脱敏串时保留数据库已存真实密钥，避免误覆盖。
	if strings.Contains(incomingHook, "****") || strings.Contains(incomingHook, "%2A%2A%2A%2A") {
		incomingHook = strings.TrimSpace(cfg.WebhookURL)
	} else {
		if err := validateWecomWebhookURL(incomingHook); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	cfg.Enabled = req.Enabled
	cfg.IntervalDays = req.IntervalDays
	cfg.NotifyHour = req.NotifyHour
	cfg.TargetChatIDs = normalizeTargetChatIDs(req.TargetChatIDs)
	cfg.WebhookURL = incomingHook
	base := cfg.LastAuthorizedAt
	if base.IsZero() {
		base = now
		cfg.LastAuthorizedAt = now
	}
	cfg.NextRemindAt = computeNextRemindAt(base, cfg.IntervalDays, cfg.NotifyHour)
	cfg.UpdatedAt = now
	if err := db.WithContext(ctx).Save(cfg).Error; err != nil {
		return nil, err
	}
	return cfg, nil
}

// ResetMCPRenewalReminder 在用户完成 7 天重新授权后重置倒计时。
func ResetMCPRenewalReminder(ctx context.Context, db *gorm.DB) (*PeriodicReminderConfig, error) {
	mcpRenewalMu.Lock()
	defer mcpRenewalMu.Unlock()
	cfg, err := GetOrInitMCPRenewalReminder(ctx, db)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	cfg.LastAuthorizedAt = now
	cfg.NextRemindAt = computeNextRemindAt(now, cfg.IntervalDays, cfg.NotifyHour)
	cfg.UpdatedAt = now
	if err := db.WithContext(ctx).Save(cfg).Error; err != nil {
		return nil, err
	}
	return cfg, nil
}

func buildMCPRenewalMarkdown(cfg *PeriodicReminderConfig, isTest bool) string {
	loc := shanghaiLocation()
	header := "**【InfoHub 续期提醒 · 企业微信「消息」MCP 授权】**"
	if isTest {
		header = "**【InfoHub 测试提醒 · 企业微信「消息」MCP 授权】**"
	}
	lastAuth := cfg.LastAuthorizedAt.In(loc).Format("2006-01-02 15:04")
	estExpire := cfg.LastAuthorizedAt.AddDate(0, 0, 7).In(loc).Format("2006-01-02 15:04")
	nextAt := cfg.NextRemindAt.In(loc).Format("2006-01-02 15:04")
	return fmt.Sprintf(
		"%s\n> 提醒周期：每 %d 天 %02d:00 自动提醒\n> 上次确认授权：%s\n> 预计 7 天到期：%s\n> 下次提醒时间：%s\n\n请机器人创建者前往企业微信智能机器人后台重新确认「消息」MCP 可使用权限。\n续期完成后，可在 InfoHub「系统监控 → 运维与数据库健康」点击「已重新授权（重置 6 天）」重新计时。",
		header, cfg.IntervalDays, cfg.NotifyHour, lastAuth, estExpire, nextAt,
	)
}

func sendWecomWebhookMarkdown(ctx context.Context, webhookURL, markdown string) error {
	if err := validateWecomWebhookURL(webhookURL); err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{
		"msgtype": "markdown",
		"markdown": map[string]string{
			"content": markdown,
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(webhookURL), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := webhookHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("webhook status %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &out); err == nil && out.ErrCode != 0 {
		return fmt.Errorf("webhook errcode=%d errmsg=%s", out.ErrCode, out.ErrMsg)
	}
	return nil
}

// SendMCPRenewalReminder 通过企微 Sidecar 与/或群机器人 Webhook 投递续期提醒。
func SendMCPRenewalReminder(ctx context.Context, svc *Service, cfg *PeriodicReminderConfig, isTest bool) ([]string, error) {
	if cfg == nil {
		return nil, errors.New("reminder config is nil")
	}
	md := buildMCPRenewalMarkdown(cfg, isTest)
	var delivered []string
	var errs []string
	attempted := false

	// 渠道 1：企微 Sidecar 主动推送
	if svc != nil && svc.sender != nil {
		targets := parseTargetChatIDs(cfg.TargetChatIDs)
		if len(targets) == 0 {
			targets = parseTargetChatIDs(os.Getenv("INFOHUB_MCP_RENEWAL_TARGETS"))
		}
		if len(targets) == 0 {
			targets = svc.resolveSystemAdminWecomIDs(ctx)
		}
		if len(targets) == 0 && strings.TrimSpace(svc.fallbackChatID) != "" {
			targets = []string{strings.TrimSpace(svc.fallbackChatID)}
		}
		for _, target := range targets {
			attempted = true
			if err := svc.sender.SendMarkdown(ctx, target, md); err != nil {
				errs = append(errs, fmt.Sprintf("sidecar(%s): %v", target, err))
			} else {
				delivered = append(delivered, "sidecar:"+target)
			}
		}
	}

	// 渠道 2：永久有效的企微群机器人 Webhook 兜底
	if hook := strings.TrimSpace(cfg.WebhookURL); hook != "" {
		attempted = true
		if err := sendWecomWebhookMarkdown(ctx, hook, md); err != nil {
			errs = append(errs, fmt.Sprintf("webhook: %v", err))
		} else {
			delivered = append(delivered, "webhook")
		}
	}

	if !attempted {
		return nil, errors.New("未配置企微接收人或群机器人 Webhook，请在下方填写企微 UserID 或群 Webhook 后重试")
	}
	if len(delivered) == 0 {
		return nil, fmt.Errorf("所有提醒渠道发送失败：%s", strings.Join(errs, "；"))
	}
	return delivered, nil
}

// CheckMCPRenewalReminderOnce 由 OpsMonitor 每小时巡检调用，到期触发一次并推进下一个 6 天周期。
func (s *Service) CheckMCPRenewalReminderOnce(ctx context.Context, now time.Time) bool {
	if s == nil || s.db == nil {
		return false
	}
	mcpRenewalMu.Lock()
	defer mcpRenewalMu.Unlock()
	cfg, err := GetOrInitMCPRenewalReminder(ctx, s.db)
	if err != nil || cfg == nil || !cfg.Enabled {
		return false
	}
	if now.Before(cfg.NextRemindAt) {
		return false
	}
	channels, sendErr := SendMCPRenewalReminder(ctx, s, cfg, false)
	if sendErr != nil {
		logger.Warnf(ctx, "[InfoHub][OpsMonitor] MCP renewal reminder send failed: %v", sendErr)
		return false
	}
	t := now.UTC()
	cfg.LastRemindedAt = &t
	cfg.NextRemindAt = computeNextRemindAt(t, cfg.IntervalDays, cfg.NotifyHour)
	cfg.UpdatedAt = t
	if err := s.db.WithContext(ctx).Save(cfg).Error; err != nil {
		logger.Warnf(ctx, "[InfoHub][OpsMonitor] MCP renewal reminder save failed: %v", err)
		return false
	}
	logger.Infof(ctx, "[InfoHub][OpsMonitor] MCP renewal reminder sent via %v, next=%s", channels, cfg.NextRemindAt.Format(time.RFC3339))
	return true
}
