package agentstree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// sys is the outside world the scan reads: commands (tern, ps), the kernel's
// per-process info, and the home directory holding agent session storage.
// Tests swap all three.
type sys struct {
	run      func(ctx context.Context, name string, args ...string) ([]byte, error)
	procInfo func(pid int) (procInfo, error)
	home     string
}

func defaultSys() sys {
	home, _ := os.UserHomeDir()
	return sys{
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		},
		procInfo: readProcInfo,
		home:     home,
	}
}

// Scan builds the tree: Tern sessions of every window, then each agent
// process anchored to its block with its session resolved. kinds limits the
// scan to those agent kinds (KindClaude, KindOmp, KindPi); none means all.
func Scan(ctx context.Context, kinds ...string) (Tree, error) {
	return scan(ctx, defaultSys(), kinds...)
}

func scan(ctx context.Context, s sys, kinds ...string) (Tree, error) {
	sessions, err := ternSessions(ctx, s)
	if err != nil {
		return Tree{}, err
	}
	procs, err := snapshotProcs(ctx, s)
	if err != nil {
		return Tree{}, fmt.Errorf("ps: %w", err)
	}

	blocks := map[int64]*Block{}
	for si := range sessions {
		for ti := range sessions[si].Tabs {
			for bi := range sessions[si].Tabs[ti].Blocks {
				b := &sessions[si].Tabs[ti].Blocks[bi]
				blocks[b.ID] = b
			}
		}
	}
	known := func(id int64) bool { return blocks[id] != nil }

	active := selectResolvers(kinds)
	tree := Tree{Sessions: sessions, Unanchored: []Agent{}}
	for _, p := range procs.sorted() {
		if err := ctx.Err(); err != nil {
			return Tree{}, err
		}
		for _, r := range active {
			if !r.matchExe(p.exe) {
				continue
			}
			c := candidate{proc: p, args: procs.launchArgs(p, r.kind()), home: s.home}
			b := blocks[procs.anchor(p, known)]
			if b != nil {
				c.paneSessionFile = b.sessionFile
			}
			inf, ok := r.resolve(c)
			if !ok {
				break
			}
			a := Agent{Kind: r.kind(), PID: p.pid, SessionID: inf.sessionID, Name: inf.name, CWD: inf.cwd}
			if b != nil {
				b.Agents = append(b.Agents, a)
			} else {
				tree.Unanchored = append(tree.Unanchored, a)
			}
			break
		}
	}
	return tree, nil
}

func selectResolvers(kinds []string) []resolver {
	if len(kinds) == 0 {
		return resolvers
	}
	var out []resolver
	for _, r := range resolvers {
		for _, k := range kinds {
			if r.kind() == k {
				out = append(out, r)
			}
		}
	}
	return out
}

// ternSessions reads every Tern window's sessions. `tern inspect` answers
// for one window at a time, so with several windows attached each is asked
// for by key.
func ternSessions(ctx context.Context, s sys) ([]Session, error) {
	first, err := ternInspectWindow(ctx, s, nil)
	if err != nil {
		return nil, err
	}
	keys := first.windowKeys()
	if len(keys) <= 1 {
		window := ""
		if len(keys) == 1 {
			window = keys[0]
		}
		return first.sessions(window), nil
	}
	all := []Session{}
	seen := map[int64]bool{}
	for _, k := range keys {
		in, err := ternInspectWindow(ctx, s, &k)
		if err != nil {
			return nil, err
		}
		for _, sess := range in.sessions(k) {
			if !seen[sess.ID] {
				seen[sess.ID] = true
				all = append(all, sess)
			}
		}
	}
	return all, nil
}

func ternInspectWindow(ctx context.Context, s sys, window *string) (ternInspect, error) {
	args := []string{"inspect", "--json"}
	if window != nil {
		args = append(args, "--window", *window)
	}
	out, err := s.run(ctx, "tern", args...)
	if err != nil {
		return ternInspect{}, ternError(err)
	}
	return parseInspect(out)
}

// ternError turns a failed tern call into one line.
func ternError(err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("tern not found in PATH")
	}
	msg := err.Error()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		msg = strings.SplitN(strings.TrimSpace(string(ee.Stderr)), "\n", 2)[0]
	}
	return fmt.Errorf("tern is not running or not reachable: %s", msg)
}
