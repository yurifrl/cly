package agentstree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// sys is the outside world the scan reads: commands (tern, rex, ps), the
// kernel's per-process info, the home directory holding agent session
// storage, and this process's environment. Tests swap all four.
type sys struct {
	getenv   func(string) string
	run      func(ctx context.Context, name string, args ...string) ([]byte, error)
	procInfo func(pid int) (procInfo, error)
	home     string
}

func defaultSys() sys {
	home, _ := os.UserHomeDir()
	return sys{
		getenv: os.Getenv,
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		},
		procInfo: readProcInfo,
		home:     home,
	}
}

// mux is one terminal multiplexer the scan can read sessions from. env is
// the variable it sets in every process of a block.
type mux struct {
	name, env string
	sessions  func(ctx context.Context, s sys) ([]Session, error)
}

var muxes = []mux{
	{name: MuxTern, env: "TERN_PANE", sessions: ternSessions},
	{name: MuxRex, env: "REX_BLOCK", sessions: rexSessions},
}

// muxSessions reads the sessions of the multiplexer this process runs in
// (its block variable is set); when that one fails, or outside both, of the
// first that answers. With none answering, the error is the first one's.
func muxSessions(ctx context.Context, s sys) (string, []Session, error) {
	order := make([]mux, 0, len(muxes))
	for _, inside := range []bool{true, false} {
		for _, m := range muxes {
			if (s.getenv != nil && s.getenv(m.env) != "") == inside {
				order = append(order, m)
			}
		}
	}
	var firstErr error
	for _, m := range order {
		sessions, err := m.sessions(ctx, s)
		if err == nil {
			return m.name, sessions, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return "", nil, firstErr
}

// Scan builds the tree: the multiplexer's sessions, then each agent
// process anchored to its block with its session resolved. kinds limits the
// scan to those agent kinds (KindClaude, KindOmp, KindPi); none means all.
func Scan(ctx context.Context, kinds ...string) (Tree, error) {
	return scan(ctx, defaultSys(), kinds...)
}

func scan(ctx context.Context, s sys, kinds ...string) (Tree, error) {
	muxName, sessions, err := muxSessions(ctx, s)
	if err != nil {
		return Tree{}, err
	}
	procs, err := snapshotProcs(ctx, s)
	if err != nil {
		return Tree{}, fmt.Errorf("ps: %w", err)
	}

	blocks := map[string]*Block{}
	for si := range sessions {
		for ti := range sessions[si].Tabs {
			for bi := range sessions[si].Tabs[ti].Blocks {
				b := &sessions[si].Tabs[ti].Blocks[bi]
				blocks[b.key] = b
			}
		}
	}
	known := func(key string) bool { return blocks[key] != nil }

	active := selectResolvers(kinds)
	tree := Tree{Mux: muxName, Sessions: sessions, Unanchored: []Agent{}}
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
		return ternInspect{}, muxError("tern", err)
	}
	return parseInspect(out)
}

// muxError turns a failed tern or rex call into one line.
func muxError(name string, err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%s not found in PATH", name)
	}
	msg := err.Error()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		msg = strings.SplitN(strings.TrimSpace(string(ee.Stderr)), "\n", 2)[0]
	}
	return fmt.Errorf("%s is not running or not reachable: %s", name, msg)
}
