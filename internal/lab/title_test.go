package lab

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModelTitle(t *testing.T) {
	for name, want := range map[string]string{
		"qwen3-embedding:4b-8k":                  "Qwen3 4B",
		"nomic-embed-text:latest":                "Nomic Text v1.5",
		"embeddinggemma:300m":                    "EmbeddingGemma 300M",
		"google/embeddinggemma-2":                "EmbeddingGemma 2",
		"snowflake-arctic-embed2":                "Arctic Embed L v2",
		"snowflake-arctic-embed:22m":             "Arctic Embed XS",
		"granite-embedding-30m-english-f16.gguf": "Granite 30M",
		"bge-m3":                                 "",
	} {
		assert.Equal(t, want, ModelTitle(name), name)
	}
}
