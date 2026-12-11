package wecomnotify

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/logger"
)

// DocTransitionEvent 描述一次文档生命周期流转通知事件。
type DocTransitionEvent struct {
	TenantID    uint64
	KnowledgeID string
	DocNo       string
	DocVersion  string
	Event       string // submit_review | approve | reject | publish | archive
	Status      string
	ActorID     string
	SubmitterID string
	OwnerDeptID *int64
	Reason      string
}

// DualControlEvent 描述一次双人复核高危审批工单事件。
type DualControlEvent struct {
	TenantID    uint64
	RequestID   string
	Operation   string
	TargetRef   string
	Reason      string
	Stage       string // created | approved_step1 | approved_final | rejected
	InitiatorID string
	ActorID     string
}

// Config 控制审批通知开关、兜底管理群及到期预警天数。
type Config struct {
	Enabled        bool
	SidecarURL     string
	SidecarToken   string
	FallbackChatID string
	ExpiryDays     int
}

func ConfigFromEnv() Config {
	enabledRaw := strings.TrimSpace(strings.ToLower(os.Getenv("WEKNORA_APPROVAL_NOTIFY_ENABLED")))
	enabled := enabledRaw == "true" || enabledRaw == "1" || enabledRaw == "yes"
	sidecarURL := strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_URL"))
	token := strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN"))
	}
	expiryDays := 30
	if raw := strings.TrimSpace(os.Getenv("WEKNORA_APPROVAL_NOTIFY_EXPIRY_DAYS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 365 {
			expiryDays = v
		}
	}
	return Config{
		Enabled:        enabled && sidecarURL != "",
		SidecarURL:     sidecarURL,
		SidecarToken:   token,
		FallbackChatID: strings.TrimSpace(os.Getenv("WEKNORA_APPROVAL_NOTIFY_FALLBACK_CHAT_ID")),
		ExpiryDays:     expiryDays,
	}
}

// Service 负责收件人解析、卡片渲染、去重预警与异步推送。
type Service struct {
	db             *gorm.DB
	sender         Sender
	fallbackChatID string
	expiryDays     int
	syncDispatch   bool // 单元测试可开启同步派发

	alertMu      sync.Mutex
	alertedToday map[string]string // knowledge_id -> YYYY-MM-DD
}

func NewService(db *gorm.DB, sender Sender, fallbackChatID string, expiryDays int) *Service {
	if expiryDays <= 0 {
		expiryDays = 30
	}
	return &Service{
		db:             db,
		sender:         sender,
		fallbackChatID: strings.TrimSpace(fallbackChatID),
		expiryDays:     expiryDays,
		alertedToday:   make(map[string]string),
	}
}

var globalNotifier atomic.Pointer[Service]

// SetGlobalNotifier 注册全局审批通知器（未启用时保持 nil，所有钩子安静 no-op）。
func SetGlobalNotifier(svc *Service) {
	globalNotifier.Store(svc)
}

func NotifyDocTransition(ctx context.Context, ev DocTransitionEvent) {
	if svc := globalNotifier.Load(); svc != nil {
		svc.NotifyDocTransition(ctx, ev)
	}
}

func NotifyDualControl(ctx context.Context, ev DualControlEvent) {
	if svc := globalNotifier.Load(); svc != nil {
		svc.NotifyDualControl(ctx, ev)
	}
}

func (s *Service) dispatch(ctx context.Context, recipients []string, markdown string) {
	if s == nil || s.sender == nil || strings.TrimSpace(markdown) == "" {
		return
	}
	targets := dedupeNonEmpty(recipients)
	if len(targets) == 0 && s.fallbackChatID != "" {
		targets = []string{s.fallbackChatID}
	}
	if len(targets) == 0 {
		return
	}
	run := func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Errorf(context.Background(), "[WecomNotify] panic recovered: %v", r)
			}
		}()
		sendCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		delivered := 0
		usedFallback := false
		for _, target := range targets {
			if target == s.fallbackChatID {
				usedFallback = true
			}
			if err := s.sender.SendMarkdown(sendCtx, target, markdown); err != nil {
				logger.Warnf(sendCtx, "[WecomNotify] send to %s failed: %v", target, err)
			} else {
				delivered++
			}
		}
		if delivered == 0 && !usedFallback && s.fallbackChatID != "" {
			if err := s.sender.SendMarkdown(sendCtx, s.fallbackChatID, markdown); err != nil {
				logger.Warnf(sendCtx, "[WecomNotify] fallback send to %s failed: %v", s.fallbackChatID, err)
			}
		}
	}
	if s.syncDispatch {
		run()
		return
	}
	go run()
}

