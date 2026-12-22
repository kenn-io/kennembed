package embedserver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego"
	"go.kenn.io/kit/embedlocal/embedassets"
)

// hfShimLibraryName returns the platform shared library name of the C shim
// wrapping llama.cpp's libllama-common Hugging Face downloader and cache.
func hfShimLibraryName() string {
	switch runtime.GOOS {
	case "darwin":
		return "libkennembed-hf.dylib"
	case "windows":
		return "kennembed-hf.dll"
	default:
		return "libkennembed-hf.so"
	}
}

// hfShim holds the process-wide loaded C shim library for llama.cpp's
// libllama-common Hugging Face downloader.
type hfShim struct {
	dir string

	resolve       func(repo string, offline int32, cancelFlag *int32, outPath **byte, outErr **byte) int32
	vision        func(string, int32, *int32, **byte, **byte, **byte) int32
	readerOpen    func(uintptr, string, uintptr, int32, int32, int32) uintptr
	readerPrepare func(uintptr, string, *byte, uintptr) int32
	readerRun     func(uintptr, int32, *int32, **byte) int32
	readerClose   func(uintptr)
	cacheDir      func(outPath **byte, outErr **byte) int32
	free          func(*byte)
}

var (
	hfShimMu     sync.Mutex
	hfShimLoaded *hfShim
)

func loadHFShim(dir string) (*hfShim, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	hfShimMu.Lock()
	defer hfShimMu.Unlock()
	if hfShimLoaded == nil {
		shim, err := openHFShim(dir)
		if err != nil {
			return nil, err
		}
		hfShimLoaded = shim
	}
	if hfShimLoaded.dir != dir {
		return nil, fmt.Errorf("HF shim already loaded from %s", hfShimLoaded.dir)
	}
	return hfShimLoaded, nil
}

func openHFShim(dir string) (*hfShim, error) {
	path := filepath.Join(dir, hfShimLibraryName())
	lib, err := openLibrary(path)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", hfShimLibraryName(), err)
	}
	s := &hfShim{dir: dir}
	var missing error
	for _, sym := range []struct {
		fn   any
		name string
	}{
		{&s.resolve, "kenn_hf_resolve"},
		{&s.vision, "kenn_hf_resolve_vision"},
		{&s.readerOpen, "kenn_reader_open"},
		{&s.readerPrepare, "kenn_reader_prepare"},
		{&s.readerRun, "kenn_reader_run"},
		{&s.readerClose, "kenn_reader_close"},
		{&s.cacheDir, "kenn_hf_cache_dir"},
		{&s.free, "kenn_hf_free"},
	} {
		addr, err := librarySymbol(lib, sym.name)
		if err != nil {
			missing = errors.Join(missing, err)
			continue
		}
		purego.RegisterFunc(sym.fn, addr)
	}
	if missing != nil {
		return nil, errors.Join(fmt.Errorf("load %s: %w", hfShimLibraryName(), missing), closeLibrary(lib))
	}
	return s, nil
}

func (s *hfShim) resolveRef(ctx context.Context, ref string, offline bool) (string, error) {
	return s.resolvePaths(ctx, ref, offline, nil)
}

