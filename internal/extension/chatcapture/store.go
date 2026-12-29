package chatcapture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrCandidateNotFound = errors.New("chat capture candidate not found")
	ErrAlreadyApproved   = errors.New("chat capture candidate already approved")
)

// syntheticIdxMsgIDRe matches transitional bridge loop-index IDs like
// "<chat_id>-1733731200-1", "<chat_id>-2026-12-09 10:00:00-1", or "<chat_id>--1".
var syntheticIdxMsgIDRe = regexp.MustCompile(`^.+-(\d{10,13}|\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}|)-\d+$`)

// NormalizeMsgID 对缺少官方不可变 msgid 或采用循环序号的采集消息生成稳定内容哈希幂等键，
// 防止滑窗重拉导致 idx 偏移而重复污染知识库。
func NormalizeMsgID(c Candidate) string {
	raw := strings.TrimSpace(c.MsgID)
	if raw != "" && !syntheticIdxMsgIDRe.MatchString(raw) {
		return raw
	}
	normText := strings.Join(strings.Fields(strings.TrimSpace(c.Text)), " ")
	normASR := strings.Join(strings.Fields(strings.TrimSpace(c.ASRText)), " ")
	tsBucket := ""
	if !c.CreatedAt.IsZero() {
		tsBucket = c.CreatedAt.UTC().Truncate(time.Minute).Format(time.RFC3339)
	}
	sum := sha256.Sum256([]byte(
		c.GroupID + "|" + strings.TrimSpace(c.Sender) + "|" + string(c.MessageType) + "|" +
			tsBucket + "|" + normText + "|" + normASR,
	))
	return "hash-" + hex.EncodeToString(sum[:16])
}

// Store persists review candidates, cursors, and per-group capture configs.
type Store struct {
	db *gorm.DB
}

func NewStore(db *gorm.DB) *Store {
	s := &Store{db: db}
	// 仅在 SQLite 单测场景自动建表；PostgreSQL 生产由版本化迁移 000158/000161/000164/000168 管控，避免重复唯一索引冲突。
	if db != nil && db.Dialector.Name() == "sqlite" {
		_ = db.AutoMigrate(&Candidate{}, &Cursor{}, &GroupConfig{}, &PeriodArchive{}, &SavedAttachment{})
	}
	return s
}

// TryAcquirePollLock 在 PostgreSQL 上获取事务外会话级分布式咨询锁，防止多副本并发重复轮询。
func (s *Store) TryAcquirePollLock(ctx context.Context) (bool, func()) {
	if s == nil || s.db == nil || s.db.Dialector.Name() != "postgres" {
		return true, func() {}
	}
	const lockKey int64 = 748291038471
	var acquired bool
	if err := s.db.WithContext(ctx).Raw("SELECT pg_try_advisory_lock(?)", lockKey).Scan(&acquired).Error; err != nil || !acquired {
		return false, func() {}
	}
	return true, func() {
		_ = s.db.Exec("SELECT pg_advisory_unlock(?)", lockKey).Error
	}
}

func (s *Store) UpsertGroupConfig(ctx context.Context, cfg *GroupConfig) error {
	if s.db == nil {
		return fmt.Errorf("chatcapture: nil database")
	}
	// 防止跨租户覆写已有群策略（现有单主键 chat_id 表平滑防劫持）。
	if cfg.TenantID > 0 && strings.TrimSpace(cfg.ChatID) != "" {
		var existing GroupConfig
		err := s.db.WithContext(ctx).Where("chat_id = ?", strings.TrimSpace(cfg.ChatID)).First(&existing).Error
		if err == nil && existing.TenantID > 0 && existing.TenantID != cfg.TenantID {
			return fmt.Errorf("chatcapture: forbidden to overwrite group config owned by another tenant")
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	cfg.UpdatedAt = time.Now().UTC()
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "chat_id"}},
		UpdateAll: true,
	}).Create(cfg).Error
}

