package chatcapture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/extension/modelrouter"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/models/chat"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/google/uuid"
)

const channelChatCapture = "chat-capture"

var (
	ErrGroupNotAllowed = errors.New("chatcapture: group is not whitelisted or configured")
	ErrControlled      = errors.New("chatcapture: controlled content blocked")
	ErrASRPending      = errors.New("chatcapture: voice candidate has no transcript")
)

// SourceProvider returns structured chat messages (text + ASR-transcribed voice + file/image refs).
type SourceProvider interface {
	Fetch(ctx context.Context, tenantID uint64, groupID string, hours int) ([]Candidate, error)
}

// MediaDownloader is an optional interface implemented by providers that can
// download chat file/image attachments by WeCom media_id.
type MediaDownloader interface {
	DownloadMedia(ctx context.Context, mediaID, fileName string) (resolvedName, mimeType string, data []byte, err error)
}

// ActiveGroupSession 描述企微智能机器人当前加入的一个群聊会话（按最后消息时间倒序）。
type ActiveGroupSession struct {
	ChatID      string `json:"chat_id"`
	GroupName   string `json:"group_name"`
	LastMsgTime string `json:"last_msg_time"`
}

// GroupSessionDiscoverer 是 SourceProvider 的可选扩展接口，用于实时发现机器人已加入的群聊与当前最活跃群。
type GroupSessionDiscoverer interface {
	ListActiveGroupSessions(ctx context.Context) ([]ActiveGroupSession, error)
}

// WindowSummarizer abstracts LLM summarization of a batch of group messages
// while honoring Stage 2 hybrid sensitivity routing.
type WindowSummarizer interface {
	Summarize(ctx context.Context, tenantID uint64, groupName string, level types.SensitivityLevel, messages []Candidate) (string, error)
}

type Service struct {
	store           *Store
	knowledge       interfaces.KnowledgeService
	source          SourceProvider
	config          Config
	summarizer      WindowSummarizer
	textExtractor   AttachmentTextExtractor
	fileSvc         interfaces.FileService
	resourceCatalog interfaces.ResourceCatalog
}

func NewService(store *Store, knowledge interfaces.KnowledgeService, source SourceProvider, cfg Config) *Service {
	if source == nil {
		source = NewFixtureProvider()
	}
	return &Service{store: store, knowledge: knowledge, source: source, config: cfg}
}

// SetSummarizer 注入支持混合部署密级路由的总结器（可选；未注入时退化为确定性结构化摘要）。
func (s *Service) SetSummarizer(sum WindowSummarizer) {
	s.summarizer = sum
}

// SetGalleryStorage 注入文件存储与资源目录，用于将群聊图片同步落盘并投影至知识库画廊。
func (s *Service) SetGalleryStorage(fileSvc interfaces.FileService, catalog interfaces.ResourceCatalog) {
	s.fileSvc = fileSvc
	s.resourceCatalog = catalog
}

// Store 返回底层持久化存储，供 MCP 群聊精确时间段查询复用。
func (s *Service) Store() *Store {
	if s == nil {
		return nil
	}
	return s.store
}

// DownloadMedia 通过底层企微 Sidecar 下载群聊文件或图片附件字节。
func (s *Service) DownloadMedia(ctx context.Context, mediaID, fileName string) (string, string, []byte, error) {
	if s == nil || s.source == nil {
		return "", "", nil, fmt.Errorf("chatcapture service not initialized")
	}
	dl, ok := s.source.(MediaDownloader)
	if !ok {
		return "", "", nil, fmt.Errorf("current chat capture provider does not support media download")
	}
	return dl.DownloadMedia(ctx, mediaID, fileName)
}

// ListActiveGroupSessions 通过企微 Sidecar 拉取智能机器人所在的全部群聊（按最后活跃时间倒序）。
func (s *Service) ListActiveGroupSessions(ctx context.Context) ([]ActiveGroupSession, error) {
	if s == nil || s.source == nil {
		return nil, nil
	}
	disc, ok := s.source.(GroupSessionDiscoverer)
	if !ok {
		return nil, nil
	}
	return disc.ListActiveGroupSessions(ctx)
}

