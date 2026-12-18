package bundle

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "-C", dir}, args...)
	cmd := exec.Command("git", full...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, string(out))
	return strings.TrimSpace(string(out))
}

func initTestRepo(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	runTestGit(t, dir, "init", "-b", "main")
	runTestGit(t, dir, "config", "user.name", "Test")
	runTestGit(t, dir, "config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644))
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "commit", "-m", "initial")
	return dir
}

func writeGitfile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "Gitfile")
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	return path
}

func newTestGitBundler(dir string) *GitBundler {
	return &GitBundler{
		baseBundler: &baseBundler{name: "git", defaultFile: "Gitfile"},
		dir:         dir,
	}
}

func TestParseGitRepo(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	tests := []struct {
		name    string
		input   string
		repo    string
		wantURL string
	}{
		{"shorthand", "yurifrl/cly", "cly", "https://github.com/yurifrl/cly.git"},
		{"shorthand .git", "yurifrl/cly.git", "cly", "https://github.com/yurifrl/cly.git"},
		{"https URL", "https://github.com/yurifrl/cly.git", "cly", "https://github.com/yurifrl/cly.git"},
		{"ssh URL", "ssh://git@github.com/yurifrl/cly.git", "cly", "ssh://git@github.com/yurifrl/cly.git"},
		{"scp style", "git@github.com:yurifrl/cly.git", "cly", "git@github.com:yurifrl/cly.git"},
		{"host/path", "github.com/yurifrl/cly", "cly", "https://github.com/yurifrl/cly.git"},
		{"local config path", "~/src/repo", "repo", filepath.Join(home, "src/repo")},
		{"absolute path", "/tmp/some/repo.git", "repo", "/tmp/some/repo.git"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseGitRepo(tt.input)
			require.NoError(t, err)
			assert.Equal(t, tt.repo, got.name)
			assert.Equal(t, tt.wantURL, got.url)
		})
	}
}

func TestParseGitRepoErrors(t *testing.T) {
	for _, input := range []string{"", ".", "owner/", "too/many/slash/segments", "owner//repo", "owner/../repo"} {
		t.Run(input, func(t *testing.T) {
			_, err := parseGitRepo(input)
			assert.Error(t, err)
		})
	}
}

func TestParseGitfileCommentsAndDuplicates(t *testing.T) {
	path := writeGitfile(t,
		"# a comment",
		"",
		"yurifrl/cly # inline comment",
		"https://github.com/yurifrl/dotfiles.git",
	)
	repos, err := parseGitfile(path)
	require.NoError(t, err)
	require.Len(t, repos, 2)
	assert.Equal(t, "cly", repos[0].name)
	assert.Equal(t, "https://github.com/yurifrl/cly.git", repos[0].url)
	assert.Equal(t, "dotfiles", repos[1].name)

	dup := writeGitfile(t,
		"yurifrl/cly",
		"https://github.com/yurifrl/cly.git",
	)
	_, err = parseGitfile(dup)
	assert.ErrorContains(t, err, "duplicate repo name")
}

func TestGitSyncClonesAndUpdates(t *testing.T) {
	source := initTestRepo(t, "source")
	reposDir := filepath.Join(t.TempDir(), "repos")
	b := newTestGitBundler(reposDir)
	file := writeGitfile(t, source)

	require.NoError(t, b.Sync(file, false, false, false, false, false))

	clone := filepath.Join(reposDir, filepath.Base(source))
	assert.FileExists(t, filepath.Join(clone, "README.md"))
	assert.DirExists(t, filepath.Join(clone, ".git"))

	require.NoError(t, os.WriteFile(filepath.Join(source, "new.txt"), []byte("new\n"), 0o644))
	runTestGit(t, source, "add", ".")
	runTestGit(t, source, "commit", "-m", "second")

	require.NoError(t, b.Sync(file, false, false, false, false, false))
	assert.FileExists(t, filepath.Join(clone, "new.txt"))

	// A non-repo directory at the target is reported and left alone.
	blocker := filepath.Join(reposDir, "blocked")
	require.NoError(t, os.MkdirAll(blocker, 0o755))
	blockedFile := writeGitfile(t, source, "https://example.invalid/blocked.git")
	err := b.Sync(blockedFile, false, false, false, false, false)
	assert.ErrorContains(t, err, "failed to sync 1 repo")
}

func TestGitSyncOriginMismatch(t *testing.T) {
	source := initTestRepo(t, "source")
	reposDir := filepath.Join(t.TempDir(), "repos")
	b := newTestGitBundler(reposDir)
	require.NoError(t, b.Sync(writeGitfile(t, source), false, false, false, false, false))

	other := initTestRepo(t, "other")
	file := writeGitfile(t, other)
	// Simulate a clone directory named "other" holding the "source" repo.
	target := filepath.Join(reposDir, filepath.Base(other))
	runTestGit(t, reposDir, "clone", source, target)

	err := b.Sync(file, false, false, false, false, false)
	assert.ErrorContains(t, err, "failed to sync 1 repo")
	assert.Equal(t, source, runTestGit(t, target, "remote", "get-url", "origin"))
}

func TestGitCleanupRemovesOnlyCleanUnlistedRepos(t *testing.T) {
	keepSource := initTestRepo(t, "keep")
	cleanSource := initTestRepo(t, "clean-extra")
	dirtySource := initTestRepo(t, "dirty-extra")
	reposDir := filepath.Join(t.TempDir(), "repos")
	b := newTestGitBundler(reposDir)
	file := writeGitfile(t, keepSource, cleanSource, dirtySource)
	require.NoError(t, b.Sync(file, false, false, false, false, false))

	// Edit the dirty clone so it cannot be removed.
	dirtyClone := filepath.Join(reposDir, "dirty-extra")
	require.NoError(t, os.WriteFile(filepath.Join(dirtyClone, "local.txt"), []byte("local\n"), 0o644))

	// A non-git directory in the repos dir is left untouched.
	require.NoError(t, os.MkdirAll(filepath.Join(reposDir, "notes"), 0o755))

	// Only keepSource remains listed.
	keepOnly := writeGitfile(t, keepSource)
	assert.ErrorContains(t, b.Check(keepOnly), "changes needed")
	require.NoError(t, b.Cleanup(keepOnly, false, false))
	require.NoError(t, b.Check(keepOnly))

	assert.DirExists(t, filepath.Join(reposDir, "keep"))
	assert.NoDirExists(t, filepath.Join(reposDir, "clean-extra"))
	assert.DirExists(t, dirtyClone)
	assert.DirExists(t, filepath.Join(reposDir, "notes"))
}

func TestGitCleanupKeepsUnpushedRepo(t *testing.T) {
	source := initTestRepo(t, "source")
	reposDir := filepath.Join(t.TempDir(), "repos")
	b := newTestGitBundler(reposDir)
	require.NoError(t, b.Sync(writeGitfile(t, source), false, false, false, false, false))

	clone := filepath.Join(reposDir, "source")
	require.NoError(t, os.WriteFile(filepath.Join(clone, "unpushed.txt"), []byte("x\n"), 0o644))
	runTestGit(t, clone, "add", ".")
	runTestGit(t, clone, "commit", "-m", "unpushed")

	require.NoError(t, b.Cleanup(writeGitfile(t), false, false))
	assert.DirExists(t, clone)
}
