package sessionstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFindFileNewestWins(t *testing.T) {
	root := t.TempDir()
	old := write(t, filepath.Join(root, "-a", "2026-01-01_abc.jsonl"), "")
	newer := write(t, filepath.Join(root, "-b", "2026-02-01_abc.jsonl"), "")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	if got := FindFile(root, "abc"); got != newer {
		t.Fatalf("FindFile = %q, want %q", got, newer)
	}
	bare := write(t, filepath.Join(root, "-c", "named.jsonl"), "")
	if got := FindFile(root, "named"); got != bare {
		t.Fatalf("bare FindFile = %q", got)
	}
	if got := FindFile(root, "missing"); got != "" {
		t.Fatalf("missing = %q", got)
	}
}

func TestIDFromPath(t *testing.T) {
	for in, want := range map[string]string{
		"/s/-w/2026-11-30T11-20-22-408Z_01a22c2f.jsonl": "01a22c2f",
		"/s/-w/cly-my-name.jsonl":                       "cly-my-name",
	} {
		if got := IDFromPath(in); got != want {
			t.Errorf("IDFromPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadHeader(t *testing.T) {
	dir := t.TempDir()
	omp := write(t, filepath.Join(dir, "omp.jsonl"),
		`{"type":"title","title":"t"}
{"type":"session","id":"01a2","cwd":"/w/x"}
`)
	if got := ReadHeader(omp); got != (Header{ID: "01a2", CWD: "/w/x"}) {
		t.Fatalf("omp header = %+v", got)
	}
	claude := write(t, filepath.Join(dir, "claude.jsonl"),
		`{"type":"summary"}
{"type":"user","cwd":"/w/y","sessionId":"s"}
`)
	if got := ReadHeader(claude); got != (Header{CWD: "/w/y"}) {
		t.Fatalf("claude header = %+v", got)
	}
	// claude writes many bookkeeping records before the first cwd.
	late := write(t, filepath.Join(dir, "late.jsonl"),
		strings.Repeat(`{"type":"mode","mode":"normal","sessionId":"s"}`+"\n", 80)+
			`{"type":"user","cwd":"/w/z","sessionId":"s"}`+"\n"+
			`{"type":"session","id":"not-a-header"}`+"\n")
	if got := ReadHeader(late); got != (Header{CWD: "/w/z"}) {
		t.Fatalf("late cwd header = %+v", got)
	}
	if got := ReadHeader(filepath.Join(dir, "none")); got != (Header{}) {
		t.Fatalf("missing = %+v", got)
	}
}

func TestPiSessionName(t *testing.T) {
	p := write(t, filepath.Join(t.TempDir(), "p.jsonl"),
		`{"type":"session","id":"x"}
{"type":"session_info","name":"first"}
{"type":"message","text":"\"session_info\""}
{"type":"session_info","name":"renamed"}
`)
	if got := PiSessionName(p); got != "renamed" {
		t.Fatalf("PiSessionName = %q", got)
	}
}
