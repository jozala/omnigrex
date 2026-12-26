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
	"sync"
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

// numberedWorkItems are Work Items of many numbers, each read once. The first read closes
// asked, and each waits for told.
type numberedWorkItems struct {
	repository.WorkItems
	numbers     *atomic.Int64
	asked, told chan struct{}
}

func (items numberedWorkItems) Get(_ context.Context, id string) (repository.WorkItem, error) {
	number := items.numbers.Add(1)
	if number == 1 {
		close(items.asked)
	}
	<-items.told
	return repository.WorkItem{ID: id, Number: 1_000_000_000 + number}, nil
}

// manyChanges are more changes than what a connection takes while nobody reads it.
const manyChanges = 100_000

// manyWritten notes the first write of at least a megabyte, by closing began.
type manyWritten struct {
	http.ResponseWriter
	began chan struct{}
	once  *sync.Once
}

func (response manyWritten) Unwrap() http.ResponseWriter { return response.ResponseWriter }

func (response manyWritten) Write(content []byte) (int, error) {
	if len(content) >= 1<<20 {
		response.once.Do(func() { close(response.began) })
	}
	return response.ResponseWriter.Write(content)
}

// openedStream is a stream that opensStream opened.
type openedStream struct {
	reader net.Conn
	// stop ends the listener within two seconds, or returns why it could not.
	stop func() error
	log  *bytes.Buffer
	// fills is closed once Omnigrex writes more than the connection takes, and ended once
	// it ended the stream.
	fills, ended <-chan struct{}
}

// opensStream serves the UI over repositories on a listener of its own, opens the stream
// there, and tells of a change.
func opensStream(t *testing.T, repositories repository.Repositories) openedStream {
	t.Helper()
	handler, log := handlerOf(t, repositories, nil)
	ended, fills := make(chan struct{}), make(chan struct{})
	stream := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		defer close(ended)
		handler.ServeHTTP(manyWritten{response, fills, &sync.Once{}}, request)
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
	var reader net.Conn
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if reader, err = net.Dial("tcp", address); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = reader.Close() })
	// With a larger buffer, the system may take all of manyChanges. Through a much smaller
	// one, Linux takes minutes to bring what was on its way.
	if err := reader.(*net.TCPConn).SetReadBuffer(64 << 10); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(reader, "GET /api/events HTTP/1.1\r\nHost: omnigrex.example\r\nRemote-User: ann\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	// The stream began, so it is told what changes.
	if _, err := reader.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Collaboration.Retire(t.Context(), "changed"); err != nil {
		t.Fatal(err)
	}
	stop := func() error {
		end()
		return <-stopped
	}
	return openedStream{reader: reader, stop: stop, log: log, fills: fills, ended: ended}
}

// opensFullStream opens a stream that tells of manyChanges, which its reader does not take.
func opensFullStream(t *testing.T) openedStream {
	t.Helper()
	repositories, asked, told := memory.New(), make(chan struct{}), make(chan struct{})
	repositories.WorkItems = numberedWorkItems{repositories.WorkItems, &atomic.Int64{}, asked, told}
	stream := opensStream(t, repositories)
	// While the stream reads the first change, the others gather for a single write.
	<-asked
	for index := range manyChanges {
		if err := repositories.Collaboration.Retire(t.Context(), fmt.Sprint(index)); err != nil {
			t.Fatal(err)
		}
	}
	close(told)
	return stream
}

// An open stream does not hold up the end of Omnigrex, whatever it waits for: the store,
// or a reader that takes nothing.
func TestAStreamDoesNotHoldUpTheShutdown(t *testing.T) {
	ends := func(t *testing.T, stream openedStream) {
		t.Helper()
		if err := stream.stop(); err != nil {
			t.Errorf("the listener stopped with %v, want nil", err)
		}
		if stream.log.Len() > 0 {
			t.Errorf("the log is %q, want nothing about a stream that ended with Omnigrex", stream.log)
		}
	}
	t.Run("while it reads the store", func(t *testing.T) {
		repositories, asked := memory.New(), make(chan struct{})
		repositories.WorkItems = waitingWorkItems{repositories.WorkItems, asked}
		stream := opensStream(t, repositories)
		<-asked
		ends(t, stream)
	})
	t.Run("while its reader takes nothing", func(t *testing.T) {
		stream := opensFullStream(t)
		<-stream.fills
		ends(t, stream)
	})
}

// A reader that takes nothing is disconnected, so it does not keep what it is told.
func TestAReaderThatTakesNothingIsDisconnected(t *testing.T) {
	usual := eventsTaken
	defer func() { eventsTaken = usual }()
	eventsTaken = 200 * time.Millisecond
	stream := opensFullStream(t)
	select {
	case <-stream.ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the stream goes on while its reader takes nothing, want it ended")
	}
	if err := stream.reader.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// What was on its way still arrives, and then the end.
	if _, err := io.Copy(io.Discard, stream.reader); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection stays open after its stream ended, want it closed")
	}
	if err := stream.stop(); err != nil {
		t.Error(err)
	}
}
