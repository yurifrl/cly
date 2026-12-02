package agentstree

import (
	"testing"
	"time"
)

func TestClaudeResolver(t *testing.T) {
	home := t.TempDir()
	writeClaudeSession(t, home, 61668, "f45ab74d", "dotfiles-99", "/Users/u/DotFiles", claudeStart)
	r := claudeResolver{}

	live := &proc{pid: 61668, start: claudeStart.Add(400 * time.Millisecond)}
	got, _ := r.resolve(candidate{proc: live, args: [][]string{nil}, home: home})
	if got != (info{sessionID: "f45ab74d", name: "dotfiles-99", cwd: "/Users/u/DotFiles"}) {
		t.Fatalf("from sessions file: %+v", got)
	}

	// No sessions file: Tern's ACP view passes the id on the command line.
	acp := candidate{proc: &proc{pid: 1765}, args: [][]string{{"--output-format", "stream-json", "--resume=25da042a"}}, home: home}
	if got, _ := r.resolve(acp); got.sessionID != "25da042a" {
		t.Fatalf("from --resume: %+v", got)
	}

	// A file left by a dead claude whose pid was reused by a new claude that
	// has not written its own yet: the start times differ, so the stale
	// session is not reported; the new process's --resume is.
	writeClaudeSession(t, home, 777, "stale", "old", "/", claudeStart)
	reused := candidate{proc: &proc{pid: 777, start: claudeStart.Add(3 * time.Hour)}, args: [][]string{{"--resume", "fresh"}}, home: home}
	if got, _ := r.resolve(reused); got != (info{sessionID: "fresh"}) {
		t.Fatalf("reused pid: %+v", got)
	}
}

func TestOmpResolver(t *testing.T) {
	home := t.TempDir()
	live := writeOmpSession(t, home, "01a22c2f", "ALERT: alerts", "/w/home")
	started := writeOmpSession(t, home, "01a00000", "older", "/w/home")
	r := ompResolver{}
	p := &proc{}

	// Tern's pane session file wins over the launch flag (omp switched session).
	c := candidate{proc: p, paneSessionFile: live, args: [][]string{{"--restore", started}}, home: home}
	if got, _ := r.resolve(c); got != (info{sessionID: "01a22c2f", name: "ALERT: alerts", cwd: "/w/home"}) {
		t.Fatalf("pane file: %+v", got)
	}

	// Outside Tern: the --resume path a launcher (headroom wrap omp) passed.
	c = candidate{proc: p, args: [][]string{nil, {"--no-proxy", "--", "--resume", started}}, home: home}
	if got, _ := r.resolve(c); got.sessionID != "01a00000" || got.name != "older" {
		t.Fatalf("launcher flag: %+v", got)
	}

	// A bare id is looked up in omp's storage.
	c = candidate{proc: p, args: [][]string{{"--session", "01a22c2f"}}, home: home}
	if got, _ := r.resolve(c); got.name != "ALERT: alerts" {
		t.Fatalf("bare id: %+v", got)
	}
	// An id with no file is reported as is.
	if got, _ := r.resolve(candidate{proc: p, args: [][]string{{"--session", "abc123"}}, home: home}); got != (info{sessionID: "abc123"}) {
		t.Fatalf("unknown id: %+v", got)
	}

	// Nothing known: empty id, no guessing.
	if got, ok := r.resolve(candidate{proc: p, args: [][]string{nil}, home: home}); !ok || got != (info{}) {
		t.Fatalf("unknown: %+v", got)
	}
}

func TestPiResolver(t *testing.T) {
	home := t.TempDir()
	path := writePiSession(t, home, "01a1594d", "/w/banana", "first", "renamed")
	r := piResolver{}

	c := candidate{args: [][]string{nil, {"-n", "flag-name", "--session", path}}, home: home}
	if got, _ := r.resolve(c); got != (info{sessionID: "01a1594d", name: "renamed", cwd: "/w/banana"}) {
		t.Fatalf("session path: %+v", got)
	}

	// An id is looked up in pi's session storage for its name and cwd.
	c = candidate{args: [][]string{nil, {"--session-id", "01a1594d"}}, home: home}
	if got, _ := r.resolve(c); got.sessionID != "01a1594d" || got.name != "renamed" {
		t.Fatalf("session id: %+v", got)
	}

	// Only a name: the name is known, the id is not.
	c = candidate{args: [][]string{nil, {"--name", "probe"}}, home: home}
	if got, _ := r.resolve(c); got != (info{name: "probe"}) {
		t.Fatalf("name only: %+v", got)
	}

	// Bare pi: nothing.
	if got, _ := r.resolve(candidate{args: [][]string{nil}, home: home}); got != (info{}) {
		t.Fatalf("bare: %+v", got)
	}
}
