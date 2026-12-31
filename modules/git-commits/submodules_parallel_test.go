package gitcommits

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParallelSubmodulesBoundedAndOrdered(t *testing.T) {
	paths := []string{"first", "second", "third", "fourth"}
	started := make(chan struct{}, len(paths))
	release := make(chan struct{})
	done := make(chan error, 1)
	var active atomic.Int32
	go func() {
		done <- forSubmodules(paths, true, func(_ int, path string) error {
			n := active.Add(1)
			defer active.Add(-1)
			started <- struct{}{}
			<-release
			if n > 2 {
				return errors.New("too many active workers")
			}
			return errors.New(path)
		})
	}()
	for range 2 {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("independent children did not overlap")
		}
	}
	close(release)
	require.EqualError(t, <-done, "first\nsecond\nthird\nfourth")
}

func TestIndependentSubmodules(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"one/nested", "one-more"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, path), 0755))
	}
	require.NoError(t, os.Symlink("one", filepath.Join(root, "alias")))
	require.True(t, independentSubmodules(root, []string{"one", "one-more"}))
	require.False(t, independentSubmodules(root, []string{"one", "one/nested"}))
	require.False(t, independentSubmodules(root, []string{"one", "alias"}))
	t.Setenv("GIT_INDEX_FILE", "shared-index")
	require.False(t, independentSubmodules(root, []string{"one", "one-more"}))
}

func TestParallelSubmoduleCommandsKeepFailuresLocal(t *testing.T) {
	newCommitRepo(t)
	paths := []string{"first", "second"}
	for _, path := range paths {
		require.NoError(t, os.Mkdir(path, 0755))
	}
	exe := filepath.Join(t.TempDir(), "cly")
	require.NoError(t, os.WriteFile(exe, []byte(`#!/bin/sh
echo "$*" > args
echo "failure in $PWD" >&2
exit 1
`), 0755))
	opts := pipelineOpts{Yes: true, All: true, Push: true, Sync: true}
	err := commitSubmodules(exe, paths, opts, true)
	for _, path := range paths {
		require.ErrorContains(t, err, "submodule "+path+": failure in")
		args, readErr := os.ReadFile(filepath.Join(path, "args"))
		require.NoError(t, readErr)
		require.Equal(t, "git-commits --yes --all --no-submodule\n", string(args))
	}
}

func TestBatchSubmodulePointersOnlyStagesDeclaredGitlinks(t *testing.T) {
	git := newCommitRepo(t)
	paths := []string{"tools/[one] with space", "tools/two\nlines", "other"}
	for _, path := range paths {
		git("init", "-b", "main", path)
		git("-C", path, "commit", "--allow-empty", "-m", "old")
		old := git("-C", path, "rev-parse", "HEAD")
		git("update-index", "--add", "--cacheinfo", "160000", old, path)
		git("-C", path, "commit", "--allow-empty", "-m", "new")
	}
	git("commit", "-m", "pin children")
	require.NoError(t, os.WriteFile("settings", []byte("private"), 0644))
	// A stale declaration for an ordinary file must not scoop up that edit.
	require.NoError(t, stageSubmodulePointers([]string{paths[0], paths[1], "settings"}))
	require.Equal(t, paths[0]+"\x00"+paths[1]+"\x00", git("diff", "--cached", "--name-only", "-z"))
	for _, path := range paths[:2] {
		require.Equal(t, git("-C", path, "rev-parse", "HEAD"), git("rev-parse", ":"+path))
	}
}
