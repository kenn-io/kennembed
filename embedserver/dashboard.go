package embedserver

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"go.kenn.io/kennembed/internal/agentsview"
	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/embedlocal"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type dashboard struct {
	history   *lab.History
	handler   *handler
	admission *requestAdmission
	library   string
	run       sync.Mutex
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

type sampleRequest struct{}

func agentsViewSample(w http.ResponseWriter, r *http.Request) {
	if !requireJSONContentType(w, r) {
		return
	}
	var req *sampleRequest
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 1024), &req, json.RejectUnknownMembers(true)); err != nil || req == nil {
		http.Error(w, "expected an empty JSON object", http.StatusBadRequest)
		return
	}
	docs, err := agentsview.Sample(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusFailedDependency)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, docs)
}

func (d *dashboard) compare(w http.ResponseWriter, r *http.Request) {
	completed := false
	defer func() {
		if !completed {
			trace.SpanFromContext(r.Context()).SetStatus(codes.Error, "comparison failed")
		}
	}()
	if !requireJSONContentType(w, r) {
		return
	}
	if !d.run.TryLock() {
		http.Error(w, "a comparison is already running", http.StatusConflict)
		return
	}
	defer d.run.Unlock()
	var req lab.Request
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 4<<20), &req, json.RejectUnknownMembers(true)); err != nil {
		http.Error(w, "expected a comparison request up to 4 MiB", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(31 * time.Minute))
	if strings.TrimSpace(req.Model) == "" {
		http.Error(w, "choose a model", http.StatusBadRequest)
		return
	}
	// Resolve once, then run the exact local file to prevent a cache miss from
	// turning an offline trial into an unexpected download.
	path, err := ResolveModel(ctx, d.library, req.Model, !req.Download)
	if err != nil {
		http.Error(w, fmt.Sprintf("resolve model (downloads enabled: %t): %v", req.Download, err), http.StatusFailedDependency)
		return
	}
	finish := d.history.Measure(ctx)
	result, err := lab.Run(ctx, req, func(ctx context.Context, texts []string) ([][]float32, int, error) {
		ctx, span := otel.Tracer(lab.Scope).Start(ctx, "kennembed.encode")
		defer span.End()
		work, err := d.admission.begin()
		if err != nil {
			d.admission.reject(err)
			return nil, 0, err
		}
		defer work.release()
		start := time.Now()
		work.model = req.Model
		defer func() { d.record(ctx, "benchmark", work, start) }()
		ctx = context.WithValue(ctx, reservationKey{}, work)
		if err := reserve(ctx, len(texts), 0); err != nil {
			d.admission.reject(err)
			return nil, 0, err
		}
		vs, _, _, err := d.handler.embedAllFor(ctx, path, 0, texts)
		if err != nil {
			return nil, 0, err
		}
		work.output(req.Model, vs)
		return vs, int(work.usage.Tokens), nil
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	finish(&result)
	if stat, e := os.Stat(path); e == nil {
		result.ModelBytes = stat.Size()
	}
	if m, ok := d.handler.engine.(*models); ok {
		m.slotsMu.Lock()
		if s := m.textSlots[canonicalTextSlotKey(path)]; !m.closed && s != nil && s.model != nil {
			result.Device = device(s.model)
		}
		m.slotsMu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	completed = json.MarshalWrite(w, result) == nil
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