func (s *Store) GetGroupConfig(ctx context.Context, tenantID uint64, chatID string) (*GroupConfig, error) {
	if s.db == nil || strings.TrimSpace(chatID) == "" {
		return nil, nil
	}
	var cfg GroupConfig
	q := s.db.WithContext(ctx).Where("chat_id = ?", chatID)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	err := q.First(&cfg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *Store) ListGroupConfigs(ctx context.Context, tenantID uint64, onlyEnabled bool) ([]GroupConfig, error) {
	if s.db == nil {
		return nil, nil
	}
	q := s.db.WithContext(ctx).Model(&GroupConfig{})
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	if onlyEnabled {
		q = q.Where("enabled = ?", true)
	}
	var rows []GroupConfig
	err := q.Order("updated_at DESC").Find(&rows).Error
	return rows, err
}

func (s *Store) DeleteGroupConfig(ctx context.Context, tenantID uint64, chatID string) error {
	if s.db == nil {
		return fmt.Errorf("chatcapture: nil database")
	}
	q := s.db.WithContext(ctx).Where("chat_id = ?", chatID)
	if tenantID > 0 {
		q = q.Where("tenant_id = ?", tenantID)
	}
	return q.Delete(&GroupConfig{}).Error
}

func (s *Store) UpsertCandidates(ctx context.Context, tenantID uint64, kbID string, in []Candidate) (int, []string, error) {
	if s.db == nil {
		return 0, nil, fmt.Errorf("chatcapture: nil database")
	}
	if len(in) == 0 {
		return 0, nil, nil
	}
	created := 0
	createdIDs := make([]string, 0, len(in))
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		for i := range in {
			c := in[i]
			c.TenantID = tenantID
			if c.TargetKBID == "" {
				c.TargetKBID = kbID
			}
			if c.RecordKind == "" {
				c.RecordKind = RecordKindMessage
			}
			if c.SensitivityLevel == "" {
				c.SensitivityLevel = types.SensitivitySensitive
			}
			c.MsgID = NormalizeMsgID(c)
			if c.CreatedAt.IsZero() {
				c.CreatedAt = now
			} else {
				c.CreatedAt = c.CreatedAt.UTC()
			}
			c.UpdatedAt = now
			var existing Candidate
			err := tx.Where("tenant_id = ? AND group_id = ? AND msgid = ?", tenantID, c.GroupID, c.MsgID).
				First(&existing).Error
			switch {
			case err == nil:
				// 若旧语音记录曾缺转写文本，现补齐了 ASRText 则回填更新。
				if existing.MessageType == MessageVoice && strings.TrimSpace(existing.ASRText) == "" && strings.TrimSpace(c.ASRText) != "" {
					updates := map[string]any{"asr_text": c.ASRText, "updated_at": now}
					if c.Status == CandidateApproved && existing.Status == CandidatePending {
						updates["status"] = CandidateApproved
						updates["reviewer"] = c.Reviewer
						updates["reason"] = c.Reason
					}
					_ = tx.Model(&Candidate{}).Where("id = ?", existing.ID).
						Updates(updates).Error
				} else if strings.Contains(c.Text, "(media_id:") && c.Text != existing.Text {
					// 企微每次拉取群聊会下发新的临时 media_id；原位刷新 text 既保持最新可下载句柄，又不产生重复行。
					_ = tx.Model(&Candidate{}).Where("id = ?", existing.ID).
						Updates(map[string]any{"text": c.Text, "updated_at": now}).Error
				}
				continue
			case !errors.Is(err, gorm.ErrRecordNotFound):
				return err
			}
			c.ID = newID()
			if c.Status == "" {
				c.Status = CandidatePending
			}
			if err := tx.Create(&c).Error; err != nil {
				return err
			}
			created++
			createdIDs = append(createdIDs, c.ID)
		}
		var cursor Cursor
		err := tx.Where("tenant_id = ? AND group_id = ?", tenantID, in[0].GroupID).First(&cursor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&Cursor{TenantID: tenantID, GroupID: in[0].GroupID, LastSeq: 1, UpdatedAt: now}).Error
		}
		if err != nil {
			return err
		}
		return tx.Model(&Cursor{}).
			Where("tenant_id = ? AND group_id = ?", tenantID, in[0].GroupID).
			Update("last_seq", cursor.LastSeq+1).Error
	})
	return created, createdIDs, err
}

