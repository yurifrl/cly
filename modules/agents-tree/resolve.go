package agentstree

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	ompsummary "github.com/yurifrl/cly/modules/omp/summary"
)

// Candidate is a matched agent process with what a resolver may use to find
// its session.
type Candidate struct {
	Proc Proc
	// Args are the process's own args, then the args its launcher ancestors
	// passed after the agent's name (see procTable.launchArgs).
	Args [][]string
	// PaneSessionFile is the session file Tern reports for the block the
	// process runs in (omp sets it through OSC 1337 SetUserVar).
	PaneSessionFile string
	Home            string
}

// Info is what a resolver found about a session. Empty fields are unknown.
type Info struct {
	SessionID string
	Name      string
	CWD       string
}

// Resolver recognises one agent kind and resolves a process's session.
type Resolver interface {
	Kind() string
	Match(p Proc) bool
	Resolve(c Candidate) Info
}

// Resolvers are the agent kinds the scan looks for.
var Resolvers = []Resolver{claudeResolver{}, ompResolver{}, piResolver{}}

// claude: the real binary (not the `headroom wrap claude` python wrapper)
// writes ~/.claude/sessions/<pid>.json with sessionId, name and cwd. A
// process without one falls back to --resume / --session-id on its argv
// (Tern's ACP view starts claude with --resume=<id>).
type claudeResolver struct{}

func (claudeResolver) Kind() string { return "claude" }

func (claudeResolver) Match(p Proc) bool { return base(p.Exe) == "claude" }

func (claudeResolver) Resolve(c Candidate) Info {
	path := filepath.Join(c.Home, ".claude", "sessions", strconv.Itoa(c.Proc.PID)+".json")
	if data, err := os.ReadFile(path); err == nil {
		var rec struct {
			PID       int    `json:"pid"`
			SessionID string `json:"sessionId"`
			Name      string `json:"name"`
			CWD       string `json:"cwd"`
		}
		if json.Unmarshal(data, &rec) == nil && rec.PID == c.Proc.PID && rec.SessionID != "" {
			return Info{SessionID: rec.SessionID, Name: rec.Name, CWD: rec.CWD}
		}
	}
	if len(c.Args) == 0 {
		return Info{}
	}
	return Info{SessionID: flagValue(c.Args[:1], "--resume", "-r", "--session-id")}
}

// omp: Tern's pane session file is the live one (omp updates it when the
// session changes); else the session file or id omp was started with
// (--restore, --resume, --session). Tern installs omp as
// .../omp/versions/<version>, so the executable name is not always "omp";
// its background worker daemon is not an agent.
type ompResolver struct{}

func (ompResolver) Kind() string { return "omp" }

func (ompResolver) Match(p Proc) bool {
	if base(p.Exe) != "omp" && !strings.Contains(p.Exe, "/omp/versions/") {
		return false
	}
	for _, a := range p.Args {
		if a == "__omp_worker_daemon" {
			return false
		}
	}
	return true
}

func (ompResolver) Resolve(c Candidate) Info {
	ref := c.PaneSessionFile
	if ref == "" {
		ref = flagValue(c.Args, "--restore", "--resume", "-r", "--session")
	}
	if !isSessionPath(ref) {
		return Info{SessionID: ref}
	}
	h := readSessionHeader(ref)
	return Info{SessionID: orDefault(h.ID, idFromFileName(ref)), Name: ompsummary.TranscriptTitle(ref), CWD: h.CWD}
}

// pi: pi replaces its argv with its process title ("pi") and keeps no
// per-process state, so the session is only known from the flags a launcher
// above it (`cly pi`, a wrapper) passed: --session <path|id> or
// --session-id <id>; --name gives the name when the session file has none.
// A pi started bare in a shell resolves to an empty session id.
type piResolver struct{}

func (piResolver) Kind() string { return "pi" }

func (piResolver) Match(p Proc) bool { return base(p.Exe) == "pi" }

func (piResolver) Resolve(c Candidate) Info {
	info := Info{Name: flagValue(c.Args, "--name", "-n")}
	ref := flagValue(c.Args, "--session", "--session-id")
	if ref == "" {
		return info
	}
	path := ref
	if !isSessionPath(ref) {
		info.SessionID = ref
		matches, _ := filepath.Glob(filepath.Join(c.Home, ".pi", "agent", "sessions", "*", "*"+ref+".jsonl"))
		if len(matches) != 1 {
			return info
		}
		path = matches[0]
	}
	h := readSessionHeader(path)
	info.SessionID = orDefault(h.ID, orDefault(info.SessionID, idFromFileName(path)))
	info.CWD = h.CWD
	if name := piSessionName(path); name != "" {
		info.Name = name
	}
	return info
}

func isSessionPath(ref string) bool {
	return strings.Contains(ref, "/") || strings.HasSuffix(ref, ".jsonl")
}

// sessionHeader is the {"type":"session"} record omp and pi write near the
// top of a session file.
type sessionHeader struct {
	ID  string `json:"id"`
	CWD string `json:"cwd"`
}

func readSessionHeader(path string) sessionHeader {
	f, err := os.Open(path)
	if err != nil {
		return sessionHeader{}
	}
	defer f.Close()
	const preamble = 8 << 10
	sc := bufio.NewScanner(io.LimitReader(f, preamble))
	sc.Buffer(make([]byte, 1024), preamble)
	for sc.Scan() {
		var rec struct {
			Type string `json:"type"`
			sessionHeader
		}
		if json.Unmarshal(sc.Bytes(), &rec) == nil && rec.Type == "session" {
			return rec.sessionHeader
		}
	}
	return sessionHeader{}
}

// piSessionName is the name of the last session_info record (pi writes one
// whenever the session is named).
func piSessionName(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	name := ""
	for _, line := range bytes.Split(data, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"session_info"`)) {
			continue
		}
		var rec struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.Type == "session_info" && rec.Name != "" {
			name = rec.Name
		}
	}
	return name
}

// idFromFileName reads the id from "<timestamp>_<id>.jsonl".
func idFromFileName(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if i := strings.LastIndex(stem, "_"); i >= 0 {
		return stem[i+1:]
	}
	return ""
}

func orDefault(v, def string) string {
	if v != "" {
		return v
	}
	return def
}
