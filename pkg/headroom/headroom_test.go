package headroom

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func serve(t *testing.T, body string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHealthy(t *testing.T) {
	assert.True(t, Healthy(serve(t, `{"service":"headroom-proxy","ready":true}`).URL))
	assert.False(t, Healthy(serve(t, `{"service":"headroom-proxy","ready":false}`).URL), "still starting")
	assert.False(t, Healthy(serve(t, `{"service":"something-else","ready":true}`).URL), "foreign service")
	assert.False(t, Healthy(serve(t, `not json`).URL))
	assert.False(t, Healthy("http://127.0.0.1:1"), "nothing listening")
}

func TestWaitReadyPicksUpLateProxy(t *testing.T) {
	ready := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-ready:
			_, _ = w.Write([]byte(`{"service":"headroom-proxy","ready":true}`))
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	time.AfterFunc(700*time.Millisecond, func() { close(ready) })
	assert.True(t, WaitReady(srv.URL, 5*time.Second))
	assert.False(t, WaitReady("http://127.0.0.1:1", 0))
}

func TestWrapArgv(t *testing.T) {
	argv, err := WrapArgv("headroom", "claude", "http://127.0.0.1:8787", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"headroom", "wrap", "claude", "--no-proxy", "--port", "8787"}, argv)

	argv, err = WrapArgv("/bin/headroom", "omp", "http://127.0.0.1:9000", []string{"-p", "hi"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/bin/headroom", "wrap", "omp", "--no-proxy", "--port", "9000", "--", "-p", "hi"}, argv)

	_, err = WrapArgv("headroom", "claude", "http://localhost", nil)
	assert.Error(t, err)
}
