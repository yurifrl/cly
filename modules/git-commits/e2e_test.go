package gitcommits

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestE2E_ExecuteCommits creates a real git repo and tests the executor.
func TestE2E_ExecuteCommits(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test in short mode")
	}

	// Create temp dir with git repo
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@test.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, out)
	}

	// Init repo with initial commit
	runGit("init")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0644))
	runGit("add", ".")
	runGit("commit", "-m", "initial commit")

	// Create mixed changes
	require.NoError(t, os.WriteFile(filepath.Join(dir, "feat.go"), []byte("package main\nfunc feat() {}\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fix.go"), []byte("package main\nfunc fix() {}\n"), 0644))
	runGit("add", ".")

	// Change to the temp dir for git operations
	oldDir, _ := os.Getwd()
	require.NoError(t, os.Chdir(dir))
	defer os.Chdir(oldDir)

	// Build a plan manually (no LLM needed)
	plan := &CommitPlan{
		Groups: []CommitGroup{
			{
				Title:   "feat: add feature",
				Type:    "feat",
				Summary: "adds feat.go",
				Files: []CommitFile{
					{Path: "feat.go", Status: StatusAdded},
				},
			},
			{
				Title:   "fix: add fix",
				Type:    "fix",
				Summary: "adds fix.go",
				Files: []CommitFile{
					{Path: "fix.go", Status: StatusAdded},
				},
			},
		},
	}

	results, err := Execute(plan, true) // --no-verify
	require.NoError(t, err)
	require.Len(t, results, 2)

	assert.Equal(t, "feat: add feature", results[0].Title)
	assert.Equal(t, "fix: add fix", results[1].Title)
	assert.NotEmpty(t, results[0].SHA)
	assert.NotEmpty(t, results[1].SHA)

	// Verify git log has 3 commits (initial + 2 new)
	cmd := exec.Command("git", "log", "--oneline")
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err)

	lines := 0
	for _, line := range splitLines(string(out)) {
		if line != "" {
			lines++
		}
	}
	assert.Equal(t, 3, lines, "should have 3 commits")
}

// TestE2E_ExecuteBestEffort verifies a failing group does not sink the others:
// every group runs, successes are committed, and the failure is reported.
func TestE2E_ExecuteBestEffort(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test in short mode")
	}

	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@test.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, out)
	}

	runGit("init")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# test\n"), 0644))
	runGit("add", ".")
	runGit("commit", "-m", "initial")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "one.go"), []byte("package main\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "two.go"), []byte("package main\n"), 0644))
	runGit("add", ".")

	oldDir, _ := os.Getwd()
	require.NoError(t, os.Chdir(dir))
	defer os.Chdir(oldDir)

	plan := &CommitPlan{
		Groups: []CommitGroup{
			{Title: "good: first", Files: []CommitFile{{Path: "one.go", Status: StatusAdded}}},
			{Title: "bad: missing file", Files: []CommitFile{{Path: "nonexistent.go", Status: StatusAdded}}},
			{Title: "good: second", Files: []CommitFile{{Path: "two.go", Status: StatusAdded}}},
		},
	}

	results, err := Execute(plan, true)
	require.Error(t, err, "the failed group must be reported")
	assert.Contains(t, err.Error(), "1 of 3 commits failed")
	require.Len(t, results, 3, "every group must yield a result")

	assert.False(t, results[0].Failed)
	assert.NotEmpty(t, results[0].SHA)
	assert.True(t, results[1].Failed)
	assert.Error(t, results[1].Err)
	assert.False(t, results[2].Failed, "a failure must not stop later groups")
	assert.NotEmpty(t, results[2].SHA)

	// initial + 2 successful commits
	cmd := exec.Command("git", "log", "--format=%s")
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, []string{"good: second", "good: first", "initial"},
		splitLines(strings.TrimSpace(string(out))))

	// no half-staged group left behind
	cmd = exec.Command("git", "status", "--porcelain")
	cmd.Dir = dir
	out, err = cmd.Output()
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(string(out)), "no staging left behind")
}

func splitLines(s string) []string {
	var lines []string
	for _, line := range []string{} {
		_ = line
	}
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

// TestE2E_ExecuteDirectoryToSymlink reproduces the split where one group turns
// a tracked directory into a symlink and a later group deletes a file inside
// that directory. The deletion is already applied by the earlier group, so it
// must be skipped instead of failing the run.
func TestE2E_ExecuteDirectoryToSymlink(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test in short mode")
	}

	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@test.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, out)
	}

	runGit("init")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "d"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "d", "SKILL.md"), []byte("skill\n"), 0644))
	runGit("add", ".")
	runGit("commit", "-m", "initial")

	// Worktree: directory d becomes a symlink, plus an unrelated new file.
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "d")))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "real"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "real", "SKILL.md"), []byte("skill\n"), 0644))
	require.NoError(t, os.Symlink("real", filepath.Join(dir, "d")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "other.txt"), []byte("x\n"), 0644))

	// Execute resolves the repo from the process cwd.
	oldDir, _ := os.Getwd()
	require.NoError(t, os.Chdir(dir))
	defer os.Chdir(oldDir)

	plan := &CommitPlan{
		Groups: []CommitGroup{
			{Title: "replace dir with symlink", Files: []CommitFile{
				{Path: "d", Status: StatusAdded},
			}},
			{Title: "delete child already gone", Files: []CommitFile{
				{Path: "d/SKILL.md", Status: StatusDeleted},
			}},
			{Title: "add other file", Files: []CommitFile{
				{Path: "other.txt", Status: StatusAdded},
			}},
		},
	}

	results, err := Execute(plan, true)
	require.NoError(t, err, "a no-op group is not a failure")
	require.Len(t, results, 3)
	assert.False(t, results[1].Failed)
	assert.True(t, results[1].Skipped, "child deletion already applied should be skipped")
	assert.Empty(t, results[0].SHA == "", "first group should commit")

	cmd := exec.Command("git", "log", "--format=%s")
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err)
	assert.Equal(t, []string{"add other file", "replace dir with symlink", "initial"},
		splitLines(strings.TrimSpace(string(out))))

	cmd = exec.Command("git", "diff", "--cached", "--quiet")
	cmd.Dir = dir
	require.NoError(t, cmd.Run(), "no staging left behind")
}
