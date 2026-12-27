package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/ui"
)

func TestUIIdentityIsThatOfTheSettings(t *testing.T) {
	got := uiIdentity(config.Config{UIUserHeader: "X-User", UINameHeader: "X-Name", UIEmailHeader: "X-Email", UISingleUser: "sam"})
	if want := (ui.Identity{UserHeader: "X-User", NameHeader: "X-Name", EmailHeader: "X-Email", SingleUser: "sam"}); got != want {
		t.Errorf("uiIdentity() = %+v, want %+v", got, want)
	}
}

// A trace of the UI tells nothing of the person who makes the request, neither
// their address nor any header, while the handler gets all of it.
func TestTracesOfTheUITellNothingOfThePerson(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider, propagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		otel.SetTracerProvider(provider)
		otel.SetTextMapPropagator(propagator)
	})
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	const trace = "4bf92f3577b34da6a3ce929d0e0e4736"
	headers := map[string]string{
		"X-Forwarded-For": "203.0.113.7", "User-Agent": "Ann's browser", "Remote-User": "ann", "Referer": "https://intranet.example/",
		"Traceparent": "00-" + trace + "-00f067aa0ba902b7-01", "Baggage": "person=ann",
	}
	handler := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		for name, value := range headers {
			if got := request.Header.Get(name); got != value {
				t.Errorf("the handler got the header %s = %q, want %q", name, got, value)
			}
		}
		if host, _, err := net.SplitHostPort(request.RemoteAddr); err != nil || host != "127.0.0.1" || request.Host != "omnigrex.example" {
			t.Errorf("the handler got the remote address %q and the host %q", request.RemoteAddr, request.Host)
		}
		response.WriteHeader(http.StatusTeapot)
	})
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		ended <- serveUI(ctx, config.Config{UIAddr: address, ShutdownTimeout: 5 * time.Second}, slog.New(slog.DiscardHandler), handler)
	}()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/api/me", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "omnigrex.example"
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	var response *http.Response
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if response, err = http.DefaultClient.Do(request); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	stop()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("one request ended %d spans", len(spans))
	}
	told := map[string]string{"the trace": spans[0].SpanContext().TraceID().String()}
	for _, attribute := range spans[0].Attributes() {
		told[string(attribute.Key)] = attribute.Value.Emit()
	}
	if told["url.path"] != "/api/me" || told["http.response.status_code"] != "418" {
		t.Errorf("the span tells %v, want the path and the status", told)
	}
	for name, value := range told {
		for _, private := range []string{"203.0.113.7", "127.0.0.1", "browser", "ann", "intranet", "omnigrex.example", trace} {
			if strings.Contains(value, private) {
				t.Errorf("%s of the span is %q, which tells of the person or their request's headers", name, value)
			}
		}
	}
}
