package wecomnotify

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
)

// OpsAlertEvent 描述一次运维或备份异常告警事件。
type OpsAlertEvent struct {
	Level      string `json:"level"`       // critical | warning | info
	Category   string `json:"category"`    // backup | parse_failed | model_error | disk | system
	Title      string `json:"title"`       // 简明告警标题
	Detail     string `json:"detail"`      // 错误明细或现场摘要
	ActionHint string `json:"action_hint"` // 建议处置动作
}

// FailedDocItem 表示巡检发现的解析失败文档。
type FailedDocItem struct {
	TenantID     uint64 `json:"tenant_id"`
	KnowledgeID  string `json:"knowledge_id"`
	Title        string `json:"title"`
	ErrorMessage string `json:"error_message"`
}

// OpsHealthReport 记录单次运维与文档临期巡检的结果。
type OpsHealthReport struct {
	CheckedAt           time.Time       `json:"checked_at"`
	FailedDocsCount     int             `json:"failed_docs_count"`
	FailedDocs          []FailedDocItem `json:"failed_docs,omitempty"`
	RecentErrorTraces   int64           `json:"recent_error_traces"`
	HealedDocsCount     int             `json:"healed_docs_count"`
	ExpiringDocsAlerted int             `json:"expiring_docs_alerted"`
	OpsAlertsSent       int             `json:"ops_alerts_sent"`
	TLSCertDaysLeft     *int            `json:"tls_cert_days_left,omitempty"`
	MCPRenewalAlerted   bool            `json:"mcp_renewal_alerted,omitempty"`
}

// ReparseDocFunc 由容器装配注入，用于在瞬态网络/ASR故障恢复后触发合规重新解析。
type ReparseDocFunc func(ctx context.Context, tenantID uint64, knowledgeID string) error

// NotifyOpsAlert 使用全局通知器推送一条运维/备份告警。
func NotifyOpsAlert(ctx context.Context, ev OpsAlertEvent) {
	if svc := globalNotifier.Load(); svc != nil {
		svc.NotifyOpsAlert(ctx, ev)
	}
}

// NotifyOpsAlert 将运维/备份告警卡片主动推送给活跃系统管理员（及兜底运维群）。
func (s *Service) NotifyOpsAlert(ctx context.Context, ev OpsAlertEvent) {
	if s == nil || s.sender == nil {
		return
	}
	levelTag := "告警"
	switch strings.ToLower(strings.TrimSpace(ev.Level)) {
	case "critical":
		levelTag = "严重告警"
	case "info":
		levelTag = "运维通知"
	case "warning":
		levelTag = "预警"
	}
	title := emptyOr(ev.Title, "系统运维异常")
	category := emptyOr(ev.Category, "system")
	detail := emptyOr(ev.Detail, "无详细信息")
	hint := emptyOr(ev.ActionHint, "请前往系统监控或宿主机检查日志。")

	md := fmt.Sprintf(
		"**【InfoHub %s · %s】**\n> 主题：%s\n> 详情：%s\n> 建议处置：%s",
		levelTag, category, title, detail, hint,
	)
	recipients := s.resolveSystemAdminWecomIDs(ctx)
	s.dispatch(ctx, recipients, md)
}

