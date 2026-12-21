package embedserver

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/mem"
	"go.kenn.io/kennembed/internal/agentsview"
	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/embedlocal"
	"go.kenn.io/kit/embedlocal/embedgpu"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// trialIdle bounds how long an abandoned sample stays in memory.
const trialIdle = 30 * time.Minute

type dashboard struct {
	history   *lab.History
	handler   *handler
	admission *requestAdmission
	library   string

	// run lets one trial request in at a time and guards the fields below.
	run    sync.Mutex
	trial  *lab.Trial
	paths  map[string]string
	expire *time.Timer
}

func (d *dashboard) activity() lab.Activity {
	a := d.history.Snapshot()
	if m, ok := d.handler.engine.(*models); ok {
		m.slotsMu.Lock()
		defer m.slotsMu.Unlock()
		if !m.closed {
			for key, s := range m.textSlots {
				if s.model != nil {
					a.Resident = append(a.Resident, lab.Resident{Model: key, Device: device(s.model), Dimensions: s.model.dimensions()})
				}
			}
		}
	}
	return a
}

func device(m *model) string {
	if m.isCPU() {
		return "CPU"
	}
	return m.runtime.placement()
}

// Use fixed route names. Request URLs, query strings, and headers are private.
func traceRequest(r *http.Request) (*http.Request, trace.Span) {
	ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, span := otel.Tracer(lab.Scope).Start(ctx, "POST "+r.URL.Path, trace.WithSpanKind(trace.SpanKindServer))
	return r.WithContext(ctx), span
}

type trialRequest struct {
	// AgentsView samples the local daemon instead of using Documents.
	AgentsView bool
	Documents  []lab.Document
}
type trialSample struct{ Documents []lab.Document }
type searchRequest struct{ Query string }

// readTrial decodes a JSON body and reports whether the handler may continue.
func readTrial(w http.ResponseWriter, r *http.Request, in any) bool {
	if !requireJSONContentType(w, r) {
		return false
	}
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 4<<20), in, json.RejectUnknownMembers(true)); err != nil {
		http.Error(w, "expected a trial request up to 4 MiB", http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, v)
}

// drop forgets the sample. The caller holds run.
func (d *dashboard) drop() {
	if d.trial != nil {
		_ = d.trial.Close()
		d.expire.Stop()
	}
	d.trial, d.paths = nil, nil
}

func (d *dashboard) dropIdle() {
	d.run.Lock()
	defer d.run.Unlock()
	d.drop()
}

// serveTrial handles the blind test: load a sample, index it with each model,
// then search it. The sample and its vectors stay in this process.
func (d *dashboard) serveTrial(w http.ResponseWriter, r *http.Request) {
	if !d.run.TryLock() {
		http.Error(w, "another blind test is busy, try again when it finishes", http.StatusConflict)
		return
	}
	defer d.run.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(31 * time.Minute))
	if r.URL.Path == "/api/trial" {
		d.startTrial(ctx, w, r)
		return
	}
	if d.trial == nil {
		http.Error(w, "the blind test expired, start it again", http.StatusGone)
		return
	}
	d.expire.Reset(trialIdle)
	if r.URL.Path == "/api/trial/index" {
		d.indexTrial(ctx, w, r)
		return
	}
	d.searchTrial(ctx, w, r)
}

func (d *dashboard) startTrial(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var req trialRequest
	if !readTrial(w, r, &req) {
		return
	}
	d.drop()
	if req.AgentsView {
		docs, err := agentsview.Sample(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusFailedDependency)
			return
		}
		req.Documents = docs
	}
	trial, err := lab.NewTrial(ctx, req.Documents)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	d.trial, d.paths = trial, map[string]string{}
	d.expire = time.AfterFunc(trialIdle, d.dropIdle)
	writeJSON(w, trialSample{trial.Documents})
}

func (d *dashboard) indexTrial(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var req lab.IndexRequest
	if !readTrial(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		http.Error(w, "choose a model", http.StatusBadRequest)
		return
	}
	// Resolve once, then run that file, so a cache miss cannot turn into a
	// download the person did not approve.
	path, err := ResolveModel(ctx, d.library, req.Model, !req.Download)
	if err != nil {
		http.Error(w, fmt.Sprintf("load %s: %v", req.Model, err), http.StatusFailedDependency)
		return
	}
	if m, ok := d.handler.engine.(*models); ok {
		// Hold the model so another app cannot evict it mid-measurement.
		release, err := m.hold(ctx, path)
		if err != nil {
			d.trialError(w, r, err)
			return
		}
		defer release()
	}
	index, err := d.trial.Index(ctx, req, d.encode(req.Model, path))
	if err != nil {
		d.trialError(w, r, err)
		return
	}
	if m, ok := d.handler.engine.(*models); ok {
		m.slotsMu.Lock()
		if s := m.textSlots[canonicalTextSlotKey(path)]; s != nil && s.model != nil {
			index.Device = device(s.model)
		}
		m.slotsMu.Unlock()
	}
	d.paths[req.Model] = path
	writeJSON(w, index)
}

func (d *dashboard) searchTrial(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if !readTrial(w, r, &req) {
		return
	}
	if len(d.paths) == 0 {
		http.Error(w, "index a model before searching", http.StatusBadRequest)
		return
	}
	findings := []lab.Finding{}
	for _, model := range slices.Sorted(maps.Keys(d.paths)) {
		found, err := d.trial.Search(ctx, model, req.Query, d.encode(model, d.paths[model]))
		if err != nil {
			d.trialError(w, r, err)
			return
		}
		findings = append(findings, found)
	}
	writeJSON(w, findings)
}

