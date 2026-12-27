package telemetry

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metrics "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	traces "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

const diagnosticSecret = "SENTINEL-PRIVATE-TELEMETRY"

func captureDiagnosticLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func TestDiagnosticKinds(t *testing.T) {
	for _, tc := range []struct {
		err  error
		kind string
	}{
		{io.EOF, "eof"}, {io.ErrUnexpectedEOF, "unexpected_eof"},
		{syscall.ECONNRESET, "connection_reset"}, {syscall.ECONNREFUSED, "connection_refused"},
		{context.DeadlineExceeded, "timeout"}, {context.Canceled, "cancelled"},
		{errors.New(diagnosticSecret), "unknown"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			logs := captureDiagnosticLogs(t)
			err := fmt.Errorf("%s: %w", diagnosticSecret, &url.Error{Op: diagnosticSecret, URL: "https://" + diagnosticSecret + "/private?token=" + diagnosticSecret, Err: tc.err})
			logTelemetryFailure(err, "metrics", "export")
			if !strings.Contains(logs.String(), `"error_kind":"`+tc.kind+`"`) || strings.Contains(logs.String(), diagnosticSecret) {
				t.Fatalf("unsafe or incorrect diagnostic: %s", logs)
			}
		})
	}
}

type brokenDiagnosticError struct{}

func (brokenDiagnosticError) Error() string { panic("must not format errors") }
func (brokenDiagnosticError) Unwrap() error { panic(diagnosticSecret) }
func TestDiagnosticExtractionFallback(t *testing.T) {
	d := diagnose(brokenDiagnosticError{}, "unknown", "unknown")
	if d.kind != "unknown" || d.signal != "unknown" || d.stage != "unknown" {
		t.Fatalf("unexpected fallback: %+v", d)
	}
}

func TestOTLPDiagnosticFixtures(t *testing.T) {
	for _, signal := range []string{"metrics", "traces"} {
		for _, scenario := range []string{"disconnect", "rejection", "partial", "invalid_response"} {
			t.Run(signal+"/"+scenario, func(t *testing.T) {
				cleanEnvironment(t)
				logs := captureDiagnosticLogs(t)
				otel.SetErrorHandler(otel.ErrorHandlerFunc(handleGlobalTelemetryError))
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != diagnosticSecret {
						t.Error("fixture header missing")
					}
					_, _ = io.Copy(io.Discard, r.Body)
					switch scenario {
					case "disconnect":
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = conn.Close()
					case "rejection":
						w.Header().Set("X-Private", diagnosticSecret)
						w.WriteHeader(400)
						_, _ = io.WriteString(w, diagnosticSecret)
					case "invalid_response":
						w.Header().Set("Content-Type", "application/x-protobuf")
						_, _ = io.WriteString(w, diagnosticSecret)
					case "partial":
						w.Header().Set("Content-Type", "application/x-protobuf")
						var message proto.Message = &metrics.ExportMetricsServiceResponse{PartialSuccess: &metrics.ExportMetricsPartialSuccess{RejectedDataPoints: 7, ErrorMessage: diagnosticSecret}}
						if signal == "traces" {
							message = &traces.ExportTraceServiceResponse{PartialSuccess: &traces.ExportTracePartialSuccess{RejectedSpans: 7, ErrorMessage: diagnosticSecret}}
						}
						data, err := proto.Marshal(message)
						if err != nil {
							t.Error(err)
							return
						}
						_, _ = w.Write(data)
					}
				}))
				defer server.Close()
				endpoint := server.URL + "/" + diagnosticSecret
				var exportErr error
				if signal == "metrics" {
					raw, err := otlpmetrichttp.New(context.Background(), otlpmetrichttp.WithEndpointURL(endpoint), otlpmetrichttp.WithHeaders(map[string]string{"Authorization": diagnosticSecret}))
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = raw.Shutdown(context.Background()) }()
					exportErr = (diagnosticMetricExporter{raw}).Export(context.Background(), &metricdata.ResourceMetrics{})
				} else {
					raw, err := otlptracehttp.New(context.Background(), otlptracehttp.WithEndpointURL(endpoint), otlptracehttp.WithHeaders(map[string]string{"Authorization": diagnosticSecret}))
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = raw.Shutdown(context.Background()) }()
					exportErr = (diagnosticTraceExporter{raw}).ExportSpans(context.Background(), []sdktrace.ReadOnlySpan{tracetest.SpanStub{Name: diagnosticSecret}.Snapshot()})
				}
				kind, stage := "unknown", "export"
				switch scenario {
				case "disconnect":
					kind = "eof"
				case "partial":
					kind = "partial_success"
					stage = "response"
				}
				// Every fixture, partial success included, fails the export. The SDK
				// hands each returned export error to the global handler.
				if exportErr == nil {
					t.Fatal("export error behavior changed: export succeeded")
				}
				otel.Handle(exportErr)
				text := logs.String()
				if n := strings.Count(text, "telemetry SDK failure"); n != 1 {
					t.Fatalf("export failure logged %d times: %s", n, text)
				}
				for _, field := range []string{`"signal":"` + signal + `"`, `"stage":"` + stage + `"`, `"error_kind":"` + kind + `"`} {
					if !strings.Contains(text, field) {
						t.Fatalf("missing %s: %s", field, text)
					}
				}
				if scenario == "partial" && !strings.Contains(text, `"rejected_items":7`) {
					t.Fatalf("missing rejected count: %s", text)
				}
				if strings.Contains(text, diagnosticSecret) {
					t.Fatalf("secret leaked: %s", text)
				}
			})
		}
	}
}