// DiscoverAndEnsureGroups 拉取机器人最新加入的群聊列表，自动将尚未登记的新群绑定到 defaultKBID 并启用；
// 已有群聊（含管理员显式停用或绑定到部门保密知识库的群）保持原配置不被覆盖，仅在群名更新时同步名称。
func (s *Service) DiscoverAndEnsureGroups(ctx context.Context, tenantID uint64, defaultKBID string) ([]ActiveGroupSession, int, error) {
	if s == nil || s.store == nil || tenantID == 0 {
		return nil, 0, nil
	}
	sessions, err := s.ListActiveGroupSessions(ctx)
	if err != nil || len(sessions) == 0 {
		return sessions, 0, err
	}
	existing, err := s.store.ListGroupConfigs(ctx, tenantID, false)
	if err != nil {
		return sessions, 0, err
	}
	byChat := make(map[string]GroupConfig, len(existing))
	for _, cfg := range existing {
		byChat[cfg.ChatID] = cfg
	}
	defaultKBID = strings.TrimSpace(defaultKBID)
	added := 0
	for _, sess := range sessions {
		cid := strings.TrimSpace(sess.ChatID)
		if cid == "" {
			continue
		}
		if prev, exists := byChat[cid]; exists {
			if sess.GroupName != "" && prev.GroupName != sess.GroupName {
				prev.GroupName = sess.GroupName
				_ = s.store.UpsertGroupConfig(ctx, &prev)
			}
			continue
		}
		if defaultKBID == "" {
			continue
		}
		newCfg := &GroupConfig{
			ChatID:               cid,
			TenantID:             tenantID,
			GroupName:            strings.TrimSpace(sess.GroupName),
			TargetKBID:           defaultKBID,
			SensitivityLevel:     types.SensitivityInternal,
			CaptureMode:          CaptureModeSummary,
			PublishMode:          PublishModeAuto,
			SummaryWindowMinutes: 120,
			AutoSaveImages:       false,
			AutoSaveFiles:        false,
			MinImageBytes:        DefaultMinImageBytes,
			Enabled:              true,
			UpdatedBy:            "system:auto_discover",
		}
		if uErr := s.store.UpsertGroupConfig(ctx, newCfg); uErr != nil {
			logger.Warnf(ctx, "[ChatCapture] auto discover register group %s failed: %v", cid, uErr)
			continue
		}
		byChat[cid] = *newCfg
		added++
	}
	return sessions, added, nil
}

// SyncGroupLive 面向实时查询场景，从企微桥接快速增量拉取最近 hours 小时（上限 160h）的群消息
// 并幂等落库到 chat_capture_candidates，不阻塞等待知识库向量化或周期归档。
func (s *Service) SyncGroupLive(ctx context.Context, tenantID uint64, groupID string, hours int) (int, error) {
	if s == nil || s.store == nil || s.source == nil {
		return 0, fmt.Errorf("chatcapture service not initialized")
	}
	if tenantID == 0 || strings.TrimSpace(groupID) == "" {
		return 0, fmt.Errorf("tenant_id and group_id are required")
	}
	groupID = strings.TrimSpace(groupID)
	gcfg, err := s.store.GetGroupConfig(ctx, tenantID, groupID)
	if err != nil {
		return 0, err
	}
	if gcfg == nil && !s.config.GroupAllowed(groupID) {
		return 0, ErrGroupNotAllowed
	}
	if gcfg != nil && !gcfg.Enabled {
		return 0, fmt.Errorf("group %s capture is disabled", groupID)
	}
	if hours <= 0 {
		hours = 24
	}
	if hours > 160 {
		hours = 160
	}
	kbID := s.config.KBID
	sensitivity := types.SensitivitySensitive
	autoPublish := s.config.AutoPublishAllowed(groupID)
	if gcfg != nil {
		if strings.TrimSpace(gcfg.TargetKBID) != "" {
			kbID = strings.TrimSpace(gcfg.TargetKBID)
		}
		if gcfg.SensitivityLevel != "" {
			sensitivity, _ = types.FailClosedSensitivityLevel(string(gcfg.SensitivityLevel))
		}
		autoPublish = gcfg.PublishMode == PublishModeAuto && !s.config.GroupControlled(groupID)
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
		item.RecordKind = RecordKindMessage
		item.TargetKBID = kbID
		item.SensitivityLevel = sensitivity
		blob := item.Text + "\n" + item.ASRText
		if isControlled(blob) || s.config.GroupControlled(groupID) {
			item.Status = CandidateBlocked
			item.Blocked = true
			item.Reason = "controlled content blocked"
		} else {
			isPendingVoice := item.MessageType == MessageVoice && strings.TrimSpace(item.ASRText) == ""
			isAttachment := item.MessageType == MessageFile || item.MessageType == MessageImage || strings.Contains(item.Text, "(media_id:")
			if !isPendingVoice && !isAttachment && isNoiseMessage(item.Text, item.ASRText) {
				continue
			}
			if autoPublish && !isPendingVoice {
				item.Status = CandidateApproved
				item.Reviewer = "system:live_sync"
				item.Reason = "live_sync:mcp_query"
			} else {
				item.Status = CandidatePending
			}
		}
		clean = append(clean, item)
	}
	if len(clean) == 0 {
		return 0, nil
	}
	created, _, err := s.store.UpsertCandidates(ctx, tenantID, kbID, clean)
	return created, err
}

// StartPollLoop 启动可优雅退出的后台定时采集协程（由 container.go 注册到 ResourceCleaner）。
func (s *Service) StartPollLoop(ctx context.Context) {
	if !s.config.PollEnabled {
		return
	}
	go s.runPollLoop(ctx)
}

func (s *Service) runPollLoop(ctx context.Context) {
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
			s.pollOnce(ctx)
		}
	}
}

