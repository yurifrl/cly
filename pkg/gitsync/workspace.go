package gitsync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yurifrl/cly/pkg/gitremote"
)

type Workspace struct {
	root     repo
	children []repo
	key      string
}

func Open(dir string) (*Workspace, error) {
	s, err := LoadSettings()
	if err != nil {
		return nil, err
	}
	return OpenWith(dir, s)
}

// OpenWith uses committed submodule declarations. A changed checkout or a
// different local origin must not redirect automatic publishing.
func OpenWith(dir string, s Settings) (*Workspace, error) {
	if len(s.Repositories) == 0 {
		return nil, nil
	}
	r := repo{dir: dir, name: "workspace"}
	url, err := r.git("remote", "get-url", "origin")
	if exitCode(err, 2) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !s.Allows(url) {
		return nil, nil
	}
	root, err := r.git("rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	r = repo{root, filepath.Base(root), gitremote.Canonical(url)}
	w := &Workspace{root: r, key: time.Now().UTC().Format("20060102T150405.000000000Z")}
	pins, err := r.pins("HEAD")
	if err != nil || len(pins) == 0 {
		return w, err
	}
	config, err := r.git("config", "-z", "--blob", "HEAD:.gitmodules", "--get-regexp", "^submodule[.].*[.](url|path|branch)$")
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	for line := range strings.SplitSeq(config, "\x00") {
		name, value, ok := strings.Cut(line, "\n")
		if ok {
			values[name] = value
		}
	}
	for k, path := range values {
		if !strings.HasSuffix(k, ".path") || pins[path] == "" {
			continue
		}
		name := strings.TrimSuffix(k, ".path")
		childURL := gitremote.Canonical(values[name+".url"])
		if !s.owns(r.remote, childURL) {
			continue
		}
		if branch := values[name+".branch"]; branch != "" && branch != "main" && branch != "." {
			continue
		}
		child := repo{filepath.Join(root, path), path, childURL}
		if _, err := os.Stat(filepath.Join(child.dir, ".git")); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		if err := child.checkOrigin(false); err != nil {
			return nil, err
		}
		w.children = append(w.children, child)
	}
	slices.SortFunc(w.children, func(a, b repo) int { return strings.Compare(a.name, b.name) })
	return w, nil
}

func (w *Workspace) Managed(path string) bool {
	for _, child := range w.children {
		if child.name == path {
			return true
		}
	}
	return false
}

// Prepare is entirely local. Do not fetch before gc has saved the user's edits.
func (w *Workspace) Prepare() error {
	if err := w.root.checkOperation(); err != nil {
		return err
	}
	branch, err := w.root.git("rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return err
	}
	if branch != "main" {
		return fmt.Errorf("%s: sync requires main, found %s (use --no-sync to bypass)", w.root.name, branch)
	}
	staged, err := w.root.git("diff", "--cached", "--raw", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(staged, "\n") {
		if strings.HasPrefix(line, ":160000 ") || strings.HasPrefix(line, ":000000 160000 ") {
			return fmt.Errorf("review staged submodule changes before syncing: %s", line)
		}
	}
	pins, err := w.root.pins("HEAD")
	if err != nil {
		return err
	}
	for _, child := range w.children {
		if err := child.checkOperation(); err != nil {
			return err
		}
		branch, err := child.git("rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return err
		}
		switch branch {
		case "main":
		case "HEAD":
			head, err := child.git("rev-parse", "HEAD")
			if err != nil {
				return err
			}
			main, err := child.git("rev-parse", "--verify", "--quiet", "refs/heads/main")
			if err != nil && !exitCode(err, 1) {
				return err
			}
			// A stopped pull can leave a clean checkout detached at the
			// previous revision. Only move it if its history is accounted for.
			if head != pins[child.name] && head != main {
				if err := child.requireClean(false); err != nil {
					return err
				}
				contained, err := child.ancestor(head, pins[child.name])
				if err != nil {
					return err
				}
				if !contained {
					return fmt.Errorf("%s: unexpected detached work, preserve it and switch to main first", child.name)
				}
			}
			// Never move an existing branch backwards or check out over dirty files.
			if main != "" && main != head {
				if err := child.requireClean(false); err != nil {
					return err
				}
				if ok, err := child.ancestor(main, head); err != nil {
					return err
				} else if !ok {
					if ok, err := child.ancestor(head, main); err != nil {
						return err
					} else if !ok {
						return fmt.Errorf("%s: detached pin and main have diverged", child.name)
					}
				}
			}
			args := []string{"switch", "main"}
			if main == "" {
				args = []string{"switch", "-c", "main"}
			}
			if _, err := child.git(args...); err != nil {
				return err
			}
			if main != "" && main != head {
				if _, err := child.git("merge", "--ff-only", head); err != nil {
					return err
				}
			}
			logf("%s: reattached recorded checkout to main", child.name)
		default:
			return fmt.Errorf("%s: unexpected branch %s, refusing to publish it as main", child.name, branch)
		}
	}
	return nil
}

// RecordLocal commits only verified forward moves. A checkout behind its
// recorded pin is never evidence that the user intended to roll back.
func (w *Workspace) RecordLocal() error {
	pins, err := w.root.pins("HEAD")
	if err != nil {
		return err
	}
	var paths, revisions []string
	for _, child := range w.children {
		head, err := child.git("rev-parse", "HEAD")
		if err != nil {
			return err
		}
		pin := pins[child.name]
		if pin == head {
			continue
		}
		if pin == "" {
			return fmt.Errorf("%s: submodule removed during sync", child.name)
		}
		if _, err := child.git("cat-file", "-e", pin+"^{commit}"); err != nil {
			logf("%s: pin unavailable locally, deferring until fetch (%v)", child.name, err)
			continue
		}
		ok, err := child.ancestor(pin, head)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		paths = append(paths, child.name)
		revisions = append(revisions, head)
	}
	if len(paths) == 0 {
		return nil
	}
	logf("recording submodule revisions: %s", strings.Join(paths, ", "))
	// An index-only update pins the exact validated SHAs, even if a child
	// checkout advances during a hook. Refuse to include anyone else's staging.
	if _, err = w.root.git("diff", "--cached", "--quiet", "--ignore-submodules=none"); err != nil {
		return fmt.Errorf("index changed before recording submodules: %w", err)
	}
	args := []string{"update-index"}
	for i, path := range paths {
		args = append(args, "--cacheinfo", "160000", revisions[i], path)
	}
	if _, err = w.root.git(args...); err != nil {
		return err
	}
	title, body, err := SubmoduleMessage(w.root.dir, paths)
	if err == nil {
		_, err = w.root.git("commit", "-m", title, "-m", body)
	}
	if err != nil {
		_, restoreErr := w.root.git(append([]string{"--literal-pathspecs", "restore", "--staged", "--"}, paths...)...)
		return errors.Join(err, restoreErr)
	}
	return nil
}