func TestGlobalSDKFailureIsNotAnExportFailure(t *testing.T) {
	logs := captureDiagnosticLogs(t)
	logTelemetryFailure(fmt.Errorf("callback failed: %s", diagnosticSecret), "unknown", "unknown")
	text := logs.String()
	if !strings.Contains(text, `"stage":"unknown"`) || !strings.Contains(text, `"signal":"unknown"`) || strings.Contains(text, "export") || strings.Contains(text, diagnosticSecret) {
		t.Fatalf("incorrect global fallback: %s", text)
	}
}

type failingMetricExporter struct {
	err   error
	calls atomic.Int64
}

func (e *failingMetricExporter) Export(context.Context, *metricdata.ResourceMetrics) error {
	e.calls.Add(1)
	return e.err
}

func (*failingMetricExporter) Temporality(k sdkmetric.InstrumentKind) metricdata.Temporality {
	return sdkmetric.DefaultTemporalitySelector(k)
}
func (*failingMetricExporter) Aggregation(k sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.DefaultAggregationSelector(k)
}
func (*failingMetricExporter) ForceFlush(context.Context) error { return nil }
func (*failingMetricExporter) Shutdown(context.Context) error   { return nil }

func TestExportDiagnosticsPreserveErrors(t *testing.T) {
	for _, err := range []error{context.Canceled, context.DeadlineExceeded} {
		logs := captureDiagnosticLogs(t)
		raw := &failingMetricExporter{err: err}
		got := (diagnosticMetricExporter{raw}).Export(context.Background(), &metricdata.ResourceMetrics{})
		if !errors.Is(got, err) || raw.calls.Load() != 1 {
			t.Fatal("diagnostics changed export propagation or retried")
		}
		if !strings.Contains(logs.String(), `"signal":"metrics"`) || !strings.Contains(logs.String(), `"stage":"export"`) {
			t.Fatalf("missing export context: %s", logs)
		}
	}
}

func TestPeriodicExportFailureIsLoggedOncePerExport(t *testing.T) {
	cleanEnvironment(t)
	logs := captureDiagnosticLogs(t)
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		// The reader counts its interval from its creation, so on a busy host the
		// first one may pass before the provider registers it, which exports nothing.
		if !errors.Is(err, sdkmetric.ErrReaderNotRegistered) {
			handleGlobalTelemetryError(err)
		}
	}))
	raw := &failingMetricExporter{err: io.EOF}
	reader := sdkmetric.NewPeriodicReader(diagnosticMetricExporter{raw}, sdkmetric.WithInterval(time.Millisecond))
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	deadline := time.Now().Add(10 * time.Second)
	for raw.calls.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("periodic export never ran")
		}
		time.Sleep(time.Millisecond)
	}
	// Shutdown stops the periodic loop, so every export's global handler call
	// has finished, and returns the final export's failure to its caller.
	logTelemetryFailure(provider.Shutdown(context.Background()), "metrics", "shutdown")
	text := logs.String()
	if n, calls := int64(strings.Count(text, "telemetry SDK failure")), raw.calls.Load(); n != calls {
		t.Fatalf("%d failed exports logged %d times: %s", calls, n, text)
	}
	if strings.Contains(text, `"stage":"unknown"`) || strings.Contains(text, `"stage":"shutdown"`) {
		t.Fatalf("export failure repeated without its export context: %s", text)
	}
}

