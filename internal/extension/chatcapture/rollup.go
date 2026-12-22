package chatcapture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// PeriodSummarizer 是 WindowSummarizer 的可选扩展接口，
// 用于将下级周期归档（如多份群聊日报）二次汇总提炼为周报或月报。
type PeriodSummarizer interface {
	SummarizePeriod(
		ctx context.Context,
		tenantID uint64,
		groupName, periodType, periodLabel string,
		level types.SensitivityLevel,
		childArchives []PeriodArchive,
	) (string, error)
}

var (
	archiveLocOnce sync.Once
	archiveLoc     *time.Location
)

// archiveLocation 返回用于划分自然日/自然周/自然月的中国标准时区（UTC+8）。
// 在缺少 tzdata 的精简容器中自动退回 FixedZone("CST", +8h)，避免时区漂移导致跨天错位。
func archiveLocation() *time.Location {
	archiveLocOnce.Do(func() {
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			loc = time.FixedZone("CST", 8*3600)
		}
		archiveLoc = loc
	})
	return archiveLoc
}

func dailyPeriodKey(t time.Time) string {
	return t.In(archiveLocation()).Format("2006-01-02")
}

func weeklyPeriodKey(t time.Time) (string, int, int) {
	y, w := t.In(archiveLocation()).ISOWeek()
	return fmt.Sprintf("%04d-W%02d", y, w), y, w
}

func monthlyPeriodKey(t time.Time) string {
	return t.In(archiveLocation()).Format("2006-01")
}

// weeklyDateRange 返回给定 ISO 年份与周次对应的周一至周日 7 个 YYYY-MM-DD 键与起止时间。
func weeklyDateRange(isoYear, isoWeek int) ([]string, time.Time, time.Time) {
	loc := archiveLocation()
	// ISO-8601 规定 1 月 4 日恒位于当年第 1 周。
	jan4 := time.Date(isoYear, time.January, 4, 0, 0, 0, 0, loc)
	wd := int(jan4.Weekday())
	if wd == 0 {
		wd = 7
	}
	week1Mon := jan4.AddDate(0, 0, -(wd - 1))
	mon := week1Mon.AddDate(0, 0, (isoWeek-1)*7)
	keys := make([]string, 7)
	for i := 0; i < 7; i++ {
		keys[i] = mon.AddDate(0, 0, i).Format("2006-01-02")
	}
	return keys, mon, mon.AddDate(0, 0, 6)
}

func sanitizeArchiveTitlePart(raw string) string {
	s := strings.TrimSpace(raw)
	replacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_",
		"\"", "", "<", "", ">", "", "|", "_", "\r", " ", "\n", " ", "\x00", "",
	)
	s = strings.TrimSpace(replacer.Replace(s))
	if s == "" {
		return "未命名群聊"
	}
	return s
}

func formatMonthLabel(monthKey string) string {
	parts := strings.Split(monthKey, "-")
	if len(parts) == 2 {
		if m, err := strconv.Atoi(parts[1]); err == nil {
			return fmt.Sprintf("%s年%02d月", parts[0], m)
		}
	}
	return monthKey
}

type weekRef struct {
	Key  string
	Year int
	Week int
}

