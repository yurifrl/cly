package agentstree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Trimmed `rex ls --json`, `rex session inspect --json` and `rex block call`
// output: two sessions; WIP has a named tab and an unnamed one (Rex labels
// it "Window <id suffix>") with two blocks.
var rexFixture = map[string]string{
	"ls --json": `{"sessions":[{"session_id":"session:s1","label":"WIP"},{"session_id":"session:s2","label":"WORK"}]}`,
	"session inspect session:s1 --json": `{"session_id":"session:s1","label":"WIP","windows":[
	  {"window_id":"window:01a27feb-22f8-77d0-9e3c-802cc730435a","label":"RUNR: Find runners","focused_block_id":"block:b1",
	   "layers":[{"kind":"tiled","blocks":[{"block_id":"block:b1","label":"shell"}]}]},
	  {"window_id":"window:01a27fee-3936-74f1-94ba-384b90134a06","label":"Window 90134a06","focused_block_id":"block:b3",
	   "layers":[{"kind":"tiled","blocks":[{"block_id":"block:b2","label":"shell"},{"block_id":"block:b3","label":"shell"}]}]}]}`,
	"session inspect session:s2 --json": `{"session_id":"session:s2","label":"WORK","windows":[]}`,
	"block call -b block:b1 title":      `{"title":"omp title","owner":{"pid":210,"name":"bun"}}`,
	"block call -b block:b1 pwd":        `{"pwd":"file://host.local/w/sre%20notes","owner":{"pid":200,"name":"fish"}}`,
	"block call -b block:b2 title":      `{"title":"left"}`,
	"block call -b block:b2 pwd":        `{"pwd":"/w/left"}`,
	"block call -b block:b3 title":      `{"title":"dotfiles"}`,
	// block:b3 has no pwd method (not a terminal).
}

// rexSys is fakeSys with Tern down and Rex answering from rexFixture.
func rexSys(t *testing.T, home string, rows []psRow) sys {
	t.Helper()
	s := fakeSys(t, home, "", rows)
	ps := s.run
	s.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "tern":
			return nil, errors.New("no Tern is running")
		case "rex":
			if len(args) == 0 || args[0] != "--autostart=false" {
				return nil, fmt.Errorf("rex must not start a server: %v", args)
			}
			if out, ok := rexFixture[strings.Join(args[1:], " ")]; ok {
				return []byte(out), nil
			}
			return nil, fmt.Errorf("rex %v: no such method", args)
		}
		return ps(ctx, name, args...)
	}
	return s
}