func (s *Service) pollOnce(ctx context.Context) {
	ok, release := s.store.TryAcquirePollLock(ctx)
	if !ok {
		return
	}
	defer release()

	// 1. 优先轮询数据库中已启用的群沉淀策略配置（多群、多目标 KB、双模式）。
	configs, err := s.store.ListGroupConfigs(ctx, 0, true)
	if err == nil && len(configs) > 0 {
		for _, gcfg := range configs {
			if gcfg.TenantID == 0 || gcfg.TargetKBID == "" {
				continue
			}
			tCtx := context.WithValue(ctx, types.TenantIDContextKey, gcfg.TenantID)
			hours := maxInt(1, (gcfg.SummaryWindowMinutes+59)/60)
			func() {
				defer func() {
					if r := recover(); r != nil {
						logger.Errorf(ctx, "[ChatCapture] panic recovered group=%s panic=%v", gcfg.ChatID, r)
					}
				}()
				if _, err := s.Import(tCtx, gcfg.TenantID, ImportRequest{
					GroupID:     gcfg.ChatID,
					Hours:       hours,
					KBID:        gcfg.TargetKBID,
					CaptureMode: gcfg.CaptureMode,
				}); err != nil {
					logger.Warnf(ctx, "[ChatCapture] poll group %s failed: %v", gcfg.ChatID, err)
				}
				if gcfg.AutoSaveImages || gcfg.AutoSaveFiles {
					cfgCopy := gcfg
					if n, err := s.AutoSaveGroupAttachments(tCtx, &cfgCopy, maxInt(hours, 24)); err != nil {
						logger.Warnf(ctx, "[ChatCapture] auto save attachments group %s failed: %v", gcfg.ChatID, err)
					} else if n > 0 {
						logger.Infof(ctx, "[ChatCapture] auto saved %d attachments for group %s", n, gcfg.ChatID)
					}
				}
			}()
		}
		return
	}

	// 2. 兼容未配置 DB 策略时通过环境变量配置的旧测试群自动轮询。
	for groupID := range s.config.AutoPublishGroups {
		if s.config.GroupAllowed(groupID) && !s.config.GroupControlled(groupID) {
			tCtx := context.WithValue(ctx, types.TenantIDContextKey, DefaultTenantID)
			if _, err := s.Import(tCtx, DefaultTenantID, ImportRequest{GroupID: groupID, Hours: 24}); err != nil {
				logger.Warnf(ctx, "[ChatCapture] legacy auto poll failed: group=%s err=%v", groupID, err)
			}
		}
	}
}

// isNoiseMessage 过滤群聊低价值水聊（“收到”、“好的”、“OK”、“1”、“哈哈”等），防止全自动沉淀污染知识库。
func isNoiseMessage(text, asrText string) bool {
	combined := strings.TrimSpace(text)
	if combined == "" {
		combined = strings.TrimSpace(asrText)
	}
	if combined == "" {
		return true
	}
	lower := strings.ToLower(strings.Trim(combined, " \t\r\n.,!?;:。，！？；：~～"))
	switch lower {
	case "", "ok", "okay", "1", "收到", "好的", "好", "明白", "了解", "嗯", "嗯嗯",
		"哈哈", "哈哈哈", "谢谢", "感谢", "辛苦了", "赞", "可以", "没问题", "已阅", "+1":
		return true
	}
	return utf8.RuneCountInString(lower) < 4
}

