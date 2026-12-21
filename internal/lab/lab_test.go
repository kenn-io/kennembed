package lab

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/embedlocal"
)

func TestTrialSearch(t *testing.T) {
	// "hound" is the meaning match in document 1's second chunk. Document 0
	// matches the word.
	docs := []Document{{"toys", "A puppy toy"}, {"dogs", strings.Repeat("bark ", 235) + "hound"}, {"mice", "Mouse"}}
	encode := func(_ context.Context, texts []string) ([][]float32, int, error) {
		var vs [][]float32
		for _, text := range texts {
			v := []float32{0, 1}
			if strings.HasPrefix(text, "search_query: ") || strings.Contains(text, "hound") {
				v = []float32{1, 0}
			} else {
				assert.True(t, strings.HasPrefix(text, "search_document: "), "missing prompt: %q", text)
			}
			vs = append(vs, v)
		}
		return vs, len(texts), nil
	}
	trial, err := NewTrial(t.Context(), docs)
	require.NoError(t, err)
	defer func() { require.NoError(t, trial.Close()) }()
	_, err = trial.Search(t.Context(), embedlocal.TextModel, "puppy", encode)
	require.Error(t, err, "search before indexing")

	index, err := trial.Index(t.Context(), IndexRequest{Model: embedlocal.TextModel, QueryPrefix: "ignored for built-in models"}, encode)
	require.NoError(t, err)
	assert.Equal(t, 2, index.Dimensions)
	assert.Greater(t, index.Chunks, len(docs))
	assert.Equal(t, index.Chunks, index.Tokens, "the warm-up query is not part of the index")

	found, err := trial.Search(t.Context(), embedlocal.TextModel, "puppy", encode)
	require.NoError(t, err)
	assert.Equal(t, []int{0, 1, 2}, found.Hits, "a keyword and vector match beats either alone")
	found, err = trial.Search(t.Context(), embedlocal.TextModel, `canine" OR (`, encode)
	require.NoError(t, err, "query text is never FTS syntax")
	assert.Equal(t, 1, found.Hits[0], "a document ranks by its best chunk")
	_, err = trial.Search(t.Context(), embedlocal.TextModel, "  ", encode)
	require.Error(t, err)
}

func TestTrialRejectsUnusableInput(t *testing.T) {
	for name, docs := range map[string][]Document{
		"one document":   {{"a", "a"}},
		"empty document": {{"a", "a"}, {"b", ""}},
		"too many":       make([]Document, maxDocuments+1),
		"too long":       {{"a", strings.Repeat("word ", 250_000)}, {"b", "b"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewTrial(t.Context(), docs)
			require.Error(t, err)
		})
	}
	trial, err := NewTrial(t.Context(), []Document{{"a", "a"}, {"b", "b"}})
	require.NoError(t, err)
	defer func() { require.NoError(t, trial.Close()) }()
	_, err = trial.Index(t.Context(), IndexRequest{Model: "m"}, func(_ context.Context, texts []string) ([][]float32, int, error) {
		return [][]float32{{1}}, 1, nil
	})
	require.ErrorContains(t, err, "incomplete batch")
	_, err = trial.Search(t.Context(), "m", "a", nil)
	require.Error(t, err, "a failed index must not be searchable")
}

func TestHistoryRestart(t *testing.T) {
	dir := t.TempDir()
	h, err := Open(t.Context(), dir)
	require.NoError(t, err)
	h.Record(t.Context(), "untrusted-label", "/path/to/private.gguf", Usage{Vectors: 2, VectorBytes: 16})
	h.GPUTime(23 * time.Millisecond)
	// Snapshots must remain stable while new requests complete.
	snapshot := h.Snapshot()
	h.Record(t.Context(), "untrusted-label", "/path/to/private.gguf", Usage{Failed: 1})
	assert.Equal(t, int64(1), snapshot.Hours[0].Clients["other / Other model"].Requests)
	require.NoError(t, h.Close())
	b, err := os.ReadFile(filepath.Join(dir, "activity.sqlite"))
	require.NoError(t, err)
	assert.NotContains(t, string(b), "private.gguf")
	assert.NotContains(t, string(b), "untrusted-label")
	h, err = Open(t.Context(), dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, h.Close()) }()
	a := h.Snapshot()
	require.NotEmpty(t, a.Hours)
	var requests, failures, size int64
	var gpu float64
	for _, hour := range a.Hours {
		u := hour.Clients["other / Other model"]
		requests += u.Requests
		failures += u.Failed
		size += u.VectorBytes
		gpu += hour.GPUTimeMS
	}
	assert.Equal(t, int64(2), requests)
	assert.Equal(t, int64(1), failures)
	assert.Equal(t, int64(16), size)
	assert.Equal(t, 23., gpu)
}

func TestUnreadableHistoryKeepsServing(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "activity.sqlite"), []byte("broken"), 0600))
	h, err := Open(t.Context(), dir)
	require.NoError(t, err)
	h.Record(t.Context(), "trial", "unknown", Usage{Inputs: 2})
	s := h.Snapshot()
	assert.Contains(t, s.Warning, "in memory only")
	assert.NotEmpty(t, s.Hours)
	require.NoError(t, h.Close())
}
