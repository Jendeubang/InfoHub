package retrieval

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// imageQueryStub 模拟上游的 knowledgeBaseService：
// 实现了接口，另外还有一个「接口外」的图片向量化方法。
type imageQueryStub struct {
	interfaces.KnowledgeBaseService
	called bool
	vec    []float32
	err    error
}

func (s *imageQueryStub) GetQueryImageEmbedding(
	_ context.Context, _ string, _ []byte,
) ([]float32, error) {
	s.called = true
	return s.vec, s.err
}

// textOnlyStub 只实现接口，没有图片方法。
type textOnlyStub struct {
	interfaces.KnowledgeBaseService
}

func TestGuardForwardsImageQueryEmbedding(t *testing.T) {
	inner := &imageQueryStub{vec: []float32{1, 2, 3}}
	g := &GuardService{KnowledgeBaseService: inner}

	got, err := g.GetQueryImageEmbedding(context.Background(), "kb-1", []byte("img"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !inner.called {
		t.Fatal("inner service was not called")
	}
	if len(got) != 3 || got[0] != 1 {
		t.Fatalf("unexpected vector: %v", got)
	}
}

func TestGuardImageQueryUnsupported(t *testing.T) {
	g := &GuardService{KnowledgeBaseService: &textOnlyStub{}}

	_, err := g.GetQueryImageEmbedding(context.Background(), "kb-1", []byte("img"))
	if err == nil {
		t.Fatal("expected error for unsupported inner service")
	}
	if !errors.Is(err, errImageQueryUnsupported) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGuardImageQueryPropagatesInnerError(t *testing.T) {
	inner := &imageQueryStub{err: errors.New("model unavailable")}
	g := &GuardService{KnowledgeBaseService: inner}

	_, err := g.GetQueryImageEmbedding(context.Background(), "kb-1", []byte("img"))
	if err == nil || err.Error() != "model unavailable" {
		t.Fatalf("expected inner error to propagate, got %v", err)
	}
}