// Import 采集群消息（文字 + 语音），按群配置执行「逐条沉淀 / 总结沉淀 / 双模式」。
func (s *Service) Import(ctx context.Context, tenantID uint64, req ImportRequest) (int, error) {
	if tenantID == 0 {
		return 0, fmt.Errorf("tenant_id is required")
	}
	groupID := strings.TrimSpace(req.GroupID)
	if groupID == "" {
		return 0, fmt.Errorf("group_id is required")
	}

	// 优先读取数据库群策略配置；无配置时回退至 env 白名单。
	gcfg, err := s.store.GetGroupConfig(ctx, tenantID, groupID)
	if err != nil {
		return 0, err
	}
	if gcfg == nil && !s.config.GroupAllowed(groupID) {
		return 0, ErrGroupNotAllowed
	}
	if gcfg != nil && !gcfg.Enabled {
		return 0, fmt.Errorf("group %s capture is disabled", groupID)
	}

	hours := req.Hours
	if hours <= 0 || hours > 168 {
		if gcfg != nil && gcfg.SummaryWindowMinutes > 0 {
			hours = maxInt(1, (gcfg.SummaryWindowMinutes+59)/60)
		} else {
			hours = 24
		}
	}

	kbID := strings.TrimSpace(req.KBID)
	if kbID == "" && gcfg != nil {
		kbID = strings.TrimSpace(gcfg.TargetKBID)
	}
	if kbID == "" {
		kbID = s.config.KBID
	}
	if kbID == "" {
		return 0, fmt.Errorf("target kb_id is required (configure group target_kb_id first)")
	}

	captureMode := strings.TrimSpace(req.CaptureMode)
	if captureMode == "" && gcfg != nil && gcfg.CaptureMode != "" {
		captureMode = gcfg.CaptureMode
	}
	if captureMode == "" {
		captureMode = CaptureModePerMessage
	}

	sensitivity := types.SensitivitySensitive
	if gcfg != nil && gcfg.SensitivityLevel != "" {
		sensitivity, _ = types.FailClosedSensitivityLevel(string(gcfg.SensitivityLevel))
	}
	autoPublish := s.config.AutoPublishAllowed(groupID)
	if gcfg != nil {
		autoPublish = gcfg.PublishMode == PublishModeAuto && !s.config.GroupControlled(groupID)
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
		item.RecordKind = RecordKindMessage
		item.TargetKBID = kbID
		item.SensitivityLevel = sensitivity
		blob := item.Text + "\n" + item.ASRText
		if isControlled(blob) || s.config.GroupControlled(groupID) {
			item.Status = CandidateBlocked
			item.Blocked = true
			item.Reason = "controlled content blocked"
		} else {
			// 待转写语音必须保留入库等待后续补录；其余低价值水聊（“收到/好的/OK/1”）在采集入口直接丢弃，防止污染审核队列与知识库。
			isPendingVoice := item.MessageType == MessageVoice && strings.TrimSpace(item.ASRText) == ""
			isAttachment := item.MessageType == MessageFile || item.MessageType == MessageImage || strings.Contains(item.Text, "(media_id:")
			if !isPendingVoice && !isAttachment && isNoiseMessage(item.Text, item.ASRText) {
				continue
			}
			item.Status = CandidatePending
		}
		clean = append(clean, item)
	}
	if len(clean) == 0 {
		return 0, nil
	}

	groupName := groupID
	if gcfg != nil && strings.TrimSpace(gcfg.GroupName) != "" {
		groupName = gcfg.GroupName
	}

	// 纯总结模式（summary）：
	// - 开启自动发布（auto_publish）时，走「日/周/月分层幂等归档」：原始有效消息直接落库标记已归档（不污染待审队列），
	//   自动生成/覆盖更新当天日报、本周周报、本月月报，做到零人工审核、无重复碎片；
	// - 人工审核（manual_review）时，保持原有待审总结候选流程。
	if captureMode == CaptureModeSummary {
		if autoPublish {
			for i := range clean {
				if clean[i].Blocked || clean[i].Status == CandidateBlocked {
					continue
				}
				if clean[i].MessageType == MessageVoice && strings.TrimSpace(clean[i].ASRText) == "" {
					continue
				}
				clean[i].Status = CandidateApproved
				clean[i].Reviewer = "system:auto_archive"
				clean[i].Reason = "auto_archive:period_rollup"
			}
			if _, _, err := s.store.UpsertCandidates(ctx, tenantID, kbID, clean); err != nil {
				return 0, err
			}
			effectiveCfg := gcfg
			if effectiveCfg == nil {
				effectiveCfg = &GroupConfig{
					ChatID:           groupID,
					TenantID:         tenantID,
					GroupName:        groupName,
					TargetKBID:       kbID,
					SensitivityLevel: sensitivity,
					CaptureMode:      CaptureModeSummary,
					PublishMode:      PublishModeAuto,
					Enabled:          true,
				}
			} else {
				cp := *effectiveCfg
				cp.TargetKBID = kbID
				cp.GroupName = groupName
				cp.SensitivityLevel = sensitivity
				effectiveCfg = &cp
			}
			since := computeRollupSince(hours, clean)
			res, rErr := s.RollupGroupArchives(ctx, tenantID, effectiveCfg, since)
			if rErr != nil {
				return 0, rErr
			}
			return res.DailyUpdated + res.WeeklyUpdated + res.MonthlyUpdated, nil
		}

		cand, sumErr := s.summarizeCandidates(ctx, tenantID, groupID, groupName, kbID, sensitivity, hours, false, clean)
		if sumErr != nil {
			return 0, sumErr
		}
		if cand == nil {
			return 0, nil
		}
		return 1, nil
	}

	created, createdIDs, err := s.store.UpsertCandidates(ctx, tenantID, kbID, clean)
	if err != nil {
		return 0, err
	}

	// 模式 1：逐条沉淀（per_message 或 both）在开启自动发布时，仅自动发布非噪音的高价值文字/已转写语音。
	if (captureMode == CaptureModePerMessage || captureMode == CaptureModeBoth) && created > 0 && autoPublish {
		publishable := make([]string, 0, len(createdIDs))
		rows, rErr := s.store.GetForReview(ctx, tenantID, createdIDs)
		if rErr != nil {
			return created, rErr
		}
		for _, row := range rows {
			if row.Blocked || row.Status == CandidateBlocked {
				continue
			}
			if row.MessageType == MessageVoice && strings.TrimSpace(row.ASRText) == "" {
				continue
			}
			if isNoiseMessage(row.Text, row.ASRText) {
				continue
			}
			publishable = append(publishable, row.ID)
		}
		if len(publishable) > 0 {
			if _, err := s.Review(ctx, tenantID, ReviewRequest{
				CandidateIDs: publishable,
				Decision:     DecisionApprove,
				Reviewer:     "system:auto_publish",
				Reason:       "auto_publish:per_message",
			}); err != nil {
				return created, err
			}
		}
	}

	// 模式 2：双模式（both）同时保留逐条记录与总结归档；自动发布时走日/周/月分层幂等归档避免碎片。
	if captureMode == CaptureModeBoth {
		if autoPublish {
			effectiveCfg := gcfg
			if effectiveCfg == nil {
				effectiveCfg = &GroupConfig{
					ChatID:           groupID,
					TenantID:         tenantID,
					GroupName:        groupName,
					TargetKBID:       kbID,
					SensitivityLevel: sensitivity,
					CaptureMode:      CaptureModeBoth,
					PublishMode:      PublishModeAuto,
					Enabled:          true,
				}
			} else {
				cp := *effectiveCfg
				cp.TargetKBID = kbID
				cp.GroupName = groupName
				cp.SensitivityLevel = sensitivity
				effectiveCfg = &cp
			}
			if res, rErr := s.RollupGroupArchives(ctx, tenantID, effectiveCfg, computeRollupSince(hours, clean)); rErr != nil {
				logger.Warnf(ctx, "[ChatCapture] hierarchical rollup failed for group %s: %v", groupID, rErr)
			} else if res != nil {
				created += res.DailyUpdated + res.WeeklyUpdated + res.MonthlyUpdated
			}
		} else {
			cand, sumErr := s.SummarizeWindow(ctx, tenantID, groupID, groupName, kbID, sensitivity, hours, false)
			if sumErr != nil {
				logger.Warnf(ctx, "[ChatCapture] window summary generation failed for group %s: %v", groupID, sumErr)
			} else if cand != nil {
				created++
			}
		}
	}

	return created, nil
}

