package lab

import (
	_ "embed"
	"encoding/json"

	"go.kenn.io/kit/embedlocal"
)

// The chooser, terminal and offline cache lookup must agree even on models
// outside Kit's default shortlist.
//
//go:embed published.json
var published []byte

func Catalog() []embedlocal.TextInfo {
	var data struct {
		Models []struct {
			Name, Title, QueryPrefix, DocumentPrefix string
			Dimensions, Tokens                       int
			Download                                 int64
			English                                  bool
		}
	}
	if err := json.Unmarshal(published, &data); err != nil {
		panic(err)
	}
	out := make([]embedlocal.TextInfo, 0, len(data.Models))
	for _, m := range data.Models {
		languages := "Multilingual"
		if m.English {
			languages = "English"
		}
		out = append(out, embedlocal.TextInfo{Name: m.Name, Title: m.Title, Dimensions: m.Dimensions, MaxTokens: m.Tokens, Languages: languages, DownloadBytes: m.Download, QueryPrefix: m.QueryPrefix, DocumentPrefix: m.DocumentPrefix})
	}
	return out
}