// NotifyDocTransition 发送文档提交审批、审批通过/驳回/发布通知。
func (s *Service) NotifyDocTransition(ctx context.Context, ev DocTransitionEvent) {
	if s == nil || s.sender == nil {
		return
	}
	docLabel := ev.DocNo
	if docLabel == "" {
		docLabel = ev.KnowledgeID
	}
	if ev.DocVersion != "" {
		docLabel += " (" + ev.DocVersion + ")"
	}

	switch ev.Event {
	case "submit_review":
		recipients := s.resolveDeptApproverWecomIDs(ctx, ev.TenantID, ev.OwnerDeptID, ev.ActorID)
		md := fmt.Sprintf(
			"**【文档待审批提醒】**\n> 文档：%s\n> 状态：待审核（in_review）\n> 提交人：%s\n> 说明：%s\n\n请前往「文档治理台」完成审批。",
			docLabel, ev.ActorID, emptyOr(ev.Reason, "无"),
		)
		s.dispatch(ctx, recipients, md)
	case "approve", "reject", "publish", "archive":
		targetUser := ev.SubmitterID
		if targetUser == "" {
			targetUser = ev.ActorID
		}
		recipients := s.resolveUserWecomIDs(ctx, ev.TenantID, []string{targetUser})
		actionName := map[string]string{
			"approve": "审批通过",
			"reject":  "已驳回",
			"publish": "已正式发布",
			"archive": "已归档",
		}[ev.Event]
		md := fmt.Sprintf(
			"**【文档审批结果通知】**\n> 文档：%s\n> 结果：%s（当前状态：%s）\n> 处理人：%s\n> 备注：%s",
			docLabel, actionName, ev.Status, ev.ActorID, emptyOr(ev.Reason, "无"),
		)
		s.dispatch(ctx, recipients, md)
	}
}

// NotifyDualControl 发送双人复核高危操作工单通知。
func (s *Service) NotifyDualControl(ctx context.Context, ev DualControlEvent) {
	if s == nil || s.sender == nil {
		return
	}
	switch ev.Stage {
	case "created":
		recipients := s.resolveSystemAdminWecomIDs(ctx, ev.InitiatorID)
		md := fmt.Sprintf(
			"**【高危操作双人复核待审】**\n> 工单 ID：`%s`\n> 受控操作：`%s`\n> 目标对象：%s\n> 发起人：%s\n> 原因：%s\n\n需**两位不同系统管理员**在「审计与风控控制台」分别登录确认。",
			ev.RequestID, ev.Operation, emptyOr(ev.TargetRef, "无"), ev.InitiatorID, emptyOr(ev.Reason, "无"),
		)
		s.dispatch(ctx, recipients, md)
	case "approved_step1":
		recipients := s.resolveSystemAdminWecomIDs(ctx, ev.InitiatorID, ev.ActorID)
		md := fmt.Sprintf(
			"**【双人复核进度提醒（1/2 已确认）】**\n> 工单 ID：`%s`\n> 操作：`%s`\n> 一审确认人：%s\n\n仍需**第二位不同系统管理员**完成终审确认。",
			ev.RequestID, ev.Operation, ev.ActorID,
		)
		s.dispatch(ctx, recipients, md)
	case "approved_final":
		recipients := s.resolveUserWecomIDs(ctx, ev.TenantID, []string{ev.InitiatorID})
		md := fmt.Sprintf(
			"**【双人复核已通过（2/2）】**\n> 工单 ID：`%s`\n> 操作：`%s`\n> 终审人：%s\n\n请前往控制台领取一次性审批令牌并执行操作。",
			ev.RequestID, ev.Operation, ev.ActorID,
		)
		s.dispatch(ctx, recipients, md)
	case "rejected":
		recipients := s.resolveUserWecomIDs(ctx, ev.TenantID, []string{ev.InitiatorID})
		md := fmt.Sprintf(
			"**【双人复核工单已驳回】**\n> 工单 ID：`%s`\n> 操作：`%s`\n> 驳回人：%s",
			ev.RequestID, ev.Operation, ev.ActorID,
		)
		s.dispatch(ctx, recipients, md)
	}
}

