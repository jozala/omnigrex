package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

type ReadinessChecker interface {
	Check(context.Context) error
}

type ReadinessFunc func(context.Context) error

func (check ReadinessFunc) Check(ctx context.Context) error {
	return check(ctx)
}

func Handler(readiness ReadinessChecker, githubWebhook http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /readyz", func(response http.ResponseWriter, request *http.Request) {
		if err := readiness.Check(request.Context()); err != nil {
			notReady(response)
			return
		}
		health(response, request)
	})
	if githubWebhook != nil {
		mux.Handle("POST /webhooks/github", githubWebhook)
	}
	return mux
}

func Run(ctx context.Context, addr string, shutdownTimeout time.Duration, logger *slog.Logger, readiness ReadinessChecker, githubWebhook http.Handler) error {
	return RunHandler(ctx, addr, shutdownTimeout, logger, "http", Handler(readiness, githubWebhook))
}

// RunHandler serves one explicitly supplied private or public HTTP handler with bounded shutdown.
func RunHandler(ctx context.Context, addr string, shutdownTimeout time.Duration, logger *slog.Logger, name string, handler http.Handler) error {
	return serve(ctx, addr, shutdownTimeout, logger, name, instrument(name, handler))
}

// RunHandlerForPeople is RunHandler for a handler that people use with their
// browsers: the telemetry of a request tells neither its addresses nor any
// header.
func RunHandlerForPeople(ctx context.Context, addr string, shutdownTimeout time.Duration, logger *slog.Logger, name string, handler http.Handler) error {
	return serve(ctx, addr, shutdownTimeout, logger, name, instrumentAnonymously(name, handler))
}

func instrument(name string, handler http.Handler) http.Handler {
	return otelhttp.NewHandler(handler, name,
		otelhttp.WithFilter(func(request *http.Request) bool {
			// An event stream lasts for hours, and its duration tells nothing.
			return request.URL.Path != "/healthz" && request.URL.Path != "/readyz" && request.URL.Path != "/api/events"
		}),
	)
}

type personalKey struct{}

// personal is what a request tells of the person who makes it.
type personal struct {
	header              http.Header
	host, remoteAddress string
}

// instrumentAnonymously instruments handler with requests that lack what is
// personal, which handler gets back.
func instrumentAnonymously(name string, handler http.Handler) http.Handler {
	instrumented := instrument(name, http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		kept, _ := request.Context().Value(personalKey{}).(personal)
		request = request.WithContext(request.Context())
		request.Header, request.Host, request.RemoteAddr = kept.header, kept.host, kept.remoteAddress
		handler.ServeHTTP(response, request)
	}))
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		kept := personal{header: request.Header, host: request.Host, remoteAddress: request.RemoteAddr}
		request = request.WithContext(context.WithValue(request.Context(), personalKey{}, kept))
		request.Header, request.Host, request.RemoteAddr = http.Header{}, "", ""
		instrumented.ServeHTTP(response, request)
	})
}

type lifetimeKey struct{}

// lifetime tells the requests of a server that it stops, and later that it stopped
// waiting for them.
type lifetime struct{ stopping, stopped context.Context }

// UntilStopping returns a copy of ctx, the context of a request, that also ends once
// the server of the request stops. The server waits for its requests to end, so one
// without an end of its own, such as an event stream, has to do its work under it. The
// caller calls the function when that work is done.
func UntilStopping(ctx context.Context) (context.Context, context.CancelFunc) {
	server, _ := ctx.Value(lifetimeKey{}).(lifetime)
	return endingWith(ctx, server.stopping)
}

// WithoutClient returns a copy of ctx, the context of a request, that does not end when
// the client leaves, but once the server of the request stopped, for which it waits no
// longer than its shutdown timeout. The caller calls the function when the work under it
// is done.
func WithoutClient(ctx context.Context) (context.Context, context.CancelFunc) {
	server, _ := ctx.Value(lifetimeKey{}).(lifetime)
	return endingWith(context.WithoutCancel(ctx), server.stopped)
}

// endingWith returns a copy of ctx that also ends with other, or nil for nothing.
func endingWith(ctx, other context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	if other == nil {
		return ctx, cancel
	}
	forget := context.AfterFunc(other, cancel)
	return ctx, func() {
		forget()
		cancel()
	}
}

// serve serves handler at addr until ctx ends.
func serve(ctx context.Context, addr string, shutdownTimeout time.Duration, logger *slog.Logger, name string, handler http.Handler) error {
	stopping, stop := context.WithCancel(context.Background())
	defer stop()
	stopped, end := context.WithCancel(context.Background())
	defer end()
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return context.WithValue(context.Background(), lifetimeKey{}, lifetime{stopping: stopping, stopped: stopped})
		},
	}
	httpServer.RegisterOnShutdown(stop)

	serveErr := make(chan error, 1)
	go func() {
		logger.Info(name+" server started", "address", addr)
		serveErr <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shut down HTTP server: %w", err)
	}

	err := <-serveErr
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP during shutdown: %w", err)
	}
	return nil
}

func health(response http.ResponseWriter, _ *http.Request) {
	response.Header().Set("Content-Type", "text/plain; charset=utf-8")
	response.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(response, "ok\n")
}

func notReady(response http.ResponseWriter) {
	response.Header().Set("Content-Type", "text/plain; charset=utf-8")
	response.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(response, "not ready\n")
}
