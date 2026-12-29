package backup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManifest(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.jsonl")
	require.NoError(t, os.WriteFile(file, []byte("abc"), 0o644))
	info, err := os.Stat(file)
	require.NoError(t, err)

	path := filepath.Join(dir, "state", "manifest.json")
	m, err := loadManifest(path, func() (map[string]manifestEntry, error) {
		return map[string]manifestEntry{"no-mtime": {Size: 3}}, nil
	})
	require.NoError(t, err)

	assert.True(t, m.needsUpload("a", info), "unknown object")
	assert.False(t, m.needsUpload("no-mtime", info), "same size, no mtime")
	m.record("a", info)
	require.NoError(t, m.save())

	// A saved manifest is reused without listing the bucket again.
	m, err = loadManifest(path, func() (map[string]manifestEntry, error) {
		return nil, errors.New("must not list")
	})
	require.NoError(t, err)
	assert.False(t, m.needsUpload("a", info))

	// Same size, older mtime (a restored or copied file) still uploads.
	old := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(file, old, old))
	info, err = os.Stat(file)
	require.NoError(t, err)
	assert.True(t, m.needsUpload("a", info))
}

func TestManifestListFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.json")
	_, err := loadManifest(path, func() (map[string]manifestEntry, error) {
		return nil, errors.New("boom")
	})
	require.Error(t, err)
	assert.NoFileExists(t, path)
}
