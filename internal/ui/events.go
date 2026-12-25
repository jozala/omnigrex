package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/server"
)

const (
	// eventsQuiet is after how long without an event a comment line comes, within
	// the 15 seconds that the contract promises.
	eventsQuiet = 14 * time.Second
	// eventsMerged is how long what happens is gathered into one write.
	eventsMerged = 100 * time.Millisecond
	// eventsTaken is how long a reader may take to accept one write.
	eventsTaken = 10 * time.Second
)

// events answers streamEvents, in the goroutine of the request alone, until the
// reader leaves or is too slow, or the listener stops. A failure ends it, too: the
// application then connects again and reads everything anew.
func (handler handler) events(response http.ResponseWriter, request *http.Request) {
	ctx, end := server.UntilStopping(request.Context())
	defer end()
	request = request.WithContext(ctx)
	listener := handler.coordinator.Listen()
	defer listener.Leave()
	controller := http.NewResponseController(response)
	// The listener gives a request a time to be read, after which it would end this
	// one, although that was read.
	_ = controller.SetReadDeadline(time.Time{})
	header := response.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("X-Accel-Buffering", "no")
	// The deadline of the last write stays on the connection, so nothing follows on it.
	header.Set("Connection", "close")
	if request.Method == http.MethodHead {
		return
	}
	write := func(content []byte) bool {
		_ = controller.SetWriteDeadline(time.Now().Add(eventsTaken))
		if ctx.Err() != nil {
			return false
		}
		_, err := response.Write(content)
		return err == nil && controller.Flush() == nil
	}
	// A write that waits for the reader ends, too.
	defer context.AfterFunc(ctx, func() { _ = controller.SetWriteDeadline(time.Now()) })()

	quiet := time.NewTimer(eventsQuiet)
	defer quiet.Stop()
	var told []byte
	for {
		changed, running, err := listener.Take(ctx)
		if err != nil {
			handler.logFailed(request, "tell a UI application what changed", err)
			return
		}
		var news bytes.Buffer
		if turns := eventOf("running_turns", runningTurnsOf(running)); !bytes.Equal(turns, told) {
			told = turns
			news.Write(turns)
		}
		for _, reference := range changed {
			news.Write(eventOf("work_item_changed", workItemChanged{WorkItem: reference}))
		}
		if news.Len() > 0 {
			if !write(news.Bytes()) {
				return
			}
			quiet.Reset(eventsQuiet)
		}
		for waiting := true; waiting; {
			select {
			case <-ctx.Done():
				return
			case <-quiet.C:
				if !write([]byte(":\n\n")) {
					return
				}
				quiet.Reset(eventsQuiet)
			case <-listener.News():
				waiting = false
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(eventsMerged):
		}
	}
}

// eventOf is the event name with data, which is one line of JSON.
func eventOf(name string, data any) []byte {
	// The types below always encode.
	encoded, _ := json.Marshal(data)
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", name, encoded)
}

type workItemChanged struct {
	WorkItem string `json:"work_item"`
}

type runningTurns struct {
	Turns []runningTurn `json:"turns"`
}

type runningTurn struct {
	WorkItem  string       `json:"work_item"`
	Stage     string       `json:"stage"`
	Tool      *runningTool `json:"tool,omitempty"`
	StepsUsed *uint64      `json:"steps_used,omitempty"`
	StepLimit *uint64      `json:"step_limit,omitempty"`
}

type runningTool struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

func runningTurnsOf(running []coordinator.RunningTurn) runningTurns {
	turns := runningTurns{Turns: make([]runningTurn, 0, len(running))}
	for _, turn := range running {
		told := runningTurn{WorkItem: turn.WorkItem, Stage: turn.Stage, StepsUsed: turn.StepsUsed, StepLimit: turn.StepLimit}
		if turn.Tool != "" {
			told.Tool = &runningTool{Name: turn.Tool, Status: string(turn.ToolStatus)}
		}
		turns.Turns = append(turns.Turns, told)
	}
	return turns
}
