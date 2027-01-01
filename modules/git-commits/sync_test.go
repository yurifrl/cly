package gitcommits

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yurifrl/cly/pkg/gitsync"
)

func newCommitRepo(t *testing.T) func(...string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.org")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.org")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("LC_ALL", "C")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("config", "submodule.recurse", "true")
	require.NoError(t, os.WriteFile("settings", []byte("before"), 0644))
	git("add", "settings")
	git("commit", "-m", "initial")
	return git
}

func TestAutomaticSubmoduleCommitUsesStagedSubjects(t *testing.T) {
	git := newCommitRepo(t)
	paths := []string{"tools/cli", "tools/second child"}
	for _, path := range paths {
		git("init", "-b", "main", path)
		git("-C", path, "commit", "--allow-empty", "-m", "old child commit")
		git("update-index", "--add", "--cacheinfo", "160000", git("-C", path, "rev-parse", "HEAD"), path)
	}
	git("commit", "-m", "record original pins")
	for _, path := range paths {
		git("-C", path, "commit", "--allow-empty", "-m", "fix: edit "+path, "-m", "private body")
	}
	git("-C", paths[0], "commit", "--allow-empty", "-m", "test: cover the fix")
	git("add", "--", paths[0], paths[1])
	staged := git("write-tree")
	git("-C", paths[0], "commit", "--allow-empty", "-m", "unstaged child commit")

	// The CLI can run from a nested directory. It should resolve the parent
	// once and keep using the staged IDs, even when the checkout moves ahead.
	trace := filepath.Join(t.TempDir(), "git-trace")
	t.Setenv("GIT_TRACE", trace)
	t.Chdir("tools")
	require.NoError(t, runPipeline(nil, pipelineOpts{Yes: true}))
	log, err := os.ReadFile(trace)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(log), "rev-parse --show-toplevel"))
	require.Empty(t, commandRoot)
	require.Equal(t, staged, git("rev-parse", "HEAD^{tree}"))
	message := git("log", "-1", "--format=%B")
	require.Contains(t, message, "chore(submodules): update cli, second child")
	require.Contains(t, message, "fix: edit tools/cli")
	require.Contains(t, message, "test: cover the fix")
	require.Contains(t, message, "fix: edit tools/second child")
	require.NotContains(t, message, "old child commit")
	require.NotContains(t, message, "unstaged child commit")
	require.NotContains(t, message, "private body")
}

func TestSubmoduleShortcutExcludesOrdinaryEdits(t *testing.T) {
	git := newCommitRepo(t)
	git("init", "-b", "main", "child")
	git("-C", "child", "commit", "--allow-empty", "-m", "initial child")
	git("update-index", "--add", "--cacheinfo", "160000", git("-C", "child", "rev-parse", "HEAD"), "child")
	cs, err := GetChangeset(false)
	require.NoError(t, err)
	require.False(t, cs.onlySubmoduleUpdates(), "new submodule")
	git("commit", "-m", "initial pin")
	git("-C", "child", "commit", "--allow-empty", "-m", "new child")
	git("add", "--", "child")
	cs, err = GetChangeset(false)
	require.NoError(t, err)
	require.True(t, cs.onlySubmoduleUpdates())
	git("-C", "child", "commit", "--allow-empty", "-m", strings.Repeat("long subject ", 1000))
	git("add", "--", "child")
	_, body, err := gitsync.SubmoduleMessage(repoRoot(), []string{"child"})
	require.NoError(t, err)
	require.Contains(t, body, "additional revisions omitted")
	require.Less(t, len(body), 8300)
	require.NoError(t, os.WriteFile("settings", []byte("private edit"), 0644))
	git("add", "--", "settings")
	cs, err = GetChangeset(false)
	require.NoError(t, err)
	require.False(t, cs.onlySubmoduleUpdates(), "mixed changes")
	_, body, err = gitsync.SubmoduleMessage(repoRoot(), []string{"child"})
	require.Error(t, err)
	require.Empty(t, body, "never put a regular file patch in a commit message")
}

