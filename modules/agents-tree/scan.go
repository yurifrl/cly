package agentstree

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

// Sys is the outside world the scan reads: commands (tern, ps) and the home
// directory holding agent session storage. Tests swap both.
type Sys struct {
	Run  func(name string, args ...string) ([]byte, error)
	Home string
}

// DefaultSys runs real commands against the user's home.
func DefaultSys() Sys {
	home, _ := os.UserHomeDir()
	return Sys{
		Run:  func(name string, args ...string) ([]byte, error) { return exec.Command(name, args...).Output() },
		Home: home,
	}
}

// Scan builds the tree: Tern sessions of every window, then each agent
// process anchored to its block with its session resolved.
func Scan(sys Sys) (Tree, error) {
	sessions, err := ternSessions(sys)
	if err != nil {
		return Tree{}, err
	}
	procs, err := snapshotProcs(sys)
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

	tree := Tree{Sessions: sessions, Unanchored: []Agent{}}
	for _, p := range sortedProcs(procs) {
		for _, r := range Resolvers {
			if !r.Match(p) {
				continue
			}
			c := Candidate{Proc: p, Args: procs.launchArgs(p, r.Kind()), Home: sys.Home}
			b := blocks[procs.anchor(p, known)]
			if b != nil {
				c.PaneSessionFile = b.sessionFile
			}
			info := r.Resolve(c)
			a := Agent{Kind: r.Kind(), PID: p.PID, SessionID: info.SessionID, Name: info.Name, CWD: info.CWD}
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

func sortedProcs(pt procTable) []Proc {
	out := make([]Proc, 0, len(pt))
	for _, p := range pt {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out
}

// ternSessions reads every Tern window's sessions. `tern inspect` answers
// for one window at a time, so with several windows attached each is asked
// for by key.
func ternSessions(sys Sys) ([]Session, error) {
	first, err := ternInspectWindow(sys, nil)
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
	var all []Session
	seen := map[int64]bool{}
	for _, k := range keys {
		in, err := ternInspectWindow(sys, &k)
		if err != nil {
			return nil, err
		}
		for _, s := range in.sessions(k) {
			if !seen[s.ID] {
				seen[s.ID] = true
				all = append(all, s)
			}
		}
	}
	return all, nil
}

func ternInspectWindow(sys Sys, window *string) (ternInspect, error) {
	args := []string{"inspect", "--json"}
	if window != nil {
		args = append(args, "--window", *window)
	}
	out, err := sys.Run("tern", args...)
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
