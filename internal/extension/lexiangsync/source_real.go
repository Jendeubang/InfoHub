package lexiangsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// Environment variables that select and configure the real source reader.
// They are process-scoped only: no .env reader and no credential is involved.
const (
	EnvSourceMode         = "LEXIANG_SYNC_SOURCE_MODE"
	EnvRealSourceIDs      = "LEXIANG_REAL_SOURCE_IDS"
	EnvRealSourceKBIDs    = "LEXIANG_REAL_SOURCE_KB_IDS"
	EnvRealSourceTenantID = "LEXIANG_REAL_SOURCE_TENANT_ID"

	SourceModeFake = "fake"
	SourceModeReal = "real"

	// knowledgeEnableStatusEnabled is the authoritative enable_status value
	// for a knowledge row that is visible to readers.
	knowledgeEnableStatusEnabled = "enabled"
)

// RealSourceConfig is the fully validated configuration of the real source
// reader. SourceIDs is the explicit document whitelist and KBIDs the explicit
// whole-library whitelist. When AutoBySensitivity is true, any KB with an
// enabled+confirmed sync_mapping row and PUBLIC/INTERNAL sensitivity is
// automatically readable without maintaining static env whitelists.
type RealSourceConfig struct {
	TenantID          uint64
	SourceIDs         map[string]struct{}
	KBIDs             map[string]struct{}
	AutoBySensitivity bool
}

// ParseRealSourceIDs splits a comma-separated whitelist, trims spaces around
// each entry and drops empty segments. The returned set is safe to read
// concurrently; callers must not mutate it.
func ParseRealSourceIDs(raw string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		id := strings.TrimSpace(part)
		if id != "" {
			out[id] = struct{}{}
		}
	}
	return out
}

// SourceModeFromEnv reports the configured source mode, defaulting to fake.
// An unknown value is returned verbatim so NewSourceReaderFromEnv can fail
// fast with a precise error instead of silently downgrading to fake.
func SourceModeFromEnv() string {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv(EnvSourceMode)))
	if mode == "" {
		return SourceModeFake
	}
	return mode
}

// LoadRealSourceConfigFromEnv reads and validates the real-mode settings.
// In default whitelist mode, at least one whitelist (document IDs or KB IDs)
// and the tenant id are mandatory. When LEXIANG_SYNC_AUTO_BY_SENSITIVITY=true,
// eligibility is enforced dynamically by enabled KB mappings + sensitivity gate.
func LoadRealSourceConfigFromEnv() (RealSourceConfig, error) {
	var cfg RealSourceConfig
	cfg.AutoBySensitivity = AutoBySensitivityFromEnv()
	ids := ParseRealSourceIDs(os.Getenv(EnvRealSourceIDs))
	kbIDs := ParseRealSourceIDs(os.Getenv(EnvRealSourceKBIDs))
	if !cfg.AutoBySensitivity && len(ids) == 0 && len(kbIDs) == 0 {
		return cfg, fmt.Errorf("lexiangsync: %s or %s is required in %s mode",
			EnvRealSourceIDs, EnvRealSourceKBIDs, SourceModeReal)
	}
	cfg.SourceIDs = ids
	cfg.KBIDs = kbIDs

	rawTenant := strings.TrimSpace(os.Getenv(EnvRealSourceTenantID))
	if rawTenant == "" {
		if !cfg.AutoBySensitivity {
			return cfg, fmt.Errorf("lexiangsync: %s is required in %s mode", EnvRealSourceTenantID, SourceModeReal)
		}
		return cfg, nil
	}
	tenant, err := strconv.ParseUint(rawTenant, 10, 64)
	if err != nil {
		return RealSourceConfig{}, fmt.Errorf("lexiangsync: %s must be a decimal uint64, got %q", EnvRealSourceTenantID, rawTenant)
	}
	cfg.TenantID = tenant
	return cfg, nil
}

