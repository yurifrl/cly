package agentstree

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseInspectSessions(t *testing.T) {
	in, err := parseInspect([]byte(strings.Replace(inspectFixture, "OMPFILE", "/s/x.jsonl", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if got := in.windowKeys(); len(got) != 1 || got[0] != "" {
		t.Fatalf("windowKeys = %q, want one empty key", got)
	}
	ss := in.sessions("")
	if len(ss) != 2 || ss[0].Name != "WIP" || ss[1].Name != "Budget" {
		t.Fatalf("sessions = %+v, want WIP then Budget", ss)
	}
	wip := ss[0]
	if !wip.Shown || len(wip.Tabs) != 2 {
		t.Fatalf("WIP = %+v", wip)
	}
	tab := wip.Tabs[0]
	if tab.ID != 100 || tab.Number != 1 || tab.Name != "" || tab.Title != "Emails" {
		t.Fatalf("tab 1 = %+v, want unnamed tab titled by its focused block", tab)
	}
	if len(tab.Blocks) != 2 || tab.Blocks[1].Title != "http://localhost:1" || tab.Blocks[0].CWD != "/w/mail" {
		t.Fatalf("blocks = %+v, want browser block titled by its url", tab.Blocks)
	}
	if wip.Tabs[1].Title != "Named" {
		t.Fatalf("named tab title = %q", wip.Tabs[1].Title)
	}
	if got := ss[1].Tabs[0].Blocks[0].sessionFile; got != "/s/x.jsonl" {
		t.Fatalf("pane session file = %q", got)
	}
	if tab.Blocks[0].Agents == nil {
		t.Fatal("agents must be an empty list, not nil, so JSON prints []")
	}
}

func TestParseInspectRejectsGarbage(t *testing.T) {
	if _, err := parseInspect([]byte("not json")); err == nil {
		t.Fatal("want error")
	}
}

func TestTernSessionsAsksEachWindow(t *testing.T) {
	var calls [][]string
	s := sys{run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, args)
		switch {
		case len(args) == 2:
			return []byte(`{"clients":[{"window":"","kind":"window"},{"window":"w2","kind":"window"}],"sessions":[]}`), nil
		case args[3] == "w2":
			return []byte(`{"sessions":[{"id":2,"name":"second","tabs":[]}]}`), nil
		default:
			return []byte(`{"sessions":[{"id":1,"name":"first","tabs":[]}]}`), nil
		}
	}}
	ss, err := ternSessions(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 2 || ss[0].Name != "first" || ss[1].Name != "second" || ss[1].Window != "w2" {
		t.Fatalf("sessions = %+v", ss)
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %v, want discovery plus one per window", calls)
	}
}

// With several windows and no sessions the JSON still prints lists, never null.
func TestEmptyListsAreNotNull(t *testing.T) {
	s := sys{
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name == "ps" {
				return nil, nil
			}
			if len(args) == 2 {
				return []byte(`{"clients":[{"window":"","kind":"window"},{"window":"w2","kind":"window"}]}`), nil
			}
			return []byte(`{}`), nil
		},
		procInfo: func(int) (procInfo, error) { return procInfo{}, nil },
	}
	tree, err := scan(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(tree)
	if got := string(data); got != `{"mux":"tern","sessions":[],"unanchored":[]}` {
		t.Fatalf("json = %s", got)
	}

	in, _ := parseInspect([]byte(`{"sessions":[{"id":1,"name":"s","tabs":[{"id":2,"number":1,"blocks":[]}]},{"id":3,"name":"e"}]}`))
	data, _ = json.Marshal(Tree{Sessions: in.sessions(""), Unanchored: []Agent{}})
	if strings.Contains(string(data), "null") {
		t.Fatalf("null list in %s", data)
	}
}