// RollupGroupArchives 对指定群自 since 起的全部有效消息执行「日 -> 周 -> 月」三级分层幂等归档：
// 1. 同一自然日/自然周/自然月在目标知识库内严格只保留 1 份最新文档（旧文档自动替换删除，无碎片）；
// 2. 内容哈希未变化时直接跳过（零 LLM 调用、零重复入库）；
// 3. 敏感群严格沿用 Stage 2 混合部署路由（本地模型提炼），非敏感群可按策略使用云端模型。
func (s *Service) RollupGroupArchives(
	ctx context.Context,
	tenantID uint64,
	gcfg *GroupConfig,
	since time.Time,
) (*RollupResult, error) {
	if tenantID == 0 {
		return nil, fmt.Errorf("tenant_id is required")
	}
	if gcfg == nil || strings.TrimSpace(gcfg.ChatID) == "" {
		return nil, fmt.Errorf("group config is required")
	}
	kbID := strings.TrimSpace(gcfg.TargetKBID)
	if kbID == "" {
		kbID = strings.TrimSpace(s.config.KBID)
	}
	if kbID == "" {
		return nil, fmt.Errorf("target kb_id is required for rollup")
	}
	groupName := strings.TrimSpace(gcfg.GroupName)
	if groupName == "" {
		groupName = gcfg.ChatID
	}
	safeGroupName := sanitizeArchiveTitlePart(groupName)
	sensitivity := types.SensitivitySensitive
	if gcfg.SensitivityLevel != "" {
		sensitivity, _ = types.FailClosedSensitivityLevel(string(gcfg.SensitivityLevel))
	}

	if !since.IsZero() {
		loc := archiveLocation()
		localSince := since.In(loc)
		since = time.Date(localSince.Year(), localSince.Month(), localSince.Day(), 0, 0, 0, 0, loc)
	}
	rawMsgs, err := s.store.ListGroupMessagesSince(ctx, tenantID, gcfg.ChatID, since)
	if err != nil {
		return nil, err
	}

	res := &RollupResult{
		ChatID:    gcfg.ChatID,
		GroupName: groupName,
	}

	dayBuckets := make(map[string][]Candidate)
	weekSet := make(map[string]weekRef)
	monthSet := make(map[string]struct{})

	for _, m := range rawMsgs {
		if m.Blocked || m.Status == CandidateBlocked {
			continue
		}
		if m.MessageType == MessageVoice && strings.TrimSpace(m.ASRText) == "" {
			continue
		}
		if isNoiseMessage(m.Text, m.ASRText) {
			continue
		}
		m.MsgID = NormalizeMsgID(m)
		ts := m.CreatedAt
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		dKey := dailyPeriodKey(ts)
		dayBuckets[dKey] = append(dayBuckets[dKey], m)

		wKey, isoY, isoW := weeklyPeriodKey(ts)
		weekSet[wKey] = weekRef{Key: wKey, Year: isoY, Week: isoW}

		mKey := monthlyPeriodKey(ts)
		monthSet[mKey] = struct{}{}
	}
	if len(dayBuckets) == 0 {
		return res, nil
	}

	// 1) 日报层（Daily）：按自然日顺序处理，确保当日新增消息自动覆盖更新当天唯一日报。
	dayKeys := make([]string, 0, len(dayBuckets))
	for k := range dayBuckets {
		dayKeys = append(dayKeys, k)
	}
	sort.Strings(dayKeys)

	for _, dayKey := range dayKeys {
		msgs := dayBuckets[dayKey]
		sort.Slice(msgs, func(i, j int) bool {
			if !msgs[i].CreatedAt.Equal(msgs[j].CreatedAt) {
				return msgs[i].CreatedAt.Before(msgs[j].CreatedAt)
			}
			return msgs[i].MsgID < msgs[j].MsgID
		})
		hash := hashDailyMessages(groupName, dayKey, msgs)
		title := fmt.Sprintf("【群聊日报】%s-%s", safeGroupName, dayKey)
		changed, err := s.upsertPeriodDocument(ctx, periodUpsertParams{
			TenantID:    tenantID,
			ChatID:      gcfg.ChatID,
			GroupName:   groupName,
			PeriodType:  PeriodDaily,
			PeriodKey:   dayKey,
			Title:       title,
			TargetKBID:  kbID,
			Sensitivity: sensitivity,
			ContentHash: hash,
			SourceCount: len(msgs),
			BuildMarkdown: func() string {
				return s.buildDailyArchiveMarkdown(ctx, tenantID, groupName, gcfg.ChatID, dayKey, sensitivity, msgs)
			},
		})
		if err != nil {
			return res, err
		}
		if changed {
			res.DailyUpdated++
			res.Titles = append(res.Titles, title)
		} else {
			res.Skipped++
		}
	}

	// 2) 周报层（Weekly）：基于该 ISO 自然周内的全部日报聚合为唯一周报。
	weekKeys := make([]string, 0, len(weekSet))
	for k := range weekSet {
		weekKeys = append(weekKeys, k)
	}
	sort.Strings(weekKeys)

	for _, wKey := range weekKeys {
		ref := weekSet[wKey]
		spanDayKeys, mon, sun := weeklyDateRange(ref.Year, ref.Week)
		dailies, err := s.store.ListPeriodArchivesByKeys(ctx, tenantID, gcfg.ChatID, PeriodDaily, spanDayKeys)
		if err != nil {
			return res, err
		}
		if len(dailies) == 0 {
			continue
		}
		totalMsgs := 0
		for _, d := range dailies {
			totalMsgs += d.SourceCount
		}
		label := fmt.Sprintf("%04d年第%02d周(%s~%s)", ref.Year, ref.Week, mon.Format("01.02"), sun.Format("01.02"))
		title := fmt.Sprintf("【群聊周报】%s-%s", safeGroupName, label)
		hash := hashChildArchives(PeriodWeekly, groupName, wKey, dailies)
		changed, err := s.upsertPeriodDocument(ctx, periodUpsertParams{
			TenantID:    tenantID,
			ChatID:      gcfg.ChatID,
			GroupName:   groupName,
			PeriodType:  PeriodWeekly,
			PeriodKey:   wKey,
			Title:       title,
			TargetKBID:  kbID,
			Sensitivity: sensitivity,
			ContentHash: hash,
			SourceCount: totalMsgs,
			BuildMarkdown: func() string {
				return s.buildHigherPeriodMarkdown(ctx, tenantID, groupName, gcfg.ChatID, PeriodWeekly, label, sensitivity, dailies)
			},
		})
		if err != nil {
			return res, err
		}
		if changed {
			res.WeeklyUpdated++
			res.Titles = append(res.Titles, title)
		} else {
			res.Skipped++
		}
	}

	// 3) 月报层（Monthly）：基于该自然月内的全部日报聚合为唯一月报。
	monthKeys := make([]string, 0, len(monthSet))
	for k := range monthSet {
		monthKeys = append(monthKeys, k)
	}
	sort.Strings(monthKeys)

	for _, mKey := range monthKeys {
		dailies, err := s.store.ListPeriodArchivesByPrefix(ctx, tenantID, gcfg.ChatID, PeriodDaily, mKey+"-")
		if err != nil {
			return res, err
		}
		if len(dailies) == 0 {
			continue
		}
		totalMsgs := 0
		for _, d := range dailies {
			totalMsgs += d.SourceCount
		}
		label := formatMonthLabel(mKey)
		title := fmt.Sprintf("【群聊月报】%s-%s", safeGroupName, label)
		hash := hashChildArchives(PeriodMonthly, groupName, mKey, dailies)
		changed, err := s.upsertPeriodDocument(ctx, periodUpsertParams{
			TenantID:    tenantID,
			ChatID:      gcfg.ChatID,
			GroupName:   groupName,
			PeriodType:  PeriodMonthly,
			PeriodKey:   mKey,
			Title:       title,
			TargetKBID:  kbID,
			Sensitivity: sensitivity,
			ContentHash: hash,
			SourceCount: totalMsgs,
			BuildMarkdown: func() string {
				return s.buildHigherPeriodMarkdown(ctx, tenantID, groupName, gcfg.ChatID, PeriodMonthly, label, sensitivity, dailies)
			},
		})
		if err != nil {
			return res, err
		}
		if changed {
			res.MonthlyUpdated++
			res.Titles = append(res.Titles, title)
		} else {
			res.Skipped++
		}
	}

	return res, nil
}