// NewSourceReaderFromEnv builds the SourceReader selected by the process
// environment. Fake mode is behaviourally identical to the original fixture
// reader; real mode needs a *gorm.DB and a complete configuration. A bad mode
// or missing real configuration is an error so the container can fail fast.
func NewSourceReaderFromEnv(db *gorm.DB) (SourceReader, error) {
	mode := SourceModeFromEnv()
	switch mode {
	case SourceModeFake:
		return NewFakeSourceReader(), nil
	case SourceModeReal:
		if db == nil {
			return nil, fmt.Errorf("lexiangsync: *gorm.DB is required in %s source mode", SourceModeReal)
		}
		cfg, err := LoadRealSourceConfigFromEnv()
		if err != nil {
			return nil, err
		}
		return NewRealSourceReader(db, cfg), nil
	default:
		return nil, fmt.Errorf("lexiangsync: invalid %s %q (want %q or %q)", EnvSourceMode, mode, SourceModeFake, SourceModeReal)
	}
}

// RealSourceReader reads real WeKnora knowledge rows through a thin *gorm.DB
// query layer. It deliberately does not depend on any repository package.
type RealSourceReader struct {
	db                *gorm.DB
	tenantID          uint64
	sourceIDs         map[string]struct{}
	kbIDs             map[string]struct{}
	autoBySensitivity bool
	sensitivity       SensitivityChecker
}

var _ SourceReader = (*RealSourceReader)(nil)
var _ KnowledgeLister = (*RealSourceReader)(nil)
var _ SourceTenantProvider = (*RealSourceReader)(nil)
var _ KnowledgeKBLookup = (*RealSourceReader)(nil)

// NewRealSourceReader builds a real reader with an already validated config.
// It is also the seam used by unit tests with an in-memory SQLite database.
func NewRealSourceReader(db *gorm.DB, cfg RealSourceConfig) *RealSourceReader {
	ids := make(map[string]struct{}, len(cfg.SourceIDs))
	for id := range cfg.SourceIDs {
		ids[id] = struct{}{}
	}
	kbs := make(map[string]struct{}, len(cfg.KBIDs))
	for id := range cfg.KBIDs {
		kbs[id] = struct{}{}
	}
	r := &RealSourceReader{
		db:                db,
		tenantID:          cfg.TenantID,
		sourceIDs:         ids,
		kbIDs:             kbs,
		autoBySensitivity: cfg.AutoBySensitivity,
	}
	if cfg.AutoBySensitivity && db != nil {
		r.sensitivity = NewSQLSensitivityChecker(db)
	}
	return r
}

// SetSensitivityChecker allows tests to inject a custom sensitivity policy.
func (r *RealSourceReader) SetSensitivityChecker(c SensitivityChecker) {
	r.sensitivity = c
}

// LookupKnowledgeKB resolves the owning KB and tenant of a knowledge row.
func (r *RealSourceReader) LookupKnowledgeKB(ctx context.Context, tenantID uint64, knowledgeID string) (string, uint64, error) {
	if r.db == nil || strings.TrimSpace(knowledgeID) == "" {
		return "", 0, ErrSourceNotFound
	}
	var row struct {
		KnowledgeBaseID string `gorm:"column:knowledge_base_id"`
		TenantID        uint64 `gorm:"column:tenant_id"`
	}
	q := r.db.WithContext(ctx).Table("knowledges").
		Select("knowledge_base_id, tenant_id").
		Where("id = ? AND deleted_at IS NULL", strings.TrimSpace(knowledgeID))
	effectiveTenant := tenantID
	if effectiveTenant == 0 {
		effectiveTenant = r.tenantID
	}
	if effectiveTenant > 0 {
		q = q.Where("tenant_id = ?", effectiveTenant)
	}
	if err := q.First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", 0, ErrSourceNotFound
		}
		return "", 0, err
	}
	return strings.TrimSpace(row.KnowledgeBaseID), row.TenantID, nil
}

// SourceTenantID implements SourceTenantProvider. It lets a KB trigger use the
// configured real-source tenant when an operator mapping omits tenant_id.
func (r *RealSourceReader) SourceTenantID() uint64 { return r.tenantID }

// validate enforces the source-type and non-empty-id preconditions before any
// database access. Only kb_document is supported by the real source; an
// artifact request is rejected with a reason instead of being served from a
// fixture or silently mapped onto a knowledge row. The whitelist decision is
// deliberately deferred to loadKnowledgeAndVersion, where the row's KB id is
// known and a KB-wide allow can be applied as well as a document-level one.
func (r *RealSourceReader) validate(sType SourceType, sourceID string) error {
	if sType != SourceKBDocument {
		return fmt.Errorf("%w: real source mode only supports %s, got %s", ErrInvalidParam, SourceKBDocument, sType)
	}
	if strings.TrimSpace(sourceID) == "" {
		return fmt.Errorf("%w: empty source_id", ErrInvalidParam)
	}
	return nil
}

