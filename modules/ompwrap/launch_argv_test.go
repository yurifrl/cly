package ompwrap

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const proxy = "http://127.0.0.1:8787"

func TestLaunchArgvWrapsWithHeadroomWhenInstalled(t *testing.T) {
	hr, err := exec.LookPath("headroom")
	if err != nil {
		t.Skip("headroom not installed on this machine")
	}

	got, err := launchArgv(proxy, nil)
	if err != nil {
		t.Fatalf("launchArgv(nil): %v", err)
	}
	want := []string{hr, "wrap", "omp", "--no-proxy", "--port", "8787"}
	if len(got) != len(want) {
		t.Fatalf("empty rest: got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("empty rest: got %v, want %v", got, want)
		}
	}

	got, err = launchArgv(proxy, []string{"--model", "opus", "-p", "hi"})
	if err != nil {
		t.Fatalf("launchArgv(rest): %v", err)
	}
	want = []string{hr, "wrap", "omp", "--no-proxy", "--port", "8787", "--", "--model", "opus", "-p", "hi"}
	if len(got) != len(want) {
		t.Fatalf("with rest: got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("with rest: got %v, want %v", got, want)
		}
	}
}

func TestLaunchArgvFallsBackToPlainOmpWithoutHeadroom(t *testing.T) {
	// PATH containing omp but not headroom.
	dir := t.TempDir()
	ompPath, err := exec.LookPath("omp")
	if err != nil {
		t.Skip("omp not installed on this machine")
	}
	if err := os.Symlink(ompPath, filepath.Join(dir, "omp")); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", dir)

	got, err := launchArgv(proxy, []string{"--version"})
	if err != nil {
		t.Fatalf("launchArgv: %v", err)
	}
	want := []string{filepath.Join(dir, "omp"), "--version"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestLaunchArgvErrorsWhenNeitherInstalled(t *testing.T) {
	t.Setenv("PATH", "/nonexistent-cly-ompwrap-test")

	_, err := launchArgv(proxy, nil)
	if err == nil {
		t.Fatal("expected error when neither headroom nor omp on PATH")
	}
}

// TestLaunchArgvDirectWithoutProxy: no ready proxy means plain omp even
// with headroom on PATH.
func TestLaunchArgvDirectWithoutProxy(t *testing.T) {
	ompPath, err := exec.LookPath("omp")
	if err != nil {
		t.Skip("omp not installed on this machine")
	}
	got, err := launchArgv("", []string{"--version"})
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != ompPath || len(got) != 2 {
		t.Fatalf("got %v, want [%s --version]", got, ompPath)
	}
}

// TestReadyProxyURLRespectsConfigToggle covers modules.ompwrap.headroom:
// unset defaults to using a healthy proxy; `false` skips it.
func TestReadyProxyURLRespectsConfigToggle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"service":"headroom-proxy","ready":true}`))
	}))
	defer srv.Close()
	t.Setenv("CLY_MODULES_CLAUDE_HEADROOM_PROXY_URL", srv.URL)

	t.Setenv("HOME", t.TempDir())
	if got := readyProxyURL(0); got != srv.URL {
		t.Fatalf("key unset: got %q, want %q", got, srv.URL)
	}

	disabledHome := t.TempDir()
	configDir := filepath.Join(disabledHome, ".config", "cly")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "modules:\n  ompwrap:\n    headroom: false\n"
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", disabledHome)
	if got := readyProxyURL(0); got != "" {
		t.Fatalf("disabled: got %q, want empty", got)
	}
}