func rexScan(t *testing.T) Tree {
	t.Helper()
	home := t.TempDir()
	ompFile := writeOmpSession(t, home, "01a22c2f", "omp title", "/w/sre notes")
	writeClaudeSession(t, home, 400, "f45ab74d", "dotfiles-99", "/w/dot", claudeStart)
	omp := "/u/.omp/plugins/node_modules/.bin/omp"
	rows := []psRow{
		{pid: 1, ppid: 0, exe: "/sbin/launchd", argv: []string{"/sbin/launchd"}},
		{pid: 200, ppid: 1, exe: "/bin/fish", argv: []string{"-fish"}, rex: "block:b1"},
		{pid: 210, ppid: 200, exe: "bun", argv: []string{"bun", omp, "--resume", ompFile}, rex: "block:b1"},
		{pid: 220, ppid: 200, exe: "bun", argv: []string{"bun", "server/index.ts"}, rex: "block:b1"},
		{pid: 300, ppid: 1, exe: "/bin/fish", argv: []string{"-fish"}, rex: "block:b3"},
		{pid: 400, ppid: 300, exe: "/u/.local/bin/claude", argv: []string{"claude"}, rex: "block:b3", start: claudeStart},
		{pid: 500, ppid: 1, exe: "/u/.local/bin/claude", argv: []string{"claude", "--resume", "gone"}, rex: "block:closed"},
	}
	s := rexSys(t, home, rows)
	s.getenv = func(k string) string { return map[string]string{"REX_BLOCK": "block:b3"}[k] }
	tree, err := scan(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestScanRex(t *testing.T) {
	tree := rexScan(t)
	if tree.Mux != MuxRex || len(tree.Sessions) != 2 {
		t.Fatalf("mux = %q sessions = %+v", tree.Mux, tree.Sessions)
	}
	wip := tree.Sessions[0]
	if wip.Ref != "session:s1" || wip.Name != "WIP" || len(wip.Tabs) != 2 {
		t.Fatalf("WIP = %+v", wip)
	}
	named, unnamed := wip.Tabs[0], wip.Tabs[1]
	if named.Number != 1 || named.Name != "RUNR: Find runners" || named.Title != named.Name {
		t.Fatalf("named tab = %+v", named)
	}
	if b := named.Blocks[0]; b.Ref != "block:b1" || b.Title != "omp title" || b.CWD != "/w/sre notes" {
		t.Fatalf("block b1 = %+v, want title and decoded file:// path", b)
	}
	if unnamed.Number != 2 || unnamed.Name != "" || unnamed.Title != "dotfiles" {
		t.Fatalf("unnamed tab = %+v, want the focused block's title, not Rex's generated label", unnamed)
	}
	if b := unnamed.Blocks[1]; b.Title != "dotfiles" || b.CWD != "" {
		t.Fatalf("block b3 = %+v, want no cwd when the block has no pwd", b)
	}

	type hit struct {
		tab   int
		block string
		agent Agent
	}
	var hits []hit
	tree.Walk(func(_ Session, tab Tab, b Block, a Agent) { hits = append(hits, hit{tab.Number, b.Ref, a}) })
	if len(hits) != 2 {
		t.Fatalf("agents = %+v, want omp and claude (not the other bun)", hits)
	}
	if h := hits[0]; h.tab != 1 || h.block != "block:b1" || h.agent.Kind != KindOmp || h.agent.PID != 210 || h.agent.SessionID != "01a22c2f" {
		t.Fatalf("omp = %+v", h)
	}
	if h := hits[1]; h.tab != 2 || h.block != "block:b3" || h.agent != (Agent{Kind: KindClaude, PID: 400, SessionID: "f45ab74d", Name: "dotfiles-99", CWD: "/w/dot"}) {
		t.Fatalf("claude = %+v", h)
	}
	if len(tree.Unanchored) != 1 || tree.Unanchored[0].PID != 500 {
		t.Fatalf("unanchored = %+v, want the claude of a closed block", tree.Unanchored)
	}
}

func TestRenderRex(t *testing.T) {
	got := ansi.Strip(render(rexScan(t)))
	want := `WIP
├──  1 RUNR: Find runners
│   └── omp     omp title  01a22c2f
└──  2 dotfiles
    └── claude  dotfiles-99  f45ab74d
WORK
outside Rex
└── claude  gone pid 500`
	if got != want {
		t.Fatalf("render:\n%s\nwant:\n%s", got, want)
	}
}

// Rex ids are strings in "ref"; Tern's numeric "id" stays, as 0.
func TestRexJSONShape(t *testing.T) {
	data, err := json.Marshal(rexScan(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"mux":"rex"`, `"id":0,"ref":"session:s1"`, `"ref":"block:b3"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("json misses %s: %s", want, data)
		}
	}
}

// The multiplexer this process runs in is asked first; the other one only
// when it does not answer.
func TestMuxOrder(t *testing.T) {
	var asked []string
	s := sys{run: func(_ context.Context, name string, _ ...string) ([]byte, error) {
		asked = append(asked, name)
		return nil, errors.New("down")
	}}
	for env, want := range map[string]string{"": "tern rex", "TERN_PANE": "tern rex", "REX_BLOCK": "rex tern"} {
		asked = nil
		s.getenv = func(k string) string {
			if k == env {
				return "x"
			}
			return ""
		}
		_, err := scan(context.Background(), s)
		if got := strings.Join(asked, " "); got != want {
			t.Errorf("inside %q asked %q, want %q", env, got, want)
		}
		if first := strings.Fields(want)[0]; err == nil || !strings.HasPrefix(err.Error(), first+" is not running") {
			t.Errorf("inside %q error = %v, want %s's", env, err, first)
		}
	}
}
