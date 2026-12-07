package lexiangsync

import (
	"fmt"
	"os"
	"strings"
)

// The four M1-M4 switches default to true. Turning one off in real
// source+writer mode is a configuration error and aborts startup: the
// compliance guarantees must never silently disappear in production.
const (
	EnvWALEnabled       = "LEXIANG_SYNC_WAL_ENABLED"
	EnvHookEnabled      = "LEXIANG_SYNC_HOOK_ENABLED"
	EnvReaperEnabled    = "LEXIANG_SYNC_REAPER_ENABLED"
	EnvAttachmentEnabled = "LEXIANG_SYNC_ATTACHMENT_ENABLED"
)

// FeatureFlags is the effective switch set.
type FeatureFlags struct {
	WAL        bool
	Hook       bool
	Reaper     bool
	Attachment bool
}

// LoadRuntimeMode combines the source and writer modes and derives the
// effective mode: real only when both ends are real.
func LoadRuntimeMode() RuntimeMode {
	source := SourceModeFromEnv()
	// Read the writer mode env directly: importing the adapter would create
	// an import cycle (the adapter implements this package's ports).
	writer := strings.ToLower(strings.TrimSpace(os.Getenv("LEXIANG_SYNC_WRITER_MODE")))
	if writer == "" {
		writer = ModeFake
	}
	effective := ModeFake
	if source == ModeReal && writer == ModeReal {
		effective = ModeReal
	}
	return RuntimeMode{SourceMode: source, WriterMode: writer, Effective: effective}
}

// EnabledFromEnv parses a boolean switch. Anything other than an explicit
// false-like value is treated as enabled, so an unset switch keeps M1-M4 on.
func EnabledFromEnv(key string) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "0", "false", "no", "off", "disabled":
		return false
	default:
		return true
	}
}

// LoadFeatureFlags validates the switches against the effective mode.
func LoadFeatureFlags(mode RuntimeMode) (FeatureFlags, error) {
	flags := FeatureFlags{
		WAL:        EnabledFromEnv(EnvWALEnabled),
		Hook:       EnabledFromEnv(EnvHookEnabled),
		Reaper:     EnabledFromEnv(EnvReaperEnabled),
		Attachment: EnabledFromEnv(EnvAttachmentEnabled),
	}
	if mode.Effective != ModeReal {
		return flags, nil
	}
	for _, item := range []struct {
		name    string
		enabled bool
	}{
		{EnvWALEnabled, flags.WAL}, {EnvHookEnabled, flags.Hook},
		{EnvReaperEnabled, flags.Reaper}, {EnvAttachmentEnabled, flags.Attachment},
	} {
		if !item.enabled {
			return FeatureFlags{}, fmt.Errorf("lexiangsync: %s cannot be false in real source+writer mode", item.name)
		}
	}
	return flags, nil
}