// hasEnabledKBMapping reports whether kbID has an enabled & confirmed sync_target_mapping row.
func (r *RealSourceReader) hasEnabledKBMapping(ctx context.Context, kbID string) bool {
	if r.db == nil || strings.TrimSpace(kbID) == "" || !r.db.Migrator().HasTable("sync_target_mapping") {
		return false
	}
	var cnt int64
	err := r.db.WithContext(ctx).Table("sync_target_mapping").
		Where("knowledge_base_id = ? AND enabled = ? AND sync_confirmed = ? AND deleted_at IS NULL",
			strings.TrimSpace(kbID), true, true).
		Count(&cnt).Error
	return err == nil && cnt > 0
}

// allowed applies the static whitelists or (when autoBySensitivity is enabled)
// checks that the document's KB has an enabled & confirmed Lexiang mapping.
func (r *RealSourceReader) allowed(ctx context.Context, knowledge *types.Knowledge) bool {
	if knowledge == nil {
		return false
	}
	if _, ok := r.sourceIDs[knowledge.ID]; ok {
		return true
	}
	if knowledge.KnowledgeBaseID != "" {
		if _, ok := r.kbIDs[knowledge.KnowledgeBaseID]; ok {
			return true
		}
		if r.autoBySensitivity && r.hasEnabledKBMapping(ctx, knowledge.KnowledgeBaseID) {
			return true
		}
	}
	return false
}

// loadKnowledgeAndVersion applies the full visibility filter in one query and
// derives the monotonic version from updated_at. Reading the row once keeps
// LatestVersion and Read consistent even if the source is updated concurrently.
func (r *RealSourceReader) hasColumn(table, column string) bool {
	if r.db == nil {
		return false
	}
	cols, err := r.db.Migrator().ColumnTypes(table)
	if err != nil {
		return false
	}
	for _, col := range cols {
		if strings.EqualFold(col.Name(), column) {
			return true
		}
	}
	return false
}

// maxContentRevision is the authoritative change signal for v2 rows: a
// edit/rollback increments chunks.content_revision even when updated_at does
// not change. Legacy rows (no column or all zeroes) keep the v1 timestamp.
func (r *RealSourceReader) maxContentRevision(ctx context.Context, tenantID uint64, sourceID string) int64 {
	if !r.hasColumn("chunks", "content_revision") {
		return 0
	}
	var revision int64
	err := r.db.WithContext(ctx).Table("chunks").
		Where("tenant_id = ? AND knowledge_id = ? AND deleted_at IS NULL", tenantID, sourceID).
		Select("COALESCE(MAX(content_revision), 0)").Scan(&revision).Error
	if err != nil {
		return 0
	}
	return revision
}

func (r *RealSourceReader) loadKnowledgeAndVersion(ctx context.Context, sType SourceType, sourceID string) (*types.Knowledge, int64, error) {
	if err := r.validate(sType, sourceID); err != nil {
		return nil, 0, err
	}
	if r.db == nil {
		return nil, 0, fmt.Errorf("lexiangsync: nil *gorm.DB in real source mode")
	}
	var knowledge types.Knowledge
	q := r.db.WithContext(ctx).
		Where("id = ? AND deleted_at IS NULL AND parse_status = ? AND enable_status = ?",
			sourceID, types.ParseStatusCompleted, knowledgeEnableStatusEnabled)
	if r.tenantID > 0 {
		q = q.Where("tenant_id = ?", r.tenantID)
	}
	err := q.First(&knowledge).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, fmt.Errorf("%w: knowledge %q (tenant=%d) is missing, deleted, or not completed/enabled",
				ErrSourceNotFound, sourceID, r.tenantID)
		}
		return nil, 0, fmt.Errorf("lexiangsync: query knowledge %q: %w", sourceID, err)
	}
	// Fail-closed allow decision: static whitelist OR enabled+confirmed KB mapping in auto-by-sensitivity mode.
	if !r.allowed(ctx, &knowledge) {
		return nil, 0, fmt.Errorf("%w: knowledge %q (kb=%q) is not in the %s or %s whitelist",
			ErrSourceNotFound, sourceID, knowledge.KnowledgeBaseID, EnvRealSourceIDs, EnvRealSourceKBIDs)
	}
	version := knowledge.UpdatedAt.Unix()
	if revision := r.maxContentRevision(ctx, knowledge.TenantID, sourceID); revision > 0 {
		version = revision
	}
	if version <= 0 {
		return nil, 0, fmt.Errorf("%w: knowledge %q has a non-positive updated_at", ErrSourceNotFound, sourceID)
	}
	return &knowledge, version, nil
}

