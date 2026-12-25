package handler

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/sandbox"
	"github.com/stretchr/testify/require"
)

func TestDeploymentCapabilityKeysMatchFrontend(t *testing.T) {
	frontendKeys, err := readFrontendDeploymentCapabilityKeys()
	if err != nil {
		t.Fatalf("read frontend capability keys: %v", err)
	}

	if !slices.Equal(DeploymentCapabilityKeys, frontendKeys) {
		t.Fatalf("backend keys = %#v, frontend keys = %#v", DeploymentCapabilityKeys, frontendKeys)
	}
}

func TestBuildDeploymentCapabilitiesIncludesAllKeys(t *testing.T) {
	result := BuildDeploymentCapabilities("standard", DeploymentFeatureAvailability{
		Organizations: true,
		Agents:        true,
		IM:            true,
		Embed:         true,
		API:           true,
		MCP:           true,
		WebSearch:     true,
		VectorStore:   true,
		Storage:       true,
		Sandbox:       true,
	})

	for _, key := range DeploymentCapabilityKeys {
		if _, ok := result.Capabilities[key]; !ok {
			t.Fatalf("missing capability key %q", key)
		}
	}
}

func TestOverlayLiveDockerSandboxCapabilityIgnoresStartupSnapshot(t *testing.T) {
	sandbox.ClearDockerBackendEnabledOverride()
	t.Cleanup(sandbox.ClearDockerBackendEnabledOverride)
	t.Setenv(sandbox.DockerBackendEnabledEnv, "")

	snapshot := BuildDeploymentCapabilities("standard", DeploymentFeatureAvailability{
		Sandbox:       true,
		SandboxDocker: true,
	})
	live := overlayLiveDockerSandboxCapability(snapshot)
	docker := live.Capabilities["settings.sandbox.docker"]
	if docker.Supported {
		t.Fatal("live env off must hide docker even if the startup snapshot was on")
	}
	if docker.Reason != "docker_backend_disabled" {
		t.Fatalf("reason = %q, want docker_backend_disabled", docker.Reason)
	}

	t.Setenv(sandbox.DockerBackendEnabledEnv, "true")
	enabled := overlayLiveDockerSandboxCapability(snapshot)
	if !enabled.Capabilities["settings.sandbox.docker"].Supported {
		t.Fatal("live env true must expose docker")
	}
	if !enabled.Capabilities["settings.sandbox"].Supported {
		t.Fatal("top-level settings.sandbox must stay enabled when docker backend is active")
	}
	if live.Capabilities["settings.sandbox"].Supported {
		t.Fatal("top-level settings.sandbox must close when all sandbox backends are disabled")
	}
	if live.Capabilities["settings.sandbox"].Reason != "no_sandbox_backend_enabled" {
		t.Fatalf("sandbox reason = %q, want no_sandbox_backend_enabled", live.Capabilities["settings.sandbox"].Reason)
	}
}

func readFrontendDeploymentCapabilityKeys() ([]string, error) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		return nil, os.ErrInvalid
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	frontendPath := filepath.Join(repoRoot, "frontend", "src", "config", "deploymentCapabilities.ts")
	content, err := os.ReadFile(frontendPath)
	if err != nil {
		return nil, err
	}

	re := regexp.MustCompile(`(?s)export const DEPLOYMENT_CAPABILITY_KEYS = \[(.*?)\]`)
	match := re.FindSubmatch(content)
	if len(match) < 2 {
		return nil, os.ErrInvalid
	}

	var keys []string
	for _, line := range strings.Split(string(match[1]), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, ","))
		if line == "" {
			continue
		}
		line = strings.Trim(line, `'`)
		keys = append(keys, line)
	}
	return keys, nil
}

