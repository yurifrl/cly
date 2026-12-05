package gitcommits

import (
	"fmt"
	"os/exec"
	"strings"
)

// CommitResult represents the result of executing a single commit group.
type CommitResult struct {
	Title  string
	SHA    string
	Files  int
	Size   int64 // On-disk size of the group's files in bytes
	Failed bool
	Err    error
}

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
	if _, err := gitExec("reset"); err != nil {
		return nil, fmt.Errorf("git reset failed: %w", err)
	}

	results := make([]CommitResult, 0, len(plan.Groups))
	failed := 0

	for _, group := range plan.Groups {
		if err := executeGroup(group, noVerify); err != nil {
			// Discard this group's partial staging; its changes remain in the
			// working tree.
			gitExec("reset") //nolint:errcheck
			results = append(results, CommitResult{
				Title:  group.Title,
				Files:  len(group.Files),
				Failed: true,
				Err:    err,
			})
			failed++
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

func executeGroup(group CommitGroup, noVerify bool) error {
	// Stage files for this group
	for _, f := range group.Files {
		switch f.Status {
		case StatusAdded, StatusModified:
			if out, err := gitExec("add", "--", f.Path); err != nil {
				return fmt.Errorf("git add %q: %s: %w", f.Path, strings.TrimSpace(out), err)
			}
		case StatusDeleted:
			if out, err := gitExec("rm", "--cached", "--", f.Path); err != nil {
				return fmt.Errorf("git rm %q: %s: %w", f.Path, strings.TrimSpace(out), err)
			}
		case StatusRenamed:
			if f.OldPath != "" {
				if out, err := gitExec("rm", "--cached", "--", f.OldPath); err != nil {
					return fmt.Errorf("git rm %q: %s: %w", f.OldPath, strings.TrimSpace(out), err)
				}
			}
			if out, err := gitExec("add", "--", f.Path); err != nil {
				return fmt.Errorf("git add %q: %s: %w", f.Path, strings.TrimSpace(out), err)
			}
		}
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

// gitOutput runs a git command from the repo root and returns trimmed stdout only.
func gitOutput(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repoRoot()
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// gitRawOutput runs a git command from the repo root and returns raw stdout without trimming.
// Use for diff output where trailing newlines matter.
func gitRawOutput(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repoRoot()
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}
