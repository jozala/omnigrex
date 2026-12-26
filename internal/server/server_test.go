package server_test

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/server"
)

func TestHealthEndpointsReportReady(t *testing.T) {
	readinessChecked := false
	handler := server.Handler(server.ReadinessFunc(func(context.Context) error {
		readinessChecked = true
		return nil
	}), nil)
	for _, path := range []string{"/healthz", "/readyz"} {
		t.Run(path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
			}
			if response.Body.String() != "ok\n" {
				t.Errorf("body = %q, want %q", response.Body.String(), "ok\n")
			}
		})
	}
	if !readinessChecked {
		t.Error("readiness checker was not called")
	}
}

func TestLivenessDoesNotCheckReadiness(t *testing.T) {
	readinessChecked := false
	handler := server.Handler(server.ReadinessFunc(func(context.Context) error {
		readinessChecked = true
		return errors.New("dependency unavailable")
	}), nil)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if response.Body.String() != "ok\n" {
		t.Errorf("body = %q, want %q", response.Body.String(), "ok\n")
	}
	if readinessChecked {
		t.Error("readiness checker was called for liveness request")
	}
}

func TestReadinessFailureReturnsUnavailableWithoutLeakingError(t *testing.T) {
	handler := server.Handler(server.ReadinessFunc(func(context.Context) error {
		return errors.New("database password was secret")
	}), nil)
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if response.Body.String() != "not ready\n" {
		t.Errorf("body = %q, want %q", response.Body.String(), "not ready\n")
	}
}

func TestReadinessReceivesRequestContext(t *testing.T) {
	type contextKey struct{}
	const contextValue = "request value"

	var got any
	handler := server.Handler(server.ReadinessFunc(func(ctx context.Context) error {
		got = ctx.Value(contextKey{})
		return nil
	}), nil)
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	request = request.WithContext(context.WithValue(request.Context(), contextKey{}, contextValue))
	response := httptest.NewRecorder()

	handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if got != contextValue {
		t.Errorf("checker context value = %v, want %q", got, contextValue)
	}
}

func TestHealthEndpointsRejectPost(t *testing.T) {
	readinessChecked := false
	handler := server.Handler(server.ReadinessFunc(func(context.Context) error {
		readinessChecked = true
		return nil
	}), nil)

	for _, path := range []string{"/healthz", "/readyz"} {
		t.Run(path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, path, nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusMethodNotAllowed)
			}
		})
	}
	if readinessChecked {
		t.Error("readiness checker was called for POST request")
	}
}

func TestGitHubWebhookRouteDelegatesOnlyPost(t *testing.T) {
	calls := 0
	webhook := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls++
		if request.Method != http.MethodPost || request.URL.Path != "/webhooks/github" {
			t.Errorf("webhook request = %s %s", request.Method, request.URL.Path)
		}
		response.WriteHeader(http.StatusAccepted)
	})
	handler := server.Handler(server.ReadinessFunc(func(context.Context) error { return nil }), webhook)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/webhooks/github", nil))
	if response.Code != http.StatusAccepted || calls != 1 {
		t.Errorf("POST webhook = status %d, calls %d; want 202, 1", response.Code, calls)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/webhooks/github", nil))
	if response.Code != http.StatusMethodNotAllowed || calls != 1 {
		t.Errorf("GET webhook = status %d, calls %d; want 405, 1", response.Code, calls)
	}
}

// An open event stream must not hold up the shutdown (M9 slice U6), but a request that
// a person made before still ends in its own time. It is a guard: it was green before
// there was a stream.
func TestAShutdownLetsARequestEnd(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	handler := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			return
		}
		stop()
		select {
		case <-request.Context().Done():
			response.WriteHeader(http.StatusInternalServerError)
		case <-time.After(300 * time.Millisecond):
		}
	})
	stopped := make(chan error, 1)
	go func() {
		stopped <- server.RunHandlerForPeople(ctx, address, 5*time.Second, slog.New(slog.DiscardHandler), "ui", handler)
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		response, err := http.Get("http://" + address)
		if err == nil {
			_ = response.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	response, err := http.Post("http://"+address, "application/json", nil)
	if err != nil {
		t.Fatalf("the request that was on its way got no answer: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Errorf("the request that was on its way = %d, want it to end as without the shutdown", response.StatusCode)
	}
	if err := <-stopped; err != nil {
		t.Errorf("the listener stopped with %v, want nil", err)
	}
}

// What a client sent goes on when the client leaves, and the server waits for it as for
// any request. When it hangs, it ends with the shutdown timeout and holds nothing up.
func TestWorkWithoutItsClientEndsWithTheShutdownTimeout(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	const timeout = 300 * time.Millisecond
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	clientCtx, leave := context.WithCancel(t.Context())
	defer leave()
	hung := make(chan time.Duration, 1)
	handler := http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			return
		}
		work, end := server.WithoutClient(request.Context())
		defer end()
		leave()
		<-request.Context().Done()
		if work.Err() != nil {
			t.Error("the work ended when its client left")
		}
		asked := time.Now()
		stop()
		<-work.Done()
		hung <- time.Since(asked)
	})
	stopped := make(chan error, 1)
	go func() {
		stopped <- server.RunHandlerForPeople(ctx, address, timeout, slog.New(slog.DiscardHandler), "ui", handler)
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		response, err := http.Get("http://" + address)
		if err == nil {
			_ = response.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	request, err := http.NewRequestWithContext(clientCtx, http.MethodPost, "http://"+address, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response, err := http.DefaultClient.Do(request); err == nil {
		_ = response.Body.Close()
		t.Fatal("the client got an answer, want it to leave before")
	}
	select {
	case err := <-stopped:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the listener stopped with %v, want that it waited no longer", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the listener still waits for the work that hangs")
	}
	select {
	case after := <-hung:
		if after < timeout {
			t.Errorf("the work ended %s after the server was asked to stop, want it to have the %s of the shutdown", after, timeout)
		}
	case <-time.After(5 * time.Second):
		t.Error("the work goes on after the server stopped")
	}
}
