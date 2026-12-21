package embedtest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/daemon"
)

// AgentsView publishes a synthetic daemon in an isolated archive.
func AgentsView(t *testing.T, sessions http.Handler) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AGENTSVIEW_DATA_DIR", dir)
	if runtime.GOOS == "windows" {
		dir = filepath.Join(dir, "run")
	}
	mux := http.NewServeMux()
	mux.Handle("GET /av/api/ping", daemon.NewPingHandler(daemon.PingHandlerOptions{Service: "agentsview"}))
	mux.Handle("GET /av/api/v1/", http.StripPrefix("/av/api/v1", sessions))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	publish(t, dir, srv.Listener.Addr().String(), "false")
}

// AgentsViewMirror registers a read-only mirror beside the daemon AgentsView
// published.
func AgentsViewMirror(t *testing.T, address string) {
	t.Helper()
	dir := os.Getenv("AGENTSVIEW_DATA_DIR")
	if runtime.GOOS == "windows" {
		dir = filepath.Join(dir, "run")
	}
	publish(t, dir, address, "true")
}

func publish(t *testing.T, dir, address, readOnly string) {
	t.Helper()
	record := daemon.NewRuntimeRecord("agentsview", "test", daemon.Endpoint{Network: daemon.NetworkTCP, Address: address})
	record.Metadata = map[string]string{"browser_url": "https://example.invalid/av/", "read_only": readOnly}
	prefix := ""
	if readOnly == "true" {
		prefix = "mirror"
	}
	_, err := (daemon.RuntimeStore{Dir: dir, Prefix: prefix}).Write(record)
	require.NoError(t, err)
}