type periodUpsertParams struct {
	TenantID      uint64
	ChatID        string
	GroupName     string
	PeriodType    string
	PeriodKey     string
	Title         string
	TargetKBID    string
	Sensitivity   types.SensitivityLevel
	ContentHash   string
	SourceCount   int
	BuildMarkdown func() string
}

func (s *Service) upsertPeriodDocument(ctx context.Context, p periodUpsertParams) (bool, error) {
	existing, err := s.store.GetPeriodArchive(ctx, p.TenantID, p.ChatID, p.PeriodType, p.PeriodKey)
	if err != nil {
		return false, err
	}
	if existing != nil &&
		existing.ContentHash == p.ContentHash &&
		existing.TargetKBID == p.TargetKBID &&
		strings.TrimSpace(existing.KnowledgeID) != "" {
		state := s.store.GetKnowledgeParseState(ctx, p.TenantID, existing.KnowledgeID)
		if !shouldHealArchiveKnowledge(state, time.Now().UTC()) {
			return false, nil
		}
		logger.Infof(ctx, "[ChatCapture] self-healing archive knowledge=%s chat=%s period=%s/%s exists=%v parse_status=%s",
			existing.KnowledgeID, p.ChatID, p.PeriodType, p.PeriodKey, state.Exists, state.ParseStatus)
	}

	fullMD := p.BuildMarkdown()
	filename, header, err := markdownFileHeader(p.Title, fullMD)
	if err != nil {
		return false, err
	}
	meta := map[string]string{
		"source_system": "wecom_chat_capture",
		"chat_id":       p.ChatID,
		"group_name":    p.GroupName,
		"period_type":   p.PeriodType,
		"period_key":    p.PeriodKey,
		"external_id":   fmt.Sprintf("chat-archive:%s:%s:%s", p.ChatID, p.PeriodType, p.PeriodKey),
	}
	createdDoc, err := s.knowledge.CreateKnowledgeFromFile(
		ctx, p.TargetKBID, header, meta, nil, filename, nil, channelChatCapture, nil,
	)
	if err != nil {
		return false, err
	}
	newKnowledgeID := ""
	if createdDoc != nil {
		newKnowledgeID = createdDoc.ID
	}
	s.store.ApplyDocSensitivity(ctx, p.TenantID, newKnowledgeID, p.Sensitivity)

	oldKnowledgeID := ""
	if existing != nil && existing.KnowledgeID != "" && existing.KnowledgeID != newKnowledgeID {
		oldKnowledgeID = existing.KnowledgeID
	}

	archive := &PeriodArchive{
		TenantID:        p.TenantID,
		ChatID:          p.ChatID,
		GroupName:       p.GroupName,
		PeriodType:      p.PeriodType,
		PeriodKey:       p.PeriodKey,
		TargetKBID:      p.TargetKBID,
		KnowledgeID:     newKnowledgeID,
		ContentHash:     p.ContentHash,
		SummaryMarkdown: fullMD,
		SourceCount:     p.SourceCount,
	}
	if err := s.store.UpsertPeriodArchive(ctx, archive); err != nil {
		return false, err
	}
	if oldKnowledgeID != "" {
		delCtx := ctx
		if granted, gErr := access.WithKBTaskWrite(ctx, &types.KnowledgeBase{ID: p.TargetKBID, TenantID: p.TenantID}, p.TenantID); gErr == nil {
			delCtx = granted
		}
		if delErr := s.knowledge.DeleteKnowledge(delCtx, oldKnowledgeID); delErr != nil {
			logger.Warnf(ctx, "[ChatCapture] delete superseded archive knowledge %s failed: %v", oldKnowledgeID, delErr)
		}
	}
	return true, nil
}

