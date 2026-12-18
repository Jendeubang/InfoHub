package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/extension/lexiangsync/hookbus"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

const (
	// EnvDefaultSpaceID 与 EnvDefaultRootEntryID 用于“新建非涉密知识库自动在乐享创建同名文件夹”。
	// 管理员只需在 .env 配一次默认根空间与根目录，后续建库自动创建子目录并绑定同步，无需手工建目录。
	EnvDefaultSpaceID     = "LEXIANG_DEFAULT_SPACE_ID"
	EnvDefaultRootEntryID = "LEXIANG_DEFAULT_ROOT_ENTRY_ID"
)

// DefaultLexiangRootTarget 返回环境配置的默认乐享根空间与根目录。
func DefaultLexiangRootTarget() (spaceID, rootEntryID string) {
	return strings.TrimSpace(os.Getenv(EnvDefaultSpaceID)),
		strings.TrimSpace(os.Getenv(EnvDefaultRootEntryID))
}

// ExtendedService 提供双轨增强接口（由 ServiceImpl 实现，不破坏已有窄 mock 测试）。
type ExtendedService interface {
	ProvisionKBFolder(ctx context.Context, req *ProvisionFolderRequest) (*ProvisionFolderResult, error)
	RenameKBFolder(ctx context.Context, kbID, newName string) error
	RevokeDocument(ctx context.Context, sourceID, reason string) (*RevokeResult, error)
	RevokeKB(ctx context.Context, kbID, reason string) (*RevokeResult, error)
	ListKnowledgeBaseOverview(ctx context.Context, tenantID uint64) (*KBOverviewResponse, error)
}

type ProvisionFolderRequest struct {
	TenantID      uint64 `json:"tenant_id"`
	KBID          string `json:"kb_id" binding:"required"`
	KBName        string `json:"kb_name"`
	SpaceID       string `json:"space_id"`
	ParentEntryID string `json:"parent_entry_id"`
	TriggerSync   bool   `json:"trigger_sync"`
	Reviewer      string `json:"reviewer"`
	Basis         string `json:"basis"`
}

type ProvisionFolderResult struct {
	Mapping       SyncTarget     `json:"mapping"`
	FolderEntryID string         `json:"folder_entry_id"`
	AlreadyMapped bool           `json:"already_mapped"`
	Trigger       *TriggerResult `json:"trigger,omitempty"`
	RequestID     string         `json:"request_id"`
}

type RevokeRequest struct {
	KBID     string `json:"kb_id"`
	SourceID string `json:"source_id"`
	Reason   string `json:"reason"`
}

type RevokeResult struct {
	RevokedCount    int      `json:"revoked_count"`
	RevokedEntryIDs []string `json:"revoked_entry_ids"`
	MappingDisabled bool     `json:"mapping_disabled,omitempty"`
	RequestID       string   `json:"request_id"`
}

type KBOverviewItem struct {
	KBID             string `json:"kb_id"`
	KBName           string `json:"kb_name"`
	SensitivityLevel string `json:"sensitivity_level"`
	SensitivityLabel string `json:"sensitivity_label"`
	SyncAllowed      bool   `json:"sync_allowed"`
	DenyReason       string `json:"deny_reason,omitempty"`
	Mapped           bool   `json:"mapped"`
	MappingID        string `json:"mapping_id,omitempty"`
	SpaceID          string `json:"space_id,omitempty"`
	ParentEntryID    string `json:"parent_entry_id,omitempty"`
}

type KBOverviewResponse struct {
	KnowledgeBases     []KBOverviewItem `json:"knowledge_bases"`
	DefaultSpaceID     string           `json:"default_space_id"`
	DefaultRootEntryID string           `json:"default_root_entry_id"`
	AutoBySensitivity  bool             `json:"auto_by_sensitivity"`
}

// WithDB 注入数据库连接，用于查询知识库清单与批量撤回映射。
func WithDB(db *gorm.DB) ServiceOption {
	return func(s *ServiceImpl) {
		s.db = db
	}
}