func (s *Store) List(ctx context.Context, tenantID uint64, status CandidateStatus, groupID string, limit int) ([]Candidate, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	q := s.db.WithContext(ctx).Where("tenant_id = ?", tenantID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if groupID != "" {
		q = q.Where("group_id = ?", groupID)
	}
	var out []Candidate
	err := q.Order("created_at DESC").Limit(limit).Find(&out).Error
	return out, err
}

// ListWindowMessages 返回指定群在最近时间窗内的原始非受控消息（文字 + 已转写语音），用于生成总结沉淀。
func (s *Store) ListWindowMessages(ctx context.Context, tenantID uint64, groupID string, since time.Time) ([]Candidate, error) {
	var out []Candidate
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND group_id = ? AND record_kind = ? AND blocked = ? AND created_at >= ?",
			tenantID, groupID, RecordKindMessage, false, since.UTC()).
		Order("created_at ASC").
		Limit(300).
		Find(&out).Error
	return out, err
}

func (s *Store) GetForReview(ctx context.Context, tenantID uint64, ids []string) ([]Candidate, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []Candidate
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND id IN ?", tenantID, ids).
		Order("created_at ASC").Find(&out).Error
	if err != nil {
		return nil, err
	}
	if len(out) != len(ids) {
		return nil, ErrCandidateNotFound
	}
	return out, nil
}

func (s *Store) MarkDecision(ctx context.Context, tenantID uint64, ids []string, status CandidateStatus, reviewer, reason string) error {
	return s.db.WithContext(ctx).Model(&Candidate{}).
		Where("tenant_id = ? AND id IN ?", tenantID, ids).
		Updates(map[string]any{
			"status": status, "reviewer": reviewer, "reason": reason, "updated_at": time.Now().UTC(),
		}).Error
}

// ListGroupMessagesSince 返回指定群自 since 起的全部原始非受控消息（文字 + 语音），供日/周/月分层归档使用。
func (s *Store) ListGroupMessagesSince(ctx context.Context, tenantID uint64, groupID string, since time.Time) ([]Candidate, error) {
	if s.db == nil {
		return nil, nil
	}
	q := s.db.WithContext(ctx).
		Where("tenant_id = ? AND group_id = ? AND record_kind = ? AND blocked = ?",
			tenantID, groupID, RecordKindMessage, false)
	if !since.IsZero() {
		q = q.Where("created_at >= ?", since.UTC())
	}
	var out []Candidate
	err := q.Order("created_at ASC, id ASC").Limit(5000).Find(&out).Error
	return out, err
}

func (s *Store) GetPeriodArchive(ctx context.Context, tenantID uint64, chatID, periodType, periodKey string) (*PeriodArchive, error) {
	if s.db == nil {
		return nil, nil
	}
	var row PeriodArchive
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND chat_id = ? AND period_type = ? AND period_key = ?",
			tenantID, chatID, periodType, periodKey).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *Store) UpsertPeriodArchive(ctx context.Context, archive *PeriodArchive) error {
	if s.db == nil || archive == nil {
		return fmt.Errorf("chatcapture: nil database or archive")
	}
	if strings.TrimSpace(archive.ID) == "" {
		archive.ID = newID()
	}
	archive.UpdatedAt = time.Now().UTC()
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "tenant_id"}, {Name: "chat_id"}, {Name: "period_type"}, {Name: "period_key"},
		},
		DoUpdates: clause.AssignmentColumns([]string{
			"group_name", "target_kb_id", "knowledge_id", "content_hash",
			"summary_markdown", "source_count", "updated_at",
		}),
	}).Create(archive).Error
}

func (s *Store) ListPeriodArchives(ctx context.Context, tenantID uint64, chatID, periodType string, limit int) ([]PeriodArchive, error) {
	if s.db == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q := s.db.WithContext(ctx).Model(&PeriodArchive{}).Where("tenant_id = ?", tenantID)
	if strings.TrimSpace(chatID) != "" {
		q = q.Where("chat_id = ?", strings.TrimSpace(chatID))
	}
	if strings.TrimSpace(periodType) != "" {
		q = q.Where("period_type = ?", strings.TrimSpace(periodType))
	}
	var out []PeriodArchive
	err := q.Order("period_key DESC, updated_at DESC").Limit(limit).Find(&out).Error
	if err != nil {
		return nil, err
	}
	s.populateArchiveParseStates(ctx, tenantID, out)
	return out, nil
}

// KnowledgeParseState 表示归档记录关联知识库文档的实时解析状态。
type KnowledgeParseState struct {
	ParseStatus  string
	ErrorMessage string
	UpdatedAt    time.Time
	Exists       bool
	Checked      bool
}