func (d *dashboard) trialError(w http.ResponseWriter, r *http.Request, err error) {
	trace.SpanFromContext(r.Context()).SetStatus(codes.Error, "trial failed")
	if !writeLimitError(w, r, err) {
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

// encode counts trial work like any other client, so limits and the usage
// history both see it.
func (d *dashboard) encode(model, path string) lab.Encode {
	return func(ctx context.Context, texts []string) ([][]float32, int, error) {
		ctx, span := otel.Tracer(lab.Scope).Start(ctx, "kennembed.encode")
		defer span.End()
		work, err := d.admission.begin()
		if err != nil {
			d.admission.reject(err)
			return nil, 0, err
		}
		defer work.release()
		work.model = model
		start := time.Now()
		defer func() { d.record(ctx, "trial", work, start) }()
		ctx = context.WithValue(ctx, reservationKey{}, work)
		if err := reserve(ctx, len(texts), 0); err != nil {
			d.admission.reject(err)
			return nil, 0, err
		}
		vs, _, _, err := d.handler.embedAllFor(ctx, path, 0, texts)
		if err != nil {
			return nil, 0, err
		}
		work.output(model, vs)
		return vs, int(work.usage.Tokens), nil
	}
}

func (r *reservation) output(model string, vs [][]float32) {
	r.model = model
	for _, v := range vs {
		if len(v) > 0 {
			r.usage.Vectors++
			r.usage.VectorBytes += int64(len(v)) * 4
		}
	}
	r.success = true
}
func (d *dashboard) record(ctx context.Context, app string, work *reservation, start time.Time) {
	u := work.usage
	if !work.success {
		u.Failed = 1
	}
	u.LatencyMS = float64(time.Since(start)) / 1e6
	d.history.Record(ctx, app, work.model, u)
}

type modelInfo struct {
	embedlocal.TextInfo
	Cached  bool
	Bytes   int64
	Problem string
}

func (d *dashboard) models(ctx context.Context) []modelInfo {
	var out []modelInfo
	nomic, _ := embedlocal.TextInfoFor(embedlocal.TextModel)
	for _, m := range append(embedlocal.TextModels(), embedlocal.TextModelOffer{TextInfo: nomic}) {
		v := modelInfo{TextInfo: m.TextInfo}
		path, err := ResolveModel(ctx, d.library, m.Name, true)
		if err == nil {
			if info, e := os.Stat(path); e == nil {
				v.Cached = true
				v.Bytes = info.Size()
			} else {
				err = e
			}
		}
		if err != nil {
			v.Problem = err.Error()
		}
		out = append(out, v)
	}
	return out
}

// setupInfo is what the chooser needs to know before anyone picks a model.
type setupInfo struct {
	// Hardware is the published benchmark machine closest to this one.
	Hardware string
	// Memory is what a model has to fit in: the largest NVIDIA card, or RAM
	// when the processor or an integrated GPU runs it. Zero means unknown.
	Memory uint64
	// AgentsView is null when no local daemon answers.
	AgentsView *currentIndex
}

type currentIndex struct {
	agentsview.Setup
	// Reference runs the same model here, or is empty when Kennembed cannot
	// reach its weights.
	Reference string
}

func (d *dashboard) setup(ctx context.Context) setupInfo {
	var gpu embedgpu.Report
	if m, ok := d.handler.engine.(*models); ok {
		gpu = m.env.probe
	}
	var ram uint64
	if v, err := mem.VirtualMemoryWithContext(ctx); err == nil {
		ram = v.Total
	}
	out := closestHardware(runtime.GOOS, gpu, ram)
	if current, err := agentsview.Current(ctx); err == nil && current.Model != "" {
		out.AgentsView = &currentIndex{Setup: current, Reference: localReference(current)}
	}
	return out
}

func closestHardware(goos string, gpu embedgpu.Report, ram uint64) setupInfo {
	if goos == "darwin" {
		return setupInfo{Hardware: embedlocal.HardwareM4, Memory: ram}
	}
	if len(gpu.NVIDIA.Devices) > 0 {
		var card uint64
		for _, d := range gpu.NVIDIA.Devices {
			card = max(card, d.MemoryBytes)
		}
		// The benchmark cards hold 4 GB and 16 GB.
		if card > 0 && card <= 6<<30 {
			return setupInfo{Hardware: embedlocal.HardwareT600, Memory: card}
		}
		return setupInfo{Hardware: embedlocal.HardwareA4000, Memory: card}
	}
	if len(gpu.Vendors) > 0 {
		// The probe does not read other vendors' memory.
		return setupInfo{Hardware: embedlocal.HardwareA4000}
	}
	return setupInfo{Hardware: embedlocal.HardwareCPU, Memory: ram}
}

// localReference names AgentsView's model the way ResolveModel expects it.
func localReference(s agentsview.Setup) string {
	if s.Endpoint == "" {
		return s.Model
	}
	u, err := url.Parse(s.Endpoint)
	if err != nil || !isLoopbackOrigin(u.Scheme+"://"+u.Host) || u.Port() != "11434" {
		return ""
	}
	return "ollama:" + s.Model
}
