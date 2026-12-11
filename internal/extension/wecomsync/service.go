package wecomsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"mime/multipart"
	"path"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// Service 编排企微会议纪要与微盘文件的定时与手动增量同步。
type Service struct {
	store     *Store
	knowledge interfaces.KnowledgeService
	provider  WorkspaceProvider
}

func NewService(store *Store, knowledge interfaces.KnowledgeService, provider WorkspaceProvider) *Service {
	if provider == nil {
		provider = DefaultProviderFromEnv()
	}
	return &Service{
		store:     store,
		knowledge: knowledge,
		provider:  provider,
	}
}

// StartPollLoop 启动可优雅退出的定时同步协程（由 container.go 挂入 ResourceCleaner）。
func (s *Service) StartPollLoop(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.pollDueConfigs(ctx)
			}
		}
	}()
}

func (s *Service) pollDueConfigs(ctx context.Context) {
	ok, release := s.store.TryAcquirePollLock(ctx)
	if !ok {
		return
	}
	defer release()

	configs, err := s.store.ListConfigs(ctx, 0, true)
	if err != nil || len(configs) == 0 {
		return
	}
	now := time.Now().UTC()
	for _, cfg := range configs {
		interval := cfg.SyncIntervalMinutes
		if interval <= 0 {
			interval = 60
		}
		if cfg.LastSyncAt != nil && now.Sub(*cfg.LastSyncAt) < time.Duration(interval)*time.Minute {
			continue
		}
		tCtx := context.WithValue(ctx, types.TenantIDContextKey, cfg.TenantID)
		func() {
			defer func() {
				if r := recover(); r != nil {
					logger.Errorf(ctx, "[WecomWorkspaceSync] panic recovered config=%s panic=%v", cfg.ID, r)
					s.store.UpdateConfigRunStatus(ctx, cfg.ID, "failed", fmt.Sprintf("panic: %v", r))
				}
			}()
			if _, sErr := s.syncConfig(tCtx, cfg.TenantID, cfg.ID, false); sErr != nil {
				logger.Warnf(ctx, "[WecomWorkspaceSync] scheduled sync failed config=%s err=%v", cfg.ID, sErr)
			}
		}()
	}
}

// SyncConfig 立即执行一次指定配置的增量同步（手动触发时对解析失败文档免冷却立即自愈）。
func (s *Service) SyncConfig(ctx context.Context, tenantID uint64, configID string) (*SyncResult, error) {
	return s.syncConfig(ctx, tenantID, configID, true)
}

