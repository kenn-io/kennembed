package embedserver

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/embedlocal/embedassets"
)

func TestResolveBuiltinVision(t *testing.T) {
	t.Setenv("LLAMA_ARG_OFFLINE", "")
	dir := t.TempDir()
	data := []byte("vision")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write(data)
	}))
	defer server.Close()
	asset := embedassets.Asset{
		Name: "model.onnx", URL: server.URL, Size: int64(len(data)), Digest: fmt.Sprintf("%x", sha256.Sum256(data)),
	}

	_, err := resolveBuiltinVision(t.Context(), dir, asset, true)
	require.ErrorIs(t, err, os.ErrNotExist)
	path, err := resolveBuiltinVision(t.Context(), dir, asset, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), requests.Load())

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = resolveBuiltinVision(ctx, dir, asset, false)
	require.ErrorIs(t, err, context.Canceled)
	_, err = resolveBuiltinVision(t.Context(), dir, asset, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), requests.Load())

	require.NoError(t, os.WriteFile(path, []byte("broken"), 0o600))
	t.Setenv("LLAMA_ARG_OFFLINE", "1")
	_, err = resolveBuiltinVision(t.Context(), dir, asset, false)
	require.ErrorContains(t, err, "SHA-256")
	require.Equal(t, int32(1), requests.Load())
	t.Setenv("LLAMA_ARG_OFFLINE", "")
	_, err = resolveBuiltinVision(t.Context(), dir, asset, false)
	require.NoError(t, err)
	require.Equal(t, int32(2), requests.Load())
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, data, got)
}

func TestResolvePinnedReader(t *testing.T) {
	t.Setenv("LLAMA_ARG_OFFLINE", "")
	dir := t.TempDir()
	data := []byte("pinned test data")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	defer server.Close()
	asset := func(name string) *embedassets.Asset {
		return &embedassets.Asset{Name: name, URL: server.URL, Size: int64(len(data)), Digest: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	spec := readerSpec{name: "test", model: asset("model.gguf"), projector: asset("projector.gguf")}
	model, projector, err := resolveVision(t.Context(), "", dir, spec, false)
	require.NoError(t, err)
	for _, path := range []string{model, projector} {
		require.NoError(t, os.WriteFile(path, []byte("bad"), 0o600))
		_, _, err = resolveVision(t.Context(), "", dir, spec, true)
		require.ErrorIs(t, err, errEncoderMismatch)
		_, _, err = resolveVision(t.Context(), "", dir, spec, false)
		require.NoError(t, err)
	}
	_, err = ResolveModel(t.Context(), "", ocrModel, true)
	require.ErrorContains(t, err, "Options.ResolveModel")
}

func TestResolvePinnedReaderDefaultDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LLAMA_ARG_OFFLINE", "")
	data := []byte("GGUF test")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	defer server.Close()
	oldModel, oldProjector := ocrWeights, ocrProjector
	t.Cleanup(func() { ocrWeights, ocrProjector = oldModel, oldProjector })
	for _, a := range []*embedassets.Asset{&ocrWeights, &ocrProjector} {
		a.URL, a.Size, a.Digest = server.URL, int64(len(data)), fmt.Sprintf("%x", sha256.Sum256(data))
	}
	result, err := (&Options{}).ResolveModel(t.Context(), ocrModel, false)
	require.NoError(t, err)
	paths := strings.Split(result, "\n")
	require.Len(t, paths, 2)
	for _, path := range paths {
		require.True(t, filepath.IsAbs(path))
		require.Equal(t, filepath.Join(home, ".kenn", "embeddings", "glm-ocr"), filepath.Dir(path))
	}
	for _, ref := range []string{" " + ocrModel, ocrModel + " ", " \t" + ocrModel + "\n"} {
		resolved, err := (&Options{}).ResolveModel(t.Context(), ref, true)
		require.NoError(t, err)
		require.Equal(t, result, resolved)
	}
}

func TestResolveLocalModelWithoutHome(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.gguf")
	require.NoError(t, os.WriteFile(path, []byte("GGUF test"), 0o600))
	t.Setenv("HOME", "")
	resolved, err := (&Options{}).ResolveModel(t.Context(), path, true)
	require.NoError(t, err)
	require.Equal(t, path, resolved)
}

func TestResolveBuiltinVisionCancelDownload(t *testing.T) {
	t.Setenv("LLAMA_ARG_OFFLINE", "")
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	data := []byte("GGUF test")
	asset := embedassets.Asset{Name: "model.gguf", URL: server.URL, Size: int64(len(data)), Digest: fmt.Sprintf("%x", sha256.Sum256(data))}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := resolveBuiltinVision(ctx, t.TempDir(), asset, false); done <- err }()
	<-started
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}
