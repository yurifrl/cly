package dotfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yurifrl/cly/pkg/mut"
)

func ternTestEntry(t *testing.T, liveContent string) TernSetupEntry {
	t.Helper()
	dir := t.TempDir()
	paths := map[string]string{
		"overlay":    filepath.Join(dir, "home", ".tern", "settings.jsonc"),
		"linuxRepo":  filepath.Join(dir, "home", ".config", "tern", "settings.json"),
		"darwinRepo": filepath.Join(dir, "home", "Library", "Application Support", "Tern", "settings.json"),
		"linuxLive":  filepath.Join(dir, "live", "config", "tern", "settings.json"),
		"darwinLive": filepath.Join(dir, "live", "Library", "Application Support", "Tern", "settings.json"),
		"state":      filepath.Join(dir, "state", "tern-sync.json"),
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(paths["overlay"]), 0o755))
	require.NoError(t, os.WriteFile(paths["overlay"], []byte("// header\n{\n  \"theme\": \"System\"\n}\n"), 0o644))
	for _, repo := range []string{paths["linuxRepo"], paths["darwinRepo"]} {
		require.NoError(t, os.MkdirAll(filepath.Dir(repo), 0o755))
		require.NoError(t, os.WriteFile(repo, []byte(`{"theme":"dark","platform_only":true}`), 0o644))
	}
	if liveContent != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(paths["linuxLive"]), 0o755))
		require.NoError(t, os.WriteFile(paths["linuxLive"], []byte(liveContent), 0o644))
	}
	return TernSetupEntry{
		Overlay:    paths["overlay"],
		LinuxRepo:  paths["linuxRepo"],
		DarwinRepo: paths["darwinRepo"],
		LinuxLive:  paths["linuxLive"],
		DarwinLive: paths["darwinLive"],
		State:      paths["state"],
	}
}

func TestApplyTernSettingsSetup_GrabsLiveAndMergesBothPlatforms(t *testing.T) {
	entry := ternTestEntry(t, `{"widgets":[{"id":"cwd"}],"theme":"light"}`)

	require.NoError(t, applyTernSettingsSetup(entry, true))

	overlay, err := os.ReadFile(entry.Overlay)
	require.NoError(t, err)
	assert.Contains(t, string(overlay), "// header")
	assert.Contains(t, string(overlay), `"widgets"`)

	for _, repo := range []string{entry.LinuxRepo, entry.DarwinRepo} {
		got, err := os.ReadFile(repo)
		require.NoError(t, err)
		// overlay grabbed from live wins over previous repo values
		assert.Contains(t, string(got), `"theme": "light"`)
		// target-only key survives the merge
		assert.Contains(t, string(got), `"platform_only": true`)
		assert.Contains(t, string(got), `"widgets"`)
	}

	// live file is only read during setup; the mapping loop replaces it with a symlink
	live, err := os.ReadFile(entry.LinuxLive)
	require.NoError(t, err)
	assert.Contains(t, string(live), `"widgets"`)
}

func TestApplyTernSettingsSetup_SkipsSymlinkedLive(t *testing.T) {
	entry := ternTestEntry(t, "")
	require.NoError(t, os.MkdirAll(filepath.Dir(entry.LinuxLive), 0o755))
	target := filepath.Join(t.TempDir(), "real.json")
	require.NoError(t, os.WriteFile(target, []byte(`{"theme":"from-symlink"}`), 0o644))
	require.NoError(t, os.Symlink(target, entry.LinuxLive))

	require.NoError(t, applyTernSettingsSetup(entry, true))

	overlay, err := os.ReadFile(entry.Overlay)
	require.NoError(t, err)
	assert.NotContains(t, string(overlay), "from-symlink")
}

func TestApplyTernSettingsSetup_DryRunWritesNothing(t *testing.T) {
	entry := ternTestEntry(t, `{"widgets":[{"id":"cwd"}]}`)
	beforeOverlay, err := os.ReadFile(entry.Overlay)
	require.NoError(t, err)
	beforeRepo, err := os.ReadFile(entry.DarwinRepo)
	require.NoError(t, err)

	mut.SetDryRun(true)
	t.Cleanup(func() { mut.SetDryRun(false) })
	require.NoError(t, applyTernSettingsSetup(entry, true))

	afterOverlay, err := os.ReadFile(entry.Overlay)
	require.NoError(t, err)
	afterRepo, err := os.ReadFile(entry.DarwinRepo)
	require.NoError(t, err)
	assert.Equal(t, string(beforeOverlay), string(afterOverlay))
	assert.Equal(t, string(beforeRepo), string(afterRepo))
}

