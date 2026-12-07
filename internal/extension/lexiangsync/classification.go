package lexiangsync

import (
	"context"
	"encoding/json"
	"strings"
)

// DefaultClassificationGate is deterministic and fail-closed. Only an
// explicit PUBLIC at the configured path yields PUBLIC; a missing path, a
// malformed container, a wrong type or any other value yields RESTRICTED.
type DefaultClassificationGate struct{}

// NewClassificationGate creates the default gate.
func NewClassificationGate() *DefaultClassificationGate { return &DefaultClassificationGate{} }

var _ ClassificationGate = (*DefaultClassificationGate)(nil)

// Resolve implements ClassificationGate. declared is the reader's convenience
// field; when both declared and configured-path values exist they must agree,
// otherwise the row is RESTRICTED.
func (g *DefaultClassificationGate) Resolve(_ context.Context, path string, meta map[string]any, declared string) (string, error) {
	if strings.TrimSpace(path) == "" {
		path = ClassificationPathDefault
	}
	parts := strings.Split(path, ".")
	var raw any = map[string]any(meta)
	for _, part := range parts {
		if part == "" {
			return ClassificationRestricted, nil
		}
		next, ok := lookupPathValue(raw, part)
		if !ok {
			return ClassificationRestricted, nil
		}
		raw = next
	}
	fromPath := classificationValue(raw)
	if strings.TrimSpace(declared) == "" {
		return fromPath, nil
	}
	fromDeclared := classificationValue(declared)
	if fromPath != ClassificationPublic || fromDeclared != ClassificationPublic {
		return ClassificationRestricted, nil
	}
	return ClassificationPublic, nil
}

func classificationValue(value any) string {
	switch v := value.(type) {
	case string:
		if strings.EqualFold(strings.TrimSpace(v), ClassificationPublic) {
			return ClassificationPublic
		}
	case json.RawMessage:
		var s string
		if json.Unmarshal(v, &s) == nil {
			return classificationValue(s)
		}
	case []byte:
		var s string
		if json.Unmarshal(v, &s) == nil {
			return classificationValue(s)
		}
	}
	return ClassificationRestricted
}

// lookupPathValue accepts the container shapes produced by encoding/json and
// by types.JSON/JSONMap, and unwraps a raw JSON object on demand.
func lookupPathValue(container any, key string) (any, bool) {
	if raw, ok := container.([]byte); ok {
		var obj map[string]any
		if json.Unmarshal(raw, &obj) != nil {
			return nil, false
		}
		container = obj
	}
	if raw, ok := container.(json.RawMessage); ok {
		var obj map[string]any
		if json.Unmarshal(raw, &obj) != nil {
			return nil, false
		}
		container = obj
	}
	switch c := container.(type) {
	case map[string]any:
		v, ok := c[key]
		return v, ok
	case map[string]string:
		v, ok := c[key]
		return v, ok
	default:
		return nil, false
	}
}