// GetKnowledgeParseState 查询知识库文档的实时解析态，用于失败自愈与前端状态展示。
func (s *Store) GetKnowledgeParseState(ctx context.Context, tenantID uint64, knowledgeID string) KnowledgeParseState {
	if s.db == nil || strings.TrimSpace(knowledgeID) == "" {
		return KnowledgeParseState{}
	}
	var row struct {
		ParseStatus  string    `gorm:"column:parse_status"`
		ErrorMessage string    `gorm:"column:error_message"`
		UpdatedAt    time.Time `gorm:"column:updated_at"`
	}
	err := s.db.WithContext(ctx).Table("knowledges").
		Select("parse_status, error_message, updated_at").
		Where("tenant_id = ? AND id = ? AND deleted_at IS NULL", tenantID, strings.TrimSpace(knowledgeID)).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return KnowledgeParseState{Exists: false, Checked: true}
	}
	if err != nil {
		// SQLite 单测未建 knowledges 表时不阻断原有幂等跳过逻辑。
		return KnowledgeParseState{Exists: true, Checked: false}
	}
	return KnowledgeParseState{
		ParseStatus:  strings.TrimSpace(row.ParseStatus),
		ErrorMessage: strings.TrimSpace(row.ErrorMessage),
		UpdatedAt:    row.UpdatedAt,
		Exists:       true,
		Checked:      true,
	}
}

func (s *Store) populateArchiveParseStates(ctx context.Context, tenantID uint64, archives []PeriodArchive) {
	if s.db == nil || len(archives) == 0 {
		return
	}
	ids := make([]string, 0, len(archives))
	seen := make(map[string]struct{}, len(archives))
	for _, a := range archives {
		kid := strings.TrimSpace(a.KnowledgeID)
		if kid == "" {
			continue
		}
		if _, ok := seen[kid]; !ok {
			seen[kid] = struct{}{}
			ids = append(ids, kid)
		}
	}
	if len(ids) == 0 {
		return
	}
	var rows []struct {
		ID           string `gorm:"column:id"`
		ParseStatus  string `gorm:"column:parse_status"`
		ErrorMessage string `gorm:"column:error_message"`
	}
	if err := s.db.WithContext(ctx).Table("knowledges").
		Select("id, parse_status, error_message").
		Where("tenant_id = ? AND id IN ? AND deleted_at IS NULL", tenantID, ids).
		Find(&rows).Error; err != nil {
		return
	}
	byID := make(map[string]struct{ status, errMsg string }, len(rows))
	for _, r := range rows {
		byID[r.ID] = struct{ status, errMsg string }{
			status: strings.TrimSpace(r.ParseStatus),
			errMsg: strings.TrimSpace(r.ErrorMessage),
		}
	}
	for i := range archives {
		kid := strings.TrimSpace(archives[i].KnowledgeID)
		if kid == "" {
			continue
		}
		if st, ok := byID[kid]; ok {
			archives[i].ParseStatus = st.status
			archives[i].ParseError = st.errMsg
		} else {
			archives[i].ParseStatus = "deleted"
		}
	}
}

func (s *Store) ListPeriodArchivesByKeys(ctx context.Context, tenantID uint64, chatID, periodType string, keys []string) ([]PeriodArchive, error) {
	if s.db == nil || len(keys) == 0 {
		return nil, nil
	}
	var out []PeriodArchive
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND chat_id = ? AND period_type = ? AND period_key IN ?",
			tenantID, chatID, periodType, keys).
		Order("period_key ASC").
		Find(&out).Error
	return out, err
}

func (s *Store) ListPeriodArchivesByPrefix(ctx context.Context, tenantID uint64, chatID, periodType, keyPrefix string) ([]PeriodArchive, error) {
	if s.db == nil || strings.TrimSpace(keyPrefix) == "" {
		return nil, nil
	}
	var out []PeriodArchive
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND chat_id = ? AND period_type = ? AND period_key LIKE ?",
			tenantID, chatID, periodType, keyPrefix+"%").
		Order("period_key ASC").
		Find(&out).Error
	return out, err
}

// GroupMessageStats 汇总单个群聊在本地持久化表中的原始非受控消息覆盖范围。
type GroupMessageStats struct {
	ChatID       string
	MessageCount int64
	EarliestAt   time.Time
	LatestAt     time.Time
}

