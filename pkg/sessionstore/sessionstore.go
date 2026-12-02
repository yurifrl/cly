// Package sessionstore reads the on-disk session storage the coding agents
// share a format for: omp (~/.omp/agent/sessions) and pi
// (~/.pi/agent/sessions) keep one "<timestamp>_<id>.jsonl" per session under
// a directory per working directory, starting with a {"type":"session"}
// record; claude transcripts (~/.claude/projects/<dir>/<id>.jsonl) carry a
// cwd near the top too.
package sessionstore

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// OmpDir is omp's session root under home.
func OmpDir(home string) string { return filepath.Join(home, ".omp", "agent", "sessions") }

// PiDir is pi's session root under home.
func PiDir(home string) string { return filepath.Join(home, ".pi", "agent", "sessions") }

// FindFile resolves a session id to its file under root: root/*/*_<id>.jsonl,
// else root/*/<id>.jsonl. When several match (the same id under several cwd
// directories) the newest is the live one. "" when none.
func FindFile(root, id string) string {
	if root == "" || id == "" {
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(root, "*", "*_"+id+".jsonl"))
	if len(matches) == 0 {
		matches, _ = filepath.Glob(filepath.Join(root, "*", id+".jsonl"))
	}
	best := ""
	var bestMod int64
	for _, m := range matches {
		fi, err := os.Stat(m)
		if err != nil {
			continue
		}
		if mod := fi.ModTime().UnixNano(); best == "" || mod > bestMod {
			best, bestMod = m, mod
		}
	}
	return best
}

// IDFromPath reads the id from a session file name: "<timestamp>_<id>.jsonl"
// gives id, any other "<name>.jsonl" gives name.
func IDFromPath(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if i := strings.LastIndex(stem, "_"); i >= 0 {
		return stem[i+1:]
	}
	return stem
}

// Header is what a session file says about itself in its first lines.
type Header struct {
	ID  string // id of the {"type":"session"} record (omp, pi)
	CWD string // first cwd recorded (omp, pi, claude)
}

// headerLines is how many lines ReadHeader looks at; omp puts a title record
// before the session record, claude a few summary lines before the first cwd.
const headerLines = 5

// ReadHeader reads the session id and cwd from the first lines of a session
// file. Zero Header when the file is missing or has neither.
func ReadHeader(path string) Header {
	f, err := os.Open(path)
	if err != nil {
		return Header{}
	}
	defer f.Close()
	var h Header
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 4*1024*1024)
	for i := 0; i < headerLines && sc.Scan(); i++ {
		var rec struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			CWD  string `json:"cwd"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		if h.CWD == "" {
			h.CWD = rec.CWD
		}
		if h.ID == "" && rec.Type == "session" {
			h.ID = rec.ID
		}
		if h.ID != "" && h.CWD != "" {
			break
		}
	}
	return h
}

// PiSessionName is the name of the last session_info record in a pi session
// file (pi writes one whenever the session is named). "" when unnamed.
func PiSessionName(path string) string {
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