func computeRollupSince(hours int, items []Candidate) time.Time {
	lookback := maxInt(7*24, hours+24)
	since := time.Now().UTC().Add(-time.Duration(lookback) * time.Hour)
	for _, it := range items {
		if !it.CreatedAt.IsZero() {
			dayStart := it.CreatedAt.UTC().Add(-24 * time.Hour)
			if dayStart.Before(since) {
				since = dayStart
			}
		}
	}
	return since
}

// SummarizeWindow 聚合指定群在最近 hours 小时内的全部有效文字 + 语音转写内容，
// 经混合部署路由（敏感群强制本地 LLM）提炼为结构化知识纪要候选，支持人工审核或自动发布。
func (s *Service) SummarizeWindow(
	ctx context.Context,
	tenantID uint64,
	groupID, groupName, kbID string,
	sensitivity types.SensitivityLevel,
	hours int,
	autoPublish bool,
) (*Candidate, error) {
	if hours <= 0 || hours > 168 {
		hours = 24
	}
	since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour)
	rawMsgs, err := s.store.ListWindowMessages(ctx, tenantID, groupID, since)
	if err != nil {
		return nil, err
	}
	return s.summarizeCandidates(ctx, tenantID, groupID, groupName, kbID, sensitivity, hours, autoPublish, rawMsgs)
}

func (s *Service) summarizeCandidates(
	ctx context.Context,
	tenantID uint64,
	groupID, groupName, kbID string,
	sensitivity types.SensitivityLevel,
	hours int,
	autoPublish bool,
	rawMsgs []Candidate,
) (*Candidate, error) {
	valuable := make([]Candidate, 0, len(rawMsgs))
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
		valuable = append(valuable, m)
	}
	if len(valuable) == 0 {
		return nil, nil
	}

	// 基于参与汇总的消息 ID 列表生成确定性摘要幂等键，同批消息绝不重复生成摘要。
	h := sha256.New()
	h.Write([]byte(groupID + "|summary|"))
	for _, m := range valuable {
		h.Write([]byte(m.MsgID + ";"))
	}
	summaryMsgID := "summary-" + hex.EncodeToString(h.Sum(nil)[:12])

	var summaryMarkdown string
	if s.summarizer != nil {
		if text, sErr := s.summarizer.Summarize(ctx, tenantID, groupName, sensitivity, valuable); sErr == nil && strings.TrimSpace(text) != "" {
			summaryMarkdown = strings.TrimSpace(text)
		} else if sErr != nil {
			logger.Warnf(ctx, "[ChatCapture] LLM summarizer fallback to deterministic digest: %v", sErr)
		}
	}
	if summaryMarkdown == "" {
		summaryMarkdown = buildDeterministicSummary(groupName, groupID, hours, valuable)
	}

	cand := Candidate{
		GroupID:          groupID,
		MsgID:            summaryMsgID,
		Sender:           "system:window_summary",
		MessageType:      MessageText,
		RecordKind:       RecordKindSummary,
		SensitivityLevel: sensitivity,
		Text:             summaryMarkdown,
		Status:           CandidatePending,
		TargetKBID:       kbID,
	}
	created, createdIDs, err := s.store.UpsertCandidates(ctx, tenantID, kbID, []Candidate{cand})
	if err != nil {
		return nil, err
	}
	if created == 0 || len(createdIDs) == 0 {
		return nil, nil
	}
	if autoPublish {
		if _, err := s.Review(ctx, tenantID, ReviewRequest{
			CandidateIDs: createdIDs,
			Decision:     DecisionApprove,
			Reviewer:     "system:auto_publish",
			Reason:       "auto_publish:summary",
		}); err != nil {
			return nil, err
		}
	}
	rows, err := s.store.GetForReview(ctx, tenantID, createdIDs)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// Review approves or rejects candidates. Approval creates one Markdown document
