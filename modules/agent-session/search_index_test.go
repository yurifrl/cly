package agentsession

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A claude session nobody saved to the catalog is still indexed with the
// folder its transcript records, so folder scope finds it and resume can
// chdir there.
func TestRebuildSearchIndexClaudePathFromTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	const id = "3a90e32c-f75f-4558-8248-5446cabdc144"
	dir := filepath.Join(home, ".claude", "projects", "-w-proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat(`{"type":"mode","mode":"normal","sessionId":"`+id+`"}`+"\n", 20) +
		`{"type":"user","cwd":"/w/proj","message":{"role":"user","content":"fix the flaky deploy"}}` + "\n" +
		`{"type":"assistant","cwd":"/w/proj","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := &searchIndex{Version: searchIndexVersion, Sessions: map[string]*indexedSession{}}
	if err := rebuildSearchIndex(idx, Sessions{}); err != nil {
		t.Fatal(err)
	}
	s := idx.Sessions[id]
	if s == nil {
		t.Fatalf("claude session not indexed: %v", idx.Sessions)
	}
	if s.Provider != "claude" || s.Path != "/w/proj" || s.FirstUserMsg != "fix the flaky deploy" {
		t.Fatalf("indexed = %+v", s)
	}
	if got := rankLocal(idx, "flaky", "all", "/w/proj", SortByDate); len(got) != 1 {
		t.Fatalf("folder-scoped search found %d sessions, want 1", len(got))
	}

	// A saved entry names the session but does not blank the path it lacks.
	s.JsonlMtime = s.JsonlMtime.Add(1)
	if err := rebuildSearchIndex(idx, Sessions{id: {ID: id, Name: "deploy fix"}}); err != nil {
		t.Fatal(err)
	}
	if s := idx.Sessions[id]; s.Name != "deploy fix" || s.Path != "/w/proj" {
		t.Fatalf("after catalog overlay = %+v", s)
	}
}
