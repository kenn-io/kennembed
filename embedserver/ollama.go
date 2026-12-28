package embedserver

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/embedlocal/embedassets"
)

// ollamaModel is a measured model that Ollama already downloaded.
type ollamaModel struct {
	Reference, Title string
	Bytes            int64
}

// ollamaModels reads Ollama's store. It works when Ollama is not running and
// skips models without published measurements.
func ollamaModels() []ollamaModel {
	out := []ollamaModel{}
	dir, err := embedassets.OllamaModelsDir()
	if err != nil {
		return out
	}
	for _, layout := range []string{"manifests-v2", "manifests"} {
		root := filepath.Join(dir, layout)
		// A missing or unreadable store means there is nothing to reuse.
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			parts := strings.Split(filepath.ToSlash(rel), "/")
			if len(parts) != 4 {
				return nil
			}
			name := strings.Join(parts[:3], "/") + ":" + parts[3]
			for _, host := range []string{"registry.ollama.ai/", "ollama.com/"} {
				name = strings.TrimPrefix(strings.TrimPrefix(name, host), "library/")
			}
			title := lab.ModelTitle(name)
			ref := embedassets.OllamaPrefix + name
			if title == "" || slices.ContainsFunc(out, func(m ollamaModel) bool { return m.Reference == ref }) {
				return nil
			}
			blob, err := embedassets.ResolveOllamaModel("", ref)
			if err != nil {
				return nil
			}
			info, err := os.Stat(blob)
			if err != nil {
				return nil
			}
			out = append(out, ollamaModel{ref, title, info.Size()})
			return nil
		})
	}
	return out
}
