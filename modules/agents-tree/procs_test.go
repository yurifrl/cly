package agentstree

import (
	"reflect"
	"strconv"
	"testing"
)

const ompExe = "/Users/u/Library/Application Support/Tern/omp/versions/19.4.0"

func TestParseProcs(t *testing.T) {
	out := []byte(`    1     0 /sbin/launchd
 1499  1291 ` + ompExe + `
 5021  1622 claude
`)
	pt := parseProcs(out, nil)
	if p := pt.byPID[1499]; p.exe != ompExe || p.ppid != 1291 {
		t.Fatalf("omp = %+v, want exe with spaces kept whole", p)
	}
	if len(pt.sorted()) != 3 || pt.sorted()[0].pid != 1 {
		t.Fatal("sorted by pid")
	}
}

// procargs2 keeps exact argument boundaries: a name with spaces and a path
// under "Application Support" stay whole.
func TestParseProcArgsExactArgv(t *testing.T) {
	argv := []string{ompExe, "-n", "fix login bug", "--restore", "/Users/u/Library/Application Support/x_1.jsonl"}
	got, panes := parseProcArgs(procArgs2(ompExe, argv, 42, "block:b1"))
	if !reflect.DeepEqual(got, argv) || !reflect.DeepEqual(panes, []string{"42", "block:b1"}) {
		t.Fatalf("argv = %q panes = %q", got, panes)
	}
	if _, panes := parseProcArgs(procArgs2("/bin/x", []string{"x", "TERN_PANE=5"}, 0, "")); panes != nil {
		t.Fatalf("TERN_PANE in the arguments is not the environment: %q", panes)
	}
	if got, _ := parseProcArgs([]byte{1, 0}); got != nil {
		t.Fatalf("short buffer = %q", got)
	}
}

func table(rows ...psRow) *procTable {
	pt := &procTable{byPID: map[int]*proc{}}
	info := map[int]procInfo{}
	for _, r := range rows {
		pt.byPID[r.pid] = &proc{pid: r.pid, ppid: r.ppid, exe: r.exe}
		info[r.pid] = procInfo{argv: r.argv, panes: rowPanes(r)}
	}
	pt.info = func(pid int) (procInfo, error) { return info[pid], nil }
	return pt
}

// rowPanes is the block variables a fixture row's environment holds.
func rowPanes(r psRow) []string {
	var panes []string
	if r.pane != 0 {
		panes = append(panes, strconv.FormatInt(r.pane, 10))
	}
	if r.rex != "" {
		panes = append(panes, r.rex)
	}
	return panes
}

func TestAnchor(t *testing.T) {
	pt := table(
		psRow{pid: 10, ppid: 1, exe: "fish", pane: 500},
		psRow{pid: 11, ppid: 10, exe: "python", pane: 500},
		psRow{pid: 12, ppid: 11, exe: "claude", pane: 500},
		psRow{pid: 13, ppid: 12, exe: "claude"},           // scrubbed env
		psRow{pid: 14, ppid: 1, exe: "claude", pane: 999}, // pane not in Tern
		psRow{pid: 20, ppid: 1, exe: "tern"},              // tern acp
		psRow{pid: 21, ppid: 20, exe: "node", pane: 600},  // ACP adapter
		psRow{pid: 22, ppid: 21, exe: "/u/bin/claude", pane: 600},
		psRow{pid: 30, ppid: 1, exe: "fish", rex: "block:b1"},
		psRow{pid: 31, ppid: 30, exe: "claude", pane: 999, rex: "block:b1"}, // stale TERN_PANE inherited
	)
	known := func(key string) bool { return key == "500" || key == "600" || key == "block:b1" }
	for pid, want := range map[int]string{12: "500", 13: "500", 14: "", 22: "600", 31: "block:b1"} {
		if got := pt.anchor(pt.byPID[pid], known); got != want {
			t.Errorf("anchor(%d) = %q, want %q", pid, got, want)
		}
	}
}

