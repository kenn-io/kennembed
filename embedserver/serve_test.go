package embedserver

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/daemon"
	"go.kenn.io/kit/embedclient"
	"go.kenn.io/kit/hometest"
	"go.kenn.io/kit/porttest"
)

func TestServeDiscoveryAndCancellation(t *testing.T) {
	for _, faces := range []bool{false, true} {
		name := "embeddings"
		if faces {
			name = "faces"
		}
		t.Run(name, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			require.NoError(t, err)
			stderr := os.Stderr
			os.Stderr = writer
			defer func() { os.Stderr = stderr; writer.Close(); reader.Close() }()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			entered, canceled, finished, release := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			defer finish()
			closed := make(chan struct{})
			closedAfterInference := false
			e := &fakeEngine{run: func(ctx context.Context, _ string) ([]float32, int, error) {
				close(entered)
				<-ctx.Done()
				close(canceled)
				<-release
				close(finished)
				return nil, 0, ctx.Err()
			}, onClose: func() {
				close(closed)
				select {
				case <-finished:
					closedAfterInference = true
				default:
				}
			}}
			var active engine = e
			path, body := "/v1/embeddings", `{"model":"nomic-embed-text","input":"x"}`
			if faces {
				active = &faceEngine{fakeEngine: e, runFace: func(ctx context.Context, _ image.Image, _ embedclient.FaceBox) ([]float32, error) {
					v, _, err := e.embed(ctx, "")
					return v, err
				}}
				var preview bytes.Buffer
				require.NoError(t, png.Encode(&preview, image.NewRGBA(image.Rect(0, 0, 1, 1))))
				encoded, err := json.Marshal(embedclient.FaceRequest{Image: preview.Bytes(), Boxes: []embedclient.FaceBox{{Width: 1, Height: 1}}})
				require.NoError(t, err)
				path, body = "/v1/faces", string(encoded)
			}
			store, record, done := startServe(t, ctx, t.TempDir(), active, daemon.Endpoint.ListenContext)
			assert.Equal(t, "2", record.Version)
			pingReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, record.Endpoint().BaseURL()+"/api/ping", nil)
			require.NoError(t, err)
			pingResp, err := (&http.Client{Timeout: 5 * time.Second}).Do(pingReq)
			require.NoError(t, err)
			var pingInfo daemon.PingInfo
			require.NoError(t, json.UnmarshalRead(pingResp.Body, &pingInfo))
			require.NoError(t, pingResp.Body.Close())
			assert.Equal(t, "2", pingInfo.Version)
			requestDone := startEmbeddingRequest(t, record, path, body)
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				require.FailNow(t, "inference did not start")
			}
			cancel()
			require.ErrorIs(t, <-requestDone, io.EOF)
			<-canceled
			select {
			case <-closed:
				require.FailNow(t, "model closed before inference returned")
			default:
			}
			finish()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				require.FailNow(t, "cancellation did not drain inference")
			}
			assert.True(t, closedAfterInference)
			require.NoError(t, writer.Close())
			if !faces {
				printed, err := io.ReadAll(reader)
				require.NoError(t, err)
				assert.Equal(t, "Starting local embeddings server...\n"+record.Endpoint().BaseURL()+"/v1\n", string(printed))
				records, err := store.List()
				require.NoError(t, err)
				assert.Empty(t, records)
				history, err := lab.Open(t.Context(), store.Dir)
				require.NoError(t, err)
				defer func() { require.NoError(t, history.Close()) }()
				var failures int64
				for _, hour := range history.Snapshot().Hours {
					failures += hour.Clients["other / Nomic Text v1.5"].Failed
				}
				assert.Equal(t, int64(1), failures)
			}
		})
	}
}

func TestServePersistsCanceledBatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	rt := &blockingTextRuntime{budget: 128}
	loaded := newModel(blockingBatchRuntime{rt})
	rt.onInferBatch = func(context.Context, [][]int) ([][]float32, error) {
		close(entered)
		// This native call outlives the HTTP request, until the model drains.
		<-loaded.closedCh
		// Send a known measurement through the installed callback. The fake
		// inference itself can start and finish in the same Windows clock tick.
		loaded.gpuTime(23 * time.Millisecond)
		return [][]float32{{1, 0, 0, 0}}, nil
	}
	m := openTestModels(t)
	m.defaultModel = "Qwen/Qwen3-Embedding-4B-GGUF:Q4_K_M"
	m.openText = func(context.Context, string, string, string) (*model, error) { return loaded, nil }
	store, record, done := startServe(t, ctx, t.TempDir(), m, daemon.Endpoint.ListenContext)
	requestDone := startEmbeddingRequest(t, record, "/v1/embeddings", `{"input":"x"}`)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "batch did not start")
	}
	cancel()
	<-requestDone
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "shutdown did not drain the batch")
	}

	history, err := lab.Open(t.Context(), store.Dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, history.Close()) }()
	var gpu float64
	var failures int64
	for _, hour := range history.Snapshot().Hours {
		gpu += hour.GPUTimeMS
		failures += hour.Clients["other / Qwen3 4B"].Failed
	}
	assert.GreaterOrEqual(t, gpu, 23.0)
	assert.Equal(t, int64(1), failures)
}

