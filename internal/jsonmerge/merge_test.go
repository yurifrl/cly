package jsonmerge

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func TestMergeFiles_DeepMergesAndPreservesTargetOnlyKeys(t *testing.T) {
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.jsonc", `{
  // overlay wins on shared keys; trailing commas are accepted
  "theme": "dark",
  "cursor": {
    "programs": false,
  },
  "widgets": ["a", "b"],
  "new_key": true,
}`)
	target := writeTemp(t, dir, "target.json", `{
  "theme": "light",
  "theme_light": "gruvbox",
  "cursor": {
    "programs": true,
    "blink": true
  },
  "widgets": ["old"],
  "keybinds": {
    "cmd+q": "quit"
  }
}`)

	changed, err := MergeFiles(overlay, target)
	require.NoError(t, err)
	assert.True(t, changed)

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	want := `{
  "theme": "dark",
  "theme_light": "gruvbox",
  "cursor": {
    "programs": false,
    "blink": true
  },
  "widgets": [
    "a",
    "b"
  ],
  "keybinds": {
    "cmd+q": "quit"
  },
  "new_key": true
}`
	assert.Equal(t, want, string(got))
}

func TestMergeFiles_NoOpLeavesTargetUntouched(t *testing.T) {
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.jsonc", `{
  "theme": "dark",
  "cursor": {"programs": true},
}`)
	original := "{\n  \"theme\": \"dark\",\n  \"cursor\": {\n    \"programs\": true\n  }\n}"
	target := writeTemp(t, dir, "target.json", original)

	changed, err := MergeFiles(overlay, target)
	require.NoError(t, err)
	assert.False(t, changed)

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, original, string(got))
}

func TestMergeFiles_CreatesMissingTarget(t *testing.T) {
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.jsonc", `{
  "theme": "dark",
  // comment
}`)
	target := filepath.Join(dir, "nested", "target.json")

	changed, err := MergeFiles(overlay, target)
	require.NoError(t, err)
	assert.True(t, changed)

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "{\n  \"theme\": \"dark\"\n}", string(got))
}

func TestMergeFiles_ExpandsEnvVarsInOverlay(t *testing.T) {
	t.Setenv("CLY_MERGE_TEST_HOME", "/Users/tester")
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.jsonc", `{"path": "${CLY_MERGE_TEST_HOME}/DotFiles"}`)
	target := writeTemp(t, dir, "target.json", `{}`)

	changed, err := MergeFiles(overlay, target)
	require.NoError(t, err)
	assert.True(t, changed)

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "{\n  \"path\": \"/Users/tester/DotFiles\"\n}", string(got))
}

func TestMergeFiles_NullOverridesAndArraysReplace(t *testing.T) {
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.json", `{"a": null, "list": []}`)
	target := writeTemp(t, dir, "target.json", `{"a": 1, "b": 2, "list": [1, 2]}`)

	changed, err := MergeFiles(overlay, target)
	require.NoError(t, err)
	assert.True(t, changed)

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "{\n  \"a\": null,\n  \"b\": 2,\n  \"list\": []\n}", string(got))
}

func TestMergeFilesWithOptions_DryRunReportsChangeWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.json", `{"theme": "dark"}`)
	original := "{\n  \"theme\": \"light\"\n}"
	target := writeTemp(t, dir, "target.json", original)

	changed, err := MergeFilesWithOptions(overlay, target, MergeOptions{DryRun: true})
	require.NoError(t, err)
	assert.True(t, changed)

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, original, string(got))
}

func TestMergeFiles_InvalidOverlayLeavesTargetUntouched(t *testing.T) {
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.jsonc", `{invalid`)
	original := "{\n  \"a\": 1\n}"
	target := writeTemp(t, dir, "target.json", original)

	_, err := MergeFiles(overlay, target)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "overlay.jsonc")

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, original, string(got))
}

func TestMergeFiles_InvalidTargetReturnsError(t *testing.T) {
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.json", `{"a": 1}`)
	target := writeTemp(t, dir, "target.json", `{invalid`)

	_, err := MergeFiles(overlay, target)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "target.json")
}

func TestMergeFiles_PreserveLeadingComments(t *testing.T) {
	dir := t.TempDir()
	overlay := writeTemp(t, dir, "overlay.jsonc", `{"b": 2}`)
	target := writeTemp(t, dir, "target.jsonc", "// header comment\n// line two\n{\n  \"a\": 1\n}")

	changed, err := MergeFilesWithOptions(overlay, target, MergeOptions{PreserveLeadingComments: true})
	require.NoError(t, err)
	require.True(t, changed)

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Contains(t, string(got), "// header comment\n// line two\n")
	assert.Contains(t, string(got), `"a": 1`)
	assert.Contains(t, string(got), `"b": 2`)
}
