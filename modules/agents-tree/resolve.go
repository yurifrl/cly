package agentstree

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	ompsummary "github.com/yurifrl/cly/modules/omp/summary"
	"github.com/yurifrl/cly/pkg/sessionstore"
)

// candidate is a process whose executable matched a kind, with what a
// resolver may use to find its session.
type candidate struct {
	proc *proc
	// args are the process's own args, then the args its launcher ancestors
	// passed after the agent's name (see procTable.launchArgs).
	args [][]string
	// paneSessionFile is the session file Tern reports for the block the
	// process runs in (omp sets it through OSC 1337 SetUserVar).
	paneSessionFile string
	home            string
}

// info is what a resolver found about a session. Empty fields are unknown.
type info struct {
	sessionID, name, cwd string
}

// resolver recognises one agent kind and resolves a process's session.
// matchExe is a cheap test on the ps snapshot; resolve may still reject the
// process (ok false) once its arguments are known.
type resolver interface {
	kind() string
	matchExe(exe string) bool
	resolve(c candidate) (inf info, ok bool)
}

// resolvers are the agent kinds the scan looks for.
var resolvers = []resolver{claudeResolver{}, ompResolver{}, piResolver{}}

// claude: the real binary (not the `headroom wrap claude` python wrapper)
// writes ~/.claude/sessions/<pid>.json with sessionId, name, cwd and
// procStart. A file whose procStart is not this process's start time was left
// by a dead process whose pid got reused, and is ignored. Without a valid
// file the id comes from --resume / --session-id on the argv (Tern's ACP
// view starts claude with --resume=<id>).
type claudeResolver struct{}

func (claudeResolver) kind() string { return KindClaude }

func (claudeResolver) matchExe(exe string) bool { return base(exe) == "claude" }

func (claudeResolver) resolve(c candidate) (info, bool) {
	path := filepath.Join(c.home, ".claude", "sessions", strconv.Itoa(c.proc.pid)+".json")
	if data, err := os.ReadFile(path); err == nil {
		var rec struct {
			SessionID string `json:"sessionId"`
			Name      string `json:"name"`
			CWD       string `json:"cwd"`
			ProcStart string `json:"procStart"`
		}
		if json.Unmarshal(data, &rec) == nil && rec.SessionID != "" && sameStart(rec.ProcStart, c.proc.start) {
			return info{sessionID: rec.SessionID, name: rec.Name, cwd: rec.CWD}, true
		}
	}
	return info{sessionID: flagValue(c.args[:1], "--resume", "-r", "--session-id")}, true
}

// sameStart compares claude's procStart ("Wed Dec  2 01:50:16 2026", UTC, as
// `TZ=UTC ps -o lstart` prints it) with the process start time. Unknown on
// either side counts as the same.
func sameStart(procStart string, start time.Time) bool {
	if procStart == "" || start.IsZero() {
		return true
	}
	t, err := time.ParseInLocation(time.ANSIC, procStart, time.UTC)
	if err != nil {
		return true
	}
	d := start.Unix() - t.Unix()
	return d >= -1 && d <= 1
}

// omp: Tern's pane session file is the live one (omp updates it when the
// session changes); else the session file or id omp was started with
// (--restore, --resume, --session). Tern installs omp as
// .../omp/versions/<version>, so the executable name is not always "omp";
// its background worker daemon is not an agent. The npm package is a script
// bun runs (`bun .../bin/omp --resume f`), so a bun process is omp when its
// script is.
type ompResolver struct{}

func (ompResolver) kind() string { return KindOmp }

func (ompResolver) matchExe(exe string) bool {
	return base(exe) == "omp" || base(exe) == "bun" || strings.Contains(exe, "/omp/versions/")
}

func (ompResolver) resolve(c candidate) (info, bool) {
	if base(c.proc.exe) == "bun" && (len(c.proc.args) == 0 || base(c.proc.args[0]) != "omp") {
		return info{}, false
	}
	for _, a := range c.proc.args {
		if a == "__omp_worker_daemon" {
			return info{}, false
		}
	}
	ref := c.paneSessionFile
	if ref == "" {
		ref = flagValue(c.args, "--restore", "--resume", "-r", "--session")
	}
	path := sessionPath(ref, sessionstore.OmpDir(c.home))
	if path == "" {
		return info{sessionID: ref}, true
	}
	h := sessionstore.ReadHeader(path)
	return info{sessionID: orDefault(h.ID, sessionstore.IDFromPath(path)), name: ompsummary.TranscriptTitle(path), cwd: h.CWD}, true
}

// pi: pi replaces its argv with its process title ("pi") and keeps no
// per-process state, so the session is only known from the flags a launcher
// above it (`cly pi`, a wrapper) passed: --session <path|id> or
// --session-id <id>; --name gives the name when the session file has none.
// A pi started bare in a shell resolves to an empty session id.
type piResolver struct{}

func (piResolver) kind() string { return KindPi }

func (piResolver) matchExe(exe string) bool { return base(exe) == "pi" }

func (piResolver) resolve(c candidate) (info, bool) {
	inf := info{name: flagValue(c.args, "--name", "-n")}
	ref := flagValue(c.args, "--session", "--session-id")
	path := sessionPath(ref, sessionstore.PiDir(c.home))
	if path == "" {
		inf.sessionID = ref
		return inf, true
	}
	h := sessionstore.ReadHeader(path)
	inf.sessionID = orDefault(h.ID, sessionstore.IDFromPath(path))
	inf.cwd = h.CWD
	if name := sessionstore.PiSessionName(path); name != "" {
		inf.name = name
	}
	return inf, true
}

// sessionPath turns a session reference (a file path or an id) into a file
// under root; "" when it names no file there.
func sessionPath(ref, root string) string {
	if ref == "" {
		return ""
	}
	if isSessionPath(ref) {
		return ref
	}
	return sessionstore.FindFile(root, ref)
}

func isSessionPath(ref string) bool {
	return strings.Contains(ref, "/") || strings.HasSuffix(ref, ".jsonl")
}

// orDefault returns v, or def when v is empty.
func orDefault(v, def string) string {
	if v != "" {
		return v
	}
	return def
}
