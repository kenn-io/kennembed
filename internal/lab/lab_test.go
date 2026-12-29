package lab

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/embedlocal"
)

func TestCompare(t *testing.T) {
	req := Request{
		Model: embedlocal.TextModel, Query: "puppy", Relevant: []int{1},
		Documents: []string{"A puppy toy", strings.Repeat("bark ", 235) + "hound", "Mouse"},
	}
	encode := func(ctx context.Context, texts []string) ([][]float32, int, error) {
		var vs [][]float32
		for _, text := range texts {
			if text == "search_query: puppy" {
				vs = append(vs, []float32{1, 0})
				continue
			}
			chunk, ok := strings.CutPrefix(text, "search_document: ")
			require.True(t, ok, "missing document prefix on chunk %q", text)
			if strings.Contains(chunk, "hound") {
				vs = append(vs, []float32{1, 0})
			} else {
				vs = append(vs, []float32{0, 1})
			}
		}
		return vs, len(texts), nil
	}
	trial, err := Prepare(t.Context(), req)
	require.NoError(t, err)
	r, err := trial.Run(t.Context(), encode)
	require.NoError(t, err)
	assert.Greater(t, r.Chunks, len(req.Documents))
	assert.Equal(t, r.Chunks, r.Tokens)
	assert.Equal(t, int64(8*r.Chunks), r.VectorBytes)
	require.Len(t, r.Comparisons, 1)
	c := r.Comparisons[0]
	assert.Equal(t, []int{0}, c.Keyword.Hits)
	assert.Equal(t, []int{1, 0, 2}, c.Vector.Hits)
	assert.Equal(t, []int{0, 1, 2}, c.Hybrid.Hits)
	assert.Equal(t, 0., *c.Keyword.NDCG)
	assert.Equal(t, 1., *c.Vector.NDCG)
	assert.InDelta(t, 0.63093, *c.Hybrid.NDCG, 0.00001)
	req.Relevant = nil
	trial, err = Prepare(t.Context(), req)
	require.NoError(t, err)
	r, err = trial.Run(t.Context(), encode)
	require.NoError(t, err)
	assert.Nil(t, r.Comparisons[0].Vector.NDCG)
}

func TestRankingCutoff(t *testing.T) {
	r := rank([]int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, []int{0, 10})
	assert.Len(t, r.Hits, 10)
	assert.InDelta(t, 0.613147, *r.NDCG, 0.00001)
}

func TestRejectInvalidTrial(t *testing.T) {
	for _, req := range []Request{
		{Query: "unpaired"}, {Documents: []string{"a", "b"}, Query: "a", Relevant: []int{2}},
		{Documents: []string{"a", ""}, Query: "a"},
	} {
		_, err := Prepare(t.Context(), req)
		require.Error(t, err)
	}
	_, err := Prepare(t.Context(), Request{Documents: slices.Repeat([]string{"a"}, 257), Query: "a"})
	require.ErrorContains(t, err, "2–256 documents")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = Prepare(ctx, Request{})
	require.ErrorIs(t, err, context.Canceled)
	trial, err := Prepare(t.Context(), Request{})
	require.NoError(t, err)
	_, err = trial.Run(t.Context(), func(context.Context, []string) ([][]float32, int, error) { return nil, 0, nil })
	require.ErrorContains(t, err, "warm-up")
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
	h.Record(t.Context(), "benchmark", "unknown", Usage{Inputs: 2})
	s := h.Snapshot()
	assert.Contains(t, s.Warning, "in memory only")
	assert.NotEmpty(t, s.Hours)
	require.NoError(t, h.Close())
}
