package chatcapture

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config keeps the operator-controlled boundary of the extension. The KB ID is
// pinned to the KB created for this project; an env override is allowed only
// for a deliberate re-binding and never changes the compiled default.
type Config struct {
	KBID               string
	AllowedGroups      map[string]struct{}
	ControlledSets     map[string]struct{}
	AutoPublishGroups  map[string]struct{}
	BridgeURL          string
	AutoPublishEnabled bool
	PollEnabled        bool
	PollInterval       time.Duration
}

func DefaultConfig() Config {
	cfg := Config{
		KBID:              DefaultKnowledgeBaseID,
		AllowedGroups:     map[string]struct{}{},
		ControlledSets:    map[string]struct{}{},
		AutoPublishGroups: map[string]struct{}{},
		PollInterval:      5 * time.Minute,
	}
	if v := strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_KB_ID")); v != "" {
		cfg.KBID = v
	}
	for _, id := range splitCSV(os.Getenv("WEKNORA_CHAT_CAPTURE_ALLOWED_GROUPS")) {
		cfg.AllowedGroups[id] = struct{}{}
	}
	for _, id := range splitCSV(os.Getenv("WEKNORA_CHAT_CAPTURE_CONTROLLED_GROUPS")) {
		cfg.ControlledSets[id] = struct{}{}
	}
	for _, id := range splitCSV(os.Getenv("WEKNORA_CHAT_CAPTURE_AUTO_PUBLISH_GROUPS")) {
		cfg.AutoPublishGroups[id] = struct{}{}
	}
	cfg.BridgeURL = strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_URL"))
	if cfg.BridgeURL == "" {
		cfg.BridgeURL = strings.TrimSpace(os.Getenv("WEKNORA_WECOM_SIDECAR_URL"))
	}
	cfg.AutoPublishEnabled = envBool("WEKNORA_CHAT_CAPTURE_AUTO_PUBLISH_ENABLED", false)
	cfg.PollEnabled = envBool("WEKNORA_CHAT_CAPTURE_POLL_ENABLED", false)
	if raw := strings.TrimSpace(os.Getenv("WEKNORA_CHAT_CAPTURE_POLL_INTERVAL")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			cfg.PollInterval = d
		}
	}
	return cfg
}

func envBool(key string, fallback bool) bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return v
}

// Source builds the configured source provider. Fixture remains the safe
// default; the bridge is opt-in and still subject to group allow-listing.
func (c Config) Source() SourceProvider {
	if c.BridgeURL != "" {
		return NewBridgeProvider(c.BridgeURL)
	}
	return NewFixtureProvider()
}

func (c Config) GroupAllowed(groupID string) bool {
	if c.BridgeURL != "" && len(c.AllowedGroups) == 0 {
		return false // real bridge must declare an explicit non-controlled allow-list
	}
	if len(c.AllowedGroups) == 0 {
		return true // fixture-only safe default
	}
	_, ok := c.AllowedGroups[groupID]
	return ok
}

func (c Config) GroupControlled(groupID string) bool {
	_, ok := c.ControlledSets[groupID]
	return ok
}

func (c Config) AutoPublishAllowed(groupID string) bool {
	if !c.AutoPublishEnabled || c.GroupControlled(groupID) {
		return false
	}
	_, ok := c.AutoPublishGroups[groupID]
	return ok
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}
