package gitsync

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const modulePath = "submodules/cli"

type syncFixture struct {
	mac, laptop   string
	parent, child string // bare repositories
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if e, ok := err.(*exec.ExitError); ok {
		t.Fatalf("git %v in %s: %s\n%s", args, dir, out, e.Stderr)
	}
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}

func edit(t *testing.T, dir, name, content string) string {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content+"\n"), 0o644))
	runGit(t, dir, "add", "--", name)
	runGit(t, dir, "commit", "-m", content)
	return runGit(t, dir, "rev-parse", "HEAD")
}

func newSyncFixture(t *testing.T) syncFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("requires two local Git clones")
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "gitconfig")
	require.NoError(t, os.WriteFile(cfg, []byte(`[user]
	name = Test
	email = test@example.org
[submodule]
	recurse = true
[pull]
	rebase = true
`), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("CLY_GIT_NO_SYNC", "1")
	t.Setenv("GIT_EDITOR", "true")
	t.Setenv("LC_ALL", "C")

	f := syncFixture{
		mac: filepath.Join(dir, "mac"), laptop: filepath.Join(dir, "laptop"),
		parent: filepath.Join(dir, "parent.git"), child: filepath.Join(dir, "child.git"),
	}
	seed := filepath.Join(dir, "seed")
	runGit(t, dir, "init", "-b", "main", seed)
	edit(t, seed, "config", "initial child")
	runGit(t, dir, "clone", "--bare", seed, f.child)
	runGit(t, dir, "init", "-b", "main", f.mac)
	runGit(t, f.mac, "submodule", "add", "-b", "main", f.child, modulePath)
	edit(t, f.mac, "settings", "initial parent")
	runGit(t, dir, "clone", "--bare", f.mac, f.parent)
	runGit(t, f.mac, "remote", "add", "origin", f.parent)
	runGit(t, dir, "clone", "--recurse-submodules", f.parent, f.laptop)
	runGit(t, filepath.Join(f.laptop, modulePath), "switch", "main")
	return f
}

func (f syncFixture) sync(t *testing.T, push bool) error {
	t.Helper()
	w, err := OpenWith(f.laptop, Settings{Repositories: []string{f.parent, f.child}})
	require.NoError(t, err)
	require.NotNil(t, w)
	if err := w.Prepare(); err != nil {
		return err
	}
	if push {
		if err := w.RecordLocal(); err != nil {
			return err
		}
	}
	return w.Sync(push)
}

// pin records independent local work, as git wip does before a network operation.
func pin(t *testing.T, dir string) string {
	t.Helper()
	runGit(t, dir, "add", "--", modulePath)
	runGit(t, dir, "commit", "-m", "record cli revision")
	return runGit(t, dir, "rev-parse", "HEAD")
}

func (f syncFixture) advanceMac(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(f.mac, modulePath)
	rev := edit(t, dir, "config", "mac setting")
	runGit(t, dir, "push", "origin", "main")
	pin(t, f.mac)
	runGit(t, f.mac, "push", "origin", "main")
	return rev
}

func TestSyncDivergentPinsMergeWithoutPublishing(t *testing.T) {
	f := newSyncFixture(t)
	dir := filepath.Join(f.laptop, modulePath)
	local := edit(t, dir, "hardware", "laptop setting")
	pin(t, f.laptop)
	runGit(t, dir, "switch", "--detach")
	remote := f.advanceMac(t)

	require.NoError(t, f.sync(t, false))
	require.Equal(t, "main", runGit(t, dir, "branch", "--show-current"))
	merged := runGit(t, dir, "rev-parse", "HEAD")
	runGit(t, dir, "merge-base", "--is-ancestor", local, merged)
	runGit(t, dir, "merge-base", "--is-ancestor", remote, merged)
	require.Equal(t, merged, runGit(t, f.laptop, "rev-parse", "HEAD:"+modulePath))
	require.Empty(t, runGit(t, f.laptop, "status", "--porcelain"))
	require.Equal(t, remote, runGit(t, f.child, "rev-parse", "HEAD"))
	require.Equal(t, runGit(t, f.mac, "rev-parse", "HEAD"), runGit(t, f.parent, "rev-parse", "HEAD"))
}

func TestSyncStaleCheckoutDoesNotRollBackPin(t *testing.T) {
	f := newSyncFixture(t)
	runGit(t, filepath.Join(f.laptop, modulePath), "switch", "--detach")
	want := f.advanceMac(t)
	// Simulate a completed parent rebase whose post-pull submodule update never ran.
	runGit(t, f.laptop, "pull", "--no-recurse-submodules", "--ff-only", "origin", "main")
	dir := filepath.Join(f.laptop, modulePath)
	require.NotEqual(t, want, runGit(t, dir, "rev-parse", "HEAD"))
	before := runGit(t, f.laptop, "rev-parse", "HEAD")

	require.NoError(t, f.sync(t, true))
	require.Equal(t, want, runGit(t, dir, "rev-parse", "HEAD"))
	require.Equal(t, before, runGit(t, f.laptop, "rev-parse", "HEAD"))
	require.Equal(t, before, runGit(t, f.parent, "rev-parse", "HEAD"))
}

func TestSyncParentConflictCanAbortOrContinue(t *testing.T) {
	f := newSyncFixture(t)
	local := edit(t, f.laptop, "settings", "laptop setting")
	remote := edit(t, f.mac, "settings", "mac setting")
	runGit(t, f.mac, "push", "origin", "main")

	err := f.sync(t, true)
	require.ErrorContains(t, err, "CONFLICT (content)")
	require.ErrorContains(t, err, "rebase paused in "+f.laptop)
	require.ErrorContains(t, err, `"settings"`)
	require.ErrorContains(t, err, "git rebase --continue")
	require.ErrorContains(t, err, "git rebase --abort")
	require.Equal(t, "UU settings", runGit(t, f.laptop, "status", "--porcelain"))
	require.Equal(t, local, runGit(t, f.laptop, "rev-parse", "REBASE_HEAD"))
	require.Contains(t, runGit(t, f.laptop, "for-each-ref", "--format=%(objectname)", "refs/cly/backups"), local)
	require.Equal(t, remote, runGit(t, f.parent, "rev-parse", "HEAD"))
	require.ErrorContains(t, f.sync(t, true), "rebase already in progress")

	runGit(t, f.laptop, "rebase", "--abort")
	require.Equal(t, local, runGit(t, f.laptop, "rev-parse", "HEAD"))
	require.Empty(t, runGit(t, f.laptop, "status", "--porcelain"))

	// A managed pull stops in exactly the same place and never pushes.
	require.ErrorContains(t, f.sync(t, false), "rebase paused")
	require.NoError(t, os.WriteFile(filepath.Join(f.laptop, "settings"), []byte("combined\n"), 0644))
	runGit(t, f.laptop, "add", "--", "settings")
	require.ErrorContains(t, f.sync(t, true), "rebase already in progress")
	runGit(t, f.laptop, "rebase", "--continue")
	require.Equal(t, "combined", runGit(t, f.laptop, "show", "HEAD:settings"))
	require.Equal(t, remote, runGit(t, f.parent, "rev-parse", "HEAD"))
	require.NoError(t, f.sync(t, true))
	require.Equal(t, "combined", runGit(t, f.parent, "show", "HEAD:settings"))
}

func TestSyncChildConflictCanAbortOrContinue(t *testing.T) {
	f := newSyncFixture(t)
	dir := filepath.Join(f.laptop, modulePath)
	local := edit(t, dir, "config", "laptop setting")
	parent := pin(t, f.laptop)
	remote := f.advanceMac(t)

	err := f.sync(t, true)
	require.ErrorContains(t, err, "merge paused in "+dir)
	require.ErrorContains(t, err, `"config"`)
	require.ErrorContains(t, err, "git merge --continue")
	require.ErrorContains(t, err, "git merge --abort")
	require.Equal(t, "UU config", runGit(t, dir, "status", "--porcelain"))
	require.Contains(t, runGit(t, dir, "for-each-ref", "--format=%(objectname)", "refs/cly/backups"), local)
	require.ErrorContains(t, f.sync(t, true), "merge already in progress")
	require.Equal(t, local, runGit(t, dir, "rev-parse", "HEAD"))
	require.Equal(t, parent, runGit(t, f.laptop, "rev-parse", "HEAD"))
	require.Equal(t, remote, runGit(t, f.child, "rev-parse", "HEAD"))
	runGit(t, dir, "merge", "--abort")
	require.Equal(t, local, runGit(t, dir, "rev-parse", "HEAD"))
	require.Empty(t, runGit(t, f.laptop, "status", "--porcelain"))

	require.ErrorContains(t, f.sync(t, false), "merge paused")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config"), []byte("combined\n"), 0644))
	runGit(t, dir, "add", "--", "config")
	runGit(t, dir, "merge", "--continue")
	merged := runGit(t, dir, "rev-parse", "HEAD")
	runGit(t, dir, "merge-base", "--is-ancestor", local, merged)
	runGit(t, dir, "merge-base", "--is-ancestor", remote, merged)
	require.NoError(t, f.sync(t, true))
	require.Equal(t, merged, runGit(t, f.child, "rev-parse", "HEAD"))
	require.Equal(t, merged, runGit(t, f.parent, "rev-parse", "HEAD:"+modulePath))
}

func TestSyncMixedConflictStagesOnlyVerifiedPins(t *testing.T) {
	f := newSyncFixture(t)
	dir := filepath.Join(f.laptop, modulePath)
	local := edit(t, dir, "hardware", "laptop setting")
	remote := f.advanceMac(t)
	files := []string{"settings", "App Support.json"}
	for _, parent := range []string{f.laptop, f.mac} {
		for _, name := range files {
			require.NoError(t, os.WriteFile(filepath.Join(parent, name), []byte(filepath.Base(parent)+"\n"), 0644))
		}
		runGit(t, parent, "add", "--", modulePath, files[0], files[1])
		runGit(t, parent, "commit", "-m", "update CLI and settings")
	}
	runGit(t, f.mac, "push", "origin", "main")
	err := f.sync(t, true)
	require.ErrorContains(t, err, "rebase paused")
	require.ErrorContains(t, err, `"App Support.json"`)
	require.ErrorContains(t, err, `"settings"`)
	require.Equal(t, "App Support.json\nsettings", runGit(t, f.laptop, "diff", "--name-only", "--diff-filter=U"))
	merged := runGit(t, dir, "rev-parse", "HEAD")
	runGit(t, dir, "merge-base", "--is-ancestor", local, merged)
	runGit(t, dir, "merge-base", "--is-ancestor", remote, merged)
	require.Equal(t, merged, runGit(t, f.laptop, "rev-parse", ":"+modulePath))
	require.Equal(t, remote, runGit(t, f.child, "rev-parse", "HEAD"))
	for _, name := range files {
		require.NoError(t, os.WriteFile(filepath.Join(f.laptop, name), []byte("combined\n"), 0644))
		runGit(t, f.laptop, "add", "--", name)
	}
	runGit(t, f.laptop, "rebase", "--continue")
	require.Equal(t, merged, runGit(t, f.laptop, "rev-parse", "HEAD:"+modulePath))
	require.NoError(t, f.sync(t, true))
	require.Equal(t, merged, runGit(t, f.parent, "rev-parse", "HEAD:"+modulePath))
}

func beforePush(t *testing.T, bare, script string) {
	t.Helper()
	dir := filepath.Join(bare, "hooks")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pre-receive"), []byte("#!/bin/sh\n"+script+"\n"), 0o755))
}

func TestSyncChildPushRejectionBlocksParent(t *testing.T) {
	f := newSyncFixture(t)
	remote := runGit(t, f.parent, "rev-parse", "HEAD")
	edit(t, filepath.Join(f.laptop, modulePath), "config", "laptop setting")
	local := pin(t, f.laptop)
	beforePush(t, f.child, "echo 'child rejected' >&2\nexit 1")

	require.ErrorContains(t, f.sync(t, true), "child rejected")
	require.Equal(t, remote, runGit(t, f.parent, "rev-parse", "HEAD"))
	require.Equal(t, local, runGit(t, f.laptop, "rev-parse", "HEAD"))
}

func TestSyncRefusesRedirectedChildPush(t *testing.T) {
	f := newSyncFixture(t)
	dir := filepath.Join(f.laptop, modulePath)
	other := filepath.Join(filepath.Dir(f.child), "other.git")
	runGit(t, dir, "clone", "--bare", f.child, other)
	runGit(t, dir, "remote", "set-url", "--push", "origin", other)
	original := runGit(t, f.child, "rev-parse", "HEAD")
	edit(t, dir, "config", "private edit")

	require.ErrorContains(t, f.sync(t, true), "push URL")
	require.Equal(t, original, runGit(t, other, "rev-parse", "HEAD"))
	require.Equal(t, original, runGit(t, f.child, "rev-parse", "HEAD"))
	require.Equal(t, original, runGit(t, f.parent, "rev-parse", "HEAD:"+modulePath))
}

func TestSyncOnlyPublishesManagedChildren(t *testing.T) {
	f := newSyncFixture(t)
	parent := edit(t, f.laptop, "settings", "laptop setting")
	original := runGit(t, f.child, "rev-parse", "HEAD")
	local := edit(t, filepath.Join(f.laptop, modulePath), "config", "local child edit")

	w, err := OpenWith(f.laptop, Settings{Repositories: []string{f.parent}})
	require.NoError(t, err)
	require.NotNil(t, w)
	require.False(t, w.Managed(modulePath))
	require.NoError(t, w.Prepare())
	require.NoError(t, w.RecordLocal())
	require.NoError(t, w.Sync(true))
	require.Equal(t, parent, runGit(t, f.parent, "rev-parse", "HEAD"))
	require.Equal(t, original, runGit(t, f.child, "rev-parse", "HEAD"))
	require.Equal(t, original, runGit(t, f.parent, "rev-parse", "HEAD:"+modulePath))

	// The next invocation explicitly authorizes the child, too.
	require.NoError(t, f.sync(t, true))
	require.Equal(t, local, runGit(t, f.child, "rev-parse", "HEAD"))
	require.Equal(t, local, runGit(t, f.parent, "rev-parse", "HEAD:"+modulePath))
}

func TestSyncRetriesWhenParentMovesDuringChildPush(t *testing.T) {
	f := newSyncFixture(t)
	child := edit(t, filepath.Join(f.laptop, modulePath), "hardware", "laptop setting")
	mac := edit(t, f.mac, "settings", "mac setting")
	// Advance the parent after the laptop's fetch, but before its first
	// parent push. Run the other clone outside the receive hook's quarantine.
	beforePush(t, f.child, `unset GIT_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_QUARANTINE_PATH
git -C ../mac push --recurse-submodules=no origin main`)
	require.NoError(t, f.sync(t, true))
	runGit(t, f.parent, "merge-base", "--is-ancestor", mac, "HEAD")
	require.Equal(t, child, runGit(t, f.parent, "rev-parse", "HEAD:"+modulePath))
	require.Equal(t, runGit(t, f.parent, "rev-parse", "HEAD"), runGit(t, f.laptop, "rev-parse", "HEAD"))
}

func TestSyncFailedFetchPreservesCommitsAndRetriesChildFirst(t *testing.T) {
	f := newSyncFixture(t)
	child := edit(t, filepath.Join(f.laptop, modulePath), "hardware", "laptop setting")
	require.NoError(t, os.Rename(f.parent, f.parent+".down"))
	require.ErrorContains(t, f.sync(t, true), "fatal:")
	parent := runGit(t, f.laptop, "rev-parse", "HEAD")
	require.Contains(t, runGit(t, f.laptop, "log", "-1", "--format=%B"), "laptop setting")
	require.Equal(t, child, runGit(t, f.laptop, "rev-parse", "HEAD:"+modulePath))
	require.Equal(t, child, runGit(t, filepath.Join(f.laptop, modulePath), "rev-parse", "HEAD"))

	require.NoError(t, os.Rename(f.parent+".down", f.parent))
	for _, repo := range []string{f.parent, f.child} {
		beforePush(t, repo, `basename "$PWD" >> ../order`)
	}
	require.NoError(t, f.sync(t, true))
	order, err := os.ReadFile(filepath.Join(filepath.Dir(f.parent), "order"))
	require.NoError(t, err)
	require.Equal(t, "child.git\nparent.git\n", string(order))
	require.Equal(t, child, runGit(t, f.child, "rev-parse", "HEAD"))
	require.Equal(t, parent, runGit(t, f.parent, "rev-parse", "HEAD"))
}
