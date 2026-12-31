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
	"slices"
	"strings"
	"sync"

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
			paths = append(paths, filepath.Clean(path))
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
	var initialized []string
	var inspectErr error
	for _, path := range paths {
		if workspace != nil && !workspace.Managed(path) {
			continue
		}
		dir := filepath.Join(root, path)
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			if !os.IsNotExist(err) {
				inspectErr = errors.Join(inspectErr, fmt.Errorf("inspect %s: %w", path, err))
			}
			continue // not initialized
		}
		initialized = append(initialized, path)
	}

	// Only the outer --yolo invocation can fan out. Child commands never
	// receive --yolo, so recursion cannot multiply the concurrency limit.
	parallel := opts.Push && opts.Yes && !opts.DryRun && !opts.JSON && independentSubmodules(root, initialized)
	dirty := make([]string, len(initialized))
	err = forSubmodules(initialized, parallel, func(i int, path string) error {
		args := []string{"--no-optional-locks", "status", "--porcelain"}
		if workspace != nil {
			args = append(args, "--ignore-submodules=all")
		}
		status := exec.Command("git", args...)
		status.Dir = filepath.Join(root, path)
		output, err := status.Output()
		if err != nil {
			return fmt.Errorf("inspect %s: %w", path, gitCommandError(err))
		}
		for line := range strings.SplitSeq(string(output), "\n") {
			if len(line) >= 2 && (opts.All || (line[0] != ' ' && line[0] != '?')) {
				dirty[i] = path
				break
			}
		}
		return nil
	})
	inspectErr = errors.Join(inspectErr, err)
	dirty = slices.DeleteFunc(dirty, func(path string) bool { return path == "" })
	var commitErr error
	if len(dirty) > 0 && (opts.Yes || confirmSubmoduleCommit(dirty)) {
		exe, err := os.Executable()
		if err != nil {
			return errors.Join(inspectErr, fmt.Errorf("locate cly binary: %w", err))
		}
		commitErr = commitSubmodules(exe, dirty, opts, parallel && len(dirty) > 1)
	}

	// In managed workspaces RecordLocal owns every pin, including commits made
	// independently of gc. A different checkout by itself is not a pin update.
	if err := errors.Join(inspectErr, commitErr); err != nil {
		return err
	}
	if workspace != nil || opts.DryRun || opts.JSON || len(paths) == 0 {
		return nil
	}
	return stageSubmodulePointers(paths)
}

// Keep shared indexes and overlapping checkouts serial, including symlink
// aliases and case variants on macOS.
func independentSubmodules(root string, paths []string) bool {
	if len(paths) < 2 {
		return false
	}
	for _, key := range []string{"GIT_INDEX_FILE", "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR"} {
		if os.Getenv(key) != "" {
			return false
		}
	}
	var seen []string
	for _, path := range paths {
		dir, err := filepath.EvalSymlinks(filepath.Join(root, path))
		if err != nil {
			return false
		}
		dir = strings.ToLower(dir) + string(filepath.Separator)
		for _, other := range seen {
			if strings.HasPrefix(dir, other) || strings.HasPrefix(other, dir) {
				return false
			}
		}
		seen = append(seen, dir)
	}
	return true
}

// Collect every error in declaration order, even when a sibling finishes first.
func forSubmodules(paths []string, parallel bool, run func(int, string) error) error {
	errs := make([]error, len(paths))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 2)
	for i, path := range paths {
		if !parallel {
			errs[i] = run(i, path)
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			errs[i] = run(i, path)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func stageSubmodulePointers(paths []string) error {
	// A stale declaration may match an ordinary file or directory. Only stage
	// exact gitlinks, and keep unusual names intact through both commands.
	args := []string{"--literal-pathspecs", "diff", "--raw", "-z", "--no-renames", "--"}
	out, err := gitRawOutput(append(args, paths...)...)
	if err != nil {
		return fmt.Errorf("inspect submodule pointers: %w", err)
	}
	var pointers []string
	for out != "" {
		var meta, path string
		meta, out, _ = strings.Cut(out, "\x00")
		path, out, _ = strings.Cut(out, "\x00")
		if strings.HasPrefix(meta, ":160000 160000 ") && slices.Contains(paths, path) {
			pointers = append(pointers, path)
		}
	}
	if err := stagePaths(pointers, "add"); err != nil {
		return fmt.Errorf("stage submodule pointers: %w", err)
	}
	for _, path := range pointers {
		fmt.Println(style.SubtleStyle.Render(fmt.Sprintf("   staged submodule pointer: %s", path)))
	}
	return nil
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
func commitSubmodules(exe string, paths []string, opts pipelineOpts, parallel bool) error {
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

	root := repoRoot()
	logs := make([]struct{ stdout, stderr bytes.Buffer }, len(paths))
	if parallel {
		fmt.Printf("📦 Committing submodules in parallel: %s\n", strings.Join(paths, ", "))
	}
	err := forSubmodules(paths, parallel, func(i int, path string) error {
		log := &logs[i]
		cmd := exec.Command(exe, args...)
		cmd.Dir = filepath.Join(root, path)
		cmd.Stdout, cmd.Stderr = &log.stdout, &log.stderr
		if !parallel {
			cmd.Stdin, cmd.Stdout = os.Stdin, os.Stdout
			cmd.Stderr = io.MultiWriter(os.Stderr, &log.stderr)
		}
		fmt.Fprintln(cmd.Stdout, style.BlueStyle.Render(fmt.Sprintf("📦 git-commits in submodule: %s", path)))
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("submodule %s: %s: %w", path, strings.TrimSpace(log.stderr.String()), err)
		}
		return nil
	})
	if parallel {
		for i := range logs {
			logs[i].stdout.WriteTo(os.Stdout)
			logs[i].stderr.WriteTo(os.Stderr)
		}
	}
	return err
}
