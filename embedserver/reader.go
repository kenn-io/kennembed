package embedserver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"unsafe"

	"go.kenn.io/kit/embedlocal/embedassets"
)

const (
	visionModel   = "Qwen/Qwen3-VL-2B-Instruct-GGUF:Q8_0"
	ocrModel      = "ggml-org/GLM-OCR-GGUF:Q8_0"
	readerContext = 8192
)

var (
	errContextLength = errors.New("input exceeds the reader context")
	errReaderInput   = errors.New("invalid image or prompt")
)

type readerSpec struct {
	name             string
	imageFirst       bool
	model, projector *embedassets.Asset
}

var ocrWeights = embedassets.Asset{Name: "GLM-OCR-Q8_0.gguf", Size: 950433408, URL: "https://huggingface.co/ggml-org/GLM-OCR-GGUF/resolve/65a42de1148dbed2297e922b5dbc7d9b70c36578/GLM-OCR-Q8_0.gguf", Digest: "45bc244a6446aff850521dc41f18bc8d7105ad5f0c2c8c28af04e7cc4f4d50b1"}
var ocrProjector = embedassets.Asset{Name: "mmproj-GLM-OCR-Q8_0.gguf", Size: 484403648, URL: "https://huggingface.co/ggml-org/GLM-OCR-GGUF/resolve/65a42de1148dbed2297e922b5dbc7d9b70c36578/mmproj-GLM-OCR-Q8_0.gguf", Digest: "9c4b58e33e316ed142eb5dcb41abec3844d3e6e5dc361ffb782c3fa9d175141f"}
var readers = []readerSpec{{name: visionModel}, {name: ocrModel, imageFirst: true, model: &ocrWeights, projector: &ocrProjector}}

func readerFor(name string) (readerSpec, bool) {
	for _, spec := range readers {
		if spec.name == name {
			return spec, true
		}
	}
	return readerSpec{}, false
}

func resolveVision(ctx context.Context, library, dir string, spec readerSpec, offline bool) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if spec.model != nil {
		cache := filepath.Join(dir, "glm-ocr")
		paths := make([]string, 0, 2)
		for _, asset := range []*embedassets.Asset{spec.model, spec.projector} {
			path, err := resolveBuiltinVision(ctx, cache, *asset, offline)
			if err != nil {
				return "", "", err
			}
			if err := embedassets.ValidateGGUFFile(path); err != nil {
				return "", "", err
			}
			paths = append(paths, path)
		}
		return paths[0], paths[1], nil
	}
	shim, err := loadHFShim(filepath.Dir(library))
	if err != nil {
		return "", "", err
	}
	var projector string
	model, err := resolveTextModelPath(ctx, library, spec.name, offline, func(ctx context.Context, ref string, off bool) (string, error) {
		path, err := shim.resolvePaths(ctx, ref, off, &projector)
		if err == nil {
			err = embedassets.ValidateGGUFFile(projector)
		}
		return path, err
	})
	return model, projector, err
}

type reader struct {
	shim      *hfShim
	handle    uintptr
	device    llamaDevice
	freeModel func()
}

func (s *textSlot) closeReader() {
	if r := s.reader; r != nil {
		r.shim.readerClose(r.handle)
		r.freeModel()
		s.reader = nil
	}
}

type completion struct {
	text, reason  string
	input, output int
}

func (m *models) chat(ctx context.Context, spec readerSpec, text string, image []byte, limit int) (completion, error) {
	slot, err := m.getOrCreateTextSlot(ctx, canonicalTextSlotKey(spec.name))
	if err != nil {
		return completion{}, err
	}
	// One context and sampler per slot. Keep the load lock through generation
	// so shutdown and a second request both wait for native work to finish.
	gate := slots(slot.lock)
	if err = gate.acquire(ctx); err != nil {
		return completion{}, err
	}
	defer gate.release()
	m.slotsMu.Lock()
	closed := m.closed
	m.slotsMu.Unlock()
	if closed {
		return completion{}, errModelsClosed
	}
	if slot.reader == nil {
		if err = m.loads.acquire(ctx); err != nil {
			return completion{}, err
		}
		env := m.env
		env.modelName = spec.name
		r, err := m.openReader(ctx, env)
		m.loads.release()
		if err != nil {
			return completion{}, &modelLoadError{err}
		}
		m.slotsMu.Lock()
		slot.reader = r
		m.slotsMu.Unlock()
		_, _ = fmt.Fprintln(m.log, spec.name+" runs on "+r.device.placement())
		if r.device.isCPU && m.onCPUText != nil {
			m.onCPUTextOnce.Do(m.onCPUText)
		}
	}
	r := slot.reader
	work := m.gpu
	if r.device.isCPU {
		work = m.cpuSlot
	}
	if err = work.acquire(ctx); err != nil {
		return completion{}, err
	}
	defer work.release()
	return r.run(ctx, text, image, limit)
}

func (r *reader) run(ctx context.Context, text string, image []byte, limit int) (completion, error) {
	n := int(r.shim.readerPrepare(r.handle, text, unsafe.SliceData(image), uintptr(len(image))))
	switch n {
	case -1:
		return completion{}, errReaderInput
	case -2:
		return completion{}, errContextLength
	}
	if n <= 0 {
		return completion{}, errors.New("reader tokenization failed")
	}
	if err := ctx.Err(); err != nil {
		return completion{}, err
	}
	if err := reserve(ctx, 0, n); err != nil {
		return completion{}, err
	}
	limit = min(limit, readerContext-n)
	var flag int32
	stop := context.AfterFunc(ctx, func() { atomic.StoreInt32(&flag, 1) })
	defer stop()
	var out *byte
	var pin runtime.Pinner
	pin.Pin(&flag)
	pin.Pin(&out)
	count := int(r.shim.readerRun(r.handle, int32(limit), &flag, &out))
	pin.Unpin()
	if out != nil {
		defer r.shim.free(out)
	}
	if err := ctx.Err(); err != nil {
		return completion{}, err
	}
	if count < 0 || out == nil {
		return completion{}, errors.New("reader generation failed")
	}
	result := completion{cString(out), "stop", n, count}
	if count == limit {
		result.reason = "length"
	}
	return result, nil
}
