package glossary

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	glossaryCacheTTL        = 60 * time.Second
	suppressedAliasSentinel = "__DISABLED__"
)

// TermRecord 是管理台与持久化层使用的词条记录。
type TermRecord struct {
	ID        string    `json:"id"`
	TenantID  uint64    `json:"tenant_id"`
	Canonical string    `json:"canonical"`
	Aliases   []string  `json:"aliases"`
	Builtin   bool      `json:"builtin"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Store 持久化租户级同义词/术语词典（兼容 PostgreSQL 与 SQLite），并提供 60s 内存缓存。
type Store struct {
	db      *gorm.DB
	initMu  sync.Mutex
	ready   bool
	cacheMu sync.RWMutex
	cache   map[uint64]cachedEntries
}

type cachedEntries struct {
	entries   []Entry
	expiresAt time.Time
}

// NewStore 创建租户词典存储实例。
func NewStore(db *gorm.DB) *Store {
	return &Store{
		db:    db,
		cache: make(map[uint64]cachedEntries),
	}
}

func (s *Store) ensureTable(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("glossary database not configured")
	}
	s.initMu.Lock()
	defer s.initMu.Unlock()
	if s.ready {
		return nil
	}
	ddl := `CREATE TABLE IF NOT EXISTS tenant_glossary_terms (
		id TEXT PRIMARY KEY,
		tenant_id BIGINT NOT NULL,
		canonical TEXT NOT NULL,
		aliases_json TEXT NOT NULL DEFAULT '[]',
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`
	if err := s.db.WithContext(ctx).Exec(ddl).Error; err != nil {
		return fmt.Errorf("ensure tenant_glossary_terms: %w", err)
	}
	s.ready = true
	return nil
}

// InvalidateCache 清理指定租户（或 0 表示全部租户）的词典缓存。
func (s *Store) InvalidateCache(tenantID uint64) {
	if s == nil {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if tenantID == 0 {
		s.cache = make(map[uint64]cachedEntries)
		return
	}
	delete(s.cache, tenantID)
}

type tenantTermRow struct {
	ID          string    `gorm:"column:id"`
	TenantID    uint64    `gorm:"column:tenant_id"`
	Canonical   string    `gorm:"column:canonical"`
	AliasesJSON string    `gorm:"column:aliases_json"`
	UpdatedAt   time.Time `gorm:"column:updated_at"`
}

func isSuppressedAliases(aliases []string) bool {
	return len(aliases) == 1 && strings.TrimSpace(aliases[0]) == suppressedAliasSentinel
}

func builtinEntryByID(id string) (Entry, int, bool) {
	if !strings.HasPrefix(id, "builtin-") {
		return Entry{}, 0, false
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(id, "builtin-"))
	if err != nil || idx < 1 || idx > len(DefaultDictionary) {
		return Entry{}, 0, false
	}
	return DefaultDictionary[idx-1], idx, true
}

func isBuiltinCanonical(canonical string) bool {
	canonLower := strings.ToLower(strings.TrimSpace(canonical))
	if canonLower == "" {
		return false
	}
	for _, e := range DefaultDictionary {
		if strings.ToLower(strings.TrimSpace(e.Canonical)) == canonLower {
			return true
		}
	}
	return false
}

func (s *Store) listTenantRows(ctx context.Context, tenantID uint64) ([]tenantTermRow, error) {
	if s == nil || s.db == nil || tenantID == 0 {
		return []tenantTermRow{}, nil
	}
	if err := s.ensureTable(ctx); err != nil {
		return nil, err
	}
	var rows []tenantTermRow
	if err := s.db.WithContext(ctx).Table("tenant_glossary_terms").
		Where("tenant_id = ?", tenantID).
		Order("updated_at DESC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListCustom 返回某租户在数据库中配置的有效自定义词条（过滤已删除的内置墓碑记录）。
func (s *Store) ListCustom(ctx context.Context, tenantID uint64) ([]TermRecord, error) {
	rows, err := s.listTenantRows(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]TermRecord, 0, len(rows))
	for _, r := range rows {
		var aliases []string
		_ = json.Unmarshal([]byte(r.AliasesJSON), &aliases)
		if isSuppressedAliases(aliases) {
			continue
		}
		out = append(out, TermRecord{
			ID:        r.ID,
			TenantID:  r.TenantID,
			Canonical: r.Canonical,
			Aliases:   normalizeAliases(r.Canonical, aliases),
			Builtin:   false,
			UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

// ListEffective 返回某租户合并后的生效词条（自定义词条优先覆盖，墓碑记录屏蔽同规范词的内置词条）。
func (s *Store) ListEffective(ctx context.Context, tenantID uint64) ([]TermRecord, error) {
	rows, err := s.listTenantRows(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	overrideSet := make(map[string]struct{}, len(rows))
	out := make([]TermRecord, 0, len(DefaultDictionary)+len(rows))
	for _, r := range rows {
		overrideSet[strings.ToLower(strings.TrimSpace(r.Canonical))] = struct{}{}
		var aliases []string
		_ = json.Unmarshal([]byte(r.AliasesJSON), &aliases)
		if isSuppressedAliases(aliases) {
			continue
		}
		out = append(out, TermRecord{
			ID:        r.ID,
			TenantID:  r.TenantID,
			Canonical: r.Canonical,
			Aliases:   normalizeAliases(r.Canonical, aliases),
			Builtin:   false,
			UpdatedAt: r.UpdatedAt,
		})
	}
	for i, e := range DefaultDictionary {
		if _, overridden := overrideSet[strings.ToLower(strings.TrimSpace(e.Canonical))]; overridden {
			continue
		}
		out = append(out, TermRecord{
			ID:        fmt.Sprintf("builtin-%d", i+1),
			TenantID:  tenantID,
			Canonical: e.Canonical,
			Aliases:   append([]string(nil), e.Aliases...),
			Builtin:   true,
		})
	}
	return out, nil
}

// effectiveEntriesCached 返回带 60s 缓存的检索用词条列表，避免每次检索查库。
func (s *Store) effectiveEntriesCached(ctx context.Context, tenantID uint64) []Entry {
	if s == nil || s.db == nil || tenantID == 0 {
		return DefaultDictionary
	}
	now := time.Now()
	s.cacheMu.RLock()
	if ce, ok := s.cache[tenantID]; ok && now.Before(ce.expiresAt) {
		entries := ce.entries
		s.cacheMu.RUnlock()
		return entries
	}
	s.cacheMu.RUnlock()

	records, err := s.ListEffective(ctx, tenantID)
	if err != nil {
		return DefaultDictionary
	}
	entries := make([]Entry, 0, len(records))
	for _, r := range records {
		entries = append(entries, Entry{
			Canonical: r.Canonical,
			Aliases:   r.Aliases,
		})
	}
	s.cacheMu.Lock()
	s.cache[tenantID] = cachedEntries{entries: entries, expiresAt: now.Add(glossaryCacheTTL)}
	s.cacheMu.Unlock()
	return entries
}

// Upsert 新增或更新一条租户自定义词条（同租户同 canonical 自动覆盖，幂等）。
func (s *Store) Upsert(ctx context.Context, tenantID uint64, id, canonical string, aliases []string) (*TermRecord, error) {
	if tenantID == 0 {
		return nil, fmt.Errorf("tenant required")
	}
	canon := strings.TrimSpace(canonical)
	if canon == "" {
		return nil, fmt.Errorf("规范词不能为空")
	}
	normAliases := normalizeAliases(canon, aliases)
	if len(normAliases) == 0 {
		return nil, fmt.Errorf("至少需要一个同义词/俗称")
	}
	if err := s.ensureTable(ctx); err != nil {
		return nil, err
	}
	termID := strings.TrimSpace(id)
	if termID == "" || strings.HasPrefix(termID, "builtin-") {
		var existingID string
		_ = s.db.WithContext(ctx).Table("tenant_glossary_terms").
			Select("id").
			Where("tenant_id = ? AND LOWER(canonical) = ?", tenantID, strings.ToLower(canon)).
			Limit(1).Scan(&existingID).Error
		if existingID != "" {
			termID = existingID
		} else {
			termID = "term-" + uuid.New().String()[:8]
		}
	}
	aliasesBytes, _ := json.Marshal(normAliases)
	now := time.Now().UTC()

	var cnt int64
	_ = s.db.WithContext(ctx).Table("tenant_glossary_terms").
		Where("id = ? AND tenant_id = ?", termID, tenantID).Count(&cnt).Error
	if cnt > 0 {
		if err := s.db.WithContext(ctx).Table("tenant_glossary_terms").
			Where("id = ? AND tenant_id = ?", termID, tenantID).
			Updates(map[string]any{
				"canonical":    canon,
				"aliases_json": string(aliasesBytes),
				"updated_at":   now,
			}).Error; err != nil {
			return nil, err
		}
	} else {
		if err := s.db.WithContext(ctx).Table("tenant_glossary_terms").Create(&map[string]any{
			"id":           termID,
			"tenant_id":    tenantID,
			"canonical":    canon,
			"aliases_json": string(aliasesBytes),
			"updated_at":   now,
		}).Error; err != nil {
			return nil, err
		}
	}
	s.InvalidateCache(tenantID)
	return &TermRecord{
		ID:        termID,
		TenantID:  tenantID,
		Canonical: canon,
		Aliases:   normAliases,
		Builtin:   false,
		UpdatedAt: now,
	}, nil
}

func (s *Store) upsertSuppressed(ctx context.Context, tenantID uint64, canonical string, idx int) error {
	canon := strings.TrimSpace(canonical)
	if canon == "" {
		return fmt.Errorf("canonical is empty")
	}
	suppressedBytes, _ := json.Marshal([]string{suppressedAliasSentinel})
	now := time.Now().UTC()

	var existingID string
	_ = s.db.WithContext(ctx).Table("tenant_glossary_terms").
		Select("id").
		Where("tenant_id = ? AND LOWER(canonical) = ?", tenantID, strings.ToLower(canon)).
		Limit(1).Scan(&existingID).Error
	if existingID != "" {
		return s.db.WithContext(ctx).Table("tenant_glossary_terms").
			Where("id = ? AND tenant_id = ?", existingID, tenantID).
			Updates(map[string]any{
				"canonical":    canon,
				"aliases_json": string(suppressedBytes),
				"updated_at":   now,
			}).Error
	}
	return s.db.WithContext(ctx).Table("tenant_glossary_terms").Create(&map[string]any{
		"id":           fmt.Sprintf("disabled-%d-%d", tenantID, idx),
		"tenant_id":    tenantID,
		"canonical":    canon,
		"aliases_json": string(suppressedBytes),
		"updated_at":   now,
	}).Error
}

// Delete 删除一条租户词条：
//   - 若为 builtin-N，写入本租户墓碑记录屏蔽该内置词条（不影响其他租户）；
//   - 若为曾覆盖内置词条的自定义记录，更新为墓碑记录避免删除后内置词条复活；
//   - 若为纯自定义词条，直接物理删除。
func (s *Store) Delete(ctx context.Context, tenantID uint64, id string) error {
	termID := strings.TrimSpace(id)
	if tenantID == 0 || termID == "" {
		return fmt.Errorf("invalid term id")
	}
	if err := s.ensureTable(ctx); err != nil {
		return err
	}
	if strings.HasPrefix(termID, "builtin-") {
		entry, idx, ok := builtinEntryByID(termID)
		if !ok {
			return fmt.Errorf("builtin term not found: %s", termID)
		}
		if err := s.upsertSuppressed(ctx, tenantID, entry.Canonical, idx); err != nil {
			return err
		}
		s.InvalidateCache(tenantID)
		return nil
	}

	var row struct {
		Canonical string `gorm:"column:canonical"`
	}
	_ = s.db.WithContext(ctx).Table("tenant_glossary_terms").
		Select("canonical").
		Where("id = ? AND tenant_id = ?", termID, tenantID).
		Limit(1).Scan(&row).Error
	if row.Canonical != "" && isBuiltinCanonical(row.Canonical) {
		suppressedBytes, _ := json.Marshal([]string{suppressedAliasSentinel})
		if err := s.db.WithContext(ctx).Table("tenant_glossary_terms").
			Where("id = ? AND tenant_id = ?", termID, tenantID).
			Updates(map[string]any{
				"aliases_json": string(suppressedBytes),
				"updated_at":   time.Now().UTC(),
			}).Error; err != nil {
			return err
		}
		s.InvalidateCache(tenantID)
		return nil
	}

	res := s.db.WithContext(ctx).Table("tenant_glossary_terms").
		Where("id = ? AND tenant_id = ?", termID, tenantID).
		Delete(nil)
	if res.Error != nil {
		return res.Error
	}
	s.InvalidateCache(tenantID)
	return nil
}

func normalizeAliases(canonical string, aliases []string) []string {
	canonLower := strings.ToLower(strings.TrimSpace(canonical))
	seen := make(map[string]struct{}, len(aliases))
	out := make([]string, 0, len(aliases))
	for _, raw := range aliases {
		a := strings.TrimSpace(raw)
		if a == "" || a == suppressedAliasSentinel {
			continue
		}
		low := strings.ToLower(a)
		if low == canonLower {
			continue
		}
		if _, ok := seen[low]; ok {
			continue
		}
		seen[low] = struct{}{}
		out = append(out, a)
	}
	return out
}

func joinQueryTokens(query string, tokens []string) string {
	base := strings.TrimSpace(query)
	if len(tokens) == 0 {
		return base
	}
	if base == "" {
		return strings.Join(tokens, " ")
	}
	return base + " " + strings.Join(tokens, " ")
}

// TenantExpander 实现 ContextExpander：按租户加载自定义词典并合并内置词典。
type TenantExpander struct {
	store *Store
}

// NewTenantExpander 创建支持租户上下文的词典扩展器。
func NewTenantExpander(store *Store) *TenantExpander {
	return &TenantExpander{store: store}
}

func (t *TenantExpander) Expand(query string, maxVariants int) []string {
	return Expand(query, maxVariants)
}

func (t *TenantExpander) ExpandContext(ctx context.Context, query string, maxVariants int) []string {
	tid, _ := types.TenantIDFromContext(ctx)
	return ExpandWithEntries(query, t.store.effectiveEntriesCached(ctx, tid), maxVariants)
}

func (t *TenantExpander) InvalidateCache(tenantID uint64) {
	t.store.InvalidateCache(tenantID)
}

func (t *TenantExpander) BoostKeywordsContext(ctx context.Context, query string) string {
	tid, _ := types.TenantIDFromContext(ctx)
	entries := t.store.effectiveEntriesCached(ctx, tid)
	extra := ExtractSynonymTokens(query, entries, 8)
	return joinQueryTokens(query, extra)
}
