package agentstree

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"
)

// Proc is one process from the ps snapshot.
type Proc struct {
	PID  int
	PPID int
	Exe  string   // ps comm: executable path or name
	Args []string // arguments after argv[0], split on spaces
	Pane int64    // TERN_PANE from the process environment, 0 when absent
}

// procTable is the ps snapshot keyed by pid.
type procTable map[int]Proc

// psArgs are the three ps calls the snapshot is built from. comm must be the
// last column of its own call because executable paths can hold spaces;
// command is fetched with and without the environment so the environment
// part (where TERN_PANE lives) is cut off exactly, and nothing else of it is
// kept.
var (
	psComm    = []string{"-axww", "-o", "pid=,ppid=,comm="}
	psCommand = []string{"-axww", "-o", "pid=,command="}
	psEnv     = []string{"-axwwE", "-o", "pid=,command="}
)

func snapshotProcs(sys Sys) (procTable, error) {
	commOut, err := sys.Run("ps", psComm...)
	if err != nil {
		return nil, err
	}
	cmdOut, err := sys.Run("ps", psCommand...)
	if err != nil {
		return nil, err
	}
	envOut, err := sys.Run("ps", psEnv...)
	if err != nil {
		return nil, err
	}
	return parseProcs(commOut, cmdOut, envOut), nil
}

func parseProcs(commOut, cmdOut, envOut []byte) procTable {
	commands := pidLines(cmdOut)
	withEnv := pidLines(envOut)
	procs := procTable{}
	sc := bufio.NewScanner(bytes.NewReader(commOut))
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
		exe := strings.Join(f[2:], " ")
		command := commands[pid]
		procs[pid] = Proc{
			PID:  pid,
			PPID: ppid,
			Exe:  exe,
			Args: splitArgs(command, exe),
			Pane: envPane(command, withEnv[pid]),
		}
	}
	return procs
}

// pidLines maps "<pid> <rest>" lines to rest.
func pidLines(out []byte) map[int]string {
	m := map[int]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := strings.TrimLeft(sc.Text(), " ")
		pidStr, rest, _ := strings.Cut(line, " ")
		pid, err := strconv.Atoi(pidStr)
		if err != nil {
			continue
		}
		m[pid] = rest
	}
	return m
}

// splitArgs drops argv[0] from command. argv[0] is usually the executable
// path (which may hold spaces), so it is cut as a prefix when it matches.
func splitArgs(command, exe string) []string {
	if exe != "" && strings.HasPrefix(command, exe) {
		return strings.Fields(command[len(exe):])
	}
	f := strings.Fields(command)
	if len(f) == 0 {
		return nil
	}
	return f[1:]
}

// envPane reads TERN_PANE from the environment part of a `ps -E` line: the
// part after the plain command line.
func envPane(command, withEnv string) int64 {
	env, ok := strings.CutPrefix(withEnv, command)
	if !ok {
		return 0
	}
	for _, kv := range strings.Fields(env) {
		if v, ok := strings.CutPrefix(kv, "TERN_PANE="); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}

// anchor returns the Tern block a process runs in: its own TERN_PANE when
// that is a known block, else the nearest ancestor's (a program that
// scrubbed its environment still descends from the block's shell).
func (pt procTable) anchor(p Proc, known func(int64) bool) int64 {
	for i := 0; i < 64; i++ {
		if p.Pane != 0 && known(p.Pane) {
			return p.Pane
		}
		parent, ok := pt[p.PPID]
		if !ok || p.PPID == p.PID || p.PPID <= 1 {
			return 0
		}
		p = parent
	}
	return 0
}

// launchArgs returns p's own args followed by the args each launcher
// ancestor passed after the kind token (`cly pi -n x`, `headroom wrap omp --
// --resume f`). Launchers matter for pi, which overwrites its own argv with
// its process title, leaving flags readable only on the processes above it.
func (pt procTable) launchArgs(p Proc, kind string) [][]string {
	sets := [][]string{p.Args}
	for i := 0; i < 8; i++ {
		parent, ok := pt[p.PPID]
		if !ok || p.PPID <= 1 {
			break
		}
		after, ok := argsAfter(parent.Args, kind)
		if !ok {
			break
		}
		sets = append(sets, after)
		p = parent
	}
	return sets
}

func argsAfter(args []string, token string) ([]string, bool) {
	for i, a := range args {
		if a == token {
			return args[i+1:], true
		}
	}
	return nil, false
}

// flagValue returns the value of the first of names found in any arg set,
// accepting both "--flag value" and "--flag=value".
func flagValue(sets [][]string, names ...string) string {
	for _, args := range sets {
		for i, a := range args {
			for _, n := range names {
				if a == n && i+1 < len(args) {
					return args[i+1]
				}
				if v, ok := strings.CutPrefix(a, n+"="); ok {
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