// GetGroupMessageStats 批量统计多个群聊的消息条数与最早/最新消息时间。
// 使用原生 sql.Rows.Scan 扫描 MIN/MAX 时间列，同时兼容 PostgreSQL (time.Time) 与 SQLite (string/[]byte)。
func (s *Store) GetGroupMessageStats(ctx context.Context, tenantID uint64, chatIDs []string) (map[string]GroupMessageStats, error) {
	out := make(map[string]GroupMessageStats)
	if s.db == nil || len(chatIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.WithContext(ctx).Table("chat_capture_candidates").
		Select("group_id, COUNT(*) AS cnt, MIN(created_at) AS earliest_at, MAX(created_at) AS latest_at").
		Where("tenant_id = ? AND group_id IN ? AND record_kind = ? AND blocked = ?",
			tenantID, chatIDs, RecordKindMessage, false).
		Group("group_id").
		Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			groupID    string
			cnt        int64
			earliestAt any
			latestAt   any
		)
		if err := rows.Scan(&groupID, &cnt, &earliestAt, &latestAt); err != nil {
			return nil, err
		}
		out[groupID] = GroupMessageStats{
			ChatID:       groupID,
			MessageCount: cnt,
			EarliestAt:   parseScannedTime(earliestAt),
			LatestAt:     parseScannedTime(latestAt),
		}
	}
	return out, rows.Err()
}

func parseScannedTime(v any) time.Time {
	switch t := v.(type) {
	case time.Time:
		return t
	case *time.Time:
		if t != nil {
			return *t
		}
	case []byte:
		return parseTimeString(string(t))
	case string:
		return parseTimeString(t)
	}
	return time.Time{}
}