func sensitivityLabelCN(level types.SensitivityLevel, configured bool) string {
	if !configured {
		return "未设密级（禁止同步乐享）"
	}
	switch level {
	case types.SensitivityPublic:
		return "公开 · 允许自动同步乐享"
	case types.SensitivityInternal:
		return "内部普通 · 允许自动同步乐享"
	case types.SensitivitySensitive:
		return "内部敏感 · 锁死本地PG"
	case types.SensitivityRestricted:
		return "核心机密 · 锁死本地PG"
	default:
		return "未知密级（禁止同步乐享）"
	}
}

// ProvisionKBFolder 为非涉密知识库自动在乐享目标空间下创建同名文件夹，
// 自动持久化启用且已确认的映射记录，并可选立即触发整库同步。
func (s *ServiceImpl) ProvisionKBFolder(ctx context.Context, req *ProvisionFolderRequest) (*ProvisionFolderResult, error) {
	if req == nil || strings.TrimSpace(req.KBID) == "" {
		return nil, fmt.Errorf("%w: kb_id is required", ErrInvalidParam)
	}
	kbID := strings.TrimSpace(req.KBID)
	// 1. 强校验知识库密级：内部敏感/核心机密/未配置密级一律 40301 拦截，绝不在乐享建目录。
	if s.sensitivity != nil {
		_, allowed, reason, err := s.sensitivity.CheckKB(ctx, kbID)
		if err != nil || !allowed {
			if reason == "" {
				reason = "涉密或未配置密级的知识库禁止同步至乐享"
			}
			return nil, fmt.Errorf("%w: %s", ErrComplianceDenied, reason)
		}
	}
	kbName := strings.TrimSpace(req.KBName)
	tenantID := req.TenantID
	if (kbName == "" || tenantID == 0) && s.db != nil && s.db.Migrator().HasTable("knowledge_bases") {
		var row struct {
			Name     string `gorm:"column:name"`
			TenantID uint64 `gorm:"column:tenant_id"`
		}
		if err := s.db.WithContext(ctx).Table("knowledge_bases").
			Select("name, tenant_id").Where("id = ? AND deleted_at IS NULL", kbID).
			First(&row).Error; err == nil {
			if kbName == "" {
				kbName = strings.TrimSpace(row.Name)
			}
			if tenantID == 0 {
				tenantID = row.TenantID
			}
		}
	}
	if kbName == "" {
		kbName = kbID
	}
	if containsControlledMarker(kbName) {
		return nil, fmt.Errorf("%w: knowledge base name contains controlled marker", ErrComplianceDenied)
	}

	// 2. 幂等检查：若该 KB 已存在启用映射，直接复用（可选触发同步）。
	if existing, err := s.findKBMapping(ctx, kbID, SourceKBDocument); err == nil && existing != nil {
		out := &ProvisionFolderResult{
			Mapping:       *existing,
			FolderEntryID: existing.ParentEntryID,
			AlreadyMapped: true,
			RequestID:     requestID(ctx),
		}
		if req.TriggerSync {
			if trig, tErr := s.Enqueue(ctx, TriggerRequest{SourceType: SourceKBDocument, KBID: kbID}); tErr == nil {
				out.Trigger = trig
			}
		}
		return out, nil
	}

	// 3. 解析目标乐享空间与父目录（优先请求参数，其次默认根空间配置）。
	defSpace, defRoot := DefaultLexiangRootTarget()
	spaceID := strings.TrimSpace(req.SpaceID)
	if spaceID == "" {
		spaceID = defSpace
	}
	parentID := strings.TrimSpace(req.ParentEntryID)
	if parentID == "" {
		parentID = defRoot
	}
	if spaceID == "" || parentID == "" {
		return nil, fmt.Errorf("%w: 请先填写乐享 space_id / parent_entry_id，或在 .env 配置 %s 与 %s",
			ErrInvalidParam, EnvDefaultSpaceID, EnvDefaultRootEntryID)
	}

	fm, ok := s.writer.(FolderManager)
	if !ok {
		return nil, fmt.Errorf("%w: current lexiang writer does not support folder provisioning", ErrUpstreamUnavailable)
	}
	folderID, err := fm.CreateFolder(ctx, spaceID, parentID, kbName)
	if err != nil {
		return nil, err
	}

	reviewer := strings.TrimSpace(req.Reviewer)
	if reviewer == "" {
		if uid, ok := types.UserIDFromContext(ctx); ok && uid != "" {
			reviewer = uid
		} else {
			reviewer = "system-auto"
		}
	}
	basis := strings.TrimSpace(req.Basis)
	if basis == "" {
		basis = "按双轨密级策略自动创建同名乐享目录（公开/内部普通）"
	}
	allTypes := []ContentType{ContentTypeBody, ContentTypeSummary, ContentTypeFAQ, ContentTypeAttachment}
	upRes, err := s.UpsertMapping(ctx, &MappingUpsertRequest{
		SourceType:              SourceKBDocument,
		TenantID:                tenantID,
		KBID:                    kbID,
		KBName:                  kbName,
		SpaceID:                 spaceID,
		ParentEntryID:           folderID,
		ContentTypes:            allTypes,
		SyncConfirmed:           true,
		Acknowledged:            true,
		ComplianceSecondConfirm: true,
		Reviewer:                reviewer,
		ComplianceConfirmedAt:   time.Now().UTC().Format("2006-01-02 15:04:05"),
		Basis:                   basis,
		ComplianceConclusion:    "public",
		CL02Signed:              true,
	})
	if err != nil {
		return nil, err
	}
	out := &ProvisionFolderResult{
		Mapping:       upRes.Mapping,
		FolderEntryID: folderID,
		AlreadyMapped: false,
		RequestID:     requestID(ctx),
	}
	if req.TriggerSync {
		if trig, tErr := s.Enqueue(ctx, TriggerRequest{SourceType: SourceKBDocument, KBID: kbID}); tErr == nil {
			out.Trigger = trig
		}
	}
	return out, nil
}

