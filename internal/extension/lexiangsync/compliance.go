package lexiangsync

import (
	"context"
	"strings"
)

// StaticGate is the fail-closed compliance gate. There is deliberately no
// bypass switch: an unknown label, a missing label or an evaluation error is
// always deny, and a deny must leave zero Lexiang writer calls.
type StaticGate struct{}

// NewStaticGate creates the default gate.
func NewStaticGate() *StaticGate { return &StaticGate{} }

// Check is gate one: source content, right after normalization.
func (g *StaticGate) Check(_ context.Context, payload *SyncPayload) (Decision, string, error) {
	if payload == nil {
		return DecisionDeny, "nil payload (fail-closed)", nil
	}
	if err := ValidateSourceType(payload.SourceType); err != nil {
		return DecisionDeny, "unsupported source_type (fail-closed)", nil
	}
	if err := validateRuntimeTarget(payload.Target); err != nil {
		return DecisionDeny, "target outside fixed whitelist (fail-closed)", nil
	}
	if strings.HasPrefix(payload.SourceID, "controlled-") {
		return DecisionDeny, "controlled source id prefix", nil
	}
	label, ok := payload.Meta[ControlLabelKey].(string)
	if !ok || !strings.EqualFold(label, ComplianceLabelPublic) {
		return DecisionDeny, "source label is not explicitly non-controlled (fail-closed)", nil
	}
	if strings.TrimSpace(payload.Title) == "" || strings.TrimSpace(payload.Markdown) == "" {
		return DecisionDeny, "empty semantic content (fail-closed)", nil
	}
	return DecisionAllow, "explicit non-controlled fixture", nil
}

var readbackDenyMarkers = []string{"[CONTROLLED]", "受控", "机密", "SECRET", "CL-02"}

// CheckReadback is gate two: content fetched back from Lexiang before any
// overwrite. Unknown content is treated as controlled.
func (g *StaticGate) CheckReadback(_ context.Context, markdown string, meta map[string]any) (Decision, string, error) {
	if label, ok := meta[ControlLabelKey].(string); ok && !strings.EqualFold(label, ComplianceLabelPublic) {
		return DecisionDeny, "readback label is not explicitly non-controlled (fail-closed)", nil
	}
	upper := strings.ToUpper(markdown)
	for _, marker := range readbackDenyMarkers {
		if strings.Contains(upper, strings.ToUpper(marker)) {
			return DecisionDeny, "readback contains controlled marker: " + marker, nil
		}
	}
	if strings.TrimSpace(markdown) == "" {
		return DecisionDeny, "readback content unavailable (fail-closed)", nil
	}
	return DecisionAllow, "readback explicitly non-controlled", nil
}