// in the candidate's target knowledge base; already-approved candidates are rejected
// to prevent duplicate publishing.
func (s *Service) Review(ctx context.Context, tenantID uint64, req ReviewRequest) (string, error) {
	if tenantID == 0 {
		return "", fmt.Errorf("tenant_id is required")
	}
	items, err := s.store.GetForReview(ctx, tenantID, req.CandidateIDs)
	if err != nil {
		return "", err
	}
	approve := strings.EqualFold(req.Decision, DecisionApprove)
	targetKB := ""
	for _, item := range items {
		if item.Blocked || item.Status == CandidateBlocked {
			return "", ErrControlled
		}
		if approve && item.Status == CandidateApproved {
			return "", ErrAlreadyApproved
		}
		if item.MessageType == MessageVoice && strings.TrimSpace(item.ASRText) == "" {
			return "", ErrASRPending
		}
		kb := strings.TrimSpace(item.TargetKBID)
		if kb == "" {
			kb = s.config.KBID
		}
		if kb == "" {
			return "", fmt.Errorf("candidate target KB is empty")
		}
		if targetKB == "" {
			targetKB = kb
		} else if targetKB != kb {
			return "", fmt.Errorf("all candidates in one review batch must target the same KB")
		}
	}
	reviewer := strings.TrimSpace(req.Reviewer)
	if reviewer == "" {
		reviewer = "system"
	}
	if !approve {
		if err := s.store.MarkDecision(ctx, tenantID, req.CandidateIDs, CandidateRejected, reviewer, req.Reason); err != nil {
			return "", err
		}
		return "", nil
	}
	prefix := "群聊沉淀"
	if len(items) == 1 && items[0].RecordKind == RecordKindSummary {
		prefix = "群聊总结沉淀"
	}
	titleGroup := items[0].GroupID
	if gcfg, _ := s.store.GetGroupConfig(ctx, tenantID, items[0].GroupID); gcfg != nil && strings.TrimSpace(gcfg.GroupName) != "" {
		titleGroup = sanitizeArchiveTitlePart(gcfg.GroupName)
	}
	title := fmt.Sprintf("%s-%s-%s", prefix, titleGroup, time.Now().In(archiveLocation()).Format("20060102-150405"))
	bodyMD := renderMarkdown(items, reviewer)
	filename, header, err := markdownFileHeader(title, bodyMD)
	if err != nil {
		return "", err
	}
	createdDoc, err := s.knowledge.CreateKnowledgeFromFile(ctx, targetKB, header, nil, nil,
		filename, nil, channelChatCapture, nil)
	if err != nil {
		return "", err
	}
	if createdDoc != nil {
		s.store.ApplyDocSensitivity(ctx, tenantID, createdDoc.ID, items[0].SensitivityLevel)
	}
	if err := s.store.MarkDecision(ctx, tenantID, req.CandidateIDs, CandidateApproved, reviewer, req.Reason); err != nil {
		return "", err
	}
	return title, nil
}

// HybridLLMSummarizer 结合 Stage 2 modelrouter 实现密级感知的群聊总结提炼：
// 敏感群（SENSITIVE/RESTRICTED）强制走本地 LLM，非敏感群在双开关开启后可走云端 LLM。
type HybridLLMSummarizer struct {
	modelSvc interfaces.ModelService
}

func NewHybridLLMSummarizer(modelSvc interfaces.ModelService) *HybridLLMSummarizer {
	return &HybridLLMSummarizer{modelSvc: modelSvc}
}

func (h *HybridLLMSummarizer) Summarize(
	ctx context.Context, tenantID uint64, groupName string, level types.SensitivityLevel, messages []Candidate,
) (string, error) {
	if h == nil || h.modelSvc == nil || len(messages) == 0 {
		return "", fmt.Errorf("model service unavailable")
	}

	loc := archiveLocation()
	var transcript strings.Builder
	for i, m := range messages {
		kind := "文字"
		body := strings.TrimSpace(m.Text)
		if m.MessageType == MessageVoice {
			kind = "语音转写"
			body = strings.TrimSpace(m.ASRText)
		}
		fmt.Fprintf(&transcript, "%d. [%s] %s (%s): %s\n", i+1, m.CreatedAt.In(loc).Format("2006-01-02 15:04"), m.Sender, kind, body)
	}
	prompt := fmt.Sprintf(
		"你是企业知识中台知识提炼助手。请将以下企微群「%s」的聊天记录（包含文字与语音转写）整理为一篇结构化 Markdown 知识沉淀文档。\n"+
			"要求：\n1. 忽略无意义寒暄，只保留有复用价值的业务结论、技术参数、进度变动、风险决策与问题排查经验；\n"+
			"2. 按「## 核心结论」「## 关键事件与决策」「## 待办与责任人」「## 关键问答 (FAQ)」四部分输出，保留具体日期、项目名、数值和责任人；\n"+
			"3. 严禁编造原文中不存在的数据或结论。\n\n原始群聊记录：\n%s",
		groupName, transcript.String(),
	)
	return h.callChatModel(ctx, tenantID, level,
		"你是一名严谨的企业知识整理专家，输出干净、重点突出、便于语义与时间检索的 Markdown。",
		prompt,
	)
}