func shouldHealArchiveKnowledge(state KnowledgeParseState, now time.Time) bool {
	if !state.Checked {
		return false
	}
	if !state.Exists {
		return true
	}
	if !strings.EqualFold(state.ParseStatus, "failed") {
		return false
	}
	if state.UpdatedAt.IsZero() {
		return true
	}
	return now.Sub(state.UpdatedAt) >= defaultFailedParseHealCooldown
}

func (s *Service) buildDailyArchiveMarkdown(
	ctx context.Context,
	tenantID uint64,
	groupName, chatID, dayKey string,
	sensitivity types.SensitivityLevel,
	msgs []Candidate,
) string {
	var body string
	if s.summarizer != nil {
		if text, err := s.summarizer.Summarize(ctx, tenantID, groupName, sensitivity, msgs); err == nil && strings.TrimSpace(text) != "" {
			body = strings.TrimSpace(text)
		} else if err != nil {
			logger.Warnf(ctx, "[ChatCapture] daily LLM summarizer fallback for %s %s: %v", chatID, dayKey, err)
		}
	}
	if body == "" {
		body = buildDeterministicDailyDigest(groupName, chatID, dayKey, msgs)
	}

	participants := collectParticipants(msgs)
	var b strings.Builder
	fmt.Fprintf(&b, "# 【群聊日报】%s（%s）\n\n", groupName, dayKey)
	fmt.Fprintf(&b, "- **群名称**：%s\n", groupName)
	fmt.Fprintf(&b, "- **群 ID**：`%s`\n", chatID)
	fmt.Fprintf(&b, "- **归档周期**：自然日 %s\n", dayKey)
	fmt.Fprintf(&b, "- **有效消息数**：%d 条（含文字与语音转写，已自动过滤水聊）\n", len(msgs))
	if len(participants) > 0 {
		fmt.Fprintf(&b, "- **主要参与人**：%s\n", strings.Join(participants, "、"))
	}
	fmt.Fprintf(&b, "- **密级**：%s\n", sensitivity)
	fmt.Fprintf(&b, "- **更新时间**：%s\n\n---\n\n", time.Now().In(archiveLocation()).Format("2006-01-02 15:04:05"))
	b.WriteString(body)
	b.WriteString("\n")
	return b.String()
}