// RenameKBFolder 在中台知识库改名时同步重命名对应的乐享文件夹。
func (s *ServiceImpl) RenameKBFolder(ctx context.Context, kbID, newName string) error {
	kbID = strings.TrimSpace(kbID)
	newName = strings.TrimSpace(newName)
	if kbID == "" || newName == "" {
		return nil
	}
	existing, err := s.findKBMapping(ctx, kbID, SourceKBDocument)
	if err != nil || existing == nil || existing.ParentEntryID == "" {
		return nil
	}
	_, defRoot := DefaultLexiangRootTarget()
	if defRoot != "" && existing.ParentEntryID == defRoot {
		// 映射到根目录本身而非子文件夹，不重命名根目录。
		return nil
	}
	if fm, ok := s.writer.(FolderManager); ok {
		if err := fm.RenameEntry(ctx, existing.ParentEntryID, newName); err != nil {
			logger.Warnf(ctx, "[lexiangsync] rename remote folder failed kb=%s entry=%s: %v", kbID, existing.ParentEntryID, err)
			return err
		}
	}
	if s.db != nil && s.db.Migrator().HasTable("sync_target_mapping") {
		_ = s.db.WithContext(ctx).Table("sync_target_mapping").
			Where("mapping_id = ?", existing.MappingID).
			Updates(map[string]any{"display_name": newName, "updated_at": time.Now().UTC()}).Error
	}
	return nil
}