func (s *hfShim) resolvePaths(ctx context.Context, ref string, offline bool, projector *string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var offlineFlag int32
	if offline {
		offlineFlag = 1
	}
	cancelFlag := new(int32)
	stopCancel := context.AfterFunc(ctx, func() {
		atomic.StoreInt32(cancelFlag, 1)
	})
	defer stopCancel()

	var outPath, outErr *byte
	var pin runtime.Pinner
	pin.Pin(cancelFlag)
	pin.Pin(&outPath)
	pin.Pin(&outErr)
	var rc int32
	if projector == nil {
		rc = s.resolve(ref, offlineFlag, cancelFlag, &outPath, &outErr)
	} else {
		var path *byte
		pin.Pin(&path)
		rc = s.vision(ref, offlineFlag, cancelFlag, &outPath, &path, &outErr)
		if path != nil {
			*projector = cString(path)
			s.free(path)
		}
	}
	pin.Unpin()
	defer func() {
		if outPath != nil && s.free != nil {
			s.free(outPath)
		}
		if outErr != nil && s.free != nil {
			s.free(outErr)
		}
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if rc != 0 {
		msg := "HF model resolution failed"
		if outErr != nil {
			if detail := strings.TrimSpace(cString(outErr)); detail != "" {
				msg = detail
			}
		}
		return "", errors.New(msg)
	}
	if outPath == nil {
		return "", fmt.Errorf("HF shim returned empty path for %q", ref)
	}
	resolved := strings.TrimSpace(cString(outPath))
	if resolved == "" {
		return "", fmt.Errorf("HF shim returned empty path for %q", ref)
	}
	return resolved, nil
}

func (s *hfShim) cachePath() (string, error) {
	var outPath, outErr *byte
	var pin runtime.Pinner
	pin.Pin(&outPath)
	pin.Pin(&outErr)
	rc := s.cacheDir(&outPath, &outErr)
	pin.Unpin()
	defer func() {
		if outPath != nil && s.free != nil {
			s.free(outPath)
		}
		if outErr != nil && s.free != nil {
			s.free(outErr)
		}
	}()
	if rc != 0 {
		msg := "HF cache lookup failed"
		if outErr != nil {
			if detail := strings.TrimSpace(cString(outErr)); detail != "" {
				msg = detail
			}
		}
		return "", errors.New(msg)
	}
	if outPath == nil {
		return "", errors.New("HF shim returned empty cache directory")
	}
	return strings.TrimSpace(cString(outPath)), nil
}

// hfResolver abstracts the shim call so unit tests can exercise resolution,
// alias mapping, error propagation, and local-path bypass without native code.
type hfResolver func(ctx context.Context, ref string, offline bool) (string, error)

// ResolveModel returns the reader and projector paths on separate lines for Qwen.
// Use Options.ResolveModel for GLM-OCR, which requires a data directory.
// It resolves a text model name (built-in alias, ollama:<name>[:tag],
// local GGUF file path with any extension, or Hugging Face "<user>/<repo>[:quant]")
// to a local GGUF file path. Local file paths and Ollama store references
// bypass the Hugging Face shim completely.
func ResolveModel(ctx context.Context, library, name string, offline bool) (string, error) {
	if spec, ok := readerFor(strings.TrimSpace(name)); ok {
		if spec.model != nil {
			return "", fmt.Errorf("use Options.ResolveModel to resolve %s in the data directory", spec.name)
		}
		model, projector, err := (engineEnv{library: library}).resolveVision(ctx, spec, offline)
		if err != nil {
			return "", err
		}
		return model + "\n" + projector, nil
	}
	return resolveTextModelPath(ctx, library, name, offline, nil)
}

func resolveTextModelPath(ctx context.Context, library, name string, offline bool, resolveHF hfResolver) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ref := strings.TrimSpace(name)
	if embedassets.IsDefaultTextAlias(ref) {
		ref = embedassets.DefaultTextHFRef
	}
	if embedassets.IsOllamaRef(ref) {
		return embedassets.ResolveOllamaModel("", ref)
	}
	if localPath, ok, err := embedassets.LocalModelPath(ref); ok {
		if err != nil {
			return "", err
		}
		if err := embedassets.ValidateGGUFFile(localPath); err != nil {
			return "", err
		}
		return localPath, nil
	}
	if !embedassets.IsValidHFRef(ref) {
		return "", fmt.Errorf("invalid model reference %q", name)
	}
	if resolveHF == nil {
		dir := filepath.Dir(library)
		resolveHF = func(callCtx context.Context, hfRef string, off bool) (string, error) {
			shim, err := loadHFShim(dir)
			if err != nil {
				return "", err
			}
			return shim.resolveRef(callCtx, hfRef, off)
		}
	}
	if offline {
		path, err := resolveHF(ctx, ref, true)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := embedassets.ValidateGGUFFile(path); err != nil {
			return "", err
		}
		return path, nil
	}
	// Check the local llama.cpp HF cache first so already-cached models (from
	// llama-server -hf or prior pulls) load instantly and work offline.
	if cached, err := resolveHF(ctx, ref, true); err == nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if embedassets.ValidateGGUFFile(cached) == nil {
			return cached, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := resolveHF(ctx, ref, false)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := embedassets.ValidateGGUFFile(path); err != nil {
		return "", err
	}
	return path, nil
}