func TestReportedExportFailureDoesNotHideOtherFailures(t *testing.T) {
	reported := (diagnosticMetricExporter{&failingMetricExporter{err: io.EOF}}).Export(context.Background(), &metricdata.ResourceMetrics{})
	for name, tc := range map[string]struct {
		err  error
		logs int
	}{
		"reported":                    {reported, 0},
		"wrapped reported":            {fmt.Errorf("shutdown: %w", reported), 0},
		"joined reported":             {errors.Join(reported, reported), 0},
		"joined with another failure": {errors.Join(reported, syscall.ECONNRESET), 1},
		"many joined reported":        {manyJoined(reported, 100), 0},
		"unreported":                  {io.EOF, 1},
		"join without failures":       {noFailures{}, 1},
		"broken wrap":                 {brokenDiagnosticError{}, 1},
		"cyclic wrap":                 {&cyclicError{}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureDiagnosticLogs(t)
			logTelemetryFailure(tc.err, "metrics", "shutdown")
			if n := strings.Count(logs.String(), "telemetry SDK failure"); n != tc.logs {
				t.Fatalf("logged %d times, want %d: %s", n, tc.logs, logs)
			}
		})
	}
	logs := captureDiagnosticLogs(t)
	logTelemetryFailure(errors.Join(reported, syscall.ECONNRESET), "metrics", "shutdown")
	if !strings.Contains(logs.String(), `"error_kind":"connection_reset"`) {
		t.Fatalf("reported failure leaked into another failure's diagnostic: %s", logs)
	}
}

// manyJoined builds the left-deep join the SDK's metric reader produces when it
// exports one collection in n batches.
func manyJoined(err error, n int) error {
	var joined error
	for range n {
		joined = errors.Join(joined, err)
	}
	return joined
}

type noFailures struct{}

func (noFailures) Error() string   { return diagnosticSecret }
func (noFailures) Unwrap() []error { return []error{nil} }

type cyclicError struct{}

func (e *cyclicError) Error() string { return diagnosticSecret }
func (e *cyclicError) Unwrap() error { return e }

func TestReportedExportFailureKeepsItsCause(t *testing.T) {
	captureDiagnosticLogs(t)
	raw := &failingMetricExporter{err: fmt.Errorf("final export: %w", sdkmetric.ErrReaderShutdown)}
	got := (diagnosticMetricExporter{raw}).Export(context.Background(), &metricdata.ResourceMetrics{})
	if !errors.Is(got, sdkmetric.ErrReaderShutdown) {
		t.Fatal("the SDK can no longer recognize the cause of a reported export failure")
	}
}

type failingSpanExporter struct {
	err   error
	calls atomic.Int64
}

func (e *failingSpanExporter) ExportSpans(context.Context, []sdktrace.ReadOnlySpan) error {
	e.calls.Add(1)
	return e.err
}
func (*failingSpanExporter) Shutdown(context.Context) error { return nil }

