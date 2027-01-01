package gitsync

import (
	"errors"
	"os"
	"path/filepath"
)

func (w *Workspace) rebase() error {
	done, err := w.root.ancestor(upstream, "HEAD")
	if err != nil || done {
		return err
	}
	if err := w.root.backup(w.key); err != nil {
		return err
	}
	logf("rebasing %s onto origin/main (backup refs/cly/backups/%s)", w.root.name, w.key)
	_, err = w.root.git("rebase", "--merge", "--no-autostash", upstream)
	for err != nil {
		problem := err
		dir, pathErr := w.root.git("rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")
		if pathErr != nil {
			return errors.Join(problem, pathErr)
		}
		if _, statErr := os.Stat(filepath.Join(dir, "head-name")); statErr != nil {
			return problem
		}
		pending, inspectErr := w.root.conflicts()
		if inspectErr != nil {
			return errors.Join(problem, inspectErr)
		}
		if len(pending) == 0 {
			return w.root.abortFailedOperation("rebase", problem)
		}
		fixErr := w.fixPins(pending)
		if len(pending) != 0 || fixErr != nil {
			return errors.Join(problem, fixErr, w.root.paused("rebase", pending))
		}
		logf("%v\n[cly] Resolved the submodule conflicts. Continuing the rebase.", problem)
		_, err = w.root.git("rebase", "--continue")
	}
	return nil
}

// Resolve safe gitlinks even when files conflict in the same commit. Leave
// every other path in the index for the user, including add/delete conflicts.
func (w *Workspace) fixPins(pending conflicts) error {
children:
	for _, c := range w.children {
		commits := pending[c.name]
		if len(commits) != 3 {
			continue
		}
		head, err := c.git("rev-parse", "HEAD")
		if err != nil {
			return err
		}
		for _, stage := range []string{"2", "3"} {
			ok, err := c.ancestor(commits[stage], head)
			if err != nil {
				return err
			}
			if !ok {
				logf("%s: merged revision does not include both histories, leaving the pointer unresolved", c.name)
				continue children
			}
		}
		if _, err := w.root.git("update-index", "--add", "--cacheinfo", "160000", head, c.name); err != nil {
			return err
		}
		delete(pending, c.name)
		logf("resolved %s at %.12s", c.name, head)
	}
	return nil
}
