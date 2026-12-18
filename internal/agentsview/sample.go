// Package agentsview reads a bounded corpus from a running local daemon.
package agentsview

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"go.kenn.io/kit/daemon"
)

var errUnavailable = errors.New("no local AgentsView daemon found, start agentsview serve or choose an export")

// Sample returns recent dialogue only. Never start a daemon, open the archive,
// or accept an address from the browser.
func Sample(ctx context.Context) ([]string, error) {
	dir := os.Getenv("AGENTSVIEW_DATA_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, errUnavailable
		}
		dir = filepath.Join(home, ".agentsview")
	}
	if runtime.GOOS == "windows" {
		dir = filepath.Join(dir, "run")
	}
	if _, err := os.Stat(dir); err != nil {
		return nil, errUnavailable
	}
	records, err := (daemon.RuntimeStore{Dir: dir, ValidateFiles: true}).List()
	if err != nil {
		return nil, errors.New("cannot read AgentsView runtime records, check AGENTSVIEW_DATA_DIR")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, rec := range slices.Backward(records) {
		ep := rec.Endpoint()
		if rec.Service != "agentsview" || ep.Network != daemon.NetworkTCP || daemon.RequireLoopback(ep.Address) != nil ||
			!daemon.RuntimeProcessAlive(rec) || daemon.CompareRuntimeProcessIdentity(rec) == daemon.ProcessIdentityMismatch {
			continue
		}
		if rec.Metadata["require_auth"] == "true" {
			return nil, errors.New("AgentsView requires authentication, choose a conversation export instead")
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
			return sample(ctx, client, base+"/api/v1/sessions")
		}
	}
	return nil, errUnavailable
}

func sample(ctx context.Context, client *http.Client, endpoint string) ([]string, error) {
	var page struct {
		Sessions []struct {
			ID        string `json:"id"`
			DeletedAt string `json:"deleted_at"`
			Secrets   int    `json:"secret_leak_count"`
		} `json:"sessions"`
	}
	if err := get(ctx, client, endpoint+"?limit=8", &page); err != nil {
		return nil, err
	}
	var docs []string
	for _, session := range page.Sessions[:min(len(page.Sessions), 8)] {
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
		path := endpoint + "/" + url.PathEscape(session.ID) + "/messages?roles=user,assistant&direction=desc&limit=32&include_dialogue=true"
		if err := get(ctx, client, path, &window); err != nil {
			return nil, err
		}
		for _, m := range window.Messages[:min(len(window.Messages), 32)] {
			if (m.Role != "user" && m.Role != "assistant") || m.System || m.Thinking || m.Tool || m.Boundary {
				continue
			}
			text := m.Content
			if window.Dialogue != nil {
				text = window.Dialogue[m.Ordinal]
			}
			// Keep even heavily escaped samples below the benchmark request cap.
			if text = strings.TrimSpace(text); text != "" && len(text) <= 2048 {
				docs = append(docs, text)
			}
		}
	}
	if len(docs) < 2 {
		return nil, errors.New("fewer than two eligible messages in recent AgentsView sessions, choose an export instead")
	}
	return docs, nil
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
		return errors.New("AgentsView refused the sample request, check the daemon or choose an export")
	}
	if err := json.UnmarshalRead(io.LimitReader(res.Body, 4<<20), out); err != nil {
		return errors.New("invalid or oversized response from AgentsView, choose a smaller export")
	}
	return nil
}