func parseTimeString(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

// ListGroupMessagesBetween 返回指定群在 [start, end] 精确时间区间内的原始非受控消息及区间总条数。
func (s *Store) ListGroupMessagesBetween(
	ctx context.Context, tenantID uint64, groupID string, start, end time.Time, limit int,
) ([]Candidate, int64, error) {
	if s.db == nil {
		return nil, 0, nil
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	base := s.db.WithContext(ctx).Model(&Candidate{}).
		Where("tenant_id = ? AND group_id = ? AND record_kind = ? AND blocked = ?",
			tenantID, groupID, RecordKindMessage, false)
	if !start.IsZero() {
		base = base.Where("created_at >= ?", start.UTC())
	}
	if !end.IsZero() {
		base = base.Where("created_at <= ?", end.UTC())
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return nil, 0, nil
	}
	var out []Candidate
	err := base.Order("created_at ASC, id ASC").Limit(limit).Find(&out).Error
	return out, total, err
}

// ListPeriodArchivesBetween 返回指定群在 [startKey, endKey] 范围内的分层归档（按 period_key 升序）。
func (s *Store) ListPeriodArchivesBetween(
	ctx context.Context, tenantID uint64, chatID, periodType, startKey, endKey string,
) ([]PeriodArchive, error) {
	if s.db == nil {
		return nil, nil
	}
	q := s.db.WithContext(ctx).Model(&PeriodArchive{}).
		Where("tenant_id = ? AND chat_id = ? AND period_type = ?", tenantID, chatID, periodType)
	if strings.TrimSpace(startKey) != "" {
		q = q.Where("period_key >= ?", strings.TrimSpace(startKey))
	}
	if strings.TrimSpace(endKey) != "" {
		q = q.Where("period_key <= ?", strings.TrimSpace(endKey))
	}
	var out []PeriodArchive
	err := q.Order("period_key ASC").Limit(120).Find(&out).Error
	return out, err
}

// ApplyDocSensitivity 将群策略密级同步落入 doc_lifecycle（如存在），保证检索和混合路由守卫生效。
func (s *Store) ApplyDocSensitivity(ctx context.Context, tenantID uint64, knowledgeID string, level types.SensitivityLevel) {
	if s.db == nil || strings.TrimSpace(knowledgeID) == "" || level == "" {
		return
	}
	_ = s.db.WithContext(ctx).Table("doc_lifecycle").
		Where("tenant_id = ? AND knowledge_id = ?", tenantID, knowledgeID).
		Updates(map[string]any{
			"sensitivity_level": string(level),
			"updated_at":        time.Now().UTC(),
		}).Error
}

// GetSavedAttachmentByMsg 检查指定群消息附件是否已转存过。
func (s *Store) GetSavedAttachmentByMsg(ctx context.Context, tenantID uint64, chatID, msgID, fileName string) (*SavedAttachment, error) {
	if s.db == nil || strings.TrimSpace(msgID) == "" {
		return nil, nil
	}
	var row SavedAttachment
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND chat_id = ? AND msgid = ? AND file_name = ?", tenantID, chatID, msgID, fileName).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// GetSavedAttachmentByHash 检查目标知识库中是否已保存过相同 SHA-256 内容的群聊附件。
func (s *Store) GetSavedAttachmentByHash(ctx context.Context, tenantID uint64, targetKBID, contentSHA256 string) (*SavedAttachment, error) {
	if s.db == nil || strings.TrimSpace(contentSHA256) == "" || strings.TrimSpace(targetKBID) == "" {
		return nil, nil
	}
	var row SavedAttachment
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND target_kb_id = ? AND content_sha256 = ? AND knowledge_id <> ''", tenantID, targetKBID, contentSHA256).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// GroupKnowledgeAsset 表示严格归属单个群聊（按 chat_id 隔离）的已入库文档或图片/文件资产。
type GroupKnowledgeAsset struct {
	Kind        string    `json:"kind"` // archive_daily | archive_weekly | archive_monthly | image | file
	KnowledgeID string    `json:"knowledge_id"`
	Title       string    `json:"title"`
	TargetKBID  string    `json:"target_kb_id"`
	FolderPath  string    `json:"folder_path,omitempty"`
	PeriodKey   string    `json:"period_key,omitempty"`
	SourceCount int       `json:"source_count,omitempty"`
	SavedBy     string    `json:"saved_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// ListGroupSavedAssets 查询严格归属指定群（tenant_id + chat_id）在时间窗口内沉淀到知识库的归档文档与图片/文件，
// 并关联 knowledges 过滤掉已软删除文档，确保物理隔离绝不混入其他群的数据。
func (s *Store) ListGroupSavedAssets(
	ctx context.Context,
	tenantID uint64,
	chatID string,
	startTime, endTime time.Time,
	allowedKBIDs map[string]bool,
) (archives []GroupKnowledgeAsset, attachments []GroupKnowledgeAsset, err error) {
	if s.db == nil || strings.TrimSpace(chatID) == "" {
		return nil, nil, nil
	}
	loc, locErr := time.LoadLocation("Asia/Shanghai")
	if locErr != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	startDay := startTime.In(loc).Format("2006-01-02")
	endDay := endTime.In(loc).Format("2006-01-02")
	endPad := endTime.Add(24 * time.Hour)
	hasKnowledges := s.db.Migrator().HasTable("knowledges")

	// 校验仍存在于 knowledges（未软删除）并补全真实文档标题与目录
	type knMeta struct {
		ID         string
		Title      string
		FileName   string
		FolderPath string
		CreatedAt  time.Time
	}
	loadKnMeta := func(ids []string) map[string]knMeta {
		m := make(map[string]knMeta, len(ids))
		if !hasKnowledges || len(ids) == 0 {
			return m
		}
		var rows []struct {
			ID         string    `gorm:"column:id"`
			Title      string    `gorm:"column:title"`
			FileName   string    `gorm:"column:file_name"`
			FolderPath string    `gorm:"column:folder_path"`
			CreatedAt  time.Time `gorm:"column:created_at"`
		}
		_ = s.db.WithContext(ctx).Table("knowledges").
			Select("id, title, file_name, folder_path, created_at").
			Where("id IN ? AND deleted_at IS NULL", ids).
			Scan(&rows).Error
		for _, r := range rows {
			m[r.ID] = knMeta{
				ID:         r.ID,
				Title:      strings.TrimSpace(r.Title),
				FileName:   strings.TrimSpace(r.FileName),
				FolderPath: strings.TrimSpace(r.FolderPath),
				CreatedAt:  r.CreatedAt,
			}
		}
		return m
	}

	// 1. 仅查询当前群的日/周/月归档文档
	var archRows []PeriodArchive
	if qErr := s.db.WithContext(ctx).Model(&PeriodArchive{}).
		Where("tenant_id = ? AND chat_id = ? AND knowledge_id <> ''", tenantID, chatID).
		Order("updated_at DESC").
		Limit(80).
		Find(&archRows).Error; qErr != nil {
		return nil, nil, qErr
	}
	archKIDs := make([]string, 0, len(archRows))
	for _, r := range archRows {
		archKIDs = append(archKIDs, r.KnowledgeID)
	}
	archMeta := loadKnMeta(archKIDs)
	for _, r := range archRows {
		if len(allowedKBIDs) > 0 && !allowedKBIDs[r.TargetKBID] {
			continue
		}
		meta, exists := archMeta[r.KnowledgeID]
		if hasKnowledges && !exists {
			continue
		}
		// 时间范围判定：日报精确按 period_key 区间；周/月报按更新时间落在查询窗口内
		inRange := false
		if r.PeriodType == PeriodDaily {
			inRange = r.PeriodKey >= startDay && r.PeriodKey <= endDay
		} else {
			inRange = !r.UpdatedAt.Before(startTime.Add(-24*time.Hour)) && !r.UpdatedAt.After(endPad)
		}
		if !inRange {
			continue
		}
		title := meta.Title
		if title == "" {
			title = meta.FileName
		}
		if title == "" {
			title = fmt.Sprintf("%s-%s", r.GroupName, r.PeriodKey)
		}
		kind := "archive_" + r.PeriodType
		archives = append(archives, GroupKnowledgeAsset{
			Kind:        kind,
			KnowledgeID: r.KnowledgeID,
			Title:       title,
			TargetKBID:  r.TargetKBID,
			FolderPath:  meta.FolderPath,
			PeriodKey:   r.PeriodKey,
			SourceCount: r.SourceCount,
			CreatedAt:   r.UpdatedAt,
		})
	}

	// 2. 仅查询当前群的已转存图片与文档附件
	var attRows []SavedAttachment
	if qErr := s.db.WithContext(ctx).Model(&SavedAttachment{}).
		Where("tenant_id = ? AND chat_id = ? AND knowledge_id <> '' AND created_at >= ? AND created_at <= ?",
			tenantID, chatID, startTime.Add(-24*time.Hour), endPad).
		Order("created_at DESC").
		Limit(200).
		Find(&attRows).Error; qErr != nil {
		return archives, nil, qErr
	}
	attKIDs := make([]string, 0, len(attRows))
	for _, r := range attRows {
		attKIDs = append(attKIDs, r.KnowledgeID)
	}
	attMeta := loadKnMeta(attKIDs)
	seenAttKID := make(map[string]bool, len(attRows))
	for _, r := range attRows {
		if len(allowedKBIDs) > 0 && !allowedKBIDs[r.TargetKBID] {
			continue
		}
		if seenAttKID[r.KnowledgeID] {
			continue
		}
		meta, exists := attMeta[r.KnowledgeID]
		if hasKnowledges && !exists {
			continue
		}
		seenAttKID[r.KnowledgeID] = true
		title := meta.Title
		if title == "" {
			title = meta.FileName
		}
		if title == "" {
			title = r.FileName
		}
		folder := meta.FolderPath
		if folder == "" {
			folder = r.FolderPath
		}
		kind := strings.ToLower(strings.TrimSpace(r.MediaKind))
		if kind != "image" {
			kind = "file"
		}
		attachments = append(attachments, GroupKnowledgeAsset{
			Kind:        kind,
			KnowledgeID: r.KnowledgeID,
			Title:       title,
			TargetKBID:  r.TargetKBID,
			FolderPath:  folder,
			SavedBy:     r.SavedBy,
			CreatedAt:   r.CreatedAt,
		})
	}
	return archives, attachments, nil
}

// RecordSavedAttachment 幂等写入已转存附件映射记录。
func (s *Store) RecordSavedAttachment(ctx context.Context, rec *SavedAttachment) error {
	if s.db == nil || rec == nil {
		return nil
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "tenant_id"},
			{Name: "chat_id"},
			{Name: "msgid"},
			{Name: "file_name"},
		},
		DoUpdates: clause.AssignmentColumns([]string{"knowledge_id", "content_sha256", "size_bytes", "target_kb_id", "folder_path", "saved_by"}),
	}).Create(rec).Error
}
