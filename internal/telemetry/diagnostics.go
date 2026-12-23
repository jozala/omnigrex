package telemetry

import (
	"context"
	"io"
	"log/slog"
	"net"
	"reflect"
	"syscall"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// inspectError never calls Error, Is, or As: those methods can contain remote
// text or arbitrary extraction code. Bound traversal also handles cyclic wraps.
// Failures already logged at the exporter boundary are not visited again.
func inspectError(err error, visit func(error) bool) {
	pending := []error{err}
	for budget := 0; len(pending) > 0 && budget < 32; budget++ {
		e := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if e == nil {
			continue
		}
		if _, reported := e.(reportedError); reported {
			continue
		}
		if visit(e) {
			return
		}
		switch e := e.(type) {
		case interface{ Unwrap() error }:
			pending = append(pending, e.Unwrap())
		case interface{ Unwrap() []error }:
			children := e.Unwrap()
			n := min(len(children), 32-len(pending))
			if n > 0 {
				pending = append(pending, children[:n]...)
			}
		}
	}
}

type failureDiagnostic struct {
	signal, stage, kind string
	rejected            *int64
}

func diagnose(err error, signal, stage string) (d failureDiagnostic) {
	d = failureDiagnostic{signal: signal, stage: stage, kind: "unknown"}
	// A broken error implementation must not turn diagnostics into a panic or
	// trigger an unsafe fallback to its original text.
	defer func() {
		if recover() != nil {
			d = failureDiagnostic{signal: signal, stage: stage, kind: "unknown"}
		}
	}()
	inspectError(err, func(e error) bool {
		if ps, ok := partialSuccess(e); ok {
			d = ps
			return true
		}
		switch e := e.(type) {
		case syscall.Errno:
			switch e {
			case syscall.ECONNRESET:
				d.kind = "connection_reset"
			case syscall.ECONNREFUSED:
				d.kind = "connection_refused"
			case syscall.ETIMEDOUT:
				d.kind = "timeout"
			}
		case net.Error:
			if e.Timeout() {
				d.kind = "timeout"
			}
		}
		// Equality is restricted to comparable concrete types; arbitrary error
		// values can hold slices and must not be compared as interfaces.
		if reflect.TypeOf(e).Comparable() {
			switch e {
			case io.EOF:
				d.kind = "eof"
			case io.ErrUnexpectedEOF:
				d.kind = "unexpected_eof"
			case context.Canceled:
				d.kind = "cancelled"
			case context.DeadlineExceeded:
				d.kind = "timeout"
			}
		}
		return false
	})
	return d
}

// The OTLP/HTTP exporters expose PartialSuccess only from an internal package.
// Inspect only that exact SDK type, never similarly named user types or error
// text. Missing/changed fields on upgrade safely degrade to unknown.
func partialSuccess(err error) (failureDiagnostic, bool) {
	t := reflect.TypeOf(err)
	if t == nil || t.Name() != "PartialSuccess" {
		return failureDiagnostic{}, false
	}
	signal := ""
	switch t.PkgPath() {
	case "go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp/internal":
		signal = "metrics"
	case "go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp/internal":
		signal = "traces"
	default:
		return failureDiagnostic{}, false
	}
	v := reflect.ValueOf(err)
	if v.Kind() != reflect.Struct {
		return failureDiagnostic{}, false
	}
	n := v.FieldByName("RejectedItems")
	if !n.IsValid() || n.Kind() != reflect.Int64 || n.Int() < 0 {
		return failureDiagnostic{}, false
	}
	count := n.Int()
	return failureDiagnostic{signal: signal, stage: "response", kind: "partial_success", rejected: &count}, true
}

// reportedError marks an export failure that the exporter boundary already
// logged with its signal and stage. The SDK passes every error an exporter
// returns on to the global error handler, and the metric reader also returns
// its final export's error from shutdown, where the same failure would
// otherwise be logged again.
type reportedError struct{ error }

func (e reportedError) Unwrap() error { return e.error }

// reportExportFailure logs err once and returns it marked as logged.
func reportExportFailure(err error, signal string) error {
	if err == nil {
		return nil
	}
	logTelemetryFailure(err, signal, "export")
	return reportedError{err}
}

// reportedWalkBudget bounds the nodes everyFailure visits, so a cyclic wrap
// ends. The SDK joins one error per failed export batch; a tree beyond the
// budget counts as not matching and is logged rather than dropped.
const reportedWalkBudget = 1024

// alreadyReported reports whether every failure in err was logged at the
// exporter boundary. A broken error implementation counts as not reported.
func alreadyReported(err error) bool {
	return everyFailure(err, isReported)
}

func isReported(err error) bool {
	_, reported := err.(reportedError)
	return reported
}

// isCancellation never calls err's methods. context.Canceled has a comparable
// dynamic type, so the comparison cannot panic, even for a nil err.
func isCancellation(err error) bool {
	return err == context.Canceled
}

// everyFailure reports whether match holds for every failure in err, without
// calling Error, Is, or As. A broken error implementation counts as not matching.
func everyFailure(err error, match func(error) bool) (matched bool) {
	defer func() {
		if recover() != nil {
			matched = false
		}
	}()
	budget := reportedWalkBudget
	return everyFailureWithin(err, match, &budget)
}

func everyFailureWithin(err error, match func(error) bool, budget *int) bool {
	if *budget--; *budget < 0 {
		return false
	}
	if match(err) {
		return true
	}
	switch e := err.(type) {
	case interface{ Unwrap() error }:
		inner := e.Unwrap()
		return inner != nil && everyFailureWithin(inner, match, budget)
	case interface{ Unwrap() []error }:
		found := false
		for _, child := range e.Unwrap() {
			if child == nil {
				continue
			}
			if !everyFailureWithin(child, match, budget) {
				return false
			}
			found = true
		}
		return found
	}
	return false
}

// handleGlobalTelemetryError is the OpenTelemetry global error handler.
// The metric reader's shutdown cancels its own periodic loop, and a periodic
// collection that starts as shutdown stops the reader then reports a bare
// context.Canceled here. That is not a telemetry failure: the shutdown flush
// that follows reports any real one with its stage. An export or durable-state
// observation already running when shutdown begins is still logged at its own
// boundary as cancelled, and shutdown returns its error to its caller.
func handleGlobalTelemetryError(err error) {
	if everyFailure(err, func(e error) bool { return isReported(e) || isCancellation(e) }) {
		return
	}
	logTelemetryFailure(err, "unknown", "unknown")
}

func logTelemetryFailure(err error, signal, stage string) {
	if err == nil || alreadyReported(err) {
		return
	}
	d := diagnose(err, signal, stage)
	attrs := []any{"signal", d.signal, "stage", d.stage, "error_kind", d.kind}
	if d.rejected != nil {
		attrs = append(attrs, "rejected_items", *d.rejected)
	}
	// Ordinary stdout logging only: never create spans or record metrics here.
	slog.Warn("telemetry SDK failure", attrs...)
}

type diagnosticMetricExporter struct{ sdkmetric.Exporter }

func (e diagnosticMetricExporter) Export(ctx context.Context, data *metricdata.ResourceMetrics) error {
	return reportExportFailure(e.Exporter.Export(ctx, data), "metrics")
}

type diagnosticTraceExporter struct{ sdktrace.SpanExporter }

func (e diagnosticTraceExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	return reportExportFailure(e.SpanExporter.ExportSpans(ctx, spans), "traces")
}