// LatestVersion implements SourceReader. The version is updated_at.Unix();
// a value <= 0 is a corrupt row and is reported as not found (fail-closed).
func (r *RealSourceReader) LatestVersion(ctx context.Context, sType SourceType, sourceID string) (int64, error) {
	_, version, err := r.loadKnowledgeAndVersion(ctx, sType, sourceID)
	return version, err
}

// ListKnowledgeIDs implements KnowledgeLister. It enumerates only enabled,
// completed, non-deleted rows of one knowledge base in one tenant, ordered by
// created_at then id so an entire-library trigger is deterministic. A KB
// outside the KB whitelist is refused up front: it cannot be expanded into
// jobs that real reads would deny anyway.
func (r *RealSourceReader) ListKnowledgeIDs(ctx context.Context, tenantID uint64, kbID string) ([]string, error) {
	if tenantID == 0 || strings.TrimSpace(kbID) == "" {
		return nil, fmt.Errorf("%w: kb listing requires tenant_id and kb_id", ErrInvalidParam)
	}
	if r.tenantID > 0 && tenantID != r.tenantID {
		return nil, fmt.Errorf("%w: kb listing tenant=%d does not match real source tenant=%d",
			ErrInvalidParam, tenantID, r.tenantID)
	}
	_, inKBWhitelist := r.kbIDs[kbID]
	if !inKBWhitelist {
		if !r.autoBySensitivity || !r.hasEnabledKBMapping(ctx, kbID) {
			return nil, fmt.Errorf("%w: kb %q is not in the %s whitelist", ErrSourceNotFound, kbID, EnvRealSourceKBIDs)
		}
	}
	if r.autoBySensitivity && r.sensitivity != nil {
		_, allowed, reason, err := r.sensitivity.CheckKB(ctx, kbID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrComplianceDenied, err)
		}
		if !allowed {
			return nil, fmt.Errorf("%w: %s", ErrComplianceDenied, reason)
		}
	}
	if r.db == nil {
		return nil, fmt.Errorf("lexiangsync: nil *gorm.DB in real source mode")
	}
	type idRow struct {
		ID string `gorm:"column:id"`
	}
	var rows []idRow
	err := r.db.WithContext(ctx).Table("knowledges").
		Where("tenant_id = ? AND knowledge_base_id = ? AND deleted_at IS NULL AND enable_status = ? AND parse_status = ?",
			tenantID, kbID, knowledgeEnableStatusEnabled, types.ParseStatusCompleted).
		Order("created_at ASC, id ASC").
		Select("id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("lexiangsync: list knowledge ids for kb %q: %w", kbID, err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if id := strings.TrimSpace(row.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// loadBody concatenates enabled, non-deleted text chunks in document order.
// source_content is the immutable parser output and wins over the editable
// content whenever it is non-empty. Summary chunks are excluded by the
// chunk_type filter.
func (r *RealSourceReader) loadBody(ctx context.Context, tenantID uint64, sourceID string) (string, error) {
	var chunks []types.Chunk
	err := r.db.WithContext(ctx).
		Where("tenant_id = ? AND knowledge_id = ? AND deleted_at IS NULL AND is_enabled = ? AND chunk_type = ?",
			tenantID, sourceID, true, types.ChunkTypeText).
		Order("chunk_index ASC").
		Find(&chunks).Error
	if err != nil {
		return "", fmt.Errorf("lexiangsync: query chunks for %q: %w", sourceID, err)
	}
	parts := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		text := chunk.SourceContent
		if strings.TrimSpace(text) == "" {
			text = chunk.Content
		}
		if text == "" {
			continue
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n\n"), nil
}

// loadSections reads the already-generated summary/FAQ chunks and attachment
// metadata. It never calls a model: the sync chain is a pure搬运 of existing
// WeKnora artifacts. Legacy schemas simply yield empty sections (v1 path).
func (r *RealSourceReader) loadSections(ctx context.Context, knowledge *types.Knowledge) (string, []FAQItem, []AttachmentRef, int) {
	if knowledge == nil {
		return "", nil, nil, 0
	}
	type sectionRow struct {
		ChunkType string `gorm:"column:chunk_type"`
		Content   string `gorm:"column:content"`
		Source    string `gorm:"column:source_content"`
		Revision  int    `gorm:"column:content_revision"`
	}
	var rows []sectionRow
	query := r.db.WithContext(ctx).Table("chunks").
		Where("tenant_id = ? AND knowledge_id = ? AND deleted_at IS NULL AND is_enabled = ? AND chunk_type IN ?",
			knowledge.TenantID, knowledge.ID, true, []string{types.ChunkTypeSummary, types.ChunkTypeFAQ}).
		Order("chunk_index ASC")
	if r.hasColumn("chunks", "content_revision") {
		query = query.Select("chunk_type, content, source_content, content_revision")
	} else {
		query = query.Select("chunk_type, content, source_content")
	}
	if err := query.Find(&rows).Error; err != nil {
		return "", nil, nil, 0
	}
	summaryParts := make([]string, 0, len(rows))
	faqParts := make([]string, 0, len(rows))
	maxRevision := 0
	for _, row := range rows {
		if row.Revision > maxRevision {
			maxRevision = row.Revision
		}
		text := row.Content
		if strings.TrimSpace(row.Source) != "" {
			text = row.Source
		}
		switch row.ChunkType {
		case types.ChunkTypeSummary:
			if strings.TrimSpace(text) != "" {
				summaryParts = append(summaryParts, text)
			}
		case types.ChunkTypeFAQ:
			faqParts = append(faqParts, text)
		}
	}
	refs := make([]AttachmentRef, 0, 1)
	if knowledge.FilePath != "" && knowledge.FileName != "" {
		ext := strings.ToLower(filepath.Ext(knowledge.FileName))
		if allowedAttachmentExt[ext] {
			refs = append(refs, AttachmentRef{
				Name: knowledge.FileName, Ext: ext, SizeBytes: knowledge.FileSize,
				SourceRef: knowledge.FilePath,
			})
		}
	}
	return strings.Join(summaryParts, "\n\n"), ParseFAQs(faqParts), refs, maxRevision
}

// classificationFromKnowledge reads the configured classification value from
// user-authored custom metadata. An absent or malformed value is RESTRICTED
// and never silently treated as public.
func classificationFromKnowledge(knowledge *types.Knowledge, path string) string {
	val, _ := classificationFromKnowledgeExplicit(knowledge, path)
	return val
}

// classificationFromKnowledgeExplicit distinguishes between:
//   - explicit=false: custom_metadata is empty or has no classification key (e.g. Postgres jsonb default "{}")
//   - explicit=true: custom_metadata explicitly declares classification (or is malformed JSON, which fails closed)
func classificationFromKnowledgeExplicit(knowledge *types.Knowledge, path string) (string, bool) {
	if knowledge == nil || len(knowledge.CustomMetadata) == 0 {
		return "", false
	}
	var meta map[string]any
	if json.Unmarshal([]byte(knowledge.CustomMetadata), &meta) != nil {
		return ClassificationRestricted, true
	}
	configured := strings.TrimSpace(path)
	if configured == "" {
		configured = ClassificationPathDefault
	}
	parts := strings.Split(configured, ".")
	// knowledge.custom_metadata already IS the custom_metadata object. The
	// public default path is written from the payload/Metadata perspective,
	// so first try it without that leading segment, then fall back to the
	// literal path for nested/exported payload shapes.
	candidates := [][]string{parts}
	if len(parts) > 1 && parts[0] == "custom_metadata" {
		candidates = [][]string{parts[1:], parts}
	}
	for _, candidate := range candidates {
		var raw any = meta
		found := true
		for _, part := range candidate {
			next, ok := lookupPathValue(raw, part)
			if !ok {
				found = false
				break
			}
			raw = next
		}
		if !found {
			continue
		}
		return classificationValue(raw), true
	}
	return ClassificationRestricted, false
}

// containsControlledMarker checks the deny markers case-insensitively. The
// same marker set is used by the readback gate so a controlled document can
// never be relabelled as public by this reader.
func containsControlledMarker(text string) bool {
	upper := strings.ToUpper(text)
	for _, marker := range readbackDenyMarkers {
		if strings.Contains(upper, strings.ToUpper(marker)) {
			return true
		}
	}
	return false
}

// Read implements SourceReader. version <= 0 resolves to the latest version;
// a positive version must equal the latest one because the real reader does
// not keep historical snapshots and must never fabricate an old version.
func (r *RealSourceReader) Read(ctx context.Context, sType SourceType, sourceID string, version int64) (*SourceRecord, error) {
	knowledge, latest, err := r.loadKnowledgeAndVersion(ctx, sType, sourceID)
	if err != nil {
		return nil, err
	}
	if version > 0 && version != latest {
		return nil, fmt.Errorf("%w: version %d is not the latest %d for %q (historical versions are unavailable)",
			ErrSourceNotFound, version, latest, sourceID)
	}
	effectiveTenantID := knowledge.TenantID
	if effectiveTenantID == 0 {
		effectiveTenantID = r.tenantID
	}
	body, err := r.loadBody(ctx, effectiveTenantID, sourceID)
	if err != nil {
		return nil, err
	}
	title := knowledge.Title
	if strings.TrimSpace(title) == "" {
		title = knowledge.FileName
	}
	controlled := containsControlledMarker(title) || containsControlledMarker(body)
	label := ComplianceLabelPublic
	if controlled {
		label = "controlled"
	}
	summary, faqs, refs, revision := r.loadSections(ctx, knowledge)
	classification, explicitClassification := classificationFromKnowledgeExplicit(knowledge, ClassificationPathDefault)
	var sensitivityLevel types.SensitivityLevel
	var sensitivityDenyReason string
	if r.autoBySensitivity && r.sensitivity != nil {
		lv, allowed, reason, sErr := r.sensitivity.CheckDocument(ctx, knowledge.KnowledgeBaseID, knowledge.ID)
		sensitivityLevel = lv
		if sErr != nil || !allowed {
			controlled = true
			label = "controlled"
			classification = ClassificationRestricted
			sensitivityDenyReason = reason
			if sensitivityDenyReason == "" && sErr != nil {
				sensitivityDenyReason = sErr.Error()
			}
		} else if !controlled && !explicitClassification {
			// 在“按密级自动分流”模式下，经密级门禁确认属于 PUBLIC/INTERNAL 且不含受控词的普通文档
			// （即使 PostgreSQL custom_metadata 默认值为 "{}"），自动推导为 PUBLIC；
			// 若 custom_metadata 显式标注了非 PUBLIC 分类（或 JSON 畸形），仍保持显式拦截。
			classification = ClassificationPublic
		}
	}
	if controlled {
		classification = ClassificationRestricted
	}
	record := &SourceRecord{
		SourceType: sType,
		SourceID:   sourceID,
		Version:    latest,
		Title:      title,
		Body:       body,
		UpdatedAt:  knowledge.UpdatedAt,
		Controlled: controlled,
		Metadata: map[string]any{
			ControlLabelKey:     label,
			"source_ref":        fmt.Sprintf("weknora://%d/knowledges/%s", effectiveTenantID, sourceID),
			"knowledge_base_id": knowledge.KnowledgeBaseID,
			"file_type":         knowledge.FileType,
		},
	}
	if sensitivityLevel != "" {
		record.Metadata["sensitivity_level"] = string(sensitivityLevel)
	}
	if sensitivityDenyReason != "" {
		record.Metadata["sensitivity_deny_reason"] = sensitivityDenyReason
	}
	// Only emit v2 fields when the row carries classification (either explicit
	// custom_metadata or derived in auto-by-sensitivity mode).
	if classification != "" {
		record.TenantID = effectiveTenantID
		record.KBID = knowledge.KnowledgeBaseID
		record.Summary = summary
		record.FAQs = faqs
		record.AttachmentRefs = refs
		record.ContentRevision = revision
		record.Classification = classification
		record.Metadata["custom_metadata"] = map[string]any{
			"classification": classification,
		}
	}
	return record, nil
}
