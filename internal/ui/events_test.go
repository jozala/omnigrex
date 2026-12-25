package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

// streams serves the event stream to a request with method, until what was called.
func streams(t *testing.T, repositories repository.Repositories, method string, what func()) (body, log string) {
	t.Helper()
	handler, logged := handlerOf(t, repositories, nil)
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	request := httptest.NewRequestWithContext(ctx, method, "https://omnigrex.example/api/events", nil)
	request.Header.Set("Remote-User", "ann")
	response, ended := httptest.NewRecorder(), make(chan struct{})
	go func() {
		defer close(ended)
		handler.ServeHTTP(response, request)
	}()
	synctest.Wait()
	what()
	leave()
	<-ended
	return response.Body.String(), logged.String()
}

// However much happens that the stream does not tell, a line comes within every 15
// seconds, and nothing twice.
func TestTheStreamIsNeverSilentForLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repositories := memory.New()
		body, log := streams(t, repositories, http.MethodGet, func() {
			for range 35 {
				// A change of a Work Item that is not there is told to nobody.
				if err := repositories.Collaboration.Retire(t.Context(), "none"); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Second)
			}
		})
		if want := "event: running_turns\ndata: {\"turns\":[]}\n\n:\n\n:\n\n"; body != want || log != "" {
			t.Errorf("the stream of 35 quiet seconds is %q with the log %q, want %q", body, log, want)
		}
	})
}

// A stream that cannot tell what changed ends, so that the application reads everything
// anew, and the log says why without the person.
func TestAStreamThatFailsEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repositories := memory.New()
		repositories.WorkItems = failingWorkItems{repositories.WorkItems}
		body, log := streams(t, repositories, http.MethodGet, func() {
			for range 2 {
				if err := repositories.Collaboration.Retire(t.Context(), "changed"); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Second)
			}
		})
		if strings.Contains(body, "work_item_changed") || strings.Count(log, "the store is away") != 1 || strings.Contains(log, "ann") {
			t.Errorf("the stream is %q with the log %q, want it to end with the reason in the log", body, log)
		}
	})
}

// A HEAD request gets the headers alone, and nothing stays open for it.
func TestTheHeadOfTheStreamEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if body, _ := streams(t, memory.New(), http.MethodHead, func() {}); body != "" {
			t.Errorf("HEAD of the stream has the body %q", body)
		}
	})
}
