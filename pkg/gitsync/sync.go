package gitsync

import (
	"errors"
	"fmt"
	"strings"
)

const attempts = 3

// Sync is the shared remote phase. Local gc work is complete before this
// point. Retries only respond to concurrent advancement, never auth or hook
// failures. A re-run with a clean index can finish a partially published run.
func (w *Workspace) Sync(push bool) error {
	base := w.key
	for attempt := 1; attempt <= attempts; attempt++ {
		w.key = fmt.Sprintf("%s-%d", base, attempt)
		if err := w.integrate(push); err != nil {
			return err
		}
		if !push {
			return nil
		}
		retry, err := w.publish()
		if !retry || attempt == attempts {
			return err
		}
		logf("push raced another machine: %v\n[cly] retrying synchronization (%d/%d)", err, attempt+1, attempts)
	}
	return nil
}

func (w *Workspace) integrate(push bool) error {
	repos := append([]repo{w.root}, w.children...)
	for i, r := range repos {
		if err := r.checkOperation(); err != nil {
			return err
		}
		if err := r.requireClean(i == 0); err != nil {
			return err
		}
		branch, err := r.git("symbolic-ref", "--short", "HEAD")
		if err != nil {
			return err
		}
		if branch != "main" {
			return fmt.Errorf("%s: branch changed to %s", r.name, branch)
		}
		if err := r.checkOrigin(false); err != nil {
			return err
		}
		if push {
			if err := r.checkOrigin(true); err != nil {
				return err
			}
		}
	}
	logf("fetching %s and %d managed submodules", w.root.name, len(w.children))
	for _, r := range repos {
		if _, err := r.git("fetch", "--no-recurse-submodules", "--no-tags", "origin", "refs/heads/main:"+upstream); err != nil {
			return fmt.Errorf("fetch failed, local commits retained: %w", err)
		}
	}
	local, err := w.root.pins("HEAD")
	if err != nil {
		return err
	}
	remote, err := w.root.pins(upstream)
	if err != nil {
		return err
	}
	for _, c := range w.children {
		a, b := local[c.name], remote[c.name]
		if a == "" || b == "" {
			return fmt.Errorf("%s: submodule added or removed on one side, review manually", c.name)
		}
		if err := w.align(c, a, b); err != nil {
			return err
		}
	}
	if err := w.rebase(); err != nil {
		return err
	}
	// Rebase can replay a gitlink update without a conflict even if the
	// checkout still points elsewhere. Confirm every resolved pin is included.
	pins, err := w.root.pins("HEAD")
	if err != nil {
		return err
	}
	for _, c := range w.children {
		if pins[c.name] == "" {
			return fmt.Errorf("%s: submodule disappeared during rebase", c.name)
		}
		ok, err := c.ancestor(pins[c.name], "HEAD")
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%s: rebased pin is outside merged history", c.name)
		}
	}
	return w.RecordLocal()
}

func (w *Workspace) align(c repo, local, remote string) error {
	before, err := c.git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	// Do not turn unrelated dependency updates on origin/main into changes
	// to a clean pin. For local work, integrate with the published branch.
	targets := []string{local, remote}
	if ahead, err := c.ancestor(before, upstream); err != nil {
		return err
	} else if !ahead {
		targets = append(targets, upstream)
	}
	saved := false
	for _, target := range targets {
		ok, err := c.ancestor(target, "HEAD")
		if err != nil {
			return fmt.Errorf("%s: cannot verify the recorded revision: %w", c.name, err)
		}
		if ok {
			continue
		}
		if !saved {
			if err := c.backup(w.key); err != nil {
				return err
			}
			saved = true
		}
		forward, err := c.ancestor("HEAD", target)
		if err != nil {
			return err
		}
		opt := "--ff-only"
		if !forward {
			opt = "--ff"
		}
		if _, err := c.git("merge", "--no-edit", "--no-autostash", opt, target); err != nil {
			if _, checkErr := c.git("rev-parse", "--verify", "--quiet", "MERGE_HEAD"); checkErr != nil {
				if exitCode(checkErr, 1) {
					return err
				}
				return errors.Join(err, checkErr)
			}
			pending, inspectErr := c.conflicts()
			if inspectErr != nil {
				return errors.Join(err, inspectErr)
			}
			if len(pending) == 0 {
				return c.abortFailedOperation("merge", err)
			}
			return errors.Join(err, c.paused("merge", pending))
		}
		if forward {
			logf("%s: fast-forwarded", c.name)
		} else {
			logf("%s: merged both histories", c.name)
		}
	}
	return nil
}

func (w *Workspace) publish() (bool, error) {
	// Only the managed remotes may receive a push. Disable implicit recursive
	// pushes even when the user has submodule.recurse enabled globally.
	for _, r := range append(w.children, w.root) {
		if err := r.checkOrigin(true); err != nil {
			return false, err
		}
		if err := r.requireClean(r == w.root); err != nil {
			return false, err
		}
		published, err := r.ancestor("HEAD", upstream)
		if err != nil {
			return false, err
		}
		if published {
			continue
		}
		if ok, err := r.ancestor(upstream, "HEAD"); err != nil {
			return false, err
		} else if !ok {
			return false, fmt.Errorf("%s: remote history is missing locally, refusing to push", r.name)
		}
		logf("pushing %s to origin/main", r.name)
		// Check reachability before publishing a parent with new gitlinks.
		// Explicit check mode never starts implicit pushes to other projects.
		out, err := r.git("push", "--porcelain", "--recurse-submodules=check", "origin", "refs/heads/main:refs/heads/main")
		if err != nil {
			retry := strings.Contains(out, "[rejected] (non-fast-forward)") || strings.Contains(out, "[rejected] (fetch first)")
			return retry, fmt.Errorf("publish failed, local commits retained: %w", err)
		}
	}
	logf("all managed changes published")
	return false, nil
}