// StartExpiryReminderLoop 启动每日文档到期预警循环（通过 PG 咨询锁防多副本重复轰炸）。
func (s *Service) StartExpiryReminderLoop(ctx context.Context) {
	go func() {
		// 启动后 1 分钟首次巡检，之后每 6 小时巡检一次（按日去重，每日最多推 1 次）。
		timer := time.NewTimer(1 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				s.CheckExpiringOnce(ctx)
				timer.Reset(6 * time.Hour)
			}
		}
	}()
}

// CheckExpiringOnce 扫描已过期及即将失效的已发布受控文档，按「已逾期 / 紧急临期(≤7天) / 常规临期」分级并按日去重发送企微预警。
func (s *Service) CheckExpiringOnce(ctx context.Context) int {
	if s == nil || s.db == nil || s.sender == nil {
		return 0
	}
	if s.db.Dialector.Name() == "postgres" {
		const lockKey int64 = 748291038473
		var acquired bool
		if err := s.db.WithContext(ctx).Raw("SELECT pg_try_advisory_lock(?)", lockKey).Scan(&acquired).Error; err != nil || !acquired {
			return 0
		}
		defer func() { _ = s.db.Exec("SELECT pg_advisory_unlock(?)", lockKey).Error }()
	}

	loc, locErr := time.LoadLocation("Asia/Shanghai")
	if locErr != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	nowLocal := time.Now().In(loc)
	now := nowLocal.UTC()
	horizon := now.Add(time.Duration(s.expiryDays) * 24 * time.Hour)
	todayKey := nowLocal.Format("2006-01-02")

	var rows []struct {
		TenantID    uint64     `gorm:"column:tenant_id"`
		KnowledgeID string     `gorm:"column:knowledge_id"`
		DocNo       string     `gorm:"column:doc_no"`
		DocVersion  string     `gorm:"column:doc_version"`
		OwnerDeptID *int64     `gorm:"column:owner_dept_id"`
		EffectiveTo *time.Time `gorm:"column:effective_to"`
	}
	q := s.db.WithContext(ctx).Table("doc_lifecycle AS dl").
		Select("dl.tenant_id, dl.knowledge_id, dl.doc_no, dl.doc_version, dl.owner_dept_id, dl.effective_to").
		Where("dl.status = ? AND dl.effective_to IS NOT NULL AND dl.effective_to <= ?", "published", horizon)
	// 若存在 knowledges 表，过滤已软删除的文档，避免误报。
	if s.db.Migrator().HasTable("knowledges") {
		q = q.Joins("JOIN knowledges AS k ON k.id = dl.knowledge_id AND k.deleted_at IS NULL")
	}
	if err := q.Find(&rows).Error; err != nil {
		return 0
	}

	sent := 0
	for _, r := range rows {
		if r.EffectiveTo == nil {
			continue
		}
		diffHours := r.EffectiveTo.Sub(now).Hours()
		tier := "warning"
		title := "**【受控文档临期预警】**"
		var statusLine string
		if diffHours < 0 {
			overdueDays := int((-diffHours)/24) + 1
			tier = "expired"
			title = "**【受控文档已过期告警】**"
			statusLine = fmt.Sprintf("已逾期 %d 天（失效日期：%s）", overdueDays, r.EffectiveTo.In(loc).Format("2006-01-02"))
		} else {
			daysLeft := int(diffHours / 24)
			if daysLeft <= 7 {
				tier = "urgent"
				title = "**【受控文档紧急临期提醒（≤7天）】**"
			}
			statusLine = fmt.Sprintf("到期日期：%s（剩余 %d 天）", r.EffectiveTo.In(loc).Format("2006-01-02"), daysLeft)
		}

		dedupeKey := r.KnowledgeID + ":" + tier
		s.alertMu.Lock()
		already := s.alertedToday[dedupeKey] == todayKey
		if !already {
			s.alertedToday[dedupeKey] = todayKey
		}
		s.alertMu.Unlock()
		if already {
			continue
		}

		label := emptyOr(r.DocNo, r.KnowledgeID)
		if r.DocVersion != "" {
			label += " (" + r.DocVersion + ")"
		}
		md := fmt.Sprintf(
			"%s\n> 文档：%s\n> 状态：%s\n\n请责任部门及时前往「文档治理台」完成评审续期、换版发布或归档停用。",
			title, label, statusLine,
		)
		recipients := s.resolveDeptApproverWecomIDs(ctx, r.TenantID, r.OwnerDeptID, "")
		s.dispatch(ctx, recipients, md)
		sent++
	}
	return sent
}

