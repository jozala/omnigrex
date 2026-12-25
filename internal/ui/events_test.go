package ui

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/server"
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

// waitingWorkItems cannot be read while the store does not answer.
type waitingWorkItems struct {
	repository.WorkItems
	asked chan struct{}
}

func (items waitingWorkItems) Get(ctx context.Context, _ string) (repository.WorkItem, error) {
	close(items.asked)
	<-ctx.Done()
	return repository.WorkItem{}, ctx.Err()
}

// numberedWorkItems are Work Items of many numbers, each read once.
type numberedWorkItems struct {
	repository.WorkItems
	reads *atomic.Int64
}

func (items numberedWorkItems) Get(_ context.Context, id string) (repository.WorkItem, error) {
	return repository.WorkItem{ID: id, Number: 1_000_000_000 + items.reads.Add(1)}, nil
}

// An open stream does not hold up the end of Omnigrex, whatever it waits for: the store,
// or a reader that takes nothing.
func TestAStreamDoesNotHoldUpTheShutdown(t *testing.T) {
	const many = 100_000
	asked, reads := make(chan struct{}), &atomic.Int64{}
	for name, test := range map[string]struct {
		items   func(repository.WorkItems) repository.WorkItems
		changes int
		// waits returns once the stream waits.
		waits func()
	}{
		"while it reads the store": {
			func(items repository.WorkItems) repository.WorkItems { return waitingWorkItems{items, asked} },
			1, func() { <-asked },
		},
		"while its reader takes nothing": {
			func(items repository.WorkItems) repository.WorkItems { return numberedWorkItems{items, reads} },
			many, func() {
				// Then it reads nothing more either.
				for before := int64(0); reads.Load() != before || before == 0; time.Sleep(500 * time.Millisecond) {
					before = reads.Load()
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			repositories := memory.New()
			repositories.WorkItems = test.items(repositories.WorkItems)
			handler, log := handlerOf(t, repositories, nil)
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
			stopped := make(chan error, 1)
			go func() {
				stopped <- server.RunHandlerForPeople(ctx, address, 2*time.Second, slog.New(slog.DiscardHandler), "ui", handler)
			}()
			var reader net.Conn
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if reader, err = net.Dial("tcp", address); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal(err)
				}
			}
			defer func() { _ = reader.Close() }()
			if _, err := io.WriteString(reader, "GET /api/events HTTP/1.1\r\nHost: omnigrex.example\r\nRemote-User: ann\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			// The stream began, so it is told what changes.
			if _, err := reader.Read(make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			for index := range test.changes {
				if err := repositories.Collaboration.Retire(t.Context(), fmt.Sprint(index)); err != nil {
					t.Fatal(err)
				}
			}
			test.waits()
			stop()
			if err := <-stopped; err != nil {
				t.Errorf("the listener stopped with %v, want nil", err)
			}
			if log.Len() > 0 {
				t.Errorf("the log is %q, want nothing about a stream that ended with Omnigrex", log)
			}
		})
	}
}
