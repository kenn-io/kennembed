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
	tinyModel     = "PaddlePaddle/PP-OCRv6_tiny"
	readerContext = 8192
)

var (
	errContextLength = errors.New("input exceeds the reader context")
	errReaderInput   = errors.New("could not read image")
)

type readerSpec struct {
	name, folder     string
	imageFirst       bool
	model, projector *embedassets.Asset
}

var ocrWeights = embedassets.Asset{Name: "GLM-OCR-Q8_0.gguf", Size: 950433408, URL: "https://huggingface.co/ggml-org/GLM-OCR-GGUF/resolve/65a42de1148dbed2297e922b5dbc7d9b70c36578/GLM-OCR-Q8_0.gguf", Digest: "45bc244a6446aff850521dc41f18bc8d7105ad5f0c2c8c28af04e7cc4f4d50b1"}
var ocrProjector = embedassets.Asset{Name: "mmproj-GLM-OCR-Q8_0.gguf", Size: 484403648, URL: "https://huggingface.co/ggml-org/GLM-OCR-GGUF/resolve/65a42de1148dbed2297e922b5dbc7d9b70c36578/mmproj-GLM-OCR-Q8_0.gguf", Digest: "9c4b58e33e316ed142eb5dcb41abec3844d3e6e5dc361ffb782c3fa9d175141f"}
var tinyDetector = embedassets.Asset{Name: "det.onnx", Size: 1780590, URL: "https://huggingface.co/PaddlePaddle/PP-OCRv6_tiny_det_onnx/resolve/2ba1506c0380b8f0b03dd142459aac66d4421f6c/inference.onnx", Digest: "193bab7a04fca699a6c82e6abb5b81bdb28177f0abd4062552b04908dafb19f8"}
var tinyRecognizer = embedassets.Asset{Name: "rec.onnx", Size: 4462639, URL: "https://huggingface.co/PaddlePaddle/PP-OCRv6_tiny_rec_onnx/resolve/2612ab37152ae0a677521bae4e1e3d4fb4cf7c30/inference.onnx", Digest: "9ef676d6ed3c88256a2d92c640c44f25b0c40947e111b14b8be8f594091563e6"}
var readers = []readerSpec{
	{name: visionModel},
	{name: ocrModel, folder: "glm-ocr", imageFirst: true, model: &ocrWeights, projector: &ocrProjector},
	{name: tinyModel, folder: "pp-ocrv6-tiny", model: &tinyDetector, projector: &tinyRecognizer},
}

func readerFor(name string) (readerSpec, bool) {
	for _, spec := range readers {
		if spec.name == name {
			return spec, true
		}
	}
	return readerSpec{}, false
}

func (env engineEnv) resolveVision(ctx context.Context, spec readerSpec, offline bool) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if spec.model != nil {
		cache := filepath.Join(env.dir, spec.folder)
		paths := make([]string, 0, 2)
		for _, asset := range []*embedassets.Asset{spec.model, spec.projector} {
			path, err := resolveBuiltinVision(ctx, cache, *asset, offline)
			if err != nil {
				return "", "", err
			}
			paths = append(paths, path)
		}
		return paths[0], paths[1], nil
	}
	shim, err := loadHFShim(filepath.Dir(env.library))
	if err != nil {
		return "", "", err
	}
	var projector string
	model, err := resolveTextModelPath(ctx, env.library, spec.name, offline, func(ctx context.Context, ref string, off bool) (string, error) {
		path, err := shim.resolvePaths(ctx, ref, off, &projector)
		if err == nil {
			err = embedassets.ValidateGGUFFile(projector)
		}
		return path, err
	})
	return model, projector, err
}

type reader struct {
	lines     *lineReader
	shim      *hfShim
	handle    uintptr
	device    llamaDevice
	freeModel func()
}

func (r *reader) placement() string {
	if r.lines != nil {
		return "CPU (ONNX Runtime)"
	}
	return r.device.placement()
}

func (s *textSlot) closeReader() error {
	if r := s.reader; r != nil {
		s.reader = nil
		if r.lines != nil {
			return errors.Join(r.lines.detector.Close(), r.lines.recognizer.Close())
		}
		r.shim.readerClose(r.handle)
		r.freeModel()
	}
	return nil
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
		_, _ = fmt.Fprintln(m.log, spec.name+" runs on "+r.placement())
		if r.lines == nil && r.device.isCPU && m.onCPUText != nil {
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
	if r.lines != nil {
		return r.lines.read(ctx, image)
	}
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