// RevokeDocument 撤回/清空单篇已同步至乐享的文档副本，并将同步状态置为 denied + 留存审计告警。
func (s *ServiceImpl) RevokeDocument(ctx context.Context, sourceID, reason string) (*RevokeResult, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, fmt.Errorf("%w: source_id is required", ErrInvalidParam)
	}
	out := &RevokeResult{RevokedEntryIDs: []string{}, RequestID: requestID(ctx)}
	st, err := s.store.GetState(ctx, SourceKBDocument, sourceID)
	if err != nil {
		if errors.Is(err, ErrStateNotFound) {
			return out, nil // 从未同步到乐享，安全空操作
		}
		return nil, err
	}
	if strings.TrimSpace(st.TargetEntryID) == "" {
		return out, nil
	}
	if strings.TrimSpace(reason) == "" {
		reason = "文档已删除、过期或密级升级为涉密"
	}
	if fm, ok := s.writer.(FolderManager); ok {
		if err := fm.RevokeEntry(ctx, st.TargetEntryID, reason); err != nil {
			return nil, err
		}
	}
	entryID := st.TargetEntryID
	job := &SyncJob{
		JobID:         newJobID(),
		SourceType:    SourceKBDocument,
		SourceID:      sourceID,
		KBID:          st.KBID,
		MappingID:     st.MappingID,
		Action:        "revoke",
		Trigger:       TriggerReplay,
		State:         StateDenied,
		Result:        ResultDenied,
		Decision:      DecisionDeny,
		TargetEntryID: entryID,
		LastError:     reason,
		ErrorCode:     "REVOKED",
		RequestID:     requestID(ctx),
		CreatedAt:     time.Now().UTC(),
	}
	_ = s.store.InsertJob(ctx, job)
	st.State = StateDenied
	st.Result = ResultDenied
	st.Decision = DecisionDeny
	st.ErrorCode = "REVOKED"
	st.LastError = reason
	st.TargetEntryID = ""
	st.TargetHash = ""
	st.SourceHash = ""
	_ = s.store.MarkDone(ctx, job, st)
	s.record(ctx, s.newAuditRecord(AuditActionSyncDenied, job, DecisionDeny, ResultDenied, StateDenied, "revoked remote Lexiang copy: "+reason))

	out.RevokedCount = 1
	out.RevokedEntryIDs = append(out.RevokedEntryIDs, entryID)
	return out, nil
}

// RevokeKB 停用该知识库的乐享映射，并批量撤回所有已同步到乐享的副本（常用于知识库升级为内部敏感/核心机密）。
func (s *ServiceImpl) RevokeKB(ctx context.Context, kbID, reason string) (*RevokeResult, error) {
	kbID = strings.TrimSpace(kbID)
	if kbID == "" {
		return nil, fmt.Errorf("%w: kb_id is required", ErrInvalidParam)
	}
	out := &RevokeResult{RevokedEntryIDs: []string{}, RequestID: requestID(ctx)}
	if strings.TrimSpace(reason) == "" {
		reason = "知识库密级已升级为涉密/核心机密，停止乐享同步并撤回副本"
	}
	// 1. 立即禁用 sync_target_mapping 中该知识库的映射，防止新文档继续外发
	if s.db != nil && s.db.Migrator().HasTable("sync_target_mapping") {
		res := s.db.WithContext(ctx).Table("sync_target_mapping").
			Where("knowledge_base_id = ? AND enabled = ? AND deleted_at IS NULL", kbID, true).
			Updates(map[string]any{"enabled": false, "updated_at": time.Now().UTC()})
		if res.Error == nil && res.RowsAffected > 0 {
			out.MappingDisabled = true
		}
	}
	// 2. 查出该知识库所有已同步至乐享且仍有 target_entry_id 的文档并逐一撤回
	sourceIDs := []string{}
	if s.db != nil && s.db.Migrator().HasTable("sync_state") {
		_ = s.db.WithContext(ctx).Table("sync_state").
			Where("source_type = ? AND knowledge_base_id = ? AND target_entry_id <> '' AND deleted_at IS NULL",
				string(SourceKBDocument), kbID).
			Pluck("source_id", &sourceIDs).Error
		// 兼容旧版未填 sync_state.knowledge_base_id 的行：联表 knowledges 查找
		if len(sourceIDs) == 0 && s.db.Migrator().HasTable("knowledges") {
			_ = s.db.WithContext(ctx).Table("sync_state s").
				Joins("JOIN knowledges k ON k.id = s.source_id").
				Where("s.source_type = ? AND k.knowledge_base_id = ? AND s.target_entry_id <> '' AND s.deleted_at IS NULL",
					string(SourceKBDocument), kbID).
				Pluck("s.source_id", &sourceIDs).Error
		}
	}
	for _, sid := range sourceIDs {
		res, err := s.RevokeDocument(ctx, sid, reason)
		if err != nil {
			logger.Warnf(ctx, "[lexiangsync] revoke kb=%s doc=%s failed: %v", kbID, sid, err)
			continue
		}
		out.RevokedCount += res.RevokedCount
		out.RevokedEntryIDs = append(out.RevokedEntryIDs, res.RevokedEntryIDs...)
	}
	return out, nil
}

