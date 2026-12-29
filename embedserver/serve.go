package embedserver

import (
	"context"
	"crypto/subtle"
	"encoding/json/v2"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.kenn.io/kennembed/internal/apps"
	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kennembed/web"

	"go.kenn.io/kit/daemon"
	"go.kenn.io/kit/embedlocal"
	"go.kenn.io/kit/embedlocal/embedassets"
	"go.kenn.io/kit/provenance"
)

type pingResponse struct {
	daemon.PingInfo
	Build    provenance.Info `json:"build,omitzero"`
	Pressure pressure        `json:"pressure"`
}

// Options configures the foreground server. DataDir defaults to DefaultDir only when APIKey is empty.
// Listen defaults to 127.0.0.1:0, Library defaults beside the executable, and
// DefaultModel names the text model a request with an empty model gets. It
// falls back to the built-in Nomic model when empty and never changes what the
// nomic-embed-text names mean. Kenn apps pass embedlocal.Granite30MModel explicitly.
// Runtime records use the kit-embed prefix in DataDir.
type Options struct {
	// ShowDashboardURL prints an additional URL for interactive starts.
	ShowDashboardURL                       bool
	Limits                                 Limits
	pairs                                  map[string]modelPair
	DataDir, Listen, Library, DefaultModel string
	// AllowedHosts adds request host names for loopback proxies and requires APIKey.
	AllowedHosts []string
	// APIKey requires a separate DataDir and a bearer token on every request.
	APIKey string
	// OnCPUText, if non-nil, runs once when a text model loads on the CPU
	// rather than a GPU.
	OnCPUText func()
	// Build is reported by /api/ping, so apps can tell that the running server
	// is older than the installed one.
	Build provenance.Info
}

// DefaultDir returns the shared per-user embeddings data directory.
func DefaultDir() (string, error) {
	return embedlocal.DefaultDir()
}

