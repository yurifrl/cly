package dotfiles

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yurifrl/cly/pkg/mut"
)

func TestApplyJSONMerges_DeepMergesAndPreservesTarget(t *testing.T) {
	dir := t.TempDir()
	overlay := filepath.Join(dir, "overlay.jsonc")
	target := filepath.Join(dir, "target.json")
	require.NoError(t, os.WriteFile(overlay, []byte(`{
  // overlay wins on shared keys; target-only keys survive
  "theme": "dark",
  "cursor": {"programs": false},
  "list": [1],
}`), 0o644))
	require.NoError(t, os.WriteFile(target, []byte(`{
  "theme": "light",
  "custom": true,
  "cursor": {"programs": true, "blink": true},
  "list": [0, 2]
}`), 0o644))

	cfg := &Config{JSONMerges: []JSONMergeEntry{{Overlay: overlay, Target: target}}}
	require.NoError(t, ApplyJSONMerges(cfg, true))

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, `{
  "theme": "dark",
  "custom": true,
  "cursor": {
    "programs": false,
    "blink": true
  },
  "list": [
    1
  ]
}`, string(got))

	// A second run is a no-op: the file is left byte-for-byte untouched.
	require.NoError(t, ApplyJSONMerges(cfg, true))
	again, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, string(got), string(again))
}

func TestApplyJSONMerges_DryRunWritesNothing(t *testing.T) {
	mut.SetDryRun(true)
	t.Cleanup(func() { mut.SetDryRun(false) })

	dir := t.TempDir()
	overlay := filepath.Join(dir, "overlay.json")
	target := filepath.Join(dir, "target.json")
	require.NoError(t, os.WriteFile(overlay, []byte(`{"theme": "dark"}`), 0o644))
	original := `{"theme": "light"}`
	require.NoError(t, os.WriteFile(target, []byte(original), 0o644))

	cfg := &Config{JSONMerges: []JSONMergeEntry{{Overlay: overlay, Target: target}}}
	require.NoError(t, ApplyJSONMerges(cfg, true))

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, original, string(got))
}

func TestApplyJSONMerges_ContinuesUnlessFailFast(t *testing.T) {
	dir := t.TempDir()
	overlay := filepath.Join(dir, "overlay.json")
	require.NoError(t, os.WriteFile(overlay, []byte(`{"theme": "dark"}`), 0o644))

	missing := JSONMergeEntry{Overlay: filepath.Join(dir, "missing.json"), Target: filepath.Join(dir, "missing-out.json")}
	goodTarget := filepath.Join(dir, "good.json")
	good := JSONMergeEntry{Overlay: overlay, Target: goodTarget}

	cfg := &Config{JSONMerges: []JSONMergeEntry{missing, good}}
	require.NoError(t, ApplyJSONMerges(cfg, false))
	got, err := os.ReadFile(goodTarget)
	require.NoError(t, err)
	assert.Contains(t, string(got), `"theme": "dark"`)

	cfg = &Config{JSONMerges: []JSONMergeEntry{missing, good}}
	assert.Error(t, ApplyJSONMerges(cfg, true))
}
