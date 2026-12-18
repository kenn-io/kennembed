//go:build !linux && !(darwin && arm64) && !windows

package embedserver

import (
	"context"
	"errors"
)

var (
	errLlamaUnavailable  = errors.New("llama.cpp unavailable")
	errNotEmbeddingModel = errors.New("not an embedding model")
)

func openLlamaTextRuntime(_, _ string, _ int) (textRuntime, error) {
	return nil, errLlamaUnavailable
}

func openLlamaCUDATextRuntime(_, _, _ string, _ int) (textRuntime, error) {
	return nil, errLlamaUnavailable
}

func openLlamaCPUTextRuntime(_, _ string, _ error) (textRuntime, error) {
	return nil, errLlamaUnavailable
}

func openReader(context.Context, engineEnv) (*reader, error) {
	return nil, errLlamaUnavailable
}