// ListKnowledgeBaseOverview 返回当前租户所有知识库及其密级、是否允许同步乐享与映射状态，供前端下拉选库。
func (s *ServiceImpl) ListKnowledgeBaseOverview(ctx context.Context, tenantID uint64) (*KBOverviewResponse, error) {
	defSpace, defRoot := DefaultLexiangRootTarget()
	resp := &KBOverviewResponse{
		KnowledgeBases:     []KBOverviewItem{},
		DefaultSpaceID:     defSpace,
		DefaultRootEntryID: defRoot,
		AutoBySensitivity:  AutoBySensitivityFromEnv(),
	}
	if s.db == nil || !s.db.Migrator().HasTable("knowledge_bases") {
		return resp, nil
	}
	var kbRows []struct {
		ID   string `gorm:"column:id"`
		Name string `gorm:"column:name"`
	}
	q := s.db.WithContext(ctx).Table("knowledge_bases").
		Select("id, name").Where("deleted_at IS NULL")
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if err := q.Order("created_at DESC").Find(&kbRows).Error; err != nil {
		return nil, err
	}

	// 读取已有启用映射
	mappedByKB := make(map[string]SyncTarget)
	if extended, ok := s.store.(ExtendedStore); ok {
		if mappings, err := extended.ListMappings(ctx); err == nil {
			for _, m := range mappings {
				if m.KBID != "" && m.Enabled {
					mappedByKB[m.KBID] = m
				}
			}
		}
	}

	checker := s.sensitivity
	if checker == nil {
		checker = NewSQLSensitivityChecker(s.db)
	}
	configuredSet := make(map[string]bool)
	if s.db.Migrator().HasTable("kb_sensitivity") {
		var ids []string
		_ = s.db.WithContext(ctx).Table("kb_sensitivity").Pluck("kb_id", &ids).Error
		for _, id := range ids {
			configuredSet[id] = true
		}
	}

	for _, kb := range kbRows {
		lv, allowed, reason, _ := checker.CheckKB(ctx, kb.ID)
		configured := configuredSet[kb.ID]
		item := KBOverviewItem{
			KBID:             kb.ID,
			KBName:           kb.Name,
			SensitivityLevel: string(lv),
			SensitivityLabel: sensitivityLabelCN(lv, configured),
			SyncAllowed:      allowed,
			DenyReason:       reason,
		}
		if !configured {
			item.SensitivityLevel = "UNSET"
		}
		if m, ok := mappedByKB[kb.ID]; ok {
			item.Mapped = true
			item.MappingID = m.MappingID
			item.SpaceID = m.SpaceID
			item.ParentEntryID = m.ParentEntryID
		}
		resp.KnowledgeBases = append(resp.KnowledgeBases, item)
	}
	return resp, nil
}

// LifecycleBridge 监听全局 hookbus 事件，自动驱动乐享建文件夹、改名与撤回清理。
type LifecycleBridge struct {
	svc *ServiceImpl
}

