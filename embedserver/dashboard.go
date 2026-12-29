package embedserver

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.kenn.io/kennembed/internal/apps"
	"go.kenn.io/kennembed/internal/lab"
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
					a.Resident = append(a.Resident, lab.Resident{Model: cmp.Or(s.title, lab.ModelTitle(key), filepath.Base(key)), Device: device(s.model), Dimensions: s.model.dimensions()})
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

type sampleRequest struct{ App string }

func appSample(w http.ResponseWriter, r *http.Request) {
	if !requireJSONContentType(w, r) {
		return
	}
	var req *sampleRequest
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 1024), &req, json.RejectUnknownMembers(true)); err != nil || req == nil || !slices.Contains(apps.Names(), req.App) {
		http.Error(w, "choose a supported app", http.StatusBadRequest)
		return
	}
	docs, err := apps.Sample(r.Context(), req.App)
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
	trial, err := lab.Prepare(ctx, req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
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
	result, err := trial.Run(ctx, func(ctx context.Context, texts []string) ([][]float32, int, error) {
		ctx, span := otel.Tracer(lab.Scope).Start(ctx, "kennembed.encode")
		defer span.End()
		work, err := d.admission.begin()
		work.model = req.Model
		defer d.record(ctx, "benchmark", work, time.Now())
		if err != nil {
			d.admission.reject(err)
			return nil, 0, err
		}
		defer work.release()
		ctx = context.WithValue(ctx, reservationKey{}, work)
		if err := reserve(ctx, len(texts), 0); err != nil {
			d.admission.reject(err)
			return nil, 0, err
		}
		vs, _, _, err := d.handler.embedAllFor(ctx, path, 0, texts)
		if err != nil {
			return nil, 0, err
		}
		work.output(vs)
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
			s.title = lab.ModelTitle(req.Model)
		}
		m.slotsMu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	completed = json.MarshalWrite(w, result) == nil
}

// Identify the model before validation or admission can reject the request.
// History converts it to a fixed label before storage or export.
func identifyModel(ctx context.Context, model string) {
	if work, ok := ctx.Value(reservationKey{}).(*reservation); ok {
		work.model = model
	}
}

func (r *reservation) output(vs [][]float32) {
	for _, v := range vs {
		if len(v) > 0 {
			r.usage.Vectors++
			r.usage.VectorBytes += int64(len(v)) * 4
		}
	}
	r.usage.Failed = 0
}
func (d *dashboard) record(ctx context.Context, app string, work *reservation, start time.Time) {
	work.usage.LatencyMS = float64(time.Since(start)) / 1e6
	d.history.Record(ctx, app, work.model, work.usage)
}

func (d *dashboard) models(ctx context.Context) []lab.ModelInfo {
	var out []lab.ModelInfo
	for _, m := range lab.Catalog() {
		v := lab.ModelInfo{TextInfo: m}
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
