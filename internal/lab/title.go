package lab

import "regexp"

// Apps name the same weights by Ollama tag, Hugging Face repository or file.
// The titles are fixed, so a name someone made up never reaches usage data.
var titles = []struct {
	pattern *regexp.Regexp
	title   string
}{
	{regexp.MustCompile(`(?i)nomic-embed-text`), "Nomic Text v1.5"},
	{regexp.MustCompile(`(?i)granite-embedding[:-]30m`), "Granite 30M"},
	{regexp.MustCompile(`(?i)arctic-embed[^/]*(xs|:22m)`), "Arctic Embed XS"},
	{regexp.MustCompile(`(?i)arctic-embed-?(2|l-v2)`), "Arctic Embed L v2"},
	{regexp.MustCompile(`(?i)embeddinggemma-?2`), "EmbeddingGemma 2"},
	{regexp.MustCompile(`(?i)embeddinggemma`), "EmbeddingGemma 300M"},
	{regexp.MustCompile(`(?i)qwen3-embedding[:-]0\.6b`), "Qwen3 0.6B"},
	{regexp.MustCompile(`(?i)qwen3-embedding[:-]4b`), "Qwen3 4B"},
	{regexp.MustCompile(`(?i)nemotron-3\.5-embed[:-]1b`), "Nemotron 1B"},
	{regexp.MustCompile(`(?i)nemotron-3\.5-embed[:-]8b`), "Nemotron 8B"},
}

// ModelTitle returns the published title for a model name or file name, or
// an empty string when we have not measured that model.
func ModelTitle(name string) string {
	for _, t := range titles {
		if t.pattern.MatchString(name) {
			return t.title
		}
	}
	return ""
}