func TestHostSandboxCapabilityFollowsAvailability(t *testing.T) {
	data := BuildDeploymentCapabilities("lite", DeploymentFeatureAvailability{
		Sandbox:     true,
		SandboxHost: true,
	})
	require.True(t, data.Capabilities["settings.sandbox.host"].Supported)

	off := BuildDeploymentCapabilities("lite", DeploymentFeatureAvailability{
		Sandbox: true,
	})
	require.False(t, off.Capabilities["settings.sandbox.host"].Supported)
	require.Equal(t, "platform_unsupported",
		off.Capabilities["settings.sandbox.host"].Reason)
}

func TestRemoteSandboxCapabilityIsOffOnLiteDesktop(t *testing.T) {
	on := BuildDeploymentCapabilities("standard", DeploymentFeatureAvailability{Sandbox: true, SandboxRemote: true})
	require.True(t, on.Capabilities["settings.sandbox.remote"].Supported)

	off := BuildDeploymentCapabilities("lite", DeploymentFeatureAvailability{
		Sandbox: true, SandboxRemote: false, SandboxHost: true,
	})
	require.False(t, off.Capabilities["settings.sandbox.remote"].Supported)
	require.Equal(t, "not_supported_in_lite", off.Capabilities["settings.sandbox.remote"].Reason)

	none := BuildDeploymentCapabilities("standard", DeploymentFeatureAvailability{})
	require.Equal(t, "route_not_registered", none.Capabilities["settings.sandbox.remote"].Reason)
}

func TestBuildDeploymentCapabilitiesUserAllocation(t *testing.T) {
	off := BuildDeploymentCapabilities("standard", DeploymentFeatureAvailability{Sandbox: true, SandboxRemote: true})
	require.False(t, off.Capabilities["settings.sandbox.user_allocation"].Supported)
	require.Equal(t, "deployment_gate_off", off.Capabilities["settings.sandbox.user_allocation"].Reason)

	on := BuildDeploymentCapabilities("standard", DeploymentFeatureAvailability{
		Sandbox: true, SandboxRemote: true, SandboxUserAllocation: true,
	})
	require.True(t, on.Capabilities["settings.sandbox.user_allocation"].Supported)
}

func TestBuildDeploymentCapabilitiesPhase2FeatureFlagsDefaultOff(t *testing.T) {
	off := BuildDeploymentCapabilities("standard", DeploymentFeatureAvailability{})
	require.False(t, off.Capabilities["extension.lexiang_sync"].Supported)
	require.Equal(t, "feature_flag_off", off.Capabilities["extension.lexiang_sync"].Reason)
	require.False(t, off.Capabilities["extension.image_search"].Supported)
	require.Equal(t, "feature_flag_off", off.Capabilities["extension.image_search"].Reason)

	on := BuildDeploymentCapabilities("standard", DeploymentFeatureAvailability{
		LexiangSync: true,
		ImageSearch: true,
	})
	require.True(t, on.Capabilities["extension.lexiang_sync"].Supported)
	require.True(t, on.Capabilities["extension.image_search"].Supported)
}

func TestResolveRuntimeBranding(t *testing.T) {
	t.Setenv("WEKNORA_BRAND_NAME", "星辰知识中台")
	t.Setenv("WEKNORA_BRAND_KB_NAME", "星辰文档库")
	t.Setenv("WEKNORA_BRAND_SUPPORT_CONTACT", "集团IT服务台")
	t.Setenv("WEKNORA_EDITION", "standard")

	b := ResolveRuntimeBranding()
	require.Equal(t, "星辰知识中台", b.Name)
	require.Equal(t, "星辰文档库", b.KnowledgeBase)
	require.Equal(t, "星辰知识中台", b.PageTitle)
	require.Equal(t, "集团IT服务台", b.SupportContact)
	require.Equal(t, "standard", b.Edition)

	// INFOHUB_* 环境变量优先于旧变量
	t.Setenv("INFOHUB_BRAND_NAME", "InfoHub 智识中台")
	t.Setenv("INFOHUB_EDITION", "regulated")
	b2 := ResolveRuntimeBranding()
	require.Equal(t, "InfoHub 智识中台", b2.Name)
	require.Equal(t, "regulated", b2.Edition)
}
