package gitsync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
		if fixErr := w.fixPins(); fixErr != nil {
			// Prepare refused pre-existing operations. Only unwind our rebase.
			_, abortErr := w.root.git("rebase", "--abort")
			return errors.Join(problem, fixErr, abortErr)
		}
		logf("recovered a submodule conflict: %v", problem)
		_, err = w.root.git("rebase", "--continue")
	}
	return nil
}

// Only resolve ordinary modify/modify gitlinks when the child's resulting
// commit contains both sides. Mixed file conflicts and deletions need review.
func (w *Workspace) fixPins() error {
	out, err := w.root.git("ls-files", "--unmerged", "-z")
	if err != nil {
		return err
	}
	if out == "" {
		return errors.New("rebase stopped without a resolvable gitlink conflict")
	}
	sides := map[string]map[string]string{}
	for entry := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		meta, path, _ := strings.Cut(entry, "\t")
		f := strings.Fields(meta)
		if len(f) != 3 || f[0] != "160000" || !w.Managed(path) {
			return fmt.Errorf("manual resolution required in %s", path)
		}
		if sides[path] == nil {
			sides[path] = map[string]string{}
		}
		sides[path][f[2]] = f[1]
	}
	for _, c := range w.children {
		commits, ok := sides[c.name]
		if !ok {
			continue
		}
		if len(commits) != 3 {
			return fmt.Errorf("%s: added or deleted submodule needs manual resolution", c.name)
		}
		for _, stage := range []string{"2", "3"} {
			ok, err := c.ancestor(commits[stage], "HEAD")
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("%s: merged revision does not include both histories", c.name)
			}
		}
		head, err := c.git("rev-parse", "HEAD")
		if err != nil {
			return err
		}
		if _, err := w.root.git("update-index", "--add", "--cacheinfo", "160000", head, c.name); err != nil {
			return err
		}
		logf("resolved %s at %.12s", c.name, head)
	}
	return nil
}
