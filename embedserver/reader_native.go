//go:build linux || (darwin && arm64) || windows

package embedserver

import (
	"context"
	"errors"
	"path/filepath"
)

func readerDevice(api *llamaAPI, env engineEnv, name string, prior error) (llamaDevice, error) {
	switch name {
	case "cpu":
		return api.selectCPU(prior)
	case "llama-cuda":
		path, err := env.packLibrary(packLlamaCUDA)
		if err != nil {
			return llamaDevice{}, err
		}
		if err = api.loadBackendLibrary(path); err != nil {
			return llamaDevice{}, err
		}
		return api.selectGPU(llamaCUDABackend, llamaCUDABackend)
	default:
		return api.selectGPU(llamaRegName, llamaBackend)
	}
}

func openReader(ctx context.Context, env engineEnv) (*reader, error) {
	readerSpec, ok := readerFor(env.modelName)
	if !ok {
		return nil, errors.New("unknown reader")
	}
	model, projector, err := resolveVision(ctx, env.library, env.dir, readerSpec, env.offline)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(env.library)
	shim, err := loadHFShim(dir)
	if err != nil {
		return nil, err
	}
	api, err := loadLlama(dir)
	if err != nil {
		return nil, err
	}
	threads, err := cpuThreadLimit()
	if err != nil {
		return nil, err
	}
	var failures error
	for _, spec := range defaultTextEngines {
		if !spec.match(env.probe) {
			continue
		}
		dev, err := readerDevice(api, env, spec.name, failures)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		handle, err := loadLlamaModel(api, dev, model)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		gpu := dev.handle
		if dev.isCPU {
			gpu = 0
		}
		var imageFirst int32
		if readerSpec.imageFirst {
			imageFirst = 1
		}
		native := shim.readerOpen(handle, projector, gpu, int32(threads), readerContext, imageFirst)
		if native != 0 {
			return &reader{shim, native, dev, func() { api.freeModel(handle) }}, nil
		}
		api.freeModel(handle)
		failures = errors.Join(failures, api.errorWithLog("cannot open reader on %s", spec.name))
	}
	return nil, failures
}
