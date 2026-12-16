package agentstree

import (
	"bufio"
	"bytes"
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

// proc is one process. pid, ppid and exe come from the ps snapshot; args,
// panes and start are read from the kernel on first use (see procTable.load),
// so only agent candidates and their ancestors are ever read.
type proc struct {
	pid, ppid int
	exe       string   // ps comm: executable path or name
	args      []string // exact arguments after argv[0]
	panes     []string // block variables of the environment (see anchorEnv)
	start     time.Time
	loaded    bool
}

// procTable is the ps snapshot keyed by pid, with a lazy kernel reader.
type procTable struct {
	byPID map[int]*proc
	info  func(pid int) (procInfo, error)
}

// psComm lists every process; comm is the last column because executable
// paths can hold spaces.
var psComm = []string{"-axww", "-o", "pid=,ppid=,comm="}

func snapshotProcs(ctx context.Context, s sys) (*procTable, error) {
	out, err := s.run(ctx, "ps", psComm...)
	if err != nil {
		return nil, err
	}
	return parseProcs(out, s.procInfo), nil
}

func parseProcs(out []byte, info func(int) (procInfo, error)) *procTable {
	pt := &procTable{byPID: map[int]*proc{}, info: info}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		pt.byPID[pid] = &proc{pid: pid, ppid: ppid, exe: strings.Join(f[2:], " ")}
	}
	return pt
}

// sorted returns the processes by pid.
func (pt *procTable) sorted() []*proc {
	out := make([]*proc, 0, len(pt.byPID))
	for _, p := range pt.byPID {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pid < out[j].pid })
	return out
}

// load reads p's argv, panes and start time once. A process the kernel will
// not describe (another user's, or gone) keeps empty values.
func (pt *procTable) load(p *proc) *proc {
	if p.loaded {
		return p
	}
	p.loaded = true
	if info, err := pt.info(p.pid); err == nil {
		if len(info.argv) > 0 {
			p.args = info.argv[1:]
		}
		p.panes, p.start = info.panes, info.start
	}
	return p
}

// parent returns p's loaded parent, or nil at the top.
func (pt *procTable) parent(p *proc) *proc {
	if p.ppid <= 1 || p.ppid == p.pid {
		return nil
	}
	if q, ok := pt.byPID[p.ppid]; ok {
		return pt.load(q)
	}
	return nil
}

// anchor returns the key of the block a process runs in: its own block
// variable when that names a known block, else the nearest ancestor's (a
// program that scrubbed its environment still descends from the block's
// shell). "" when it runs in no known block.
func (pt *procTable) anchor(p *proc, known func(string) bool) string {
	for i := 0; p != nil && i < 64; i++ {
		for _, key := range pt.load(p).panes {
			if known(key) {
				return key
			}
		}
		p = pt.parent(p)
	}
	return ""
}

// launchArgs returns p's own args followed by the args each launcher
// ancestor passed after the kind (`cly pi -n x`, `headroom wrap omp --
// --resume f`). Launchers matter for pi, which overwrites its own argv with
// its process title, leaving flags readable only on the processes above it.
// The walk stops at the first ancestor that is not a launcher, such as the
// block's shell.
func (pt *procTable) launchArgs(p *proc, kind string) [][]string {
	sets := [][]string{pt.load(p).args}
	for i := 0; i < 8; i++ {
		p = pt.parent(p)
		if p == nil {
			break
		}
		after, ok := launcherArgs(p.args, kind)
		if !ok {
			break
		}
		sets = append(sets, after)
	}
	return sets
}

// launcherArgs reports whether args launch kind, as `<launcher> kind ...`
// (cly pi) or `<launcher> wrap kind ...` (headroom wrap omp; headroom is a
// python script, so its own path may come first), and returns what follows
// kind.
func launcherArgs(args []string, kind string) ([]string, bool) {
	if len(args) > 0 && args[0] == kind {
		return args[1:], true
	}
	for i := 0; i <= 1 && i+1 < len(args); i++ {
		if args[i] == "wrap" && args[i+1] == kind {
			return args[i+2:], true
		}
	}
	return nil, false
}

// flagValue returns the value of the first of names found in any arg set,
// accepting both "--flag value" and "--flag=value". A following argument
// that starts with "-" is another flag, not a value.
func flagValue(sets [][]string, names ...string) string {
	for _, args := range sets {
		for i, a := range args {
			for _, n := range names {
				if a == n && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					return args[i+1]
				}
				if v, ok := strings.CutPrefix(a, n+"="); ok && v != "" {
					return v
				}
			}
		}
	}
	return ""
}

// base returns the last path element of an executable path.
func base(exe string) string {
	if i := strings.LastIndex(exe, "/"); i >= 0 {
		return exe[i+1:]
	}
	return exe
}