// Reproduce the accidental rollback: another machine recorded a newer child,
// but this checkout still has the old child when the user edits a normal file.
func TestManagedCommitExcludesStaleCheckouts(t *testing.T) {
	git := newCommitRepo(t)
	const child = "local tools/child"
	git("init", "-b", "main", child)
	git("-C", child, "commit", "--allow-empty", "-m", "old")
	git("-C", child, "commit", "--allow-empty", "-m", "new")
	newPin := git("-C", child, "rev-parse", "HEAD")
	git("update-index", "--add", "--cacheinfo", "160000", newPin, child)
	git("commit", "-m", "record newer revision")
	git("-C", child, "switch", "--detach", "HEAD^")

	_, err := collectChangeset(true, true)
	require.ErrorIs(t, err, errNoStagedChanges)
	require.Empty(t, git("diff", "--cached", "--name-only"))

	require.NoError(t, os.WriteFile("settings", []byte("changed"), 0644))
	require.NoError(t, os.WriteFile("untracked", []byte("new"), 0644))
	cs, err := collectChangeset(true, true)
	require.NoError(t, err)
	require.Len(t, cs.Files, 2)
	require.Equal(t, "settings\nuntracked", git("diff", "--cached", "--name-only"))
	plan := &CommitPlan{indexTree: git("write-tree"), Groups: []CommitGroup{{
		Title: "edit ordinary files", Files: []CommitFile{
			{Path: "settings", Status: StatusModified}, {Path: "untracked", Status: StatusAdded},
		},
	}}}
	_, err = Execute(plan, true)
	require.NoError(t, err)
	require.Equal(t, newPin, git("rev-parse", "HEAD:"+child))
	require.Equal(t, "changed", git("show", "HEAD:settings"))
}

func TestManagedPartialStagingAndPreview(t *testing.T) {
	git := newCommitRepo(t)
	require.NoError(t, os.WriteFile("settings", []byte("staged"), 0644))
	git("add", "settings")
	require.NoError(t, os.WriteFile("settings", []byte("private"), 0644))
	require.NoError(t, os.WriteFile("other", []byte("other"), 0644))
	tree := git("write-tree")
	func() {
		restore, err := usePreviewIndex()
		require.NoError(t, err)
		defer restore()
		_, err = collectChangeset(true, true)
		require.NoError(t, err)
		require.NotEqual(t, tree, git("write-tree"))
	}()
	require.Equal(t, tree, git("write-tree"))
	_, err := Execute(&CommitPlan{indexTree: tree, Groups: []CommitGroup{{
		Title: "commit staged edits", Files: []CommitFile{{Path: "settings", Status: StatusModified}},
	}}}, true)
	require.NoError(t, err)
	require.Equal(t, "staged", git("show", "HEAD:settings"))
	require.Equal(t, "M settings\n?? other", git("status", "--porcelain"))
}

// No AI connection or fresh local edits should be needed to finish a failed
// sync. An unavailable origin still has to produce a visible, nonzero error.
func TestManagedRetryWithoutNewChanges(t *testing.T) {
	git := newCommitRepo(t)
	origin := filepath.Join(t.TempDir(), "remote.git")
	git("remote", "add", "origin", origin)
	git("commit", "--allow-empty", "-m", "pending")
	pending := git("rev-parse", "HEAD")
	run := func() error {
		w, err := gitsync.OpenWith(repoRoot(), gitsync.Settings{Repositories: []string{origin}})
		require.NoError(t, err)
		require.NotNil(t, w)
		return runWorkspace(pipelineOpts{All: true, Yes: true, Push: true}, StrategyFile, w)
	}

	err := run()
	require.ErrorContains(t, err, "git fetch")
	require.ErrorContains(t, err, "does not appear to be a git repository")
	require.Equal(t, pending, git("rev-parse", "HEAD"))

	git("init", "--bare", "-b", "main", origin)
	git("push", "origin", "HEAD^:refs/heads/main")
	require.NoError(t, run())
	require.Equal(t, pending, git("-C", origin, "rev-parse", "main"))
	require.Equal(t, "2", git("rev-list", "--count", "HEAD"))
}

func TestPlainWipCannotStageOrCommitPausedRebase(t *testing.T) {
	git := newCommitRepo(t)
	for _, change := range []string{"middle", "latest"} {
		require.NoError(t, os.WriteFile("settings", []byte(change+"\n"), 0644))
		git("commit", "-am", change)
	}
	// Replay the latest edit without its prerequisite to get real index stages.
	out, err := exec.Command("git", "rebase", "--merge", "--onto", "HEAD~2", "HEAD^").CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "CONFLICT")
	opts := pipelineOpts{All: true, Yes: true, Push: true}
	before := git("ls-files", "-u")
	require.NotEmpty(t, before)
	require.ErrorContains(t, runPipeline(nil, opts), "git rebase --continue")
	require.Equal(t, before, git("ls-files", "-u"))

	require.NoError(t, os.WriteFile("settings", []byte("resolved\n"), 0644))
	git("add", "--", "settings")
	require.ErrorContains(t, runPipeline(nil, opts), "git rebase --abort")
	require.Equal(t, "resolved", git("show", ":settings"))
	require.Equal(t, "before", git("show", "HEAD:settings"))
	git("rebase", "--abort")
}
