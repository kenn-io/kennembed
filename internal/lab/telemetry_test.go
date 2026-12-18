package lab

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTelemetryGroupsUnknownClientsAndPaths(t *testing.T) {
	reader := metric.NewManualReader()
	meters := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { require.NoError(t, meters.Shutdown(t.Context())) }()
	spans := tracetest.NewSpanRecorder()
	traces := trace.NewTracerProvider(trace.WithSpanProcessor(spans))
	defer func() { require.NoError(t, traces.Shutdown(t.Context())) }()
	h := History{metrics: newInstruments(meters.Meter(Scope)), dirty: make(map[int64]bool)}
	ctx, span := traces.Tracer(Scope).Start(t.Context(), "kennembed.encode")
	h.Record(ctx, "unknown-identifier", "/secret/example.gguf", Usage{Failed: 1, Inputs: 2, Tokens: 17, LatencyMS: 50})
	span.End()

	require.Len(t, spans.Ended(), 1)
	ended := spans.Ended()[0]
	assert.Equal(t, codes.Error, ended.Status().Code)
	checkLabels := func(attrs attribute.Set) {
		t.Helper()
		app, ok := attrs.Value("kennembed.client")
		require.True(t, ok)
		assert.Equal(t, "other", app.AsString())
		model, ok := attrs.Value("kennembed.model")
		require.True(t, ok)
		assert.Equal(t, "Other model", model.AsString())
	}
	checkLabels(attribute.NewSet(ended.Attributes()...))
	assert.Contains(t, ended.Attributes(), attribute.Int64("kennembed.tokens", 17))

	var data metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(t.Context(), &data))
	require.Len(t, data.ScopeMetrics, 1)
	var seen []string
	for _, m := range data.ScopeMetrics[0].Metrics {
		seen = append(seen, m.Name)
		switch m.Name {
		case "kennembed.tokens":
			points := m.Data.(metricdata.Sum[int64]).DataPoints
			require.Len(t, points, 1)
			assert.Equal(t, int64(17), points[0].Value)
			checkLabels(points[0].Attributes)
		case "kennembed.request.duration":
			points := m.Data.(metricdata.Histogram[float64]).DataPoints
			require.Len(t, points, 1)
			assert.InDelta(t, .05, points[0].Sum, 1e-9)
		}
	}
	assert.Subset(t, seen, []string{"kennembed.requests", "kennembed.tokens", "kennembed.request.duration"})
}

func TestTelemetrySkipsUnrepresentableMemory(t *testing.T) {
	reader := metric.NewManualReader()
	meters := metric.NewMeterProvider(metric.WithReader(reader))
	defer func() { require.NoError(t, meters.Shutdown(t.Context())) }()
	m := newInstruments(meters.Meter(Scope))
	m.sample(t.Context(), Resources{RSS: 123, VRAM: new(uint64(456))}, 0)
	overflow := uint64(1) << 63
	m.sample(t.Context(), Resources{RSS: overflow, VRAM: &overflow}, 0)

	var data metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(t.Context(), &data))
	require.Len(t, data.ScopeMetrics, 1)
	values := map[string]int64{}
	for _, measurement := range data.ScopeMetrics[0].Metrics {
		points := measurement.Data.(metricdata.Gauge[int64]).DataPoints
		require.Len(t, points, 1)
		values[measurement.Name] = points[0].Value
	}
	assert.Equal(t, map[string]int64{"kennembed.process.memory": 123, "kennembed.device.memory": 456}, values)
}