// isTransientParseError 判断文档解析失败是否属于服务重启/切网前的瞬态基础设施错误。
func isTransientParseError(errMsg string) bool {
	lower := strings.ToLower(strings.TrimSpace(errMsg))
	if lower == "" {
		return false
	}
	transientPatterns := []string{
		"connection refused",
		"eof",
		"context deadline exceeded",
		"i/o timeout",
		"tls handshake timeout",
		"no such host",
		"502 bad gateway",
		"503 service unavailable",
		"504 gateway timeout",
	}
	for _, pat := range transientPatterns {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// HealTransientFailedDocsOnce 扫描因瞬态网络/ASR/向量超时导致的失败文档，并按进程级去重最多自动触发一次重新解析。
func (s *Service) HealTransientFailedDocsOnce(ctx context.Context, reparseFn ReparseDocFunc) int {
	if s == nil || s.db == nil || reparseFn == nil || !s.db.Migrator().HasTable("knowledges") {
		return 0
	}
	var rows []FailedDocItem
	if err := s.db.WithContext(ctx).Table("knowledges").
		Select("tenant_id, id AS knowledge_id, title, COALESCE(error_message, '') AS error_message").
		Where("deleted_at IS NULL AND parse_status = ?", "failed").
		Limit(20).
		Find(&rows).Error; err != nil {
		return 0
	}
	healed := 0
	for _, r := range rows {
		if !isTransientParseError(r.ErrorMessage) {
			continue
		}
		key := "healed:" + r.KnowledgeID
		s.alertMu.Lock()
		already := s.alertedToday[key] != ""
		if !already {
			s.alertedToday[key] = "1"
		}
		s.alertMu.Unlock()
		if already {
			continue
		}
		if err := reparseFn(ctx, r.TenantID, r.KnowledgeID); err != nil {
			logger.Warnf(ctx, "[OpsMonitor] transient auto-reparse failed knowledge=%s: %v", r.KnowledgeID, err)
			continue
		}
		logger.Infof(ctx, "[OpsMonitor] transient auto-reparse triggered knowledge=%s title=%q", r.KnowledgeID, r.Title)
		healed++
	}
	return healed
}

// CheckOpsHealthOnce 巡检解析失败文档与近 1 小时问答链路异常激增，并按日签名去重推送企微运维告警。
func (s *Service) CheckOpsHealthOnce(ctx context.Context) OpsHealthReport {
	loc, locErr := time.LoadLocation("Asia/Shanghai")
	if locErr != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	nowLocal := time.Now().In(loc)
	todayKey := nowLocal.Format("2006-01-02")
	report := OpsHealthReport{CheckedAt: nowLocal}
	if s == nil || s.db == nil {
		return report
	}

	if s.db.Dialector.Name() == "postgres" {
		const opsLockKey int64 = 748291038479
		var acquired bool
		if err := s.db.WithContext(ctx).Raw("SELECT pg_try_advisory_lock(?)", opsLockKey).Scan(&acquired).Error; err != nil || !acquired {
			return report
		}
		defer func() { _ = s.db.Exec("SELECT pg_advisory_unlock(?)", opsLockKey).Error }()
	}

	// 1. 巡检解析失败文档
	if s.db.Migrator().HasTable("knowledges") {
		var total int64
		_ = s.db.WithContext(ctx).Table("knowledges").
			Where("deleted_at IS NULL AND parse_status = ?", "failed").
			Count(&total).Error
		report.FailedDocsCount = int(total)
		if total > 0 {
			var top []FailedDocItem
			_ = s.db.WithContext(ctx).Table("knowledges").
				Select("tenant_id, id AS knowledge_id, title, COALESCE(error_message, '') AS error_message").
				Where("deleted_at IS NULL AND parse_status = ?", "failed").
				Order("updated_at DESC").
				Limit(5).
				Find(&top).Error
			report.FailedDocs = top

			sigParts := make([]string, 0, len(top)+1)
			sigParts = append(sigParts, fmt.Sprintf("cnt=%d", total))
			lines := make([]string, 0, len(top))
			for _, d := range top {
				sigParts = append(sigParts, d.KnowledgeID)
				errShort := truncateRunes(strings.TrimSpace(d.ErrorMessage), 80)
				if errShort == "" {
					errShort = "未知解析错误"
				}
				lines = append(lines, fmt.Sprintf("- %s：%s", emptyOr(d.Title, d.KnowledgeID), errShort))
			}
			dedupeKey := "ops:failed_docs:" + shortHash(strings.Join(sigParts, "|"))
			if s.markAlertKeyOnce(dedupeKey, todayKey) {
				s.NotifyOpsAlert(ctx, OpsAlertEvent{
					Level:      "warning",
					Category:   "parse_failed",
					Title:      fmt.Sprintf("发现 %d 篇知识文档解析失败", total),
					Detail:     "\n" + strings.Join(lines, "\n"),
					ActionHint: "请检查 ASR/Embedding 服务连通性，并在知识库列表点击「重新解析」。",
				})
				report.OpsAlertsSent++
			}
		}
	}

	// 2. 巡检近 1 小时问答/模型链路异常激增（阈值 >= 3 次）
	if s.db.Migrator().HasTable("observability_traces") {
		since := time.Now().UTC().Add(-1 * time.Hour)
		var errTraces int64
		_ = s.db.WithContext(ctx).Table("observability_traces").
			Where("started_at >= ? AND (error_count > 0 OR status = ?)", since, "failed").
			Count(&errTraces).Error
		report.RecentErrorTraces = errTraces
		if errTraces >= 3 {
			hourBucket := nowLocal.Format("2006-01-02-15")
			if s.markAlertKeyOnce("ops:trace_errors", hourBucket) {
				s.NotifyOpsAlert(ctx, OpsAlertEvent{
					Level:      "critical",
					Category:   "model_error",
					Title:      fmt.Sprintf("近 1 小时问答链路出现 %d 次异常/模型报错", errTraces),
					Detail:     "系统监控检测到模型调用或检索链路连续出错，可能存在云端 API 超时、额度耗尽或代理中断。",
					ActionHint: "请打开「系统监控 → 最近问答链路」点击报错 Trace ID 查看详情，并核对网络与模型额度。",
				})
				report.OpsAlertsSent++
			}
		}
	}

	// 3. 巡检对外 HTTPS 证书有效期（<= 30 天预警，<= 14 天严重告警，按天去重）
	if tlsAddr := resolveOpsTLSAddr(); tlsAddr != "" {
		if subj, notAfter, daysLeft, err := ProbeTLSCertStatus(ctx, tlsAddr, false); err == nil {
			d := daysLeft
			report.TLSCertDaysLeft = &d
			if daysLeft <= 30 && s.markAlertKeyOnce("ops:tls_cert:"+tlsAddr, todayKey) {
				level := "warning"
				if daysLeft <= 14 {
					level = "critical"
				}
				s.NotifyOpsAlert(ctx, OpsAlertEvent{
					Level:    level,
					Category: "tls_cert",
					Title:    fmt.Sprintf("HTTPS 证书即将到期（剩余 %d 天）", daysLeft),
					Detail: fmt.Sprintf("目标：%s | 域名：%s | 到期时间：%s",
						tlsAddr, subj, notAfter.In(loc).Format("2006-01-02 15:04")),
					ActionHint: "请尽快在腾讯云 SSL 控制台续签并替换宿主机 Nginx 证书，避免网页端与 MCP 回调中断。",
				})
				report.OpsAlertsSent++
			}
		} else {
			logger.Warnf(ctx, "[InfoHub][OpsMonitor] TLS cert probe failed target=%s: %v", tlsAddr, err)
		}
	}

	// 4. 巡检企业微信智能机器人「消息」MCP 6 天续期提醒
	if s.CheckMCPRenewalReminderOnce(ctx, time.Now().UTC()) {
		report.MCPRenewalAlerted = true
		report.OpsAlertsSent++
	}

	return report
}

func resolveOpsTLSAddr() string {
	if raw := strings.TrimSpace(os.Getenv("INFOHUB_TLS_CHECK_ADDR")); raw != "" {
		return normalizeOpsTLSAddr(raw)
	}
	for _, k := range []string{"APP_EXTERNAL_URL", "FRONTEND_BASE_URL"} {
		raw := strings.TrimSpace(os.Getenv(k))
		if strings.HasPrefix(strings.ToLower(raw), "https://") {
			return normalizeOpsTLSAddr(raw)
		}
	}
	return ""
}

func normalizeOpsTLSAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(s), "https://") || strings.HasPrefix(strings.ToLower(s), "http://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			s = u.Host
		}
	}
	if _, _, err := net.SplitHostPort(s); err != nil {
		return net.JoinHostPort(s, "443")
	}
	return s
}