func TestLaunchArgs(t *testing.T) {
	pt := table(
		psRow{pid: 10, ppid: 1, exe: "bash", argv: []string{"bash", "-c", "cly pi --name decoy"}},
		psRow{pid: 11, ppid: 10, exe: "cly", argv: []string{"cly", "pi", "-n", "fix login bug", "--session", "/s/p.jsonl"}},
		psRow{pid: 12, ppid: 11, exe: "pi", argv: []string{"pi"}},
		psRow{pid: 20, ppid: 1, exe: "python", argv: []string{"python", "/u/bin/headroom", "wrap", "omp", "--no-proxy", "--", "--resume", "/s/o.jsonl"}},
		psRow{pid: 21, ppid: 20, exe: "omp", argv: []string{"omp", "--resume", "/s/o.jsonl"}},
	)
	got := pt.launchArgs(pt.byPID[12], "pi")
	want := [][]string{{}, {"-n", "fix login bug", "--session", "/s/p.jsonl"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pi launchArgs = %q, want %q (stop at the shell)", got, want)
	}
	if v := flagValue(got, "--name", "-n"); v != "fix login bug" {
		t.Fatalf("name = %q", v)
	}
	if got := pt.launchArgs(pt.byPID[21], "omp"); len(got) != 2 {
		t.Fatalf("omp launchArgs = %q, want own args plus headroom's", got)
	}
}

func TestFlagValue(t *testing.T) {
	sets := [][]string{{"--output-format", "stream-json", "--resume=abc"}, {"--resume", "later"}}
	if got := flagValue(sets, "--resume", "-r"); got != "abc" {
		t.Fatalf("flagValue = %q", got)
	}
	if got := flagValue(sets, "--session"); got != "" {
		t.Fatalf("flagValue = %q, want empty", got)
	}
	// A following flag is not a value.
	if got := flagValue([][]string{{"--resume", "--model", "opus"}}, "--resume"); got != "" {
		t.Fatalf("flagValue = %q, want empty", got)
	}
}

// The headroom wrapper (python ... headroom wrap claude) and its proxy child
// are not agents; only the real claude binary is. omp's worker daemon is
// rejected once its arguments are known.
func TestMatchWrapperVsRealBinary(t *testing.T) {
	cases := []struct {
		exe  string
		kind string
	}{
		{"/u/.local/share/uv/tools/headroom-ai/bin/python", ""},
		{"/u/.local/bin/claude", KindClaude},
		{"claude", KindClaude},
		{"/u/.local/share/mise/installs/node/latest/bin/node", ""},
		{ompExe, KindOmp},
		{"/opt/bin/omp", KindOmp},
		{"/u/bun/1.4.4/bin/bun", KindOmp}, // narrowed by resolve to bun running the omp script
		{"pi", KindPi},
		{"/bin/pip", ""},
	}
	for _, c := range cases {
		got := ""
		for _, r := range resolvers {
			if r.matchExe(c.exe) {
				got = r.kind()
				break
			}
		}
		if got != c.kind {
			t.Errorf("matchExe(%s) = %q, want %q", c.exe, got, c.kind)
		}
	}
	script := &proc{exe: "bun", args: []string{"/u/.omp/plugins/node_modules/.bin/omp", "--resume", "abc"}}
	if inf, ok := (ompResolver{}).resolve(candidate{proc: script, args: [][]string{script.args}}); !ok || inf.sessionID != "abc" {
		t.Fatalf("bun running the omp script = %+v %v, want omp session abc", inf, ok)
	}
	other := &proc{exe: "bun", args: []string{"server/index.ts"}}
	if _, ok := (ompResolver{}).resolve(candidate{proc: other, args: [][]string{other.args}}); ok {
		t.Fatal("bun running another script is not omp")
	}
	worker := candidate{proc: &proc{exe: ompExe, args: []string{"__omp_worker_daemon"}}, args: [][]string{{"__omp_worker_daemon"}}}
	if _, ok := (ompResolver{}).resolve(worker); ok {
		t.Fatal("omp worker daemon must be rejected")
	}
}
