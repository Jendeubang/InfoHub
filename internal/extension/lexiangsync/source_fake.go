package lexiangsync

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// fakeVersion is one version of an in-repo, non-production fixture. All
// bodies are [QA-TEST] samples; no real controlled document is embedded.
type fakeVersion struct {
	Title     string
	Body      string
	UpdatedAt time.Time
}

type fakeFixture struct {
	SourceType SourceType
	SourceID   string
	Controlled bool
	Latest     int64
	Versions   map[int64]fakeVersion
}

type fixtureKey struct {
	sType    SourceType
	sourceID string
}

// FakeSourceReader is an in-memory source. It never queries knowledges or
// message_artifacts; all content comes from the fixtures below.
type FakeSourceReader struct {
	fixtures      map[fixtureKey]*fakeFixture
	reads         int
	latestQueries int
}

// NewFakeSourceReader builds the fixture-backed reader.
func NewFakeSourceReader() *FakeSourceReader {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	v := func(day int) time.Time { return base.AddDate(0, day-1, 0) }
	fixtures := []*fakeFixture{
		{
			SourceType: SourceKBDocument,
			SourceID:   "doc-public-001",
			Latest:     3,
			Versions: map[int64]fakeVersion{
				1: {"[QA-TEST] Public Document", "[QA-TEST] Alpha content for sync smoke test.", v(1)},
				// Same semantic content as v1 with a different timestamp: the
				// normalized hash must be identical.
				2: {"[QA-TEST] Public Document", "[QA-TEST] Alpha content for sync smoke test.", v(2)},
				3: {"[QA-TEST] Public Document", "[QA-TEST] Alpha content for sync smoke test.\nSecond section added.", v(3)},
			},
		},
		{
			SourceType: SourceArtifact,
			SourceID:   "artifact-public-001",
			Latest:     1,
			Versions: map[int64]fakeVersion{
				1: {"[QA-TEST] Public Artifact", "[QA-TEST] Q: How to sync?\nA: Only non-controlled fixtures are synced.", v(1)},
			},
		},
		// Same source_id under a different source_type: the mapping key is
		// (source_type, source_id), so these must never share a target entry.
		{
			SourceType: SourceKBDocument,
			SourceID:   "shared-id-001",
			Latest:     1,
			Versions: map[int64]fakeVersion{
				1: {"[QA-TEST] Shared ID Document", "[QA-TEST] Document side of the shared id.", v(1)},
			},
		},
		{
			SourceType: SourceArtifact,
			SourceID:   "shared-id-001",
			Latest:     1,
			Versions: map[int64]fakeVersion{
				1: {"[QA-TEST] Shared ID Artifact", "[QA-TEST] Artifact side of the shared id.", v(1)},
			},
		},
		{
			SourceType: SourceKBDocument,
			SourceID:   "controlled-doc-001",
			Controlled: true,
			Latest:     1,
			Versions: map[int64]fakeVersion{
				1: {"[QA-TEST] Controlled Document", "[QA-TEST] controlled fixture - must never be written", v(1)},
			},
		},
		{
			SourceType: SourceArtifact,
			SourceID:   "controlled-artifact-001",
			Controlled: true,
			Latest:     1,
			Versions: map[int64]fakeVersion{
				1: {"[QA-TEST] Controlled Artifact", "[QA-TEST] controlled fixture - must never be written", v(1)},
			},
		},
	}
	m := make(map[fixtureKey]*fakeFixture, len(fixtures))
	for _, f := range fixtures {
		m[fixtureKey{f.SourceType, f.SourceID}] = f
	}
	return &FakeSourceReader{fixtures: m}
}

// ReaderCounts records how many reads were served (useful in assertions).
type ReaderCounts struct {
	Reads         int
	LatestQueries int
}

// Counts is a snapshot of reader usage.
func (r *FakeSourceReader) Counts() ReaderCounts {
	return ReaderCounts{Reads: r.reads, LatestQueries: r.latestQueries}
}

// resolve returns a fixture or a fail-closed synthetic controlled fixture for
// any source_id carrying the "controlled-" prefix.
func (r *FakeSourceReader) resolve(sType SourceType, sourceID string) (*fakeFixture, error) {
	if err := ValidateSourceType(sType); err != nil {
		return nil, err
	}
	if sourceID == "" {
		return nil, fmt.Errorf("%w: empty source_id", ErrInvalidParam)
	}
	if f, ok := r.fixtures[fixtureKey{sType, sourceID}]; ok {
		return f, nil
	}
	if strings.HasPrefix(sourceID, "controlled-") {
		return &fakeFixture{
			SourceType: sType,
			SourceID:   sourceID,
			Controlled: true,
			Latest:     1,
			Versions: map[int64]fakeVersion{
				1: {"[QA-TEST] Controlled Fallback", "[QA-TEST] controlled fixture - must never be written",
					time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
			},
		}, nil
	}
	return nil, fmt.Errorf("%w: %s/%s", ErrSourceNotFound, sType, sourceID)
}

func toRecord(f *fakeFixture, version int64) *SourceRecord {
	content := f.Versions[version]
	control := ComplianceLabelPublic
	if f.Controlled {
		control = "controlled"
	}
	return &SourceRecord{
		SourceType: f.SourceType,
		SourceID:   f.SourceID,
		Version:    version,
		Title:      content.Title,
		Body:       content.Body,
		UpdatedAt:  content.UpdatedAt,
		Controlled: f.Controlled,
		Classification: func() string {
			if f.Controlled {
				return ClassificationRestricted
			}
			return ClassificationPublic
		}(),
		Metadata: map[string]any{
			ControlLabelKey: control,
			"custom_metadata": map[string]any{
				"classification": func() string {
					if f.Controlled {
						return ClassificationRestricted
					}
					return ClassificationPublic
				}(),
			},
			// Deliberately unstable across calls: it must not affect the hash.
			"trace_id":   fmt.Sprintf("fake-trace-%d", version),
			"source_ref": "fixture://" + string(f.SourceType) + "/" + f.SourceID,
		},
	}
}

// Read implements SourceReader. version <= 0 resolves to the fixture's latest.
func (r *FakeSourceReader) Read(_ context.Context, sType SourceType, sourceID string, version int64) (*SourceRecord, error) {
	f, err := r.resolve(sType, sourceID)
	if err != nil {
		return nil, err
	}
	r.reads++
	if version <= 0 {
		version = f.Latest
	}
	if version > f.Latest {
		return nil, fmt.Errorf("%w: version %d > latest %d for %s/%s", ErrSourceNotFound, version, f.Latest, sType, sourceID)
	}
	if _, ok := f.Versions[version]; !ok {
		version = f.Latest
	}
	return toRecord(f, version), nil
}

// LatestVersion implements SourceReader.
func (r *FakeSourceReader) LatestVersion(_ context.Context, sType SourceType, sourceID string) (int64, error) {
	f, err := r.resolve(sType, sourceID)
	if err != nil {
		return 0, err
	}
	r.latestQueries++
	return f.Latest, nil
}