func TestBatchedSpanExportFailureIsLoggedOncePerExport(t *testing.T) {
	// cleanEnvironment would set an empty OTEL_TRACES_SAMPLER, which the SDK
	// reports to the global handler as a failure of its own.
	previous := otel.GetErrorHandler()
	t.Cleanup(func() { otel.SetErrorHandler(previous) })
	logs := captureDiagnosticLogs(t)
	otel.SetErrorHandler(otel.ErrorHandlerFunc(handleGlobalTelemetryError))
	raw := &failingSpanExporter{err: io.EOF}
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(diagnosticTraceExporter{raw}, sdktrace.WithBatchTimeout(time.Millisecond), sdktrace.WithMaxExportBatchSize(2)))
	tracer := provider.Tracer("fixture")
	// Three spans cover a size-triggered export and one left to the timer, the
	// flush, or the shutdown drain.
	for range 3 {
		_, span := tracer.Start(context.Background(), "fixture")
		span.End()
	}
	logTelemetryFailure(provider.ForceFlush(context.Background()), "traces", "export")
	// Shutdown stops the batch loop, so every export's global handler call has
	// finished.
	logTelemetryFailure(provider.Shutdown(context.Background()), "traces", "shutdown")
	text := logs.String()
	calls := raw.calls.Load()
	if calls == 0 {
		t.Fatal("no span export ran")
	}
	if n := int64(strings.Count(text, "telemetry SDK failure")); n != calls {
		t.Fatalf("%d failed exports logged %d times: %s", calls, n, text)
	}
	if n := int64(strings.Count(text, `"signal":"traces","stage":"export","error_kind":"eof"`)); n != calls {
		t.Fatalf("export failure repeated without its export context: %s", text)
	}
}

func TestGlobalHandlerDropsOnlyTheReaderShutdownCancellation(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		logged string
	}{
		"cancellation":               {err: context.Canceled},
		"wrapped cancellation":       {err: fmt.Errorf("collect: %w", context.Canceled)},
		"cancellation with reported": {err: errors.Join(context.Canceled, reportedError{io.EOF})},
		"deadline":                   {err: context.DeadlineExceeded, logged: `"error_kind":"timeout"`},
		"cancellation with failure":  {err: errors.Join(context.Canceled, io.EOF), logged: `"stage":"unknown"`},
		"failure":                    {err: io.EOF, logged: `"error_kind":"eof"`},
		"broken":                     {err: brokenDiagnosticError{}, logged: `"error_kind":"unknown"`},
		"nil":                        {err: nil},
		"typed nil":                  {err: (*cyclicError)(nil), logged: `"error_kind":"unknown"`},
		"cyclic with cancellation":   {err: errors.Join(context.Canceled, &cyclicError{}), logged: `"stage":"unknown"`},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureDiagnosticLogs(t)
			handleGlobalTelemetryError(tc.err)
			text := logs.String()
			if n := strings.Count(text, "telemetry SDK failure"); tc.logged == "" && n != 0 || tc.logged != "" && (n != 1 || !strings.Contains(text, tc.logged)) {
				t.Fatalf("%s logged %d times: %s", name, n, text)
			}
		})
	}
	// A caller-visible cancellation keeps its boundary record.
	logs := captureDiagnosticLogs(t)
	logTelemetryFailure(context.Canceled, "metrics", "shutdown")
	if !strings.Contains(logs.String(), `"signal":"metrics","stage":"shutdown","error_kind":"cancelled"`) {
		t.Fatalf("shutdown cancellation was dropped: %s", logs.String())
	}
}

func TestSDKCollectionFailureBeforeExportStaysUnknown(t *testing.T) {
	logs := captureDiagnosticLogs(t)
	// A real SDK callback failure must not pass through the exporter boundary.
	// This callback is not the application's instrumented durable observer, so
	// neither signal nor stage can be recovered from its global SDK error.
	raw := &failingMetricExporter{}
	reader := sdkmetric.NewPeriodicReader(diagnosticMetricExporter{raw}, sdkmetric.WithInterval(time.Hour))
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = provider.Shutdown(context.Background()) }()
	meter := provider.Meter("fixture")
	gauge, err := meter.Int64ObservableGauge("fixture")
	if err != nil {
		t.Fatal(err)
	}
	registration, err := meter.RegisterCallback(func(context.Context, metric.Observer) error { return fmt.Errorf("%s: %w", diagnosticSecret, io.EOF) }, gauge)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = registration.Unregister() }()
	err = provider.ForceFlush(context.Background())
	if err == nil {
		t.Fatal("expected callback failure")
	}
	logTelemetryFailure(err, "unknown", "unknown")
	text := logs.String()
	if raw.calls.Load() != 0 || strings.Contains(text, "export") || strings.Contains(text, diagnosticSecret) || !strings.Contains(text, `"error_kind":"eof"`) || !strings.Contains(text, `"stage":"unknown"`) || !strings.Contains(text, `"signal":"unknown"`) {
		t.Fatalf("collection was misclassified: %s", text)
	}
}
