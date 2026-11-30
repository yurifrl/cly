// Package headroom connects cly launchers to the machine's single Headroom
// proxy. The proxy is owned by a process manager (process-compose); cly never
// starts one. Launchers wait for it to be healthy, then run
// `headroom wrap <tool> --no-proxy` so concurrent launches (e.g. a tern
// restore resuming many sessions at once) cannot race each other or the
// process manager for the port.
package headroom

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/yurifrl/cly/pkg/config"
)

// DefaultURL is the proxy base URL used when modules.claude.headroom.proxy_url is unset.
const DefaultURL = "http://127.0.0.1:8787"

// DefaultWait bounds how long a launcher waits for the proxy to come up,
// long enough to cover process-compose starting it after login.
const DefaultWait = 20 * time.Second

const pollInterval = 500 * time.Millisecond

// ProxyURL returns the configured proxy base URL
// (modules.claude.headroom.proxy_url, default DefaultURL). It is the one
// proxy every cly launcher (claude, omp) connects to.
func ProxyURL() string {
	if raw := config.GetString("modules.claude.headroom.proxy_url"); raw != "" {
		return raw
	}
	return DefaultURL
}

// Healthy reports whether a ready Headroom proxy answers at baseURL.
func Healthy(baseURL string) bool {
	client := http.Client{Timeout: time.Second}
	resp, err := client.Get(baseURL + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body struct {
		Service string `json:"service"`
		Ready   bool   `json:"ready"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return false
	}
	return body.Service == "headroom-proxy" && body.Ready
}

// WaitReady polls baseURL until the proxy is healthy or wait elapses. It
// prints one line while waiting and a warning on timeout, so callers can
// fall back to talking to Anthropic directly.
func WaitReady(baseURL string, wait time.Duration) bool {
	if Healthy(baseURL) {
		return true
	}
	fmt.Fprintf(os.Stderr, "⏳ waiting for headroom proxy at %s…\n", baseURL)
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); {
		time.Sleep(pollInterval)
		if Healthy(baseURL) {
			return true
		}
	}
	fmt.Fprintf(os.Stderr, "⚠️  headroom proxy not ready at %s; continuing without it\n", baseURL)
	return false
}

// WrapArgv builds `headroom wrap <tool> --no-proxy --port <port> [-- args]`
// for the proxy at baseURL. argv0 is placed first verbatim.
func WrapArgv(argv0, tool, baseURL string, args []string) ([]string, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Port() == "" {
		return nil, fmt.Errorf("headroom proxy url %q has no port", baseURL)
	}
	argv := []string{argv0, "wrap", tool, "--no-proxy", "--port", u.Port()}
	if len(args) > 0 {
		argv = append(argv, "--")
		argv = append(argv, args...)
	}
	return argv, nil
}