func (s *Service) resolveUserWecomIDs(ctx context.Context, _ uint64, localUserIDs []string) []string {
	if s.db == nil || len(localUserIDs) == 0 {
		return nil
	}
	cleaned := dedupeNonEmpty(localUserIDs)
	if len(cleaned) == 0 {
		return nil
	}
	// 单企业模式下 wecom_user 为全局企微通讯录表（无 tenant_id 列），按 local_user_id 精确关联活跃成员。
	var ids []string
	_ = s.db.WithContext(ctx).Table("wecom_user").
		Select("userid").
		Where("local_user_id IN ? AND status = ? AND deleted_at IS NULL", cleaned, "active").
		Pluck("userid", &ids).Error
	return dedupeNonEmpty(ids)
}

func (s *Service) resolveDeptApproverWecomIDs(ctx context.Context, _ uint64, deptID *int64, excludeLocalUserID string) []string {
	if s.db == nil {
		return nil
	}
	var ids []string
	// 关联真实表 user_dept_map (user_id -> wecom_user.id, dept_id)，查找归属该部门的活跃企微成员。
	if deptID != nil && *deptID > 0 {
		q := s.db.WithContext(ctx).Table("wecom_user AS wu").
			Select("wu.userid").
			Joins("JOIN user_dept_map AS udm ON udm.user_id = wu.id").
			Where("wu.status = ? AND wu.deleted_at IS NULL AND udm.dept_id = ?", "active", *deptID)
		if excludeLocalUserID != "" {
			q = q.Where("(wu.local_user_id IS NULL OR wu.local_user_id != ?)", excludeLocalUserID)
		}
		_ = q.Limit(20).Pluck("wu.userid", &ids).Error
	}
	if len(ids) == 0 {
		ids = s.resolveSystemAdminWecomIDs(ctx, excludeLocalUserID)
	}
	return dedupeNonEmpty(ids)
}

func (s *Service) resolveSystemAdminWecomIDs(ctx context.Context, excludeLocalUserIDs ...string) []string {
	if s.db == nil {
		return nil
	}
	excluded := make(map[string]struct{}, len(excludeLocalUserIDs))
	for _, id := range excludeLocalUserIDs {
		if id = strings.TrimSpace(id); id != "" {
			excluded[id] = struct{}{}
		}
	}
	var adminIDs []string
	_ = s.db.WithContext(ctx).Table("users").
		Select("id").
		Where("is_system_admin = ? AND is_system_auditor = ? AND is_active = ? AND status != ? AND deleted_at IS NULL",
			true, false, true, "disabled").
		Pluck("id", &adminIDs).Error
	filtered := make([]string, 0, len(adminIDs))
	for _, id := range adminIDs {
		if _, skip := excluded[id]; !skip {
			filtered = append(filtered, id)
		}
	}
	return s.resolveUserWecomIDs(ctx, 0, filtered)
}

func dedupeNonEmpty(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func emptyOr(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}
