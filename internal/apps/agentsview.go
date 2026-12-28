package apps

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"unicode"

	"go.kenn.io/kennembed/internal/lab"
)

const (
	sampleSessions = 24
	sampleMessages = 16
)

var agentsView = app{
	label: "AgentsView",
	dirs: func(home string) []string {
		dirs := under("AGENTSVIEW_DATA_DIR", ".agentsview")(home)
		if isWindows() {
			dirs[0] = filepath.Join(dirs[0], "run")
		}
		return dirs
	},
	key: func(metadata map[string]string) (string, error) {
		if metadata["require_auth"] == "true" {
			return "", needsKey("AgentsView")
		}
		return "", nil
	},
	current: func(ctx context.Context, c conn) (Setup, error) {
		var list struct {
			Generations []struct {
				State     string `json:"state"`
				Model     string `json:"model"`
				Dimension int    `json:"dimension"`
				Embedded  int    `json:"embedded"`
				Endpoint  string `json:"search_endpoint"`
			} `json:"generations"`
		}
		if err := c.get(ctx, "/embeddings/generations", &list); err != nil {
			return Setup{}, err
		}
		for _, g := range list.Generations {
			if g.State == "active" {
				return Setup{g.Model, g.Dimension, g.Embedded, provider(g.Endpoint)}, nil
			}
		}
		return Setup{}, nil
	},
	sample: agentsViewSample,
}

func agentsViewSample(ctx context.Context, c conn) ([]lab.Document, error) {
	var page struct {
		Sessions []struct {
			ID        string `json:"id"`
			Name      string `json:"display_name"`
			First     string `json:"first_message"`
			DeletedAt string `json:"deleted_at"`
			Secrets   int    `json:"secret_leak_count"`
		} `json:"sessions"`
	}
	if err := c.get(ctx, fmt.Sprintf("/sessions?include_one_shot=true&limit=%d", sampleSessions), &page); err != nil {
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
		path := fmt.Sprintf("/sessions/%s/messages?roles=user,assistant&direction=desc&limit=%d&include_dialogue=true", url.PathEscape(session.ID), sampleMessages)
		if err := c.get(ctx, path, &window); err != nil {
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
			if text = strings.TrimSpace(text); text != "" {
				docs = append(docs, lab.Document{Title: title(session.Name, session.First), Text: text})
			}
		}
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
	return "Untitled"
}
