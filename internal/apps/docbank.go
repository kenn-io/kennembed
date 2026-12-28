package apps

import (
	"context"
	"fmt"

	"go.kenn.io/kennembed/internal/lab"
)

// Reading a document's text takes one request each.
const sampleDocuments = 200

var docbank = app{
	label: "Docbank",
	dirs:  under("DOCBANK_HOME", ".docbank"),
	// Docbank asks every caller for a key and leaves it for this user's own
	// programs beside its address.
	key: func(metadata map[string]string) (string, error) {
		if metadata["api_key"] == "" {
			return "", needsKey("Docbank")
		}
		return metadata["api_key"], nil
	},
	current: func(ctx context.Context, c conn) (Setup, error) {
		var status struct {
			Active   bool   `json:"active"`
			Provider string `json:"provider"`
		}
		if err := c.get(ctx, "/processing/local/status", &status); err != nil {
			return Setup{}, err
		}
		if !status.Active {
			return Setup{}, nil
		}
		// The status leaves out the model. This report names it and changes
		// nothing.
		var report struct {
			Lanes []struct {
				Kind       string `json:"input_kind"`
				Model      string `json:"model"`
				Dimensions int    `json:"dimensions"`
				Existing   bool   `json:"existing"`
			} `json:"lanes"`
		}
		if err := c.post(ctx, "/processing/local/lanes", map[string]string{"server": "auto"}, &report); err != nil {
			return Setup{}, err
		}
		for _, lane := range report.Lanes {
			if !lane.Existing || lane.Kind != "rendition_chunk" {
				continue
			}
			out := Setup{Model: lane.Model, Dimensions: lane.Dimensions, Provider: Server}
			switch status.Provider {
			case "local":
				out.Provider = Kennembed
			case "ollama":
				out.Provider = Ollama
			}
			return out, nil
		}
		return Setup{}, nil
	},
	sample: func(ctx context.Context, c conn) ([]lab.Document, error) {
		var vault struct {
			ID string `json:"vault_id"`
		}
		if err := c.get(ctx, "/vault", &vault); err != nil {
			return nil, err
		}
		var list struct {
			Items []struct {
				NodeID     int64  `json:"node_id"`
				Version    string `json:"content_version_id"`
				Name       string `json:"name"`
				Renditions []struct {
					AttachmentID string `json:"attachment_id"`
				} `json:"active_renditions"`
			} `json:"items"`
		}
		if err := c.get(ctx, fmt.Sprintf("/documents?sort=modified_at&direction=desc&page_size=%d", sampleDocuments), &list); err != nil {
			return nil, err
		}
		var docs []lab.Document
		for _, item := range list.Items {
			// Documents without extracted text cannot be searched by meaning.
			if len(item.Renditions) == 0 {
				continue
			}
			var window struct {
				Text string `json:"text"`
			}
			if err := c.post(ctx, "/renditions/windows", map[string]any{
				"vault_id": vault.ID, "node_id": item.NodeID, "content_version_id": item.Version,
				"attachment_id": item.Renditions[0].AttachmentID, "max_chars": maxText,
			}, &window); err != nil {
				return nil, err
			}
			docs = append(docs, lab.Document{Title: item.Name, Text: window.Text})
		}
		return docs, nil
	},
}
