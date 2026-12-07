package lexiangsync

import (
	"context"
	"testing"
)

func TestClassificationGateFailClosed(t *testing.T) {
	gate := NewClassificationGate()
	ctx := context.Background()
	cases := []struct {
		name     string
		path     string
		meta     map[string]any
		declared string
		want     string
	}{
		{"missing path", ClassificationPathDefault, map[string]any{}, "", ClassificationRestricted},
		{"explicit public", ClassificationPathDefault,
			map[string]any{"custom_metadata": map[string]any{"classification": "PUBLIC"}}, "", ClassificationPublic},
		{"lowercase public", ClassificationPathDefault,
			map[string]any{"custom_metadata": map[string]any{"classification": "public"}}, "", ClassificationPublic},
		{"internal value", ClassificationPathDefault,
			map[string]any{"custom_metadata": map[string]any{"classification": "INTERNAL"}}, "", ClassificationRestricted},
		{"malformed container", ClassificationPathDefault,
			map[string]any{"custom_metadata": "not-an-object"}, "", ClassificationRestricted},
		{"declared mismatch", ClassificationPathDefault,
			map[string]any{"custom_metadata": map[string]any{"classification": "PUBLIC"}},
			ClassificationRestricted, ClassificationRestricted},
		{"declared fallback", ClassificationPathDefault,
			map[string]any{}, ClassificationPublic, ClassificationRestricted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := gate.Resolve(ctx, tc.path, tc.meta, tc.declared)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("classification = %s want %s", got, tc.want)
			}
		})
	}
}
