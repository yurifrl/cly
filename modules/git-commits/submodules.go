package gitcommits

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/yurifrl/cly/pkg/gitsync"
	"github.com/yurifrl/cly/pkg/style"
)

// Read gitlinks from the index, including those whose checkout is missing or
// whose .gitmodules entry changed. Never mistake a space for a path separator.
func gitlinkPaths() ([]string, error) {
	out, err := gitRawOutput("ls-files", "--stage", "-z")
	if err != nil {
		return nil, fmt.Errorf("list submodules: %w", err)
	}
	var paths []string
	for entry := range strings.SplitSeq(out, "\x00") {
		if strings.HasPrefix(entry, "160000 ") {
			_, path, _ := strings.Cut(entry, "\t")
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// Preserve gc's normal opt-in for submodule recursion outside managed
// workspaces. An embedded repository alone isn't a submodule declaration.
func declaredSubmodules() ([]string, error) {
	if _, err := os.Stat(filepath.Join(repoRoot(), ".gitmodules")); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	out, err := gitRawOutput("config", "-z", "--file", ".gitmodules", "--get-regexp", "^submodule[.].*[.]path$")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for entry := range strings.SplitSeq(out, "\x00") {
		if _, path, ok := strings.Cut(entry, "\n"); ok && path != "" {
			if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
				return nil, fmt.Errorf("invalid submodule path %q", path)
			}
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func prepareSubmodules(opts pipelineOpts, workspace *gitsync.Workspace) error {
	list := gitlinkPaths
	if workspace == nil {
		list = declaredSubmodules
	}
	paths, err := list()
	if err != nil {
		return err
	}
	root := repoRoot()
	var dirty []string
	var errs []error
	for _, path := range paths {
		if workspace != nil && !workspace.Managed(path) {
			continue
		}
		dir := filepath.Join(root, path)
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			if !os.IsNotExist(err) {
				errs = append(errs, fmt.Errorf("inspect %s: %w", path, err))
			}
			continue // not initialized
		}
		args := []string{"status", "--porcelain"}
		if workspace != nil {
			args = append(args, "--ignore-submodules=all")
		}
		status := exec.Command("git", args...)
		status.Dir = dir
		output, err := status.Output()
		if err != nil {
			errs = append(errs, fmt.Errorf("inspect %s: %w", path, gitCommandError(err)))
			continue
		}
		for line := range strings.SplitSeq(string(output), "\n") {
			if len(line) >= 2 && (opts.All || (line[0] != ' ' && line[0] != '?')) {
				dirty = append(dirty, path)
				break
			}
		}
	}
	if len(dirty) > 0 && (opts.Yes || confirmSubmoduleCommit(dirty)) {
		for _, path := range dirty {
			if err := commitSubmodule(path, opts); err != nil {
				errs = append(errs, err)
			}
		}
	}

	// In managed workspaces RecordLocal owns every pin, including commits made
	// independently of gc. A different checkout by itself is not a pin update.
	if workspace == nil && !opts.DryRun && !opts.JSON && len(errs) == 0 {
		for _, path := range paths {
			cmd := exec.Command("git", "--literal-pathspecs", "diff", "--quiet", "--", path)
			cmd.Dir = root
			if _, err := cmd.Output(); err == nil {
				continue
			} else if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
				errs = append(errs, fmt.Errorf("inspect submodule pointer %s: %w", path, gitCommandError(err)))
				continue
			}
			if out, err := gitExec("--literal-pathspecs", "add", "--", path); err != nil {
				errs = append(errs, fmt.Errorf("stage submodule %s: %s: %w", path, strings.TrimSpace(out), err))
				continue
			}
			fmt.Println(style.SubtleStyle.Render(fmt.Sprintf("   staged submodule pointer: %s", path)))
		}
	}
	return errors.Join(errs...)
}

// confirmSubmoduleCommit asks the user whether to commit dirty submodules first.
// Returns true on yes (default), false on no.
func confirmSubmoduleCommit(paths []string) bool {
	fmt.Println(style.YellowStyle.Render(fmt.Sprintf("📦 %d submodule(s) have uncommitted changes:", len(paths))))
	for _, p := range paths {
		fmt.Printf("   - %s\n", p)
	}
	fmt.Println(style.SubtleStyle.Render("  Commit these submodules first via cly git-commits? [Y]es  [n]o"))
	fmt.Print("→ ")
	reader := bufio.NewReader(os.Stdin)
	input, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(input))
	return lower == "" || lower == "y" || lower == "yes"
}

// Child invocations only commit local files. The outer workspace coordinates
// pins and remote operations after all local attempts have finished.
func commitSubmodule(path string, opts pipelineOpts) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate cly binary: %w", err)
	}
	fmt.Println(style.BlueStyle.Render(fmt.Sprintf("📦 git-commits in submodule: %s", path)))
	args := []string{"git-commits"}
	if opts.DryRun || opts.JSON {
		args = append(args, "--dry-run")
	}
	if opts.Yes {
		args = append(args, "--yes")
	}
	if opts.All {
		args = append(args, "--all")
	}
	if opts.NoVerify {
		args = append(args, "--no-verify")
	}
	if opts.Strategy != "" && opts.Strategy != StrategyFile {
		args = append(args, "--strategy", opts.Strategy)
	}
	if opts.Ignored {
		args = append(args, "--ignored")
	}
	if opts.Sync {
		args = append(args, "--no-submodule")
	}
	if opts.Planner != "" {
		args = append(args, "--planner", opts.Planner)
	}
	if opts.NoJev {
		args = append(args, "--no-jev")
	}
	if opts.Prompt != "" {
		args = append(args, "--prompt", opts.Prompt)
	}

	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Join(repoRoot(), path)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	var stderr bytes.Buffer
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("submodule %s: %s: %w", path, strings.TrimSpace(stderr.String()), err)
	}
	return nil
}
