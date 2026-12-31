package gitcommits

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// CommitResult represents the result of executing a single commit group.
type CommitResult struct {
	Title   string
	SHA     string
	Files   int
	Size    int64 // On-disk size of the group's files in bytes
	Skipped bool  // group was already applied by an earlier group; nothing to stage
	Failed  bool
	Err     error
}

// errNothingToCommit marks a group whose files are already in their target
// state, so staging produces no index change. That is a no-op, not a failure:
// e.g. a group deleting a child path that an earlier group's directory→symlink
// replacement already removed from the index.
var errNothingToCommit = errors.New("nothing to commit")

// Execute creates git commits according to the plan.
//
// Best effort: groups are independent. A group that fails is reported and its
// staging discarded; the remaining groups still run, so one bad group never
// costs the good commits around it. Failed groups' changes stay in the working
// tree (unstaged) for a follow-up run.
func Execute(plan *CommitPlan, noVerify bool) ([]CommitResult, error) {
	// Precondition: at least one existing commit.
	if _, err := gitOutput("rev-parse", "HEAD"); err != nil {
		return nil, fmt.Errorf("no initial commit found — create one first")
	}

	// Start from a clean index: each group stages only its own files, so no
	// group can inherit another's leftovers. Working tree is preserved.
	if err := clearCommitIndex(); err != nil {
		return nil, err
	}

	results := make([]CommitResult, 0, len(plan.Groups))
	failed := 0

	for _, group := range plan.Groups {
		if err := executeGroup(group, noVerify, plan.indexTree); err != nil {
			// Discard this group's partial staging; its changes remain in the
			// working tree.
			if resetErr := clearCommitIndex(); resetErr != nil {
				return results, errors.Join(err, resetErr)
			}
			skipped := errors.Is(err, errNothingToCommit)
			if !skipped {
				failed++
			}
			results = append(results, CommitResult{
				Title:   group.Title,
				Files:   len(group.Files),
				Skipped: skipped,
				Failed:  !skipped,
				Err:     err,
			})
			continue
		}

		sha, _ := gitOutput("rev-parse", "--short", "HEAD")
		results = append(results, CommitResult{
			Title: group.Title,
			SHA:   sha,
			Files: len(group.Files),
			Size:  groupSize(group),
		})
	}

	if failed > 0 {
		return results, fmt.Errorf("%d of %d commits failed", failed, len(plan.Groups))
	}

	return results, nil
}

// Do not continue with a failed group's partial staging in the index. Never
// recurse into child repositories while preparing a parent commit.
func clearCommitIndex() error {
	if out, err := gitExec("reset", "--no-recurse-submodules"); err != nil {
		return fmt.Errorf("git reset failed: %s: %w", strings.TrimSpace(out), err)
	}
	return nil
}

func executeGroup(group CommitGroup, noVerify bool, indexTree string) error {
	if err := stageFiles(group.Files, indexTree); err != nil {
		return err
	}

	// Nothing staged means the group's intent is already satisfied by an earlier
	// group. Skip it instead of failing a commit that git cannot make.
	if indexIsClean() {
		return errNothingToCommit
	}

	// Build commit command
	args := []string{"commit", "-m", group.Title}
	if group.Body != "" {
		args = append(args, "-m", group.Body)
	}
	if noVerify {
		args = append(args, "--no-verify")
	}

	if out, err := gitExec(args...); err != nil {
		return fmt.Errorf("git commit failed: %s: %w", strings.TrimSpace(out), err)
	}

	return nil
}

// Keep the batch boundary at one commit, including both sides of a rename.
func stageFiles(files []CommitFile, tree string) error {
	var add, remove []string
	for _, f := range files {
		if f.Status == StatusDeleted {
			remove = append(remove, f.Path)
			continue
		}
		add = append(add, f.Path)
		if f.OldPath != "" && f.OldPath != f.Path {
			remove = append(remove, f.OldPath)
		}
	}
	// Managed commits must use only reviewed content, even if a path has
	// since become a gitlink or acquired additional unstaged edits.
	if tree != "" {
		return stagePaths(append(add, remove...), "restore", "--staged", "--source="+tree)
	}
	// A previous directory-to-symlink replacement can remove a child early.
	if err := stagePaths(remove, "rm", "--cached", "--ignore-unmatch"); err != nil {
		return err
	}
	return stagePaths(add, "add")
}

// Sending literal, NUL-delimited paths on stdin also avoids argv size limits.
func stagePaths(paths []string, operation string, args ...string) error {
	if len(paths) == 0 {
		return nil
	}
	cmd := append([]string{"--literal-pathspecs", operation}, args...)
	cmd = append(cmd, "--pathspec-from-file=-", "--pathspec-file-nul")
	if out, err := gitExecInput(strings.Join(paths, "\x00")+"\x00", cmd...); err != nil {
		return fmt.Errorf("git %s: %s: %w", operation, strings.TrimSpace(out), err)
	}
	return nil
}

// indexIsClean reports whether nothing is staged for commit.
func indexIsClean() bool {
	_, err := gitExec("diff", "--cached", "--quiet")
	return err == nil
}

// gitOutput runs a git command from the repo root and returns trimmed stdout only.
func gitOutput(args ...string) (string, error) {
	out, err := gitRawOutput(args...)
	return strings.TrimSpace(out), err
}

// gitRawOutput runs a git command from the repo root and returns raw stdout without trimming.
// Use for diff output where trailing newlines matter.
func gitRawOutput(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repoRoot()
	out, err := cmd.Output()
	if err != nil {
		return "", gitCommandError(err)
	}
	return string(out), nil
}

func gitCommandError(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return fmt.Errorf("%s: %w", strings.TrimSpace(string(exit.Stderr)), err)
	}
	return err
}