func (s *Service) syncConfig(ctx context.Context, tenantID uint64, configID string, forceHeal bool) (*SyncResult, error) {
	if tenantID == 0 {
		return nil, fmt.Errorf("tenant_id is required")
	}
	cfg, err := s.store.GetConfig(ctx, tenantID, configID)
	if err != nil {
		return nil, err
	}
	if err := s.store.ValidateKBOwnership(ctx, tenantID, cfg.TargetKBID); err != nil {
		s.store.UpdateConfigRunStatus(ctx, cfg.ID, "failed", err.Error())
		return nil, err
	}

	var docs []WorkspaceDocument
	switch cfg.SourceType {
	case SourceTypeMeeting:
		docs, err = s.provider.FetchMeetings(ctx, cfg.LookbackHours)
	case SourceTypeWeDrive:
		docs, err = s.provider.FetchWeDriveFiles(ctx, cfg.SpaceID, cfg.FolderID, 50)
	default:
		err = fmt.Errorf("unsupported source_type: %s", cfg.SourceType)
	}
	if err != nil {
		s.store.UpdateConfigRunStatus(ctx, cfg.ID, "failed", err.Error())
		return nil, err
	}

	res := &SyncResult{
		ConfigID: cfg.ID,
		Fetched:  len(docs),
	}
	for _, doc := range docs {
		extID := strings.TrimSpace(doc.ExternalID)
		if extID == "" {
			res.Skipped++
			continue
		}
		payload := doc.Content
		if len(payload) == 0 && doc.Text != "" {
			payload = []byte(doc.Text)
		}
		if len(payload) == 0 {
			res.Skipped++
			continue
		}
		fileName := strings.TrimSpace(doc.FileName)
		if fileName == "" {
			title := strings.TrimSpace(doc.Title)
			if title == "" {
				title = extID
			}
			fileName = title + ".md"
		}
		fileName = sanitizeFilename(fileName)

		sum := sha256.Sum256(append([]byte(fileName+"\n"), payload...))
		hash := hex.EncodeToString(sum[:])

		existing, err := s.store.GetItem(ctx, tenantID, cfg.SourceType, extID)
		if err != nil {
			res.Failed++
			continue
		}
		if existing != nil && existing.Status == ItemStatusSynced && existing.ContentHash == hash && existing.TargetKBID == cfg.TargetKBID {
			state := s.store.GetKnowledgeParseState(ctx, tenantID, existing.KnowledgeID)
			if !shouldHealFailedKnowledge(state, forceHeal, time.Now().UTC()) {
				res.Skipped++
				continue
			}
			logger.Infof(ctx, "[WecomWorkspaceSync] self-healing knowledge=%s external_id=%s exists=%v parse_status=%s",
				existing.KnowledgeID, extID, state.Exists, state.ParseStatus)
		}

		fh, err := buildMultipartFileHeader(fileName, payload)
		if err != nil {
			res.Failed++
			_ = s.store.UpsertItem(ctx, &SyncItem{
				TenantID: tenantID, ConfigID: cfg.ID, SourceType: cfg.SourceType,
				ExternalID: extID, Title: doc.Title, TargetKBID: cfg.TargetKBID,
				Status: ItemStatusFailed, ErrorMessage: err.Error(),
			})
			continue
		}

		meta := map[string]string{
			"source_system": "wecom_" + cfg.SourceType,
			"external_id":   extID,
			"sync_config":   cfg.ID,
		}
		for k, v := range doc.Metadata {
			meta[k] = v
		}

		createdDoc, err := s.knowledge.CreateKnowledgeFromFile(
			ctx, cfg.TargetKBID, fh, meta, nil, fileName, nil, channelWecomWorkspace, nil,
		)
		if err != nil {
			res.Failed++
			_ = s.store.UpsertItem(ctx, &SyncItem{
				TenantID: tenantID, ConfigID: cfg.ID, SourceType: cfg.SourceType,
				ExternalID: extID, Title: doc.Title, TargetKBID: cfg.TargetKBID,
				Status: ItemStatusFailed, ErrorMessage: err.Error(),
			})
			continue
		}

		// 同步落盘密级与归口部门，确保检索与混合部署路由守卫立即生效。
		s.store.ApplyDocGovernanceMetadata(ctx, tenantID, createdDoc.ID, cfg.SensitivityLevel, cfg.OwnerDeptID)

		oldKnowledgeID := ""
		if existing != nil && existing.KnowledgeID != "" && existing.KnowledgeID != createdDoc.ID {
			oldKnowledgeID = existing.KnowledgeID
		}
		if err := s.store.UpsertItem(ctx, &SyncItem{
			TenantID:    tenantID,
			ConfigID:    cfg.ID,
			SourceType:  cfg.SourceType,
			ExternalID:  extID,
			Title:       firstNonEmpty(doc.Title, fileName),
			ContentHash: hash,
			KnowledgeID: createdDoc.ID,
			TargetKBID:  cfg.TargetKBID,
			Status:      ItemStatusSynced,
		}); err != nil {
			res.Failed++
			continue
		}
		if oldKnowledgeID != "" {
			delCtx := ctx
			if granted, gErr := access.WithKBTaskWrite(ctx, &types.KnowledgeBase{ID: cfg.TargetKBID, TenantID: tenantID}, tenantID); gErr == nil {
				delCtx = granted
			}
			_ = s.knowledge.DeleteKnowledge(delCtx, oldKnowledgeID)
			res.Updated++
		} else {
			res.Created++
		}
	}

	msg := fmt.Sprintf("fetched=%d created=%d updated=%d skipped=%d failed=%d",
		res.Fetched, res.Created, res.Updated, res.Skipped, res.Failed)
	status := "success"
	if res.Failed > 0 && res.Created == 0 && res.Updated == 0 {
		status = "failed"
	} else if res.Failed > 0 {
		status = "partial"
	}
	s.store.UpdateConfigRunStatus(ctx, cfg.ID, status, msg)
	return res, nil
}

func shouldHealFailedKnowledge(state KnowledgeParseState, forceHeal bool, now time.Time) bool {
	if !state.Checked {
		return false
	}
	if !state.Exists {
		return true
	}
	if !strings.EqualFold(state.ParseStatus, "failed") {
		return false
	}
	if forceHeal || state.UpdatedAt.IsZero() {
		return true
	}
	return now.Sub(state.UpdatedAt) >= defaultFailedParseHealCooldown
}

func sanitizeFilename(name string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	clean = path.Base(clean)
	clean = strings.ReplaceAll(clean, "\x00", "")
	if clean == "" || clean == "." || clean == "/" {
		return "wecom-document.md"
	}
	return clean
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func buildMultipartFileHeader(filename string, content []byte) (*multipart.FileHeader, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(content); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	r := multipart.NewReader(&body, w.Boundary())
	form, err := r.ReadForm(int64(len(content)) + 4096)
	if err != nil {
		return nil, err
	}
	files := form.File["file"]
	if len(files) == 0 {
		return nil, fmt.Errorf("failed to build multipart file header")
	}
	return files[0], nil
}