func serverDir(dir string, keyed bool) (string, error) {
	if !keyed && dir != "" {
		return filepath.Abs(dir)
	}
	shared, err := DefaultDir()
	if err != nil {
		return "", err
	}
	if !keyed {
		return filepath.Abs(shared)
	}
	ownDir := errors.New("a server with an API key requires its own --data-dir because local apps discover the default server and send no key")
	if dir == "" {
		return "", ownDir
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	// Create only the requested directory so aliases resolve even on first use.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	discovery, err := os.Stat(shared)
	if errors.Is(err, os.ErrNotExist) {
		return dir, nil
	}
	if err != nil {
		return "", err
	}
	chosen, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if os.SameFile(chosen, discovery) {
		return "", ownDir
	}
	return dir, nil
}

// Serve prints its loopback URL to stderr after publishing its runtime record.
// Models load on demand from installed assets. Cancellation closes connections
// and waits for active inference before native cleanup. Serve prints any
// returned error to stderr.
func Serve(ctx context.Context, opts Options) error {
	load := func(ctx context.Context, dir, library string) (engine, error) {
		return openModelsContext(ctx, dir, library, opts.DefaultModel, os.Stderr)
	}
	return serve(ctx, opts, load, daemon.Endpoint.ListenContext)
}

func serve(ctx context.Context, opts Options, load func(context.Context, string, string) (engine, error), listen func(daemon.Endpoint, context.Context) (net.Listener, error)) (err error) {
	var release func()
	defer func() {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		if release != nil {
			release()
		}
	}()
	if err := opts.Limits.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(opts.APIKey) != opts.APIKey {
		return errors.New("API key must not have leading or trailing whitespace")
	}
	if len(opts.AllowedHosts) > 0 && opts.APIKey == "" {
		return errors.New("allowed hosts require an API key")
	}
	admission, err := newAdmission(opts.Limits)
	if err != nil {
		return err
	}
	opts.DataDir, err = serverDir(opts.DataDir, opts.APIKey != "")
	if err != nil {
		return err
	}
	ep, err := daemon.ParseEndpoint(opts.Listen, daemon.ParseEndpointOptions{DefaultTCPAddress: "127.0.0.1:0", TCPPolicy: daemon.RequireLoopback})
	if err != nil {
		return err
	}
	if ep.IsUnix() {
		return errors.New("embeddings requires a loopback TCP endpoint")
	}
	store := daemon.RuntimeStore{Dir: opts.DataDir, Prefix: embedlocal.Service}
	lockCtx, cancelLock := context.WithTimeout(ctx, time.Second)
	release, err = store.AcquireOwnerLock(lockCtx)
	cancelLock()
	if err != nil {
		return fmt.Errorf("cannot own %s, another kennembed may be running: %w", opts.DataDir, err)
	}
	// The owner lock proves that servers which left records are gone.
	if _, err := store.CleanupDead(); err != nil {
		return fmt.Errorf("remove stale runtime records: %w", err)
	}
	if opts.Library == "" {
		executable, e := os.Executable()
		if e != nil {
			return e
		}
		opts.Library = filepath.Join(filepath.Dir(executable), embedassets.LibraryName())
	}
	if _, err := fmt.Fprintln(os.Stderr, "Starting local embeddings server..."); err != nil {
		return err
	}
	engine, err := load(ctx, opts.DataDir, opts.Library)
	if err != nil {
		return err
	}
	if m, ok := engine.(*models); ok {
		m.onCPUText = opts.OnCPUText
		m.setLimits(opts.Limits)
	}
	var path string
	var history *lab.History
	defer func() {
		// Native batches can record GPU time until the engine finishes closing.
		err = errors.Join(err, engine.Close())
		if history != nil {
			err = errors.Join(err, history.Close())
		}
		if path != "" {
			err = errors.Join(err, os.Remove(path))
		}
	}()
	listener, err := listen(ep, ctx)
	if err != nil {
		return err
	}
	defer listener.Close()
	ep.Address = listener.Addr().String()
	record := daemon.NewRuntimeRecord(embedlocal.Service, embedlocal.Version, ep)
	ping := daemon.PingInfo{OK: true, Service: record.Service, Version: record.Version, PID: record.PID}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	local := newLocal(engine)
	embeddings := local.h
	embeddings.log = os.Stderr
	if opts.pairs == nil {
		if err := opts.SetModelPairs(nil, ""); err != nil {
			return err
		}
	}
	embeddings.pairs = opts.pairs
	kitHandler := localModelHandler(local)
	history, err = lab.Open(ctx, opts.DataDir)
	if err != nil {
		return fmt.Errorf("open embedding activity: %w", err)
	}
	if m, ok := engine.(*models); ok {
		m.history = history
	}
	dash := dashboard{history: history, handler: embeddings, admission: admission, library: opts.Library}
	ui := web.Handler()
	// Serve registers new connections synchronously. Close interrupts I/O
	// but the handlers can still be recording their final usage.
	var connections sync.WaitGroup
	server := &http.Server{
		ConnState: func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				connections.Add(1)
			case http.StateClosed, http.StateHijacked:
				connections.Done()
			}
		},
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute, BaseContext: func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowLoopbackRequest(w, r, ep, opts) {
				return
			}
			// Clients that can only configure a base URL can still identify
			// their traffic. Normalize before admission and tracing.
			app := r.Header.Get("X-Kenn-App")
			if name, path, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/"); ok && opts.APIKey == "" && (path == "v1/embed" || path == "v1/embeddings") && slices.Contains(apps.Names(), name) {
				app = name
				r.URL.Path, r.URL.RawPath = "/"+path, ""
			}
			if r.Method == http.MethodPost && (r.URL.Path == "/v1/embed" || r.URL.Path == "/v1/embeddings" || r.URL.Path == "/v1/faces" || r.URL.Path == chatPath) {
				if !requireJSONContentType(w, r) {
					return
				}
				work, err := admission.begin()
				if r.URL.Path != chatPath {
					traced, span := traceRequest(r)
					defer span.End()
					r = traced
					// Only the face route identifies the model without reading the body.
					if r.URL.Path == "/v1/faces" {
						work.model = embedassets.FaceModel
					}
					defer dash.record(r.Context(), app, work, time.Now())
				}
				if err != nil {
					admission.reject(err)
					writeLimitError(w, r, err)
					return
				}
				defer work.release()
				r = r.WithContext(context.WithValue(r.Context(), reservationKey{}, work))
			}
			if strings.HasPrefix(r.URL.Path, "/v1/models/") {
				embeddings.describePair(w, r)
				return
			}
			switch r.URL.Path {
			case "/api/setup", "/api/activity", "/api/models", "/api/benchmark", "/api/samples":
				// A shared inference key does not grant access to local data or model files.
				if opts.APIKey != "" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Cache-Control", "no-store")
				if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
					http.Error(w, "same origin required", http.StatusForbidden)
					return
				}
				if r.URL.Path == "/api/benchmark" || r.URL.Path == "/api/samples" {
					if r.Method != http.MethodPost {
						http.Error(w, "POST required", http.StatusMethodNotAllowed)
						return
					}
					if r.URL.Path == "/api/samples" {
						appSample(w, r)
						return
					}
					traced, span := traceRequest(r)
					defer span.End()
					dash.compare(w, traced)
					return
				}
				if r.Method != http.MethodGet {
					http.Error(w, "GET required", http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/setup" {
					_ = json.MarshalWrite(w, dash.setup(r.Context()))
					return
				}
				if r.URL.Path == "/api/models" {
					_ = json.MarshalWrite(w, dash.models(r.Context()))
					return
				}
				_ = json.MarshalWrite(w, dash.activity())
			case "/api/ping":
				if r.Method != http.MethodGet {
					w.Header().Set("Allow", http.MethodGet)
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.MarshalWrite(w, pingResponse{PingInfo: ping, Build: opts.Build, Pressure: admission.snapshot(engine)})
			case "/v1/models":
				if r.Method != http.MethodGet {
					w.Header().Set("Allow", "GET")
					http.Error(w, "GET required", http.StatusMethodNotAllowed)
					return
				}
				embeddings.availableModels(w, r)
			case chatPath:
				serveChat(w, r, engine, embeddings.log)
			case "/v1/faces":
				if r.Method != http.MethodPost {
					w.Header().Set("Allow", "POST")
					http.Error(w, "POST required", http.StatusMethodNotAllowed)
					return
				}
				embeddings.faces(w, r)
			case "/v1/embed":
				kitHandler.ServeHTTP(w, r)
			case "/v1/embeddings":
				if r.Method != http.MethodPost {
					w.Header().Set("Allow", "POST")
					http.Error(w, "POST required", http.StatusMethodNotAllowed)
					return
				}
				embeddings.ServeHTTP(w, r)
			default:
				if opts.APIKey != "" || r.Method != http.MethodGet || (r.URL.Path != "/" && !strings.HasPrefix(r.URL.Path, "/assets/")) {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				ui.ServeHTTP(w, r)
			}
		}),
	}
	path, err = store.Write(record)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(os.Stderr, ep.BaseURL()+"/v1"); err != nil {
		return err
	}
	if opts.ShowDashboardURL {
		fmt.Fprintln(os.Stderr, "Dashboard", ep.BaseURL()+"/")
	}
	shutdown := make(chan error, 1)
	go func() { <-ctx.Done(); shutdown <- server.Close() }()
	err = server.Serve(listener)
	cancel()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	err = errors.Join(err, <-shutdown)
	connections.Wait()
	// Drain decoded previews and synchronous native calls before closing models,
	// even after Close has interrupted their HTTP connections. Hold both gates
	// through cleanup.
	embeddings.previews <- struct{}{}
	embeddings.gate <- struct{}{}
	if embeddings.batches != nil {
		embeddings.batches.close()
	}
	return err
}

func allowLoopbackRequest(w http.ResponseWriter, r *http.Request, ep daemon.Endpoint, opts Options) bool {
	if !isAllowedLoopbackHost(r.Host, ep, opts.AllowedHosts) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && !isLoopbackOrigin(origin) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return false
	}
	if opts.APIKey != "" {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare([]byte(strings.TrimLeft(token, " ")), []byte(opts.APIKey)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return false
		}
	}
	return true
}

func isAllowedLoopbackHost(host string, ep daemon.Endpoint, allowed []string) bool {
	if ep.IsUnix() && (host == "" || strings.EqualFold(host, "unix") || strings.EqualFold(host, "localhost")) {
		return true
	}
	h := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		h = parsedHost
	} else {
		h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	}
	if strings.EqualFold(h, "localhost") || slices.ContainsFunc(allowed, func(name string) bool { return strings.EqualFold(h, strings.TrimSpace(name)) }) {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	h := u.Hostname()
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func requireJSONContentType(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		if r.URL.Path == chatPath {
			writeError(w, 415, "unsupported_media_type", "Content-Type must be application/json")
		} else {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		}
		return false
	}
	return true
}
