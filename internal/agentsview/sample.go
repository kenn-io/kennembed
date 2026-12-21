// Package agentsview reads the search setup and a small sample of recent
// conversations from a running local daemon.
package agentsview

import (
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
	"unicode"

	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/daemon"
)

var errUnavailable = errors.New("no local AgentsView daemon found, start agentsview serve or choose files")

const (
	sampleSessions = 24
	sampleMessages = 16
)

// Setup is the index AgentsView searches today.
type Setup struct {
	Model      string
	Dimensions int
	// Indexed counts the messages in the active index.
	Indexed int
	// Endpoint is empty when AgentsView uses the built-in server.
	Endpoint string
}

// Current reports the active embedding index, or a zero Setup when search by
// meaning is off.
func Current(ctx context.Context) (Setup, error) {
	var out Setup
	err := connect(ctx, func(ctx context.Context, client *http.Client, api string) error {
		var list struct {
			Generations []struct {
				State     string `json:"state"`
				Model     string `json:"model"`
				Dimension int    `json:"dimension"`
				Embedded  int    `json:"embedded"`
				Endpoint  string `json:"search_endpoint"`
			} `json:"generations"`
		}
		if err := get(ctx, client, api+"/embeddings/generations", &list); err != nil {
			return err
		}
		for _, g := range list.Generations {
			if g.State == "active" {
				out = Setup{g.Model, g.Dimension, g.Embedded, g.Endpoint}
			}
		}
		return nil
	})
	return out, err
}

// Sample returns recent dialogue, each message titled with its session.
func Sample(ctx context.Context) ([]lab.Document, error) {
	var docs []lab.Document
	err := connect(ctx, func(ctx context.Context, client *http.Client, api string) (err error) {
		docs, err = sample(ctx, client, api+"/sessions")
		return err
	})
	return docs, err
}

// connect finds the running daemon and calls use with its API base. It never
// starts a daemon, opens the archive or accepts an address from the browser.
func connect(ctx context.Context, use func(ctx context.Context, client *http.Client, api string) error) error {
	dir := os.Getenv("AGENTSVIEW_DATA_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return errUnavailable
		}
		dir = filepath.Join(home, ".agentsview")
	}
	if runtime.GOOS == "windows" {
		dir = filepath.Join(dir, "run")
	}
	if _, err := os.Stat(dir); err != nil {
		return errUnavailable
	}
	records, err := (daemon.RuntimeStore{Dir: dir, ValidateFiles: true}).List()
	if err != nil {
		return errors.New("cannot read AgentsView runtime records, check AGENTSVIEW_DATA_DIR")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Mirrors of other machines' archives also register here. Prefer the daemon
	// that owns this computer's archive, then the newest.
	slices.Reverse(records)
	slices.SortStableFunc(records, func(a, b daemon.RuntimeRecord) int {
		return cmp.Compare(a.Metadata["read_only"], b.Metadata["read_only"])
	})
	for _, rec := range records {
		ep := rec.Endpoint()
		if rec.Service != "agentsview" || ep.Network != daemon.NetworkTCP || daemon.RequireLoopback(ep.Address) != nil ||
			!daemon.RuntimeProcessAlive(rec) || daemon.CompareRuntimeProcessIdentity(rec) == daemon.ProcessIdentityMismatch {
			continue
		}
		if rec.Metadata["require_auth"] == "true" {
			return errors.New("AgentsView requires authentication, choose files instead")
		}
		base := ep.BaseURL()
		if browser, err := url.Parse(rec.Metadata["browser_url"]); err == nil {
			base += strings.TrimRight(browser.EscapedPath(), "/")
		}
		client := ep.HTTPClient(daemon.HTTPClientOptions{})
		defer client.CloseIdleConnections()
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		info, err := daemon.ProbeHTTP(ctx, client, base, daemon.ProbeOptions{ExpectedService: "agentsview"})
		if err == nil && info.PID == rec.PID {
			return use(ctx, client, base+"/api/v1")
		}
	}
	return errUnavailable
}

func sample(ctx context.Context, client *http.Client, endpoint string) ([]lab.Document, error) {
	var page struct {
		Sessions []struct {
			ID        string `json:"id"`
			Name      string `json:"display_name"`
			First     string `json:"first_message"`
			DeletedAt string `json:"deleted_at"`
			Secrets   int    `json:"secret_leak_count"`
		} `json:"sessions"`
	}
	if err := get(ctx, client, fmt.Sprintf("%s?limit=%d", endpoint, sampleSessions), &page); err != nil {
		return nil, err
	}
	var docs []lab.Document
	for _, session := range page.Sessions[:min(len(page.Sessions), sampleSessions)] {
		if session.ID == "" || session.ID == "." || session.ID == ".." || session.DeletedAt != "" || session.Secrets > 0 {
			continue
		}
		var window struct {
			Dialogue map[int]string `json:"dialogue_text"`
			Messages []struct {
				Ordinal  int    `json:"ordinal"`
				Role     string `json:"role"`
				Content  string `json:"content"`
				System   bool   `json:"is_system"`
				Thinking bool   `json:"has_thinking"`
				Tool     bool   `json:"has_tool_use"`
				Boundary bool   `json:"is_compact_boundary"`
			} `json:"messages"`
		}
		path := fmt.Sprintf("%s/%s/messages?roles=user,assistant&direction=desc&limit=%d&include_dialogue=true", endpoint, url.PathEscape(session.ID), sampleMessages)
		if err := get(ctx, client, path, &window); err != nil {
			return nil, err
		}
		for _, m := range window.Messages[:min(len(window.Messages), sampleMessages)] {
			if (m.Role != "user" && m.Role != "assistant") || m.System || m.Thinking || m.Tool || m.Boundary {
				continue
			}
			text := m.Content
			if window.Dialogue != nil {
				text = window.Dialogue[m.Ordinal]
			}
			// Long messages would dominate the time a small sample takes.
			if text = strings.TrimSpace(text); text != "" && len(text) <= 2048 {
				docs = append(docs, lab.Document{Title: title(session.Name, session.First), Text: text})
			}
		}
	}
	if len(docs) < 2 {
		return nil, errors.New("fewer than two eligible messages in recent AgentsView sessions, choose files instead")
	}
	return docs, nil
}

// title returns the first line of the first name that says something, short
// enough for a list.
func title(names ...string) string {
	for _, name := range names {
		name, _, _ = strings.Cut(strings.TrimSpace(name), "\n")
		if !strings.ContainsFunc(name, unicode.IsLetter) {
			continue
		}
		if r := []rune(name); len(r) > 80 {
			name = strings.TrimSpace(string(r[:79])) + "…"
		}
		return name
	}
	return "Untitled session"
}

func get(ctx context.Context, client *http.Client, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return errUnavailable
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("could not reach AgentsView, check the local daemon and try again")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("AgentsView refused the sample request, check the daemon or choose files")
	}
	if err := json.UnmarshalRead(io.LimitReader(res.Body, 4<<20), out); err != nil {
		return errors.New("invalid or oversized response from AgentsView, choose files instead")
	}
	return nil
}