func (s *Service) buildHigherPeriodMarkdown(
	ctx context.Context,
	tenantID uint64,
	groupName, chatID, periodType, periodLabel string,
	sensitivity types.SensitivityLevel,
	dailies []PeriodArchive,
) string {
	kindLabel := "周报"
	if periodType == PeriodMonthly {
		kindLabel = "月报"
	}
	var body string
	if ps, ok := s.summarizer.(PeriodSummarizer); ok && ps != nil {
		if text, err := ps.SummarizePeriod(ctx, tenantID, groupName, periodType, periodLabel, sensitivity, dailies); err == nil && strings.TrimSpace(text) != "" {
			body = strings.TrimSpace(text)
		} else if err != nil {
			logger.Warnf(ctx, "[ChatCapture] %s LLM rollup fallback for %s %s: %v", periodType, chatID, periodLabel, err)
		}
	}
	if body == "" {
		body = buildDeterministicPeriodRollup(groupName, periodType, periodLabel, dailies)
	}

	coveredDates := make([]string, 0, len(dailies))
	totalMsgs := 0
	for _, d := range dailies {
		coveredDates = append(coveredDates, d.PeriodKey)
		totalMsgs += d.SourceCount
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# 【群聊%s】%s（%s）\n\n", kindLabel, groupName, periodLabel)
	fmt.Fprintf(&b, "- **群名称**：%s\n", groupName)
	fmt.Fprintf(&b, "- **群 ID**：`%s`\n", chatID)
	fmt.Fprintf(&b, "- **归档周期**：%s（覆盖 %d 个活跃日：%s）\n", periodLabel, len(coveredDates), strings.Join(coveredDates, "、"))
	fmt.Fprintf(&b, "- **累计有效消息数**：%d 条\n", totalMsgs)
	fmt.Fprintf(&b, "- **密级**：%s\n", sensitivity)
	fmt.Fprintf(&b, "- **更新时间**：%s\n\n---\n\n", time.Now().In(archiveLocation()).Format("2006-01-02 15:04:05"))
	b.WriteString(body)
	b.WriteString("\n")
	return b.String()
}

var ephemeralMediaIDRE = regexp.MustCompile(`\s*\(media_id:[A-Za-z0-9_\-=+/]+\)`)

func stripEphemeralMediaID(raw string) string {
	return strings.TrimSpace(ephemeralMediaIDRE.ReplaceAllString(raw, ""))
}

func buildDeterministicDailyDigest(groupName, chatID, dayKey string, messages []Candidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s 关键对话记录（%s）\n\n", dayKey, groupName)
	loc := archiveLocation()
	for _, m := range messages {
		tag := "文字"
		body := stripEphemeralMediaID(m.Text)
		switch m.MessageType {
		case MessageVoice:
			tag = "语音转写"
			body = strings.TrimSpace(m.ASRText)
		case MessageFile:
			tag = "文件"
		case MessageImage:
			tag = "图片"
		}
		sender := strings.TrimSpace(m.Sender)
		if sender == "" {
			sender = "群成员"
		}
		fmt.Fprintf(&b, "- **[%s] %s（%s）**：%s\n", m.CreatedAt.In(loc).Format("15:04"), sender, tag, body)
	}
	return b.String()
}

func buildDeterministicPeriodRollup(groupName, periodType, periodLabel string, dailies []PeriodArchive) string {
	var b strings.Builder
	kind := "本周"
	if periodType == PeriodMonthly {
		kind = "本月"
	}
	fmt.Fprintf(&b, "## %s关键事件时间线（%s · %s）\n\n", kind, groupName, periodLabel)
	for _, d := range dailies {
		fmt.Fprintf(&b, "### %s（有效消息 %d 条）\n\n", d.PeriodKey, d.SourceCount)
		excerpt := stripArchiveBanner(d.SummaryMarkdown)
		if len(excerpt) > 2500 {
			excerpt = string([]rune(excerpt)[:800]) + "\n...(详见当日群聊日报)"
		}
		b.WriteString(strings.TrimSpace(excerpt))
		b.WriteString("\n\n")
	}
	return b.String()
}

func stripArchiveBanner(md string) string {
	idx := strings.Index(md, "\n---\n")
	if idx >= 0 {
		return strings.TrimSpace(md[idx+5:])
	}
	return strings.TrimSpace(md)
}

func collectParticipants(msgs []Candidate) []string {
	seen := make(map[string]struct{}, len(msgs))
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		s := strings.TrimSpace(m.Sender)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func hashDailyMessages(groupName, dayKey string, msgs []Candidate) string {
	h := sha256.New()
	h.Write([]byte("daily|v1|" + groupName + "|" + dayKey + "|"))
	for _, m := range msgs {
		h.Write([]byte(m.MsgID + "|" + m.Sender + "|" + string(m.MessageType) + "|" +
			stripEphemeralMediaID(m.Text) + "|" + strings.TrimSpace(m.ASRText) + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashChildArchives(periodType, groupName, periodKey string, children []PeriodArchive) string {
	h := sha256.New()
	h.Write([]byte(periodType + "|v1|" + groupName + "|" + periodKey + "|"))
	for _, c := range children {
		h.Write([]byte(c.PeriodKey + "|" + c.ContentHash + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}
