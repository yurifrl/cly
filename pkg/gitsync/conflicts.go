package gitsync

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Every unmerged path is present. Only gitlink stages have a commit ID,
// so a file/type change can never appear to be a three-way gitlink conflict.
type conflicts map[string]map[string]string

func (r repo) conflicts() (conflicts, error) {
	out, err := r.git("ls-files", "--unmerged", "-z")
	if err != nil {
		return nil, err
	}
	pending := conflicts{}
	for entry := range strings.SplitSeq(out, "\x00") {
		if entry == "" {
			continue
		}
		meta, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, fmt.Errorf("%s: invalid unmerged index entry %q", r.name, entry)
		}
		if pending[path] == nil {
			pending[path] = map[string]string{}
		}
		if fields[0] == "160000" {
			pending[path][fields[2]] = fields[1]
		}
	}
	return pending, nil
}

func (r repo) paused(operation string, pending conflicts) error {
	var msg strings.Builder
	fmt.Fprintf(&msg, "[cly] %s paused in %s. Sync stopped before publishing this result.\n", operation, r.dir)
	if len(pending) > 0 {
		msg.WriteString("Resolve each path below and stage it in that repository with git add or git rm.\n")
		for _, path := range slices.Sorted(maps.Keys(pending)) {
			fmt.Fprintf(&msg, "  %q\n", path)
		}
	}
	fmt.Fprintf(&msg, "Continue with git %s --continue or cancel with git %s --abort.\n", operation, operation)
	msg.WriteString("After completing it, rerun the original sync command from the parent repository.")
	return errors.New(msg.String())
}

// Only unwind operations started by this sync that stopped without conflicts.
func (r repo) abortFailedOperation(operation string, problem error) error {
	if _, err := r.git(operation, "--abort"); err != nil {
		return errors.Join(problem, err)
	}
	return fmt.Errorf("%w\n[cly] Aborted the failed %s in %s. No %s is in progress.", problem, operation, r.dir, operation)
}
