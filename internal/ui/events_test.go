package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/server"
)

// streams serves the event stream to a request, until what was called.
func streams(t *testing.T, repositories repository.Repositories, what func()) (body, log string) {
	t.Helper()
	handler, logged := handlerOf(t, repositories, nil)
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://omnigrex.example/api/events", nil)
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
		body, log := streams(t, repositories, func() {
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
		body, log := streams(t, repositories, func() {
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

// A HEAD request gets the headers alone, of which one tells a proxy to pass each event
// on at once. Nothing stays open for it, and nobody listens after it.
func TestTheHeadOfTheStreamEnds(t *testing.T) {
	core := coreOf(t, memory.New())
	response := httptest.NewRecorder()
	handler{coordinator: core, logger: slog.New(slog.DiscardHandler)}.events(response, httptest.NewRequestWithContext(t.Context(), http.MethodHead, "/api/events", nil))
	if response.Body.Len() != 0 || response.Header().Get("Content-Type") != "text/event-stream" || response.Header().Get("X-Accel-Buffering") != "no" {
		t.Errorf("HEAD of the stream has the headers %v and the body %q", response.Header(), response.Body)
	}
	if listeners := reflect.ValueOf(core).Elem().FieldByName("activity").Elem().FieldByName("listeners"); listeners.Len() != 0 {
		t.Errorf("%d listeners are there after the stream ended, want none", listeners.Len())
	}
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

// manyChanges are more changes than what a connection takes while nobody reads it.
const manyChanges = 100_000

// opensStream serves the UI over repositories on a listener of its own, opens the stream
// there, and tells of changes. stop ends the listener within two seconds, or returns why
// it could not. ended is closed once Omnigrex ended the stream.
func opensStream(t *testing.T, repositories repository.Repositories, changes int) (reader net.Conn, stop func() error, log *bytes.Buffer, ended <-chan struct{}) {
	t.Helper()
	handler, log := handlerOf(t, repositories, nil)
	served := make(chan struct{})
	stream := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		defer close(served)
		handler.ServeHTTP(response, request)
	})
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, end := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() {
		stopped <- server.RunHandlerForPeople(ctx, address, 2*time.Second, slog.New(slog.DiscardHandler), "ui", stream)
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if reader, err = net.Dial("tcp", address); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = reader.Close() })
	// Otherwise the system may let the buffers grow until they take manyChanges.
	if err := reader.(*net.TCPConn).SetReadBuffer(4096); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(reader, "GET /api/events HTTP/1.1\r\nHost: omnigrex.example\r\nRemote-User: ann\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	// The stream began, so it is told what changes.
	if _, err := reader.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	for index := range changes {
		if err := repositories.Collaboration.Retire(t.Context(), fmt.Sprint(index)); err != nil {
			t.Fatal(err)
		}
	}
	return reader, func() error {
		end()
		return <-stopped
	}, log, served
}

// An open stream does not hold up the end of Omnigrex, whatever it waits for: the store,
// or a reader that takes nothing.
func TestAStreamDoesNotHoldUpTheShutdown(t *testing.T) {
	ends := func(t *testing.T, stop func() error, log *bytes.Buffer) {
		t.Helper()
		if err := stop(); err != nil {
			t.Errorf("the listener stopped with %v, want nil", err)
		}
		if log.Len() > 0 {
			t.Errorf("the log is %q, want nothing about a stream that ended with Omnigrex", log)
		}
	}
	t.Run("while it reads the store", func(t *testing.T) {
		repositories, asked := memory.New(), make(chan struct{})
		repositories.WorkItems = waitingWorkItems{repositories.WorkItems, asked}
		_, stop, log, _ := opensStream(t, repositories, 1)
		<-asked
		ends(t, stop, log)
	})
	t.Run("while its reader takes nothing", func(t *testing.T) {
		repositories, reads := memory.New(), &atomic.Int64{}
		repositories.WorkItems = numberedWorkItems{repositories.WorkItems, reads}
		_, stop, log, _ := opensStream(t, repositories, manyChanges)
		// Once it writes what nobody takes, it reads nothing more either.
		for before := int64(0); reads.Load() != before || before == 0; time.Sleep(500 * time.Millisecond) {
			before = reads.Load()
		}
		ends(t, stop, log)
	})
}

// A reader that takes nothing is disconnected, so it does not keep what it is told.
func TestAReaderThatTakesNothingIsDisconnected(t *testing.T) {
	usual := eventsTaken
	defer func() { eventsTaken = usual }()
	eventsTaken = 200 * time.Millisecond
	repositories := memory.New()
	repositories.WorkItems = numberedWorkItems{repositories.WorkItems, &atomic.Int64{}}
	reader, stop, _, ended := opensStream(t, repositories, manyChanges)
	select {
	case <-ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the stream goes on while its reader takes nothing, want it ended")
	}
	if err := reader.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// What was on its way still arrives, and then the end.
	if _, err := io.Copy(io.Discard, reader); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection stays open after its stream ended, want it closed")
	}
	if err := stop(); err != nil {
		t.Error(err)
	}
}
