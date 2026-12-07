package lexiangsync

import (
	"context"
	"errors"
	"fmt"
	"os"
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
	EnvRealSourceTenantID = "LEXIANG_REAL_SOURCE_TENANT_ID"

	SourceModeFake = "fake"
	SourceModeReal = "real"

	// knowledgeEnableStatusEnabled is the authoritative enable_status value
	// for a knowledge row that is visible to readers.
	knowledgeEnableStatusEnabled = "enabled"
)

// RealSourceConfig is the fully validated configuration of the real source
// reader. SourceIDs is the explicit operator whitelist: an ID outside it is
// never queried, regardless of what the database contains.
type RealSourceConfig struct {
	TenantID  uint64
	SourceIDs map[string]struct{}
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
// Both the whitelist and the tenant id are mandatory: there is no default
// tenant and no "read everything" fallback.
func LoadRealSourceConfigFromEnv() (RealSourceConfig, error) {
	var cfg RealSourceConfig
	ids := ParseRealSourceIDs(os.Getenv(EnvRealSourceIDs))
	if len(ids) == 0 {
		return cfg, fmt.Errorf("lexiangsync: %s is required in %s mode", EnvRealSourceIDs, SourceModeReal)
	}
	cfg.SourceIDs = ids

	rawTenant := strings.TrimSpace(os.Getenv(EnvRealSourceTenantID))
	if rawTenant == "" {
		return cfg, fmt.Errorf("lexiangsync: %s is required in %s mode", EnvRealSourceTenantID, SourceModeReal)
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
	db        *gorm.DB
	tenantID  uint64
	sourceIDs map[string]struct{}
}

var _ SourceReader = (*RealSourceReader)(nil)

// NewRealSourceReader builds a real reader with an already validated config.
// It is also the seam used by unit tests with an in-memory SQLite database.
func NewRealSourceReader(db *gorm.DB, cfg RealSourceConfig) *RealSourceReader {
	ids := make(map[string]struct{}, len(cfg.SourceIDs))
	for id := range cfg.SourceIDs {
		ids[id] = struct{}{}
	}
	return &RealSourceReader{db: db, tenantID: cfg.TenantID, sourceIDs: ids}
}

// validate enforces the source-type and whitelist preconditions before any
// database access. Only kb_document is supported by the real source; an
// artifact request is rejected with a reason instead of being served from a
// fixture or silently mapped onto a knowledge row.
func (r *RealSourceReader) validate(sType SourceType, sourceID string) error {
	if sType != SourceKBDocument {
		return fmt.Errorf("%w: real source mode only supports %s, got %s", ErrInvalidParam, SourceKBDocument, sType)
	}
	if strings.TrimSpace(sourceID) == "" {
		return fmt.Errorf("%w: empty source_id", ErrInvalidParam)
	}
	if _, ok := r.sourceIDs[sourceID]; !ok {
		return fmt.Errorf("%w: source_id %q is not in the %s whitelist", ErrSourceNotFound, sourceID, EnvRealSourceIDs)
	}
	return nil
}

// loadKnowledgeAndVersion applies the full visibility filter in one query and
// derives the monotonic version from updated_at. Reading the row once keeps
// LatestVersion and Read consistent even if the source is updated concurrently.
func (r *RealSourceReader) loadKnowledgeAndVersion(ctx context.Context, sType SourceType, sourceID string) (*types.Knowledge, int64, error) {
	if err := r.validate(sType, sourceID); err != nil {
		return nil, 0, err
	}
	if r.db == nil {
		return nil, 0, fmt.Errorf("lexiangsync: nil *gorm.DB in real source mode")
	}
	var knowledge types.Knowledge
	err := r.db.WithContext(ctx).
		Where("tenant_id = ? AND id = ? AND deleted_at IS NULL AND parse_status = ? AND enable_status = ?",
			r.tenantID, sourceID, types.ParseStatusCompleted, knowledgeEnableStatusEnabled).
		First(&knowledge).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, fmt.Errorf("%w: knowledge %q (tenant=%d) is missing, deleted, or not completed/enabled",
				ErrSourceNotFound, sourceID, r.tenantID)
		}
		return nil, 0, fmt.Errorf("lexiangsync: query knowledge %q: %w", sourceID, err)
	}
	version := knowledge.UpdatedAt.Unix()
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

// loadBody concatenates enabled, non-deleted text chunks in document order.
// source_content is the immutable parser output and wins over the editable
// content whenever it is non-empty. Summary chunks are excluded by the
// chunk_type filter.
func (r *RealSourceReader) loadBody(ctx context.Context, sourceID string) (string, error) {
	var chunks []types.Chunk
	err := r.db.WithContext(ctx).
		Where("tenant_id = ? AND knowledge_id = ? AND deleted_at IS NULL AND is_enabled = ? AND chunk_type = ?",
			r.tenantID, sourceID, true, types.ChunkTypeText).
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
	body, err := r.loadBody(ctx, sourceID)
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
	return &SourceRecord{
		SourceType: sType,
		SourceID:   sourceID,
		Version:    latest,
		Title:      title,
		Body:       body,
		UpdatedAt:  knowledge.UpdatedAt,
		Controlled: controlled,
		Metadata: map[string]any{
			ControlLabelKey:     label,
			"source_ref":        fmt.Sprintf("weknora://%d/knowledges/%s", r.tenantID, sourceID),
			"knowledge_base_id": knowledge.KnowledgeBaseID,
			"file_type":         knowledge.FileType,
		},
	}, nil
}
