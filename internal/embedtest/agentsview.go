package embedtest

import (
	"net/http"
	"net/http/httptest"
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
	ep := daemon.Endpoint{Network: daemon.NetworkTCP, Address: srv.Listener.Addr().String()}
	record := daemon.NewRuntimeRecord("agentsview", "test", ep)
	record.Metadata = map[string]string{"browser_url": "https://example.invalid/av/"}
	_, err := (daemon.RuntimeStore{Dir: dir}).Write(record)
	require.NoError(t, err)
}
