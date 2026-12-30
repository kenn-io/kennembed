package embedserver

import (
	"bytes"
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

func TestResolvePinnedReaderDefaultDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LLAMA_ARG_OFFLINE", "")
	model, projector := []byte("pinned model"), []byte("GGUF projector")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/model" {
			_, _ = w.Write(model)
		} else {
			_, _ = w.Write(projector)
		}
	}))
	defer server.Close()
	for name, folder := range map[string]string{ocrModel: "glm-ocr", tinyModel: "pp-ocrv6-tiny"} {
		t.Run(name, func(t *testing.T) {
			spec, _ := readerFor(name)
			oldModel, oldProjector := *spec.model, *spec.projector
			t.Cleanup(func() { *spec.model, *spec.projector = oldModel, oldProjector })
			for _, item := range []struct {
				asset *embedassets.Asset
				path  string
				data  []byte
			}{{spec.model, "/model", model}, {spec.projector, "/projector", projector}} {
				item.asset.URL, item.asset.Size, item.asset.Digest = server.URL+item.path, int64(len(item.data)), fmt.Sprintf("%x", sha256.Sum256(item.data))
			}
			result, err := (&Options{}).ResolveModel(t.Context(), name, false)
			require.NoError(t, err)
			paths := strings.Split(result, "\n")
			require.Len(t, paths, 2)
			for _, path := range paths {
				require.True(t, filepath.IsAbs(path))
				require.Equal(t, filepath.Join(home, ".kenn", "embeddings", folder), filepath.Dir(path))
			}
			if name == tinyModel {
				return
			}
			_, err = ResolveModel(t.Context(), "", " "+name+" ", false)
			require.ErrorContains(t, err, "Options.ResolveModel")
			padded, err := (&Options{}).ResolveModel(t.Context(), " "+name+"\n", true)
			require.NoError(t, err)
			require.Equal(t, result, padded)
			env := engineEnv{dir: filepath.Dir(filepath.Dir(paths[0]))}
			for i, data := range [][]byte{model, projector} {
				_, _, err := env.resolveVision(t.Context(), spec, true)
				require.NoError(t, err)
				corruptReader(t, paths[i], data)
				_, _, err = env.resolveVision(t.Context(), spec, true)
				require.ErrorIs(t, err, errEncoderMismatch)
				_, _, err = env.resolveVision(t.Context(), spec, false)
				require.NoError(t, err)
				got, err := os.ReadFile(paths[i])
				require.NoError(t, err)
				require.Equal(t, data, got)
			}
		})
	}
}

func corruptReader(t *testing.T, path string, data []byte) {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	bad := bytes.Clone(data)
	bad[len(bad)-1] ^= 1
	require.NoError(t, os.WriteFile(path, bad, 0600))
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
}