func TestApplyTernSettingsSetup_PullsAndPushesThreeWay(t *testing.T) {
	entry := ternTestEntry(t, "")

	// Seed the sync state from an initial push.
	require.NoError(t, applyTernSettingsSetup(entry, true))
	_, err := os.Stat(entry.State)
	require.NoError(t, err)

	// Tern edits the Linux repo copy: the change must be pulled into the
	// overlay and pushed to the other platform too.
	require.NoError(t, os.WriteFile(entry.LinuxRepo, []byte(`{"theme":"light","platform_only":true,"linux_key":1}`), 0o644))
	require.NoError(t, applyTernSettingsSetup(entry, true))

	overlay, err := os.ReadFile(entry.Overlay)
	require.NoError(t, err)
	assert.Contains(t, string(overlay), "// header")
	assert.Contains(t, string(overlay), `"theme": "light"`)
	assert.Contains(t, string(overlay), `"linux_key": 1`)

	for _, repo := range []string{entry.LinuxRepo, entry.DarwinRepo} {
		got, err := os.ReadFile(repo)
		require.NoError(t, err)
		assert.Contains(t, string(got), `"theme": "light"`)
		assert.Contains(t, string(got), `"linux_key": 1`)
	}

	// An overlay edit with no Tern-side change is not reverted, and it is
	// pushed out to both platforms.
	overlayEdit := strings.Replace(string(overlay), `"theme": "light"`, `"theme": "solarized"`, 1)
	require.NoError(t, os.WriteFile(entry.Overlay, []byte(overlayEdit), 0o644))
	require.NoError(t, applyTernSettingsSetup(entry, true))

	for _, repo := range []string{entry.LinuxRepo, entry.DarwinRepo} {
		got, err := os.ReadFile(repo)
		require.NoError(t, err)
		assert.Contains(t, string(got), `"theme": "solarized"`)
	}

	// Conflict: both overlay and a platform edit the same key to different
	// values; the overlay override wins.
	require.NoError(t, os.WriteFile(entry.Overlay, []byte(`{
  "theme": "override",
  "platform_only": true,
  "linux_key": 1
}`), 0o644))
	require.NoError(t, os.WriteFile(entry.LinuxRepo, []byte(`{"theme":"from-tern","platform_only":true,"linux_key":1}`), 0o644))
	require.NoError(t, applyTernSettingsSetup(entry, true))

	overlay, err = os.ReadFile(entry.Overlay)
	require.NoError(t, err)
	assert.Contains(t, string(overlay), `"theme": "override"`)
	for _, repo := range []string{entry.LinuxRepo, entry.DarwinRepo} {
		got, err := os.ReadFile(repo)
		require.NoError(t, err)
		assert.Contains(t, string(got), `"theme": "override"`)
	}
}

func TestParseConfig_TernSettingsSetup(t *testing.T) {
	old := ternSetupGOOS
	t.Cleanup(func() { ternSetupGOOS = old })
	ternSetupGOOS = "linux"

	dir := t.TempDir()
	configPath := filepath.Join(dir, "dotfiles.conf")
	require.NoError(t, os.WriteFile(configPath, []byte("@tern-settings-setup\n"), 0o644))

	cfg, err := ParseConfig(configPath)
	require.NoError(t, err)
	require.Empty(t, cfg.Errors)
	require.Len(t, cfg.TernSetups, 1)
	require.Len(t, cfg.Mappings, 1)
	assert.Equal(t, filepath.Join(dir, "home/.config/tern/settings.json"), cfg.Mappings[0].Source)
	assert.Equal(t, expandTilde("~/.config/tern/settings.json"), cfg.Mappings[0].Destination)
	assert.True(t, cfg.Mappings[0].ViaTernSetup)

	require.NoError(t, os.WriteFile(configPath, []byte("@tern-settings-setup extra\n"), 0o644))
	cfg, err = ParseConfig(configPath)
	require.NoError(t, err)
	require.Len(t, cfg.Errors, 1)
	assert.Contains(t, cfg.Errors[0], "takes no arguments")
}
