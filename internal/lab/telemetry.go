package lab

import (
	"context"
	"math"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const Scope = "kennembed"

type instruments struct {
	requests, inputs, tokens, vectors, bytes metric.Int64Counter
	latency                                  metric.Float64Histogram
	cpu, gpu                                 metric.Float64Counter
	ram, vram                                metric.Int64Gauge
	busy                                     metric.Float64Gauge
}

func instrument[T any](i T, err error) T {
	if err != nil {
		otel.Handle(err)
	}
	return i
}

func newInstruments(m metric.Meter) instruments {
	return instruments{
		requests: instrument(m.Int64Counter("kennembed.requests")),
		inputs:   instrument(m.Int64Counter("kennembed.inputs")),
		tokens:   instrument(m.Int64Counter("kennembed.tokens")),
		vectors:  instrument(m.Int64Counter("kennembed.vectors")),
		bytes:    instrument(m.Int64Counter("kennembed.vector.size", metric.WithUnit("By"))),
		latency:  instrument(m.Float64Histogram("kennembed.request.duration", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.001, .002, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60))),
		cpu:      instrument(m.Float64Counter("kennembed.process.cpu.time", metric.WithUnit("s"))),
		gpu:      instrument(m.Float64Counter("kennembed.gpu.batch.time", metric.WithUnit("s"))),
		ram:      instrument(m.Int64Gauge("kennembed.process.memory", metric.WithUnit("By"))),
		vram:     instrument(m.Int64Gauge("kennembed.device.memory", metric.WithUnit("By"))),
		busy:     instrument(m.Float64Gauge("kennembed.device.utilization", metric.WithUnit("1"))),
	}
}

// Only the fixed client and model groups used in local history may leave the
// process. Native errors can include file paths and input text.
func (m instruments) record(ctx context.Context, app, title string, u Usage) {
	attrs := []attribute.KeyValue{attribute.String("kennembed.client", app), attribute.String("kennembed.model", title), attribute.Bool("kennembed.failed", u.Failed != 0)}
	set := metric.WithAttributeSet(attribute.NewSet(attrs...))
	m.requests.Add(ctx, 1, set)
	m.inputs.Add(ctx, u.Inputs, set)
	m.tokens.Add(ctx, u.Tokens, set)
	m.vectors.Add(ctx, u.Vectors, set)
	m.bytes.Add(ctx, u.VectorBytes, set)
	m.latency.Record(ctx, u.LatencyMS/1000, set)
	span := trace.SpanFromContext(ctx)
	if span.IsRecording() {
		span.SetAttributes(attrs...)
		span.SetAttributes(attribute.Int64("kennembed.inputs", u.Inputs), attribute.Int64("kennembed.tokens", u.Tokens), attribute.Int64("kennembed.vectors", u.Vectors), attribute.Int64("kennembed.vector.size", u.VectorBytes))
		if u.Failed != 0 {
			span.SetStatus(codes.Error, "embedding failed")
		}
	}
}

func (m instruments) sample(ctx context.Context, r Resources, delta float64) {
	if delta > 0 {
		m.cpu.Add(ctx, delta)
	}
	if r.RSS > 0 && r.RSS <= math.MaxInt64 {
		m.ram.Record(ctx, int64(r.RSS))
	}
	if r.VRAM != nil {
		if vram := *r.VRAM; vram <= math.MaxInt64 {
			m.vram.Record(ctx, int64(vram))
		}
	}
	if r.GPUPercent != nil {
		m.busy.Record(ctx, float64(*r.GPUPercent)/100)
	}
}

func (m instruments) batch(d time.Duration) {
	// A native batch can serve several requests and outlive all of them.
	m.gpu.Add(context.Background(), d.Seconds())
}
