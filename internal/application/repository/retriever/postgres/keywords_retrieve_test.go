package postgres

import (
	"context"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestSanitizeParadeDBQuery(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "preserves document codes numbers dates and plus",
			in:   "WI-QA-012 A959 151 2026-12-23 30+",
			want: "WI-QA-012 A959 151 2026-12-23 30+",
		},
		{
			name: "strips paradedb operators and unbalanced quotes parens",
			in:   "foo ||| bar &&& baz @@@ (test \"unclosed [x]",
			want: "foo bar baz test unclosed x",
		},
		{
			name: "strips control characters",
			in:   "hello\x00\n\t\rworld",
			want: "hello world",
		},
		{
			name: "returns empty when only operators or punctuation",
			in:   "||| &&& @@@ \"\" () []",
			want: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeParadeDBQuery(tc.in); got != tc.want {
				t.Fatalf("sanitizeParadeDBQuery(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestBuildKeywordsRetrieveQuery_IsolatesBM25Subquery(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DryRun: true})
	if err != nil {
		t.Fatalf("open dry-run db: %v", err)
	}
	repo := &pgRepository{db: db}
	var out []pgVectorWithScore
	stmt := repo.buildKeywordsRetrieveQuery(context.Background(), "paradedb.score", "WI-QA-012 报销", types.RetrieveParams{
		Query:                         "WI-QA-012 报销",
		KnowledgeBaseIDs:              []string{"kb-1", "kb-2"},
		KnowledgeIDs:                  []string{"doc-1", "doc-2"},
		TagIDs:                        []string{"tag-1", "tag-2"},
		ExcludeGeneratedQuestionKBIDs: []string{"kb-1"},
		TopK:                          20,
	}).Find(&out).Statement

	sqlText := strings.ReplaceAll(strings.ReplaceAll(stmt.SQL.String(), "`", ""), "\"", "")
	// Inner subquery must hold content ||| ? and BM25-indexed filters.
	if !strings.Contains(sqlText, "AS bm25_candidates") {
		t.Fatalf("expected two-stage subquery alias bm25_candidates, got SQL: %s", sqlText)
	}
	innerIdx := strings.Index(sqlText, "FROM (")
	outerIdx := strings.Index(sqlText, ") AS bm25_candidates")
	if innerIdx < 0 || outerIdx <= innerIdx {
		t.Fatalf("unexpected subquery boundaries in SQL: %s", sqlText)
	}
	innerSQL := sqlText[innerIdx:outerIdx]
	outerSQL := sqlText[outerIdx:]

	if !strings.Contains(innerSQL, "content ||| ?") {
		t.Fatalf("expected inner subquery to contain content ||| ?, got: %s", innerSQL)
	}
	if !strings.Contains(innerSQL, "knowledge_base_id IN") || !strings.Contains(innerSQL, "knowledge_id IN") {
		t.Fatalf("expected inner subquery to keep indexed filters, got: %s", innerSQL)
	}
	if strings.Contains(innerSQL, "is_enabled IS NULL") || strings.Contains(innerSQL, "tag_id IN") {
		t.Fatalf("expected non-indexed filters moved out of inner subquery, got: %s", innerSQL)
	}
	if !strings.Contains(outerSQL, "(is_enabled IS NULL OR is_enabled = ?)") {
		t.Fatalf("expected outer query to filter is_enabled, got: %s", outerSQL)
	}
	if !strings.Contains(outerSQL, "tag_id IN") {
		t.Fatalf("expected outer query to filter tag_id, got: %s", outerSQL)
	}
	if !strings.Contains(outerSQL, "NOT (knowledge_base_id IN") {
		t.Fatalf("expected outer query to exclude generated questions, got: %s", outerSQL)
	}
	if !strings.Contains(innerSQL, "LIMIT 100") {
		t.Fatalf("expected inner candidate limit floor of 100 for topK=20, got: %s", innerSQL)
	}
	if !strings.Contains(outerSQL, "LIMIT 20") {
		t.Fatalf("expected outer limit 20, got: %s", outerSQL)
	}
}

func TestKeywordsRetrieve_EmptySanitizedQueryShortCircuits(t *testing.T) {
	repo := &pgRepository{}
	res, err := repo.KeywordsRetrieve(context.Background(), types.RetrieveParams{
		Query: "||| &&& \"\"",
		TopK:  10,
	})
	if err != nil || res != nil {
		t.Fatalf("expected (nil, nil) for empty sanitized query, got (%v, %v)", res, err)
	}
}
