package gitsync

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/yurifrl/cly/pkg/gitremote"
)

type repo struct {
	dir, name, remote string
}

const upstream = "refs/remotes/origin/main"

func logf(format string, values ...any) {
	fmt.Fprintf(os.Stderr, "[cly] "+format+"\n", values...)
}

// Git's recursive checkout is explicitly disabled here. We coordinate each
// checkout separately, including while replaying parent commits.
func (r repo) git(args ...string) (string, error) {
	exe := os.Getenv("CLY_REAL_GIT")
	if exe == "" {
		exe = "git"
	}
	cmd := exec.Command(exe, append([]string{"-c", "submodule.recurse=false", "-c", "rebase.updateRefs=false", "-c", "rerere.enabled=false"}, args...)...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "CLY_GIT_NO_SYNC=1", "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true", "GIT_MERGE_AUTOEDIT=no", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := strings.TrimSuffix(stdout.String(), "\n")
	if err != nil {
		return out, fmt.Errorf("%s: git %s: %w\n%s", r.name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()+"\n"+out))
	}
	if stderr.Len() > 0 {
		fmt.Fprint(os.Stderr, stderr.String())
	}
	return out, nil
}

func exitCode(err error, code int) bool {
	var e *exec.ExitError
	return errors.As(err, &e) && e.ExitCode() == code
}

func (r repo) ancestor(a, b string) (bool, error) {
	_, err := r.git("merge-base", "--is-ancestor", a, b)
	if exitCode(err, 1) {
		return false, nil
	}
	return err == nil, err
}

func (r repo) checkOrigin(push bool) error {
	args := []string{"remote", "get-url", "--all"}
	kind := "fetch"
	if push {
		kind = "push"
		args = append(args, "--push")
	}
	url, err := r.git(append(args, "origin")...)
	if err != nil {
		return err
	}
	if strings.Contains(url, "\n") || gitremote.Canonical(url) != r.remote {
		return fmt.Errorf("%s: origin changed or has an unexpected %s URL", r.name, kind)
	}
	return nil
}

// CheckOperation guards automatic staging outside a managed sync, including
// child gc processes. A paused operation still matters after git add has
// removed all unmerged index entries.
func CheckOperation(dir string) error {
	return (repo{dir: dir, name: filepath.Base(dir)}).checkOperation()
}

func (r repo) checkOperation() error {
	dir, err := r.git("rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	for _, name := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer", "BISECT_LOG", "index.lock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			if name == "rebase-merge" || name == "MERGE_HEAD" {
				operation := "rebase"
				if name == "MERGE_HEAD" {
					operation = "merge"
				}
				return fmt.Errorf("%s already in progress in %s. Check git status, then use git %s --continue or git %s --abort", operation, r.dir, operation, operation)
			}
			return fmt.Errorf("%s: %s already exists, finish the current Git operation first", r.name, name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	unmerged, err := r.git("ls-files", "-u")
	if err != nil {
		return err
	}
	if unmerged != "" {
		return fmt.Errorf("%s: unresolved files:\n%s", r.name, unmerged)
	}
	return nil
}

func (r repo) requireClean(parent bool) error {
	// Gitlinks are reconciled separately in the parent. Never ignore the
	// index, or staged changes could leak into an automatic merge.
	if _, err := r.git("diff", "--cached", "--quiet", "--ignore-submodules=none"); err != nil {
		if exitCode(err, 1) {
			return fmt.Errorf("%s: still has staged changes", r.name)
		}
		return err
	}
	args := []string{"status", "--porcelain", "--untracked-files=no"}
	if parent {
		args = append(args, "--ignore-submodules=all")
	}
	dirty, err := r.git(args...)
	if err != nil {
		return err
	}
	if dirty != "" {
		return fmt.Errorf("%s: working tree has uncommitted changes:\n%s", r.name, dirty)
	}
	return nil
}

func (r repo) backup(key string) error {
	_, err := r.git("update-ref", "refs/cly/backups/"+key, "HEAD")
	return err
}

func (r repo) pins(rev string) (map[string]string, error) {
	out, err := r.git("ls-tree", "-rz", rev)
	if err != nil {
		return nil, err
	}
	pins := map[string]string{}
	for line := range strings.SplitSeq(out, "\x00") {
		if !strings.HasPrefix(line, "160000 ") {
			continue
		}
		meta, path, _ := strings.Cut(line, "\t")
		pins[path] = strings.Fields(meta)[2]
	}
	return pins, nil
}