// ProbeTLSCertStatus 探测目标 HTTPS 端点的叶证书主体、到期时间与剩余天数。
func ProbeTLSCertStatus(ctx context.Context, addr string, insecureSkipVerify bool) (subject string, notAfter time.Time, daysLeft int, err error) {
	target := normalizeOpsTLSAddr(addr)
	host, _, splitErr := net.SplitHostPort(target)
	if splitErr != nil {
		return "", time.Time{}, 0, splitErr
	}
	dialCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	dialer := &tls.Dialer{
		Config: &tls.Config{
			ServerName:         host,
			InsecureSkipVerify: insecureSkipVerify, //nolint:gosec // 仅测试自签证书时显式传入 true
		},
	}
	conn, dErr := dialer.DialContext(dialCtx, "tcp", target)
	if dErr != nil {
		return "", time.Time{}, 0, dErr
	}
	defer conn.Close()

	tc, ok := conn.(*tls.Conn)
	if !ok || len(tc.ConnectionState().PeerCertificates) == 0 {
		return "", time.Time{}, 0, fmt.Errorf("no peer certificates presented by %s", target)
	}
	leaf := tc.ConnectionState().PeerCertificates[0]
	exp := leaf.NotAfter.UTC()
	return leaf.Subject.CommonName, exp, int(math.Floor(time.Until(exp).Hours() / 24)), nil
}

// StartOpsMonitorLoop 启动后台运维健康巡检与瞬态失败自愈循环（45 秒首次巡检，之后每 1 小时巡检一次）。
func (s *Service) StartOpsMonitorLoop(ctx context.Context, reparseFn ReparseDocFunc) {
	go func() {
		timer := time.NewTimer(45 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				_ = s.HealTransientFailedDocsOnce(ctx, reparseFn)
				_ = s.CheckOpsHealthOnce(ctx)
				timer.Reset(1 * time.Hour)
			}
		}
	}()
}

func (s *Service) markAlertKeyOnce(key, bucket string) bool {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	if s.alertedToday[key] == bucket {
		return false
	}
	s.alertedToday[key] = bucket
	return true
}

func shortHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:6])
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}
