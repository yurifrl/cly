package agentstree

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func scanFixture(t *testing.T, kinds ...string) Tree {
	t.Helper()
	home := t.TempDir()
	ompFile := writeOmpSession(t, home, "01a22c2f", "omp title", "/w/budget")
	writeClaudeSession(t, home, 61668, "f45ab74d", "dotfiles-99", "/w/mail", claudeStart)
	py := "/u/headroom-ai/bin/python"
	rows := []psRow{
		{pid: 1, ppid: 0, exe: "/sbin/launchd", argv: []string{"/sbin/launchd"}},
		{pid: 100, ppid: 1, exe: "/bin/fish", argv: []string{"/bin/fish", "-l"}, pane: 101},
		{pid: 110, ppid: 100, exe: py, argv: []string{py, "/u/.local/bin/headroom", "wrap", "claude", "--no-proxy"}, pane: 101},
		{pid: 61668, ppid: 110, exe: "/u/.local/bin/claude", argv: []string{"/u/.local/bin/claude"}, pane: 101, start: claudeStart},
		{pid: 61700, ppid: 61668, exe: py, argv: []string{py, "-m", "headroom", "proxy"}, pane: 101},
		{pid: 200, ppid: 1, exe: "/bin/fish", argv: []string{"/bin/fish", "-l"}, pane: 201},
		{pid: 210, ppid: 200, exe: ompExe, argv: []string{ompExe, "--restore", ompFile}, pane: 201},
		{pid: 211, ppid: 210, exe: ompExe, argv: []string{ompExe, "__omp_worker_daemon"}, pane: 201},
		{pid: 300, ppid: 1, exe: "pi", argv: []string{"pi"}},
	}
	inspect := strings.Replace(inspectFixture, "OMPFILE", ompFile, 1)
	tree, err := scan(context.Background(), fakeSys(t, home, inspect, rows), kinds...)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestScanAnchorsAgentsToBlocks(t *testing.T) {
	tree := scanFixture(t)
	type hit struct {
		session string
		tab     int
		agent   Agent
	}
	var hits []hit
	tree.Walk(func(s Session, tab Tab, _ Block, a Agent) { hits = append(hits, hit{s.Name, tab.Number, a}) })
	if len(hits) != 2 {
		t.Fatalf("agents = %+v, want claude and omp only (no wrapper, proxy or worker)", hits)
	}
	if h := hits[0]; h.session != "WIP" || h.tab != 1 || h.agent != (Agent{Kind: "claude", PID: 61668, SessionID: "f45ab74d", Name: "dotfiles-99", CWD: "/w/mail"}) {
		t.Fatalf("claude = %+v", h)
	}
	if h := hits[1]; h.session != "Budget" || h.agent.Kind != "omp" || h.agent.SessionID != "01a22c2f" || h.agent.Name != "omp title" {
		t.Fatalf("omp = %+v", h)
	}
	if len(tree.Unanchored) != 1 || tree.Unanchored[0].Kind != "pi" || tree.Unanchored[0].SessionID != "" {
		t.Fatalf("unanchored = %+v, want the bare pi with no session id", tree.Unanchored)
	}
}

func TestTreeJSONShape(t *testing.T) {
	data, err := json.Marshal(scanFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Sessions []struct {
			ID     int64  `json:"id"`
			Name   string `json:"name"`
			Window string `json:"window"`
			Tabs   []struct {
				ID     int64  `json:"id"`
				Number int    `json:"number"`
				Name   string `json:"name"`
				Title  string `json:"title"`
				Blocks []struct {
					ID     int64             `json:"id"`
					Title  string            `json:"title"`
					CWD    string            `json:"cwd"`
					Agents []json.RawMessage `json:"agents"`
				} `json:"blocks"`
			} `json:"tabs"`
		} `json:"sessions"`
		Unanchored []json.RawMessage `json:"unanchored"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	b := got.Sessions[0].Tabs[0].Blocks[0]
	if got.Sessions[0].ID != 17 || b.ID != 101 || b.CWD != "/w/mail" || len(b.Agents) != 1 {
		t.Fatalf("shape = %s", data)
	}
	var agent map[string]any
	if err := json.Unmarshal(b.Agents[0], &agent); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"kind", "pid", "session_id", "name", "cwd"} {
		if _, ok := agent[k]; !ok {
			t.Errorf("agent missing %q: %s", k, b.Agents[0])
		}
	}
	if !strings.Contains(string(data), `"agents":[]`) {
		t.Errorf("blocks without agents should print an empty list: %s", data)
	}
}

func TestRender(t *testing.T) {
	got := ansi.Strip(render(scanFixture(t)))
	want := `WIP
├──  1 Emails
│   └── claude  dotfiles-99  f45ab74d
└──  2 Named
Budget
└──  1 omp work
    └── omp     omp title  01a22c2f
outside Tern
└── pi      (session id unknown) pid 300`
	if got != want {
		t.Fatalf("render:\n%s\nwant:\n%s", got, want)
	}
}

func TestScanTernErrors(t *testing.T) {
	ctx := context.Background()
	notFound := sys{run: func(context.Context, string, ...string) ([]byte, error) {
		return nil, &exec.Error{Name: "tern", Err: exec.ErrNotFound}
	}}
	if _, err := scan(ctx, notFound); err == nil || err.Error() != "tern not found in PATH" {
		t.Fatalf("missing tern: %v", err)
	}
	down := sys{run: func(context.Context, string, ...string) ([]byte, error) {
		return nil, &exec.ExitError{Stderr: []byte("tern: no session daemon running\nmore")}
	}}
	_, err := scan(ctx, down)
	if err == nil || err.Error() != "tern is not running or not reachable: tern: no session daemon running" {
		t.Fatalf("tern down: %v", err)
	}
}

// Only the requested kinds are resolved.
func TestScanKinds(t *testing.T) {
	tree := scanFixture(t, KindPi)
	n := 0
	tree.Walk(func(Session, Tab, Block, Agent) { n++ })
	if n != 0 || len(tree.Unanchored) != 1 || tree.Unanchored[0].Kind != KindPi {
		t.Fatalf("pi-only scan: %d anchored, unanchored %+v", n, tree.Unanchored)
	}
}

// No environment content other than the pane id reaches the output: every
// fixture environment holds SECRET=x and TOKEN=hunter2.
func TestNoEnvironmentLeaks(t *testing.T) {
	tree := scanFixture(t)
	data, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{string(data), render(tree)} {
		for _, leak := range []string{"SECRET", "hunter2", "HOME=", "TERN_PANE"} {
			if strings.Contains(out, leak) {
				t.Errorf("output contains %q:\n%s", leak, out)
			}
		}
	}
}
