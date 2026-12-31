// Command git-wrapper is installed as git ahead of the system Git on PATH.
// Normal Git operations never require a cly installation or configuration.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/yurifrl/cly/pkg/gitsync"
)

func main() {
	git, err := realGit()
	if err != nil {
		fmt.Fprintln(os.Stderr, "git-wrapper:", err)
		os.Exit(127)
	}
	args := os.Args[1:]
	switch {
	case len(args) > 0 && args[0] == "pull":
		pull(git, args[1:])
	case len(args) > 0 && args[0] == "push":
		if settings().ProtectForcePush {
			args, err = protectPush(args)
			if err != nil {
				fmt.Fprintln(os.Stderr, "git-wrapper:", err)
				os.Exit(1)
			}
		}
	}
	replace(git, args...)
}

func settings() gitsync.Settings {
	cfg, err := gitsync.LoadSettings()
	if err != nil {
		fmt.Fprintln(os.Stderr, "git-wrapper: using defaults:", err)
		return gitsync.Settings{ProtectForcePush: true}
	}
	return cfg
}

func realGit() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	self, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	dirs := filepath.SplitList(os.Getenv("PATH"))
	for _, dir := range append(dirs, "/opt/homebrew/bin", "/run/current-system/sw/bin", "/usr/bin") {
		// The sibling git can be a shell launcher, so comparing the two
		// executables alone wouldn't catch a loop through that launcher.
		if !filepath.IsAbs(dir) || filepath.Clean(dir) == filepath.Dir(path) {
			continue
		}
		candidate := filepath.Join(dir, "git")
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 && !os.SameFile(self, info) {
			if sibling, err := os.Stat(filepath.Join(dir, "cly-git-wrapper")); err == nil && os.SameFile(self, sibling) {
				continue
			}
			return candidate, nil
		}
	}
	return "", fmt.Errorf("cannot find the system git executable")
}

// Replace the wrapper so the child owns the terminal, signals and exit code.
// Never retry with native Git after a managed command has started.
func replace(path string, args ...string) {
	if err := syscall.Exec(path, append([]string{path}, args...), os.Environ()); err != nil {
		fmt.Fprintln(os.Stderr, "git-wrapper:", err)
		os.Exit(126)
	}
}

func protectPush(args []string) ([]string, error) {
	result := []string{"push"}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--":
			return append(result, args[i:]...), nil
		case "--push-option", "-o", "--repo", "--receive-pack", "--exec":
			result = append(result, arg)
			if i+1 < len(args) {
				i++
				result = append(result, args[i])
			}
		case "-f", "--force":
			fmt.Fprintln(os.Stderr, "git-wrapper: rewrote --force → --force-with-lease --force-if-includes")
			result = append(result, "--force-with-lease", "--force-if-includes")
		case "-ff":
			fmt.Fprintln(os.Stderr, "git-wrapper: -ff → real --force (no lease)")
			result = append(result, "--force")
		default:
			if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && !strings.HasPrefix(arg, "-o") && strings.Contains(arg, "f") {
				return nil, fmt.Errorf("refusing combined short flag %q; use --force-with-lease explicitly", arg)
			}
			result = append(result, arg)
		}
	}
	return result, nil
}

func pull(git string, args []string) {
	bypass := os.Getenv("CLY_GIT_NO_SYNC") == "1"
	original := []string{"pull"}
	for i, arg := range args {
		if arg == "--" {
			original = append(original, args[i:]...)
			break
		}
		if arg == "--no-sync" {
			bypass = true
			continue
		}
		original = append(original, arg)
	}
	if !bypass && managedPull(git, args) {
		cly, err := exec.LookPath("cly")
		if err == nil {
			err = checkVersion(cly)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "git-wrapper: falling back to native git pull:", err)
		} else {
			fmt.Fprintln(os.Stderr, "git-wrapper: syncing via cly (bypass with --no-sync)")
			os.Setenv("CLY_REAL_GIT", git)
			os.Setenv("CLY_GIT_NO_SYNC", "1")
			replace(cly, append([]string{"git", "sync", "--"}, args...)...)
		}
	}
	replace(git, original...)
}

// A machine may have a new wrapper and an older cly during bootstrapping.
func checkVersion(cly string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, cly, "git", "sync", "--wrapper-version").Output()
	if err != nil {
		return fmt.Errorf("cannot verify cly git sync support: %w", err)
	}
	if strings.TrimSpace(string(out)) != "1" {
		return fmt.Errorf("incompatible cly git sync version")
	}
	return nil
}

// All other combinations of Git options, branches and remotes retain their
// native meaning, including explicit --[no-]recurse-submodules requests.
func managedPull(git string, args []string) bool {
	if !gitsync.PullArgs(args) {
		return false
	}
	cfg := settings()
	if !cfg.Pull || len(cfg.Repositories) == 0 {
		return false
	}
	query := func(args ...string) string {
		out, err := exec.Command(git, args...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	if !cfg.Allows(query("remote", "get-url", "origin")) || query("rev-parse", "--abbrev-ref", "HEAD", "@{upstream}") != "main\norigin/main" {
		return false
	}
	if slices.Contains(args, "--rebase") || slices.Contains(args, "--rebase=true") || slices.Contains(args, "-r") {
		return true
	}
	rebase := query("config", "--get", "branch.main.rebase")
	if rebase == "" {
		rebase = query("config", "--get", "pull.rebase")
	}
	return strings.EqualFold(rebase, "true")
}
