package embedtest

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/daemon"
)

// NoApps hides the Kenn apps that run on the developer's own computer.
func NoApps(t *testing.T) {
	t.Helper()
	for _, env := range []string{"AGENTSVIEW_DATA_DIR", "DOCBANK_HOME", "KATA_HOME", "MSGVAULT_HOME"} {
		t.Setenv(env, t.TempDir())
	}
}

// AgentsView publishes a synthetic daemon in an isolated archive.
func AgentsView(t *testing.T, api http.Handler) {
	t.Helper()
	NoApps(t)
	agentsView(t, api, os.Getpid(), "false")
}

// AgentsViewMirror adds a healthy read-only mirror of another archive beside
// the daemon AgentsView published.
func AgentsViewMirror(t *testing.T, api http.Handler) {
	t.Helper()
	// Records are named by process, so the mirror borrows the parent's live PID.
	agentsView(t, api, os.Getppid(), "true")
}

func agentsView(t *testing.T, api http.Handler, pid int, readOnly string) {
	t.Helper()
	dir := os.Getenv("AGENTSVIEW_DATA_DIR")
	if runtime.GOOS == "windows" {
		dir = filepath.Join(dir, "run")
	}
	Daemon{Service: "agentsview", Dir: dir, Base: "/av", PID: pid, Metadata: map[string]string{
		"browser_url": "https://example.invalid/av/", "read_only": readOnly,
	}}.Start(t, api)
}

// Daemon is a synthetic Kenn app. Empty fields use the usual values.
type Daemon struct {
	Service, Dir, Base, Ping string
	Unix                     bool
	PID                      int
	Metadata                 map[string]string
}

// Start serves api below /api/v1 and publishes the daemon's address.
func (d Daemon) Start(t *testing.T, api http.Handler) {
	t.Helper()
	record := daemon.NewRuntimeRecord(d.Service, "test", daemon.Endpoint{})
	if d.PID != 0 && d.PID != record.PID {
		record.PID, record.ProcessIdentity, record.ProcessIdentityV2 = d.PID, "", ""
	}
	if d.Ping == "" {
		d.Ping = "/api/ping"
	}
	mux := http.NewServeMux()
	mux.Handle("GET "+d.Base+d.Ping, daemon.NewPingHandler(daemon.PingHandlerOptions{Service: d.Service, PID: record.PID}))
	mux.Handle(d.Base+"/api/v1/", http.StripPrefix(d.Base+"/api/v1", api))
	srv := httptest.NewUnstartedServer(mux)
	record.Network = daemon.NetworkTCP
	if d.Unix {
		// Socket paths have a short limit, so t.TempDir is too deep.
		dir, err := os.MkdirTemp("", "k")
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
		listener, err := net.Listen("unix", filepath.Join(dir, "s"))
		require.NoError(t, err)
		require.NoError(t, srv.Listener.Close())
		srv.Listener, record.Network = listener, daemon.NetworkUnix
	}
	srv.Start()
	t.Cleanup(srv.Close)
	record.Address = srv.Listener.Addr().String()
	record.Metadata = d.Metadata
	_, err := (daemon.RuntimeStore{Dir: d.Dir}).Write(record)
	require.NoError(t, err)
}
