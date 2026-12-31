package update

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSourceUpdateInstallsBothBinariesWithoutReplacingGit(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a minimal local Go module")
	}
	src, dest := t.TempDir(), t.TempDir()
	wrapperSource := filepath.Join(src, "cmd", "git-wrapper")
	require.NoError(t, os.MkdirAll(wrapperSource, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "go.mod"), []byte("module github.com/yurifrl/cly\n\ngo 1.25\n"), 0644))
	main := []byte("package main\nfunc main() {}\n")
	require.NoError(t, os.WriteFile(filepath.Join(src, "main.go"), main, 0644))
	cly, git := filepath.Join(dest, "cly"), filepath.Join(dest, "git")
	wrapper := filepath.Join(dest, "cly-git-wrapper")
	require.NoError(t, os.WriteFile(cly, []byte("previous"), 0755))
	require.NoError(t, os.WriteFile(git, []byte("system git"), 0755))
	env := append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GOFLAGS=-buildvcs=false")

	// A missing wrapper source must leave the previous CLI usable.
	require.ErrorContains(t, buildLocalBinaries(src, cly, "-s -w", env), "build ./cmd/git-wrapper")
	before, err := os.ReadFile(cly)
	require.NoError(t, err)
	require.Equal(t, "previous", string(before))
	require.NoFileExists(t, wrapper)

	require.NoError(t, os.WriteFile(filepath.Join(wrapperSource, "main.go"), main, 0644))
	for range 2 { // first install, then update the recognized wrapper
		require.NoError(t, buildLocalBinaries(src, cly, "-s -w", env))
		for _, path := range []string{cly, wrapper} {
			info, err := os.Stat(path)
			require.NoError(t, err)
			require.True(t, info.Mode().IsRegular() && info.Mode()&0111 != 0)
		}
	}
	current, err := os.ReadFile(git)
	require.NoError(t, err)
	require.Equal(t, "system git", string(current))
}

func TestSourceUpdateProtectsUnmanagedWrapper(t *testing.T) {
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "cly-git-wrapper")
	require.NoError(t, os.WriteFile(wrapper, []byte("user script"), 0755))
	require.ErrorContains(t, buildLocalBinaries("", filepath.Join(dir, "cly"), "", nil), "refusing to overwrite")
	data, err := os.ReadFile(wrapper)
	require.NoError(t, err)
	require.Equal(t, "user script", string(data))
}
