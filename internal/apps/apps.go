// Package apps reads the search setup and a small sample of recent text from
// the Kenn apps running on this computer.
package apps

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/daemon"
)

const (
	maxItems = 256
	// Long texts would dominate the time a small sample takes.
	maxText = 1900
	// The comparison indexes about 1,000 passages at most.
	maxSample = 640_000
)

// Where an app sends its text to be embedded.
const (
	Kennembed = "kennembed"
	Ollama    = "ollama"
	Server    = "server"
)

// Setup is what an app searches by meaning with today. An app that runs but
// has this turned off has no model.
type Setup struct {
	Model      string
	Dimensions int
	// Indexed counts the app's own items. Zero when the app does not say.
	Indexed  int
	Provider string
}

// ErrNotRunning means no daemon of the app answers on this computer.
var ErrNotRunning = errors.New("is not running")

type app struct {
	label, ping string
	// dirs lists where the daemon publishes its address.
	dirs func(home string) []string
	// key returns what the daemon asks local callers to send, or an error
	// when only its owner can supply it.
	key     func(metadata map[string]string) (string, error)
	current func(context.Context, conn) (Setup, error)
	sample  func(context.Context, conn, *sample) error
}

var apps = map[string]app{
	"agentsview": agentsView,
	"docbank":    docbank,
	"kata":       kata,
	"msgvault":   msgvault,
}

// Names lists the apps this package can read.
func Names() []string { return []string{"agentsview", "msgvault", "docbank", "kata"} }

// Current reports what a running app searches with.
func Current(ctx context.Context, name string) (Setup, error) {
	return use(ctx, name, func(ctx context.Context, a app, c conn) (Setup, error) { return a.current(ctx, c) })
}

// Sample returns recent text from a running app, newest first.
func Sample(ctx context.Context, name string) ([]lab.Document, error) {
	return use(ctx, name, func(ctx context.Context, a app, c conn) ([]lab.Document, error) {
		var out sample
		if err := a.sample(ctx, c, &out); err != nil {
			return nil, err
		}
		if len(out.docs) < 2 {
			return nil, fmt.Errorf("%s has fewer than two recent items to compare", a.label)
		}
		return out.docs, nil
	})
}

type sample struct {
	docs []lab.Document
	size int
}

// add retains only the clipped text and reports when the reader should stop.
func (s *sample) add(text string, names ...string) bool {
	text = clip(strings.TrimSpace(text), maxText)
	if text == "" {
		return false
	}
	if s.size+len(text) > maxSample {
		return true
	}
	s.size += len(text)
	s.docs = append(s.docs, lab.Document{Title: strings.Clone(title(names...)), Text: strings.Clone(text)})
	return len(s.docs) == maxItems || s.size == maxSample
}

// conn talks to one running daemon.
type conn struct {
	client *http.Client
	label  string
	base   string
	key    string
}

// use finds the running daemon and calls read. It never starts a daemon,
// opens an archive or accepts an address from the browser.
func use[T any](ctx context.Context, name string, read func(context.Context, app, conn) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var none T
	a, ok := apps[name]
	if !ok {
		return none, fmt.Errorf("unknown app %q", name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return none, err
	}
	stopped := fmt.Errorf("%s %w", a.label, ErrNotRunning)
	var records []daemon.RuntimeRecord
	for _, dir := range a.dirs(home) {
		// List would create a missing directory.
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		found, err := (daemon.RuntimeStore{Dir: dir, ValidateFiles: true}).List()
		if err != nil {
			return none, fmt.Errorf("cannot read where %s is running", a.label)
		}
		records = append(records, found...)
	}
	// Only read the local archive, never a mirror of another computer.
	slices.Reverse(records)
	for _, rec := range records {
		ep := rec.Endpoint()
		if rec.Service != name || rec.Metadata["read_only"] == "true" || (!ep.IsUnix() && daemon.RequireLoopback(ep.Address) != nil) ||
			!daemon.RuntimeProcessAlive(rec) || daemon.CompareRuntimeProcessIdentity(rec) == daemon.ProcessIdentityMismatch {
			continue
		}
		base := ep.BaseURL()
		if browser, err := url.Parse(rec.Metadata["browser_url"]); err == nil {
			base += strings.TrimRight(browser.EscapedPath(), "/")
		}
		client := ep.HTTPClient(daemon.HTTPClientOptions{Timeout: 15 * time.Second})
		defer client.CloseIdleConnections()
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		info, err := daemon.ProbeHTTP(ctx, client, base, daemon.ProbeOptions{Path: a.ping, ExpectedService: name})
		if err != nil || info.PID != rec.PID {
			continue
		}
		c := conn{client: client, label: a.label, base: base + "/api/v1"}
		if a.key != nil {
			if c.key, err = a.key(rec.Metadata); err != nil {
				return none, err
			}
		}
		return read(ctx, a, c)
	}
	return none, stopped
}

func (c conn) get(ctx context.Context, path string, out any) error {
	return c.call(ctx, http.MethodGet, path, nil, out)
}

// post is for reads whose question does not fit in a URL.
func (c conn) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return c.call(ctx, http.MethodPost, path, body, out)
}

// call keeps the daemon's own error text out of the page, because it can hold
// private names.
func (c conn) call(ctx context.Context, method, path string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.key != "" {
		req.Header.Set("X-Api-Key", c.key)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s stopped answering, try again", c.label)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotImplemented:
		// AgentsView can still serve a corpus before embeddings are configured.
		if c.label == "AgentsView" && path == "/embeddings/generations" {
			return nil
		}
		return fmt.Errorf("%s does not support this request", c.label)
	case http.StatusUnauthorized, http.StatusForbidden:
		return needsKey(c.label)
	default:
		return fmt.Errorf("%s could not answer (HTTP %d), an update may help", c.label, res.StatusCode)
	}
	if err := json.UnmarshalRead(io.LimitReader(res.Body, 32<<20), out); err != nil {
		return fmt.Errorf("%s sent an answer Kennembed cannot read, an update may help", c.label)
	}
	return nil
}

func needsKey(label string) error {
	return fmt.Errorf("%s is protected by a key, so Kennembed cannot read it", label)
}

// under returns the app's data directory below home unless env moves it.
func under(env, name string) func(string) []string {
	return func(home string) []string {
		return []string{cmp.Or(os.Getenv(env), filepath.Join(home, name))}
	}
}

// provider places an embedding server address.
func provider(endpoint string) string {
	if endpoint == "" {
		return Kennembed
	}
	u, err := url.Parse(endpoint)
	if err == nil && u.Port() == "11434" && (u.Hostname() == "localhost" || daemon.RequireLoopback(u.Host) == nil) {
		return Ollama
	}
	return Server
}

func clip(s string, most int) string {
	for i := range s {
		if most == 0 {
			return s[:i]
		}
		most--
	}
	return s
}

func isWindows() bool { return runtime.GOOS == "windows" }
