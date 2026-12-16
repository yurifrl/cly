package agentstree

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// inspectFixture is trimmed `tern inspect --json` output: two sessions, a
// tab with two blocks (one a browser block), and an omp pane.
const inspectFixture = `{
  "clients": [{"window": "", "kind": "window"}, {"window": "", "kind": "script"}],
  "detached": [],
  "panes": [
    {"pane": 101, "omp_session_file": null},
    {"pane": 201, "omp_session_file": "OMPFILE"}
  ],
  "sessions": [
    {"id": 17, "name": "WIP", "shown": true, "tabs": [
      {"id": 100, "number": 1, "name": null, "blocks": [
        {"id": 101, "title": "Emails", "cwd": "/w/mail", "program": "/bin/fish", "focused": true},
        {"id": 102, "title": "", "cwd": "/w/mail", "program": "", "browser": "http://localhost:1", "focused": false}
      ]},
      {"id": 110, "number": 2, "name": "Named", "blocks": [
        {"id": 111, "title": "shell", "cwd": "/w/x", "focused": true}
      ]}
    ]},
    {"id": 18, "name": "Budget", "shown": false, "tabs": [
      {"id": 200, "number": 1, "name": null, "blocks": [
        {"id": 201, "title": "omp work", "cwd": "/w/budget", "focused": true}
      ]}
    ]}
  ]
}`

// psRow is one process of the fake system.
type psRow struct {
	pid, ppid int
	exe       string   // ps comm
	argv      []string // exact argv, argv[0] included
	pane      int64    // TERN_PANE, 0 for none
	rex       string   // REX_BLOCK, "" for none
	start     time.Time
}

// procArgs2 builds a kern.procargs2 buffer. Every environment also holds a
// secret that must never come out of the scan.
func procArgs2(exe string, argv []string, pane int64, rex string) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, int32(len(argv)))
	b.WriteString(exe)
	b.Write([]byte{0, 0, 0, 0})
	for _, a := range argv {
		b.WriteString(a)
		b.WriteByte(0)
	}
	env := []string{"HOME=/h", "SECRET=x", "TOKEN=hunter2"}
	if pane != 0 {
		env = append(env, fmt.Sprintf("TERN_PANE=%d", pane))
	}
	if rex != "" {
		env = append(env, "REX_BLOCK="+rex)
	}
	for _, kv := range env {
		b.WriteString(kv)
		b.WriteByte(0)
	}
	b.WriteByte(0)
	return b.Bytes()
}

// fakeSys answers tern and ps from fixtures, describes processes through the
// real procargs2 parser, and reads files under home.
func fakeSys(t *testing.T, home, inspect string, rows []psRow) sys {
	t.Helper()
	var comm strings.Builder
	byPID := map[int]psRow{}
	for _, r := range rows {
		fmt.Fprintf(&comm, "%5d %5d %s\n", r.pid, r.ppid, r.exe)
		byPID[r.pid] = r
	}
	return sys{
		home: home,
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "tern":
				return []byte(inspect), nil
			case "ps":
				return []byte(comm.String()), nil
			}
			return nil, fmt.Errorf("unexpected command %s %v", name, args)
		},
		procInfo: func(pid int) (procInfo, error) {
			r, ok := byPID[pid]
			if !ok {
				return procInfo{}, errors.New("no such process")
			}
			argv, panes := parseProcArgs(procArgs2(r.exe, r.argv, r.pane, r.rex))
			return procInfo{argv: argv, panes: panes, start: r.start}, nil
		},
	}
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// claudeStart is the start time claude session fixtures record.
var claudeStart = time.Date(2026, 12, 2, 1, 50, 16, 0, time.UTC)

func writeClaudeSession(t *testing.T, home string, pid int, id, name, cwd string, start time.Time) {
	t.Helper()
	writeFile(t, filepath.Join(home, ".claude", "sessions", fmt.Sprintf("%d.json", pid)),
		fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":%q,"name":%q,"procStart":%q,"status":"idle"}`,
			pid, id, cwd, name, start.Format(time.ANSIC)))
}

func writeOmpSession(t *testing.T, home, id, title, cwd string) string {
	t.Helper()
	return writeFile(t, filepath.Join(home, ".omp", "agent", "sessions", "-w", "2026-11-30T11-20-22-408Z_"+id+".jsonl"),
		fmt.Sprintf(`{"type":"title","v":1,"title":%q,"source":"auto"}
{"type":"session","version":3,"id":%q,"cwd":%q,"title":%q}
{"type":"message","id":"a"}
`, title, id, cwd, title))
}

func writePiSession(t *testing.T, home, id, cwd string, names ...string) string {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"session","version":3,"id":%q,"cwd":%q}`+"\n", id, cwd)
	for _, n := range names {
		fmt.Fprintf(&b, `{"type":"session_info","name":%q}`+"\n", n)
	}
	return writeFile(t, filepath.Join(home, ".pi", "agent", "sessions", "--w--", "2026-10-20T12-33-30-421Z_"+id+".jsonl"), b.String())
}