func TestServeRejectsStartup(t *testing.T) {
	called := false
	load := func(context.Context, string, string) (engine, error) {
		called = true
		return nil, errors.New("model must not load")
	}
	err := serve(t.Context(), Options{DataDir: t.TempDir(), Listen: "0.0.0.0:0"}, load, daemon.Endpoint.ListenContext)
	require.ErrorContains(t, err, "loopback")
	err = serve(t.Context(), Options{DataDir: t.TempDir(), AllowedHosts: []string{"studio.example.ts.net"}}, load, daemon.Endpoint.ListenContext)
	require.ErrorContains(t, err, "API key")
	err = serve(t.Context(), Options{APIKey: "test-key"}, load, daemon.Endpoint.ListenContext)
	require.ErrorContains(t, err, "--data-dir")
	for _, key := range []string{" test-key", "test-key ", "test-key\n", "\t"} {
		err = serve(t.Context(), Options{DataDir: t.TempDir(), APIKey: key}, load, daemon.Endpoint.ListenContext)
		require.ErrorContains(t, err, "whitespace")
	}
	assert.False(t, called)
}

func TestServeRejectsKeyInDiscoveryDir(t *testing.T) {
	for _, tc := range []struct {
		name          string
		exists, alias bool
	}{
		{"explicit", true, false},
		{"symlink", true, true},
		{"missing", false, false},
		{"missing via symlink", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hometest.Isolate(t)
			dir, err := DefaultDir()
			require.NoError(t, err)
			if tc.exists {
				require.NoError(t, os.MkdirAll(dir, 0o700))
			}
			if tc.alias {
				parent := filepath.Dir(dir)
				require.NoError(t, os.MkdirAll(parent, 0o700))
				alias := filepath.Join(t.TempDir(), "alias")
				if err := os.Symlink(parent, alias); err != nil {
					t.Skipf("cannot create symlink: %v", err)
				}
				dir = filepath.Join(alias, filepath.Base(dir))
			}
			err = serve(t.Context(), Options{DataDir: dir, APIKey: "test-key"}, func(context.Context, string, string) (engine, error) {
				return nil, errors.New("model must not load")
			}, daemon.Endpoint.ListenContext)
			require.ErrorContains(t, err, "--data-dir")
		})
	}
}

func TestServeRejectsSecondOwner(t *testing.T) {
	store := daemon.RuntimeStore{Dir: t.TempDir(), Prefix: "kit-embed"}
	release, err := store.AcquireOwnerLock(t.Context())
	require.NoError(t, err)
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	loaded := false
	err = serve(ctx, Options{DataDir: store.Dir}, func(context.Context, string, string) (engine, error) {
		loaded = true
		return nil, errors.New("model must not load")
	}, daemon.Endpoint.ListenContext)
	require.ErrorContains(t, err, "cannot own "+store.Dir+", another kennembed may be running")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, ctx.Err(), "owner lock wait exceeded its startup timeout")
	assert.False(t, loaded)
}

func TestServeRemovesStaleRecords(t *testing.T) {
	const stalePID = 999999
	if daemon.ProcessAlive(stalePID) {
		t.Skipf("pid %d is alive on this host", stalePID)
	}
	dir := t.TempDir()
	stale, err := daemon.RuntimeStore{Dir: dir, Prefix: "kit-embed"}.Write(daemon.RuntimeRecord{PID: stalePID, Network: daemon.NetworkTCP, Address: porttest.RefusedAddr()})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store, record, done := startServe(t, ctx, dir, new(fakeEngine), daemon.Endpoint.ListenContext)
	records, err := store.List()
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, record.PID, records[0].PID)
	assert.NoFileExists(t, stale)
	cancel()
	require.NoError(t, <-done)
}

func startServe(t *testing.T, ctx context.Context, dir string, e engine, listen func(daemon.Endpoint, context.Context) (net.Listener, error)) (daemon.RuntimeStore, daemon.RuntimeRecord, <-chan error) {
	t.Helper()
	return startServeWithOptions(t, ctx, Options{DataDir: dir}, e, listen)
}

