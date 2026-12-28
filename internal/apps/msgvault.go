package apps

import (
	"cmp"
	"context"
	"fmt"

	"go.kenn.io/kennembed/internal/lab"
)

// Reading a message body takes one request each.
const sampleMail = 200

var msgvault = app{
	label: "msgvault",
	dirs:  under("MSGVAULT_HOME", ".msgvault"),
	key: func(metadata map[string]string) (string, error) {
		if cmp.Or(metadata["auth_fingerprint"], "none") != "none" {
			return "", needsKey("msgvault")
		}
		return "", nil
	},
	current: func(ctx context.Context, c conn) (Setup, error) {
		var stats struct {
			Vector *struct {
				Active *struct {
					Model     string `json:"model"`
					Dimension int    `json:"dimension"`
					Messages  int    `json:"message_count"`
				} `json:"active_generation"`
			} `json:"vector_search"`
		}
		if err := c.get(ctx, "/stats", &stats); err != nil {
			return Setup{}, err
		}
		if stats.Vector == nil || stats.Vector.Active == nil {
			return Setup{}, nil
		}
		active := stats.Vector.Active
		out := Setup{active.Model, active.Dimension, active.Messages, Server}
		var local struct {
			Provider string `json:"provider"`
		}
		// Older versions do not say where the model runs.
		if err := c.get(ctx, "/embeddings/local", &local); err == nil {
			switch local.Provider {
			case "builtin":
				out.Provider = Kennembed
			case "ollama":
				out.Provider = Ollama
			}
		}
		return out, nil
	},
	sample: func(ctx context.Context, c conn) ([]lab.Document, error) {
		var docs []lab.Document
		for page := 1; page <= sampleMail/100; page++ {
			var list struct {
				Messages []struct {
					ID int64 `json:"id"`
				} `json:"messages"`
			}
			if err := c.get(ctx, fmt.Sprintf("/messages?page=%d&page_size=100", page), &list); err != nil {
				return nil, err
			}
			for _, item := range list.Messages {
				var m struct {
					Subject      string `json:"subject"`
					Conversation string `json:"conversation_title"`
					Body         string `json:"body_text"`
					DeletedAt    string `json:"deleted_at"`
				}
				if err := c.get(ctx, fmt.Sprintf("/messages/%d", item.ID), &m); err != nil {
					return nil, err
				}
				if m.Body == "" || m.DeletedAt != "" {
					continue
				}
				// msgvault embeds the subject with the body.
				if m.Subject != "" {
					m.Body = "Subject: " + m.Subject + "\n\n" + m.Body
				}
				docs = append(docs, lab.Document{Title: cmp.Or(m.Subject, m.Conversation), Text: m.Body})
			}
			if len(list.Messages) < 100 {
				break
			}
		}
		return docs, nil
	},
}