// SummarizePeriod 将同群多份下级日报汇总提炼为周报或月报，同样严格遵守 Stage 2 混合部署密级路由。
func (h *HybridLLMSummarizer) SummarizePeriod(
	ctx context.Context,
	tenantID uint64,
	groupName, periodType, periodLabel string,
	level types.SensitivityLevel,
	childArchives []PeriodArchive,
) (string, error) {
	if h == nil || h.modelSvc == nil || len(childArchives) == 0 {
		return "", fmt.Errorf("model service unavailable")
	}
	kindName := "周报"
	if periodType == PeriodMonthly {
		kindName = "月报"
	}
	var corpus strings.Builder
	for _, c := range childArchives {
		excerpt := stripArchiveBanner(c.SummaryMarkdown)
		if len([]rune(excerpt)) > 1800 {
			excerpt = string([]rune(excerpt)[:1800]) + "\n...(已截断)"
		}
		fmt.Fprintf(&corpus, "### 日期 %s（有效消息 %d 条）\n%s\n\n", c.PeriodKey, c.SourceCount, excerpt)
	}
	prompt := fmt.Sprintf(
		"你是企业知识中台知识汇总助手。请基于企微群「%s」在 %s 期间的每日群聊日报，汇总生成一份高信息密度的「群聊%s」。\n"+
			"使用场景：员工可能一星期或一个月未查看该群，希望通过向知识库提问「这周/这个月群里发生了什么」一次性掌握全部关键进展。\n"+
			"要求：\n1. 合并重复讨论，提炼最终落地结论与状态变化，明确标出事件发生的日期与责任人；\n"+
			"2. 按「## 周期总览」「## 关键进展与决策（按时间线）」「## 风险与未决事项」「## 待办跟踪」四部分输出；\n"+
			"3. 严禁编造原材料中未提及的数据、人名或结论。\n\n每日归档汇总材料：\n%s",
		groupName, periodLabel, kindName, corpus.String(),
	)
	return h.callChatModel(ctx, tenantID, level,
		"你是一名严谨的企业知识中台编辑，擅长将多日零散讨论提炼为清晰、可回溯的周报和月报。",
		prompt,
	)
}

func (h *HybridLLMSummarizer) callChatModel(
	ctx context.Context, tenantID uint64, level types.SensitivityLevel, systemPrompt, userPrompt string,
) (string, error) {
	mCtx := types.WithExecutionTenant(ctx, tenantID)
	mCtx, st := types.WithHybridRoutingState(mCtx)
	st.SetPhaseA(level, nil, false, "")

	var modelID string
	if router := modelrouter.GetGlobalRouter(); router != nil {
		id, _, err := router.EnforceStageModel(mCtx, h.modelSvc, modelrouter.StageLLM, types.ModelTypeKnowledgeQA, "")
		if err != nil {
			return "", err
		}
		modelID = id
	} else {
		models, err := h.modelSvc.ListModels(mCtx)
		if err != nil {
			return "", err
		}
		for _, m := range models {
			if m != nil && m.Type == types.ModelTypeKnowledgeQA && (!level.RequiresLocal() || types.IsLocalModel(m)) {
				modelID = m.ID
				break
			}
		}
	}
	if modelID == "" {
		return "", modelrouter.ErrLocalModelUnavailable
	}
	chatModel, err := h.modelSvc.GetChatModel(mCtx, modelID)
	if err != nil {
		return "", err
	}
	if name := strings.ToLower(strings.TrimSpace(chatModel.GetModelName())); name == "workbuddy-managed" || strings.HasPrefix(name, "workbuddy-managed:") {
		return "", modelrouter.ErrLocalModelUnavailable
	}
	resp, err := chatModel.Chat(mCtx, []chat.Message{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: userPrompt},
	}, &chat.ChatOptions{Temperature: 0.2})
	if err != nil || resp == nil {
		return "", fmt.Errorf("chat summarize failed: %w", err)
	}
	return strings.TrimSpace(resp.Content), nil
}