func startServeWithOptions(t *testing.T, ctx context.Context, opts Options, e engine, listen func(daemon.Endpoint, context.Context) (net.Listener, error)) (daemon.RuntimeStore, daemon.RuntimeRecord, <-chan error) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, opts, func(context.Context, string, string) (engine, error) { return e, nil }, listen)
	}()
	store := daemon.RuntimeStore{Dir: opts.DataDir, Prefix: "kit-embed"}
	var record daemon.RuntimeRecord
	require.Eventually(t, func() bool {
		// Discovery pings without credentials, so wait for publication directly on keyed servers.
		if opts.APIKey != "" {
			records, err := store.List()
			if err != nil || len(records) != 1 {
				return false
			}
			record = records[0]
			return true
		}
		found, _, ok, err := daemon.Discover(t.Context(), store, daemon.DiscoverOptions{})
		if err != nil || !ok {
			return false
		}
		record = found
		return true
	}, 5*time.Second, 10*time.Millisecond)
	return store, record, done
}

func startEmbeddingRequest(t *testing.T, record daemon.RuntimeRecord, path, body string) <-chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, record.Endpoint().BaseURL()+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan error, 1)
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			res.Body.Close()
		}
		done <- err
	}()
	return done
}

type pausedError struct {
	formatting chan struct{}
	resume     chan struct{}
	once       sync.Once
}

func (e *pausedError) Error() string {
	e.once.Do(func() { close(e.formatting) })
	<-e.resume
	return "model unavailable"
}

func TestServePrintsFailureBeforeOwnerRelease(t *testing.T) {
	output, err := os.CreateTemp(t.TempDir(), "stderr")
	require.NoError(t, err)
	defer output.Close()
	stderr := os.Stderr
	os.Stderr = output
	defer func() { os.Stderr = stderr }()
	store := daemon.RuntimeStore{Dir: t.TempDir(), Prefix: "kit-embed"}
	failure := &pausedError{formatting: make(chan struct{}), resume: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- serve(t.Context(), Options{DataDir: store.Dir}, func(context.Context, string, string) (engine, error) { return nil, failure }, daemon.Endpoint.ListenContext)
	}()
	defer func() {
		close(failure.resume)
		require.ErrorIs(t, <-done, failure)
		printed, err := os.ReadFile(output.Name())
		require.NoError(t, err)
		require.Contains(t, string(printed), "model unavailable")
	}()
	select {
	case <-failure.formatting:
	case err := <-done:
		done <- err
		require.FailNow(t, "Serve returned before printing its error")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond) //nolint:kennlint // deadlinetest: probes the OS lock while error formatting is paused
	defer cancel()
	release, err := store.AcquireOwnerLock(ctx)
	if release != nil {
		release()
	}
	require.ErrorIs(t, err, context.DeadlineExceeded, "failure must be published before ownership is released")
}

func TestTrialRejectsInvalidSampleBeforeModelLookup(t *testing.T) {
	d := dashboard{}
	req := lab.Request{Model: filepath.Join(t.TempDir(), "absent.gguf"), Download: true, Query: "q", Documents: []string{"first", ""}}
	body, err := json.Marshal(req)
	require.NoError(t, err)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/benchmark", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.compare(w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "document 2 is empty")
}

