package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// An event stream lasts for hours, so it would be a trace that never ends, and the
// slowest request of every metric.
func TestAnEventStreamHasNoTelemetry(t *testing.T) {
	spans, reader := tracetest.NewSpanRecorder(), metric.NewManualReader()
	tracers, meters := otel.GetTracerProvider(), otel.GetMeterProvider()
	otel.SetTracerProvider(trace.NewTracerProvider(trace.WithSpanProcessor(spans)))
	otel.SetMeterProvider(metric.NewMeterProvider(metric.WithReader(reader)))
	t.Cleanup(func() {
		otel.SetTracerProvider(tracers)
		otel.SetMeterProvider(meters)
	})
	served := 0
	handler := instrumentAnonymously("ui", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
	for _, path := range []string{"/api/events", "/api/work-items"} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	}
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	measured := map[string]uint64{}
	for _, scope := range collected.ScopeMetrics {
		for _, one := range scope.Metrics {
			if durations, ok := one.Data.(metricdata.Histogram[float64]); ok {
				for _, point := range durations.DataPoints {
					measured[one.Name] += point.Count
				}
			}
		}
	}
	if len(measured) == 0 {
		t.Error("no request was measured, want the one of the list")
	}
	for name, count := range measured {
		if count != 1 {
			t.Errorf("%s has %d requests, want that of the list alone", name, count)
		}
	}
	if ended := spans.Started(); served != 2 || len(ended) != 1 {
		t.Errorf("%d requests have %d spans, want one for the list alone", served, len(ended))
	}
}