func NewLifecycleBridge(svc *ServiceImpl) *LifecycleBridge {
	return &LifecycleBridge{svc: svc}
}

var _ hookbus.LifecycleHook = (*LifecycleBridge)(nil)

func (b *LifecycleBridge) OnKBRenamed(ctx context.Context, _ uint64, kbID, newName string) {
	if b == nil || b.svc == nil {
		return
	}
	_ = b.svc.RenameKBFolder(ctx, kbID, newName)
}

func (b *LifecycleBridge) OnKBLevelChanged(ctx context.Context, tenantID uint64, kbID, level string) {
	if b == nil || b.svc == nil {
		return
	}
	lv, ok := types.ParseSensitivityLevel(level)
	if !ok {
		return
	}
	if !IsLexiangAllowedSensitivity(lv) {
		if res, err := b.svc.RevokeKB(ctx, kbID, fmt.Sprintf("知识库密级调整为 %s（禁止出域）", lv)); err != nil {
			logger.Warnf(ctx, "[lexiangsync] auto revoke on KB sensitivity upgrade failed kb=%s: %v", kbID, err)
		} else if res.RevokedCount > 0 || res.MappingDisabled {
			logger.Infof(ctx, "[lexiangsync] auto revoked kb=%s docs=%d mapping_disabled=%v", kbID, res.RevokedCount, res.MappingDisabled)
		}
		return
	}
	// 当配置了默认乐享根空间且开启按密级自动分流时，设为 PUBLIC/INTERNAL 自动建同名文件夹并触发同步。
	if AutoBySensitivityFromEnv() {
		defSpace, defRoot := DefaultLexiangRootTarget()
		if defSpace != "" && defRoot != "" {
			if _, err := b.svc.ProvisionKBFolder(ctx, &ProvisionFolderRequest{
				TenantID:      tenantID,
				KBID:          kbID,
				SpaceID:       defSpace,
				ParentEntryID: defRoot,
				TriggerSync:   true,
				Basis:         fmt.Sprintf("知识库密级设为 %s，自动创建同名乐享文件夹并同步", lv),
			}); err != nil {
				logger.Warnf(ctx, "[lexiangsync] auto provision folder on KB level=%s failed kb=%s: %v", lv, kbID, err)
			}
		}
	}
}

func (b *LifecycleBridge) OnDocDeleted(ctx context.Context, _ uint64, knowledgeID string) {
	if b == nil || b.svc == nil {
		return
	}
	if _, err := b.svc.RevokeDocument(ctx, knowledgeID, "源文档已在中台删除"); err != nil {
		logger.Warnf(ctx, "[lexiangsync] auto revoke on doc delete failed doc=%s: %v", knowledgeID, err)
	}
}

func (b *LifecycleBridge) OnDocLevelChanged(ctx context.Context, _ uint64, knowledgeID, level string) {
	if b == nil || b.svc == nil {
		return
	}
	lv, ok := types.ParseSensitivityLevel(level)
	if !ok || IsLexiangAllowedSensitivity(lv) {
		return
	}
	if _, err := b.svc.RevokeDocument(ctx, knowledgeID, fmt.Sprintf("文档密级已升级为 %s", lv)); err != nil {
		logger.Warnf(ctx, "[lexiangsync] auto revoke on doc sensitivity upgrade failed doc=%s: %v", knowledgeID, err)
	}
}

func (b *LifecycleBridge) OnDocStatusChanged(ctx context.Context, _ uint64, knowledgeID, status string) {
	if b == nil || b.svc == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "expired", "superseded", "archived":
		if _, err := b.svc.RevokeDocument(ctx, knowledgeID, fmt.Sprintf("文档生命周期变更为 %s", status)); err != nil {
			logger.Warnf(ctx, "[lexiangsync] auto revoke on doc status=%s failed doc=%s: %v", status, knowledgeID, err)
		}
	}
}