func TestServeRequestAdmission(t *testing.T) {
	const host = "studio.example.ts.net"
	const auth = "Bearer test-key"

	ctx, cancel := context.WithCancel(t.Context())
	called := false
	e := &fakeEngine{dims: 2, run: func(context.Context, string) ([]float32, int, error) {
		called = true
		return []float32{1, 0}, 1, nil
	}}
	start := func(opts Options) string {
		opts.DataDir = t.TempDir()
		_, record, done := startServeWithOptions(t, ctx, opts, e, daemon.Endpoint.ListenContext)
		t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
		return record.Endpoint().BaseURL()
	}
	local := start(Options{})
	shared := start(Options{AllowedHosts: []string{"other.test", " " + host + " "}, APIKey: "test-key"})
	for _, tc := range []struct {
		base, contentType, name, host, auth, origin, path string
		ping                                              bool
		want                                              int
	}{
		{base: shared, name: "shared key cannot run local trials", path: "/api/benchmark", host: host, auth: auth, want: http.StatusNotFound},
		{base: shared, name: "shared key cannot discover apps", path: "/api/setup", host: host, auth: auth, want: http.StatusNotFound},
		{base: shared, name: "shared key cannot read AgentsView samples", path: "/api/samples", host: host, auth: auth, want: http.StatusNotFound},
		{base: local, name: "dashboard cross-port", path: "/api/benchmark", origin: "http://localhost:1", contentType: "application/json", want: http.StatusForbidden},
		{base: local, name: "trial content type", path: "/api/benchmark", contentType: "text/plain", want: http.StatusUnsupportedMediaType},
		{base: local, name: "trial rejects embedding payload", path: "/api/benchmark", contentType: "application/json", want: http.StatusBadRequest},
		{base: local, name: "read-only history", path: "/api/activity", contentType: "application/json", want: http.StatusMethodNotAllowed},
		{base: local, name: "foreign host", host: "rebind.example:1234", contentType: "application/json", want: http.StatusForbidden},
		{base: local, name: "foreign origin", origin: "https://site.example", contentType: "application/json", want: http.StatusForbidden},
		{base: local, name: "text plain chat post", path: chatPath, contentType: "text/plain", want: http.StatusUnsupportedMediaType},
		{base: shared, name: "chat without key", path: chatPath, host: host, want: http.StatusUnauthorized},
		{base: shared, name: "chat unlisted host", path: chatPath, host: "other.example", auth: auth, want: http.StatusForbidden},
		{base: local, name: "text plain post", contentType: "text/plain", want: http.StatusUnsupportedMediaType},
		{base: local, name: "missing content type", contentType: "", want: http.StatusUnsupportedMediaType},
		{base: local, name: "valid loopback json", origin: "http://127.0.0.1:8080", contentType: "application/json; charset=utf-8", want: http.StatusOK},
		{base: shared, name: "mixed case scheme", host: host, auth: "bEaReR test-key", want: http.StatusOK},
		{base: shared, name: "case and port", host: "Studio.Example.TS.net:443", auth: auth, want: http.StatusOK},
		{base: shared, name: "multiple bearer spaces", host: host, auth: "Bearer   test-key", want: http.StatusOK},
		{base: shared, name: "wrong key", host: host, auth: "Bearer TEST-KEY", want: http.StatusUnauthorized},
		{base: shared, name: "loopback", host: "127.0.0.1", want: http.StatusUnauthorized},
		{base: shared, name: "ping", host: host, ping: true, want: http.StatusUnauthorized},
		{base: shared, name: "unlisted", host: "other.example", auth: auth, want: http.StatusForbidden},
		{base: shared, name: "shared foreign origin", host: host, auth: auth, origin: "https://other.example", want: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			method, path, body := http.MethodPost, "/v1/embeddings", `{"model":"nomic-embed-text","input":"hi"}`
			if tc.path != "" {
				path = tc.path
			}
			if tc.ping {
				method, path, body = http.MethodGet, "/api/ping", ""
			}
			if tc.base == shared {
				tc.contentType = "application/json"
			}
			req, err := http.NewRequestWithContext(t.Context(), method, tc.base+path, strings.NewReader(body))
			require.NoError(t, err)
			if tc.host != "" {
				req.Host = tc.host
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
			require.NoError(t, err)
			defer res.Body.Close()
			assert.Equal(t, tc.want, res.StatusCode)
			if tc.path == chatPath && tc.want == http.StatusUnsupportedMediaType {
				var body kitError
				require.NoError(t, json.UnmarshalRead(res.Body, &body))
				assert.Equal(t, "unsupported_media_type", body.Error.Code)
			}
			assert.Equal(t, tc.want == http.StatusOK, called)
		})
	}
}

func TestAgentsViewSampleRequiresLocalJSONPost(t *testing.T) {
	t.Setenv("AGENTSVIEW_DATA_DIR", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	_, record, done := startServe(t, ctx, t.TempDir(), &fakeEngine{dims: 2}, daemon.Endpoint.ListenContext)
	t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
	base := record.Endpoint().BaseURL()
	for _, tc := range []struct {
		method, origin, contentType, body string
		status                            int
	}{
		{"GET", base, "", "", http.StatusMethodNotAllowed},
		{"POST", "http://localhost:1", "application/json", "{}", http.StatusForbidden},
		{"POST", base, "text/plain", "{}", http.StatusUnsupportedMediaType},
		{"POST", base, "application/json", `{"url":"http://example.invalid"}`, http.StatusBadRequest},
		{"POST", base, "application/json", `{"App":"agentsview"}`, http.StatusFailedDependency},
	} {
		req, err := http.NewRequestWithContext(ctx, tc.method, base+"/api/samples", strings.NewReader(tc.body))
		require.NoError(t, err)
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Content-Type", tc.contentType)
		res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		assert.Equal(t, tc.status, res.StatusCode)
	}
}