func buildDeterministicSummary(groupName, groupID string, hours int, messages []Candidate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 群聊阶段汇总：%s\n\n", groupName)
	fmt.Fprintf(&b, "- 群 ID：%s\n- 时间窗：最近 %d 小时\n- 有效消息数：%d（含文字与语音转写）\n\n", groupID, hours, len(messages))
	b.WriteString("## 关键内容摘要\n\n")
	loc := archiveLocation()
	for _, m := range messages {
		tag := "文字"
		body := strings.TrimSpace(m.Text)
		if m.MessageType == MessageVoice {
			tag = "语音转写"
			body = strings.TrimSpace(m.ASRText)
		}
		fmt.Fprintf(&b, "- **[%s] %s（%s）**：%s\n", m.CreatedAt.In(loc).Format("2006-01-02 15:04"), m.Sender, tag, body)
	}
	return b.String()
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
	loc := archiveLocation()
	if len(items) == 1 && items[0].RecordKind == RecordKindSummary {
		return fmt.Sprintf("%s\n\n---\n> 审核人：%s | 来源群：%s | 生成时间：%s\n",
			strings.TrimSpace(items[0].Text), reviewer, items[0].GroupID, items[0].CreatedAt.In(loc).Format("2006-01-02 15:04:05"))
	}
	var b strings.Builder
	b.WriteString("# 群聊沉淀候选\n\n")
	fmt.Fprintf(&b, "> 审核人：%s  \n", reviewer)
	fmt.Fprintf(&b, "> 候选数：%d  \n\n", len(items))
	for _, item := range items {
		ts := item.CreatedAt
		if ts.IsZero() {
			ts = item.UpdatedAt
		}
		fmt.Fprintf(&b, "## %s\n\n", item.MsgID)
		fmt.Fprintf(&b, "- 群：%s\n- 发言人：%s\n- 时间：%s\n- 类型：%s\n\n",
			item.GroupID, item.Sender, ts.In(loc).Format("2006-01-02 15:04:05"), item.MessageType)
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

// BridgeProvider connects to the hardened transitional collector HTTP endpoint.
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
	token := strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_TOKEN"))
	}
	if token != "" {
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
		return nil, fmt.Errorf("chatcapture bridge status %d: %s", resp.StatusCode, string(body[:minInt(len(body), 300)]))
	}
	type bridgeMessage struct {
		Candidate
		SendTime any `json:"send_time"`
	}
	var result struct {
		OK       bool            `json:"ok"`
		Error    string          `json:"error"`
		Messages []bridgeMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	if !result.OK {
		return nil, fmt.Errorf("chatcapture bridge: %s", result.Error)
	}
	out := make([]Candidate, 0, len(result.Messages))
	for _, m := range result.Messages {
		c := m.Candidate
		if c.CreatedAt.IsZero() {
			if parsed, ok := parseBridgeSendTime(m.SendTime); ok {
				c.CreatedAt = parsed
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// DownloadMedia fetches a WeCom group file or image attachment through the
// containerized sidecar's /media/download endpoint.
func (p *BridgeProvider) DownloadMedia(ctx context.Context, mediaID, fileName string) (string, string, []byte, error) {
	base := strings.TrimSpace(p.BaseURL)
	if base == "" {
		return "", "", nil, fmt.Errorf("chatcapture bridge URL is empty")
	}
	mediaID = strings.TrimSpace(mediaID)
	if mediaID == "" {
		return "", "", nil, fmt.Errorf("media_id is required")
	}
	endpoint, err := url.Parse(strings.TrimRight(base, "/") + "/media/download")
	if err != nil {
		return "", "", nil, err
	}
	payload, _ := json.Marshal(map[string]any{"media_id": mediaID, "file_name": strings.TrimSpace(fileName)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return "", "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	token := strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_TOKEN"))
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 40<<20))
	if err != nil {
		return "", "", nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", nil, fmt.Errorf("chatcapture media download status %d: %s", resp.StatusCode, string(body[:minInt(len(body), 300)]))
	}
	var result struct {
		OK            bool   `json:"ok"`
		Error         string `json:"error"`
		Detail        string `json:"detail"`
		FileName      string `json:"file_name"`
		MimeType      string `json:"mime_type"`
		ContentBase64 string `json:"content_base64"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", "", nil, err
	}
	if !result.OK {
		msg := result.Error
		if result.Detail != "" {
			msg += ": " + result.Detail
		}
		return "", "", nil, fmt.Errorf("chatcapture media download: %s", msg)
	}
	data, err := base64.StdEncoding.DecodeString(result.ContentBase64)
	if err != nil {
		return "", "", nil, fmt.Errorf("decode media base64: %w", err)
	}
	resolved := strings.TrimSpace(result.FileName)
	if resolved == "" {
		resolved = strings.TrimSpace(fileName)
	}
	return resolved, strings.TrimSpace(result.MimeType), data, nil
}

// ListActiveGroupSessions queries /groups/sessions on the WeCom CLI sidecar
// to retrieve all groups the bot belongs to ordered by most recent message.
func (p *BridgeProvider) ListActiveGroupSessions(ctx context.Context) ([]ActiveGroupSession, error) {
	base := strings.TrimSpace(p.BaseURL)
	if base == "" {
		return nil, nil
	}
	endpoint, err := url.Parse(strings.TrimRight(base, "/") + "/groups/sessions")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_TOKEN"))
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("chatcapture sessions status %d: %s", resp.StatusCode, string(body[:minInt(len(body), 300)]))
	}
	var result struct {
		OK     bool                 `json:"ok"`
		Error  string               `json:"error"`
		Groups []ActiveGroupSession `json:"groups"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	if !result.OK {
		return nil, fmt.Errorf("chatcapture sessions: %s", result.Error)
	}
	return result.Groups, nil
}

// parseBridgeSendTime 兼容企微 Sidecar / Bridge 返回的 Unix 秒/毫秒、本地日期时间字符串与 RFC3339。
func parseBridgeSendTime(raw any) (time.Time, bool) {
	if raw == nil {
		return time.Time{}, false
	}
	loc := archiveLocation()
	switch v := raw.(type) {
	case float64:
		if v <= 0 {
			return time.Time{}, false
		}
		if v > 1e12 {
			return time.UnixMilli(int64(v)).UTC(), true
		}
		return time.Unix(int64(v), 0).UTC(), true
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}, false
		}
		var n int64
		if _, err := fmt.Sscanf(s, "%d", &n); err == nil && fmt.Sprintf("%d", n) == s && n > 0 {
			if n > 1e12 {
				return time.UnixMilli(n).UTC(), true
			}
			return time.Unix(n, 0).UTC(), true
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC(), true
			}
		}
		for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006/01/02 15:04:05"} {
			if t, err := time.ParseInLocation(layout, s, loc); err == nil {
				return t.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
