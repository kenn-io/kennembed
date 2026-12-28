package apps

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"

	"go.kenn.io/kennembed/internal/lab"
)

var kata = app{
	label: "Kata",
	ping:  "/api/v1/ping",
	// Kata keeps one directory for each database.
	dirs: func(home string) []string {
		dirs, _ := filepath.Glob(filepath.Join(cmp.Or(os.Getenv("KATA_HOME"), filepath.Join(home, ".kata")), "runtime", "*"))
		return dirs
	},
	current: func(ctx context.Context, c conn) (Setup, error) {
		var status struct {
			Provider   string `json:"provider"`
			Model      string `json:"model"`
			Dimensions int    `json:"dimensions"`
		}
		if err := c.get(ctx, "/embeddings/local", &status); err != nil {
			return Setup{}, err
		}
		if status.Provider == "none" {
			return Setup{}, nil
		}
		out := Setup{Model: status.Model, Dimensions: status.Dimensions, Provider: Server}
		switch status.Provider {
		case "built_in":
			out.Provider = Kennembed
		case "ollama":
			out.Provider = Ollama
		}
		var health struct {
			Embeddings struct {
				Embedded int `json:"embedded"`
			} `json:"embeddings"`
		}
		if err := c.get(ctx, "/health", &health); err != nil {
			return Setup{}, err
		}
		out.Indexed = health.Embeddings.Embedded
		return out, nil
	},
	sample: func(ctx context.Context, c conn) ([]lab.Document, error) {
		var list struct {
			Issues []struct {
				Title string `json:"title"`
				Body  string `json:"body"`
			} `json:"issues"`
		}
		if err := c.get(ctx, fmt.Sprintf("/issues?limit=%d", maxItems), &list); err != nil {
			return nil, err
		}
		var docs []lab.Document
		for _, issue := range list.Issues {
			docs = append(docs, lab.Document{Title: issue.Title, Text: issue.Title + "\n\n" + issue.Body})
		}
		return docs, nil
	},
}
