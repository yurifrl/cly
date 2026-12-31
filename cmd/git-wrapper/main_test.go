package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Run the actual exec path, including the case where PATH points at the
// wrapper through a symlink. No child command can contact a Git remote.
func TestMain(m *testing.M) {
	if os.Getenv("CLY_TEST_GIT_WRAPPER") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestWrapper(t *testing.T) {
	const config = "modules:\n  git:\n    sync:\n      pull: true\n      repositories: [github.com/yurifrl/dotfiles]\n"
	const fakeGit = `#!/bin/sh
case "$*" in
  "remote get-url origin") echo "${REMOTE:-git@github.com:Yurifrl/DotFiles.git}";;
  "rev-parse --abbrev-ref HEAD @{upstream}") printf '%s\n' "${BRANCH:-main}" origin/main;;
  "config --get branch.main.rebase") echo "$BRANCH_REBASE";;
  "config --get pull.rebase") echo true;;
  *) printf 'git'; printf ' [%s]' "$@"; exit "${STATUS:-0}";;
esac
`
	const fakeCly = `#!/bin/sh
if [ "$*" = "git sync --wrapper-version" ]; then echo "${VERSION:-1}"; exit 0; fi
test "$CLY_REAL_GIT" = "$EXPECTED_GIT" || exit 90
test "$CLY_GIT_NO_SYNC" = 1 || exit 91
printf 'cly'; printf ' [%s]' "$@"
exit "${STATUS:-0}"
`
	bin, err := os.Executable()
	require.NoError(t, err)
	for _, test := range []struct {
		name           string
		args           []string
		config         string
		env            []string
		noCly          bool
		stdout, notice string
		exit           int
	}{
		{name: "ordinary git", args: []string{"add", "--", "a b"}, stdout: "git [add] [--] [a b]"},
		{name: "default protection", args: []string{"push", "-f", "origin", "main"}, stdout: "git [push] [--force-with-lease] [--force-if-includes] [origin] [main]", notice: "rewrote"},
		{name: "protect long flag", args: []string{"push", "--force"}, stdout: "git [push] [--force-with-lease] [--force-if-includes]", notice: "rewrote"},
		{name: "raw force", args: []string{"push", "-ff"}, stdout: "git [push] [--force]", notice: "no lease"},
		{name: "ambiguous force", args: []string{"push", "-uf"}, notice: "refusing combined", exit: 1},
		{name: "option value", args: []string{"push", "-o", "--force", "--", "-f"}, stdout: "git [push] [-o] [--force] [--] [-f]"},
		{name: "protection off", config: "modules:\n  git:\n    protect_force_push: false\n", args: []string{"push", "--force"}, stdout: "git [push] [--force]"},
		{name: "default pull", args: []string{"pull", "--rebase"}, stdout: "git [pull] [--rebase]"},
		{name: "managed pull", config: config, args: []string{"pull", "origin", "--rebase"}, stdout: "cly [git] [sync] [--] [origin] [--rebase]", notice: "syncing"},
		{name: "configured rebase", config: config, args: []string{"pull"}, stdout: "cly [git] [sync] [--]", notice: "syncing"},
		{name: "branch disables rebase", config: config, args: []string{"pull"}, env: []string{"BRANCH_REBASE=false"}, stdout: "git [pull]"},
		{name: "different branch", config: config, args: []string{"pull", "--rebase"}, env: []string{"BRANCH=topic"}, stdout: "git [pull] [--rebase]"},
		{name: "unlisted repo", config: config, args: []string{"pull", "--rebase"}, env: []string{"REMOTE=git@github.com:someone/dotfiles.git"}, stdout: "git [pull] [--rebase]"},
		{name: "explicit recursion", config: config, args: []string{"pull", "--recurse-submodules"}, stdout: "git [pull] [--recurse-submodules]"},
		{name: "bypass", config: config, args: []string{"pull", "--no-sync", "origin", "-r"}, stdout: "git [pull] [origin] [-r]"},
		{name: "env bypass", config: config, args: []string{"pull", "-r"}, env: []string{"CLY_GIT_NO_SYNC=1"}, stdout: "git [pull] [-r]"},
		{name: "missing cly", config: config, args: []string{"pull", "origin", "main", "--rebase"}, noCly: true, stdout: "git [pull] [origin] [main] [--rebase]", notice: "falling back"},
		{name: "old cly", config: config, args: []string{"pull", "-r"}, env: []string{"VERSION=0"}, stdout: "git [pull] [-r]", notice: "falling back"},
		{name: "sync error never triggers second pull", config: config, args: []string{"pull", "origin", "main", "--rebase"}, env: []string{"STATUS=57"}, stdout: "cly [git] [sync] [--] [origin] [main] [--rebase]", notice: "syncing", exit: 57},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, real := t.TempDir(), t.TempDir()
			wrapper := filepath.Join(dir, "git")
			native := filepath.Join(real, "git")
			// Model the DotFiles shell launcher with a sibling binary. If
			// the wrapper ever re-enters the launcher, fail immediately.
			require.NoError(t, os.Symlink(bin, filepath.Join(dir, "cly-git-wrapper")))
			require.NoError(t, os.WriteFile(wrapper, []byte(`#!/bin/sh
test -z "$REENTERED" || exit 92
export REENTERED=1
exec cly-git-wrapper "$@"
`), 0755))
			require.NoError(t, os.WriteFile(native, []byte(fakeGit), 0755))
			if !test.noCly {
				require.NoError(t, os.WriteFile(filepath.Join(real, "cly"), []byte(fakeCly), 0755))
			}
			if test.config != "" {
				cfg := filepath.Join(dir, ".config", "cly")
				require.NoError(t, os.MkdirAll(cfg, 0755))
				require.NoError(t, os.WriteFile(filepath.Join(cfg, "config.yaml"), []byte(test.config), 0600))
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, wrapper, test.args...)
			cmd.Dir = dir
			cmd.Env = append([]string{"CLY_TEST_GIT_WRAPPER=1", "HOME=" + dir, "PATH=" + dir + ":" + real, "EXPECTED_GIT=" + native}, test.env...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if test.exit == 0 {
				require.NoError(t, err, stderr.String())
			} else {
				require.Error(t, err)
				require.Equal(t, test.exit, cmd.ProcessState.ExitCode(), stderr.String())
			}
			require.Equal(t, test.stdout, string(out), stderr.String())
			if test.notice == "" {
				require.Empty(t, stderr.String())
			} else {
				require.Contains(t, stderr.String(), test.notice)
			}
		})
	}
}
