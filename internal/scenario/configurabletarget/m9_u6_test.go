package configurabletarget_test

// M9 slice U6 "Live activity" (M9 plan sections 2.3 and 4.1; design record UI-Q23,
// Q36, Q42, and Q45; decisions 0039 and 0111). The scenarios run on every target
// (memory, and postgres in the integration tier) and hear Omnigrex through the event
// stream of the UI's listener, as an open application does. They are written from
// the plan and the record before the implementation. ui/browser/live.spec.ts covers
// what the page makes of the stream.
//
// The reading of the record that they take:
//
//   - The stream says that a Work Item changed once the API answers the change, so an
//     application that reads again then has it.
//   - A change is whatever the overview, the inbox, or the page of the Work Item shows
//     differently afterwards.
//   - The current tool is the one that the agent called last. It keeps its name, with
//     how it ended, until the next one.
//   - "Within a few seconds" is within five.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/server"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

const eventsPath = "/api/events"

// aFewSeconds is how long an open application waits for what it has to learn.
const aFewSeconds = 5 * time.Second

// eventually reports whether held becomes true within a few seconds.
func eventually(held func() bool) bool {
	for deadline := time.Now().Add(aFewSeconds); !held(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

// runningTurn is a running Turn as the stream tells it.
type runningTurn struct {
	WorkItem string `json:"work_item"`
	Stage    string `json:"stage"`
	Tool     struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"tool"`
	StepsUsed int `json:"steps_used"`
	StepLimit int `json:"step_limit"`
}

// uses is turn with the tool name in status.
func (turn runningTurn) uses(name, status string) runningTurn {
	turn.Tool.Name, turn.Tool.Status = name, status
	return turn
}

// spent is turn with used steps of a budget of limit, or 0 for one without a limit.
func (turn runningTurn) spent(used, limit int) runningTurn {
	turn.StepsUsed, turn.StepLimit = used, limit
	return turn
}

// eventStream is the event stream as one open application hears it.
type eventStream struct {
	t *testing.T
	// changed is called with the reference of each Work Item that changed.
	changed func(reference string)

	mutex sync.Mutex
	// lines are all lines that came.
	lines []string
	// turns are the running Turns that the last event told, and told whether one did.
	turns []runningTurn
	told  bool
	ended bool
}

// serves is a server of the UI's listener, which ends with the test.
func (run *uiRun) serves() *httptest.Server {
	run.t.Helper()
	listener := httptest.NewServer(run.core.UI(proxied, nil))
	run.t.Cleanup(listener.Close)
	return listener
}

// hears opens the event stream at address as Ann, until the test ends. It stops the
// test unless Omnigrex serves it.
func (run *uiRun) hears(address string, changed func(reference string)) *eventStream {
	run.t.Helper()
	contract := apiContract(run.t)
	ctx, leave := context.WithCancel(run.t.Context())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address+eventsPath, nil)
	run.must(err)
	for name, value := range annSigned {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	run.must(err)
	if kind := response.Header.Get("Content-Type"); response.StatusCode != http.StatusOK || !strings.HasPrefix(kind, "text/event-stream") {
		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		leave()
		run.t.Fatalf("GET %s = %d %s %q, want 200 with the event stream (UI-Q36)", eventsPath, response.StatusCode, kind, body)
	}
	stream, left := &eventStream{t: run.t, changed: changed}, make(chan struct{})
	go func() {
		defer close(left)
		stream.read(contract, response.Body)
	}()
	run.t.Cleanup(func() {
		leave()
		<-left
		_ = response.Body.Close()
	})
	return stream
}

// read reads the events of body until it ends, and checks each against contract.
func (stream *eventStream) read(contract map[string]any, body io.Reader) {
	schemas := map[string]string{"work_item_changed": "WorkItemChanged", "running_turns": "RunningTurns"}
	name, data := "", ""
	for lines := bufio.NewScanner(body); lines.Scan(); {
		line := lines.Text()
		stream.mutex.Lock()
		stream.lines = append(stream.lines, line)
		stream.mutex.Unlock()
		if field, value, _ := strings.Cut(line, ":"); field == "event" {
			name = strings.TrimPrefix(value, " ")
		} else if field == "data" {
			data += strings.TrimPrefix(value, " ")
		}
		if line != "" || name == "" && data == "" {
			continue
		}
		var value any
		if err := json.Unmarshal([]byte(data), &value); schemas[name] == "" || err != nil {
			stream.t.Errorf("the stream has the event %q with the data %q, want one of the contract", name, data)
		}
		for _, problem := range violations(contract, contractObject(contract, "components", "schemas", schemas[name]), value, "the data") {
			stream.t.Errorf("the event %s breaks the contract: %s", name, problem)
		}
		stream.take(name, []byte(data))
		name, data = "", ""
	}
	stream.mutex.Lock()
	defer stream.mutex.Unlock()
	stream.ended = true
}

func (stream *eventStream) take(name string, data []byte) {
	if name == "running_turns" {
		var running struct {
			Turns []runningTurn `json:"turns"`
		}
		_ = json.Unmarshal(data, &running)
		stream.mutex.Lock()
		stream.turns, stream.told = running.Turns, true
		stream.mutex.Unlock()
		return
	}
	var change struct {
		WorkItem string `json:"work_item"`
	}
	_ = json.Unmarshal(data, &change)
	if stream.changed != nil {
		stream.changed(change.WorkItem)
	}
}

// wantTurns checks that the stream tells, within a few seconds, that want run and
// nothing else.
func (stream *eventStream) wantTurns(when string, want ...runningTurn) {
	stream.t.Helper()
	now := func() bool {
		stream.mutex.Lock()
		defer stream.mutex.Unlock()
		return stream.told && slices.Equal(stream.turns, want)
	}
	if !eventually(now) {
		stream.mutex.Lock()
		defer stream.mutex.Unlock()
		stream.t.Errorf("%s the stream tells the running Turns %+v (told: %t), want %+v (UI-Q23)", when, stream.turns, stream.told, want)
	}
}

// wantNothingOf checks that nothing which came has one of texts.
func (stream *eventStream) wantNothingOf(texts ...string) {
	stream.t.Helper()
	stream.mutex.Lock()
	defer stream.mutex.Unlock()
	for _, line := range stream.lines {
		for _, text := range texts {
			if strings.Contains(line, text) {
				stream.t.Errorf("the stream tells %q, want nothing of the conversation, of what an agent ran, or of a person (decision 0039): %s", text, line)
			}
		}
	}
}

// What the connection to an agent reports, as that to Pi does.

// toolStarts is the start of the tool name.
func toolStarts(name string) scriptedagent.Intent {
	return scriptedagent.Report(agentevent.AgentEvent{Kind: "activity", Metadata: agentevent.OperationalMetadata{Status: "running", ToolName: name, ToolCallID: "call-" + name}})
}

// toolEnds is the end of the tool name.
func toolEnds(name string, failed bool) scriptedagent.Intent {
	return scriptedagent.Report(agentevent.AgentEvent{Kind: "activity", Metadata: agentevent.OperationalMetadata{
		Status: "running", ToolCallID: "call-" + name, ToolObservation: &agentevent.ToolObservation{Layer: "native", Name: name, Error: failed},
	}})
}

// stepsUsed is that the agent used steps of a budget of limit, a number or unlimited.
func stepsUsed(t *testing.T, used uint64, limit string) scriptedagent.Intent {
	t.Helper()
	budget, err := stepbudget.Parse(limit)
	if err != nil {
		t.Fatal(err)
	}
	return scriptedagent.Report(agentevent.AgentEvent{Kind: "step_budget", Metadata: agentevent.OperationalMetadata{
		Status: "running", StepBudget: &agentevent.StepBudgetObservation{Limit: budget, Used: used, Responses: used},
	}})
}

// whileLive does what while the Turn is live.
func whileLive(what func()) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		what()
		return nil
	})
}

// running-tool-shown-live (UI-Q23, Q36; M9 plan section 2.3; decision 0039): while the
// Turn of W-1 runs, the stream tells its Stage, the tool that the agent called last
// with how it goes, and the steps against the budget, as each of them changes, and an
// application that is opened meanwhile learns the same at once. Other activity of the
// agent changes nothing of it. When the Turn ends, nothing runs any more, however it
// ends. The stream tells nothing that the agent ran or said, and needs a person as
// every request does.
func TestRunningToolShownLive(t *testing.T) {
	t.Parallel()
	const command, stuck = "rm -rf /srv/private", "The licence needs a decision."
	uiScenario(t, "running-tool-shown-live", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.wantRefused(proxied, eventsPath, nil)
		run.creates(ann, unlinkedTitle)
		address := run.serves().URL
		open := run.hears(address, nil)
		open.wantTurns("before the Turn")

		look := runningTurn{WorkItem: "W-1", Stage: "look"}
		tells := func(when string, want runningTurn) scriptedagent.Intent {
			return whileLive(func() { open.wantTurns(when, want) })
		}
		runtime, err := json.Marshal(map[string]string{"command": command})
		run.must(err)
		run.starts(ann, "W-1", "survey",
			toolStarts("bash"), tells("while bash runs", look.uses("bash", "running")),
			stepsUsed(t, 7, "40"), tells("after seven steps", look.uses("bash", "running").spent(7, 40)),
			scriptedagent.Report(agentevent.AgentEvent{Kind: "activity", Metadata: agentevent.OperationalMetadata{Status: "running", Runtime: runtime}}),
			toolEnds("bash", false), tells("after bash ended", look.uses("bash", "succeeded").spent(7, 40)),
			toolStarts("get_work_item"), toolEnds("get_work_item", true), stepsUsed(t, 8, "40"),
			tells("after a tool failed", look.uses("get_work_item", "failed").spent(8, 40)),
			whileLive(func() {
				run.hears(address, nil).wantTurns("to an application that is opened during the Turn", look.uses("get_work_item", "failed").spent(8, 40))
			}),
			scriptedagent.Finish("blocked", stuck))
		open.wantTurns("after the Turn")

		run.resumes("resume-1", stepsUsed(t, 3, "unlimited"), tells("without a limit of steps", look.spent(3, 0)), toolStarts("read"), scriptedagent.Crash())
		open.wantTurns("after the agent crashed")
		open.wantNothingOf(command, stuck, unlinkedTitle, ann.Name, ann.ExternalID, "a.nowak")
	})
}

// openApplication is an application that a person has open: it shows what the API
// answered, and reads that again only when the stream says that something changed.
type openApplication struct {
	*eventStream
	run     *uiRun
	address string

	mutex sync.Mutex
	// shown is what it shows, by the path that it read.
	shown map[string]string
	// changes counts the changes that the stream told, by the reference.
	changes map[string]int
	// before is what the API answered at the last wantCurrent.
	before map[string]string
}

// opens opens the application, on the page of W-1, beside the overview and the inbox.
func (run *uiRun) opens() *openApplication {
	run.t.Helper()
	return run.opensOn("W-1")
}

// opensOn is opens on the page of the Work Item opened.
func (run *uiRun) opensOn(opened string) *openApplication {
	run.t.Helper()
	application := &openApplication{run: run, address: run.serves().URL, shown: map[string]string{}, changes: map[string]int{}}
	application.eventStream = run.hears(application.address, func(reference string) {
		paths := []string{workItemsPath, inboxPath}
		if reference == opened {
			paths = append(paths, workItemsPath+"/"+opened)
		}
		answers := application.answers(paths...)
		application.mutex.Lock()
		defer application.mutex.Unlock()
		maps.Copy(application.shown, answers)
		application.changes[reference]++
	})
	application.before = application.answers(workItemsPath, inboxPath, workItemsPath+"/"+opened)
	application.mutex.Lock()
	defer application.mutex.Unlock()
	maps.Copy(application.shown, application.before)
	return application
}

// answers are the answers of the API to paths.
func (application *openApplication) answers(paths ...string) map[string]string {
	answers := map[string]string{}
	for _, path := range paths {
		request, err := http.NewRequest(http.MethodGet, application.address+path, nil)
		if err != nil {
			application.run.t.Error(err)
			return nil
		}
		for name, value := range annSigned {
			request.Header.Set(name, value)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			application.run.t.Errorf("GET %s: %v", path, err)
			return nil
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			application.run.t.Errorf("GET %s: %v", path, err)
		}
		answers[path] = string(body)
	}
	return answers
}

// wantCurrent checks that, a few seconds after what happened, the application shows
// what the API answers now. It stops the test unless what happened changed that.
func (application *openApplication) wantCurrent(what string) {
	application.run.t.Helper()
	now := application.answers(slices.Collect(maps.Keys(application.before))...)
	if maps.Equal(now, application.before) {
		application.run.t.Fatalf("%s changed nothing that the API answers", what)
	}
	application.before = now
	current := func() bool {
		application.mutex.Lock()
		defer application.mutex.Unlock()
		return maps.Equal(application.shown, now)
	}
	if eventually(current) {
		return
	}
	application.mutex.Lock()
	defer application.mutex.Unlock()
	for path, answer := range now {
		if application.shown[path] != answer {
			application.run.t.Errorf("after %s the open application still shows of GET %s\n%s\nwant (M9 plan section 2.3)\n%s", what, path, application.shown[path], answer)
		}
	}
	maps.Copy(application.shown, now)
}

// state-change-updates-open-page (UI-Q23, Q36; M9 plan section 2.3): an application
// that reads its data again only when the stream says so shows each change of W-1 a few
// seconds later: that somebody started it on the Code Host, a Stage that starts and
// that ends, a question, an answer and an action of somebody else, a Human Handoff, a
// message written in either place, and new texts. The stream names no Work Item that
// did not change, and tells nothing of what changed.
func TestStateChangeUpdatesOpenPage(t *testing.T) {
	t.Parallel()
	const comment, elsewhere, title, stuck = "Greet them warmly.", "I would like this, too.", "Greet the readers", "The licence needs a decision."
	uiScenario(t, "state-change-updates-open-page", inboxFiles(), func(t *testing.T, run *uiRun) {
		number := run.openIssueAfter(run.GitHub(), 0, unlinkedTitle, "Please.")
		open := run.opens()
		starting := whileLive(func() { open.wantCurrent("the start of a Stage") })
		run.Script(baseline.Developer, starting, askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		run.bind(run.GitHub(), number, bindingLabelOf("survey"))
		open.wantCurrent("a question of the agent")
		other := run.creates(ann, "An idea")
		if other != "W-2" {
			t.Fatalf("the second Work Item is %s, want W-2", other)
		}

		run.accepts(written(carl, toAnswer, "answer-1", answersText("a.txt")), carl)
		open.wantCurrent("the answer of somebody else")
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read it."), scriptedagent.Finish("blocked", stuck))
		run.Step()
		open.wantCurrent("a Human Handoff")
		run.accepts(written(ann, toComment, uuid.NewString(), map[string]string{"text": comment}), ann)
		open.wantCurrent("a message")
		run.commented(run.bob, number, elsewhere)
		run.Step()
		open.wantCurrent("a message on the Code Host")
		run.must(run.core.EditTexts(t.Context(), carl, "W-1", title, "All of them."))
		open.wantCurrent("new texts")
		run.Script(baseline.Developer, scriptedagent.Finish("noted", "Looked at it."))
		run.accepts(run.action(carl, "resume"), carl)
		open.wantCurrent("an action of somebody else")
		run.Step()
		open.wantCurrent("the end of a Stage")
		run.accepts(run.action(carl, "close"), carl)
		open.wantCurrent("closing it")

		open.mutex.Lock()
		if told := open.changes[other]; told > 1 {
			t.Errorf("the stream told %d changes of %s, which changed only when it was created", told, other)
		}
		open.mutex.Unlock()
		open.wantNothingOf(comment, elsewhere, title, unlinkedTitle, stuck, "a.txt", ann.Name, ann.ExternalID, "a.nowak", carl.Name, carl.ExternalID, emailOf(carl), run.bob.Login)
	})
}

// state-change-updates-open-page, for what happens to the Change Proposal: the outcome
// of its checks, and that somebody closed it on the Code Host, which takes the Work
// Item out of the inbox without any work on it.
func TestChangesOfTheChangeProposalUpdateOpenPage(t *testing.T) {
	t.Parallel()
	uiScenario(t, "state-change-updates-open-page of the Change Proposal", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, "a map"), "checked", publishesFarewell()...)
		run.starts(ann, run.creates(ann, "a farewell"), "proposal", publishesFarewell()...)
		pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
		if len(pulls) != 2 {
			t.Fatalf("there are %d Change Proposals, want two", len(pulls))
		}
		open := run.opens()
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "In which language?"))
		run.decideCI(pulls[0], "success")
		open.wantCurrent("the outcome of the checks")
		run.ClosePullRequest(run.bob, pulls[1].Number)
		run.Step()
		open.wantCurrent("closing the Change Proposal")
	})
}

// The stream lasts as long as somebody hears it, also when nothing happens, and it
// tells then that it is there, so that no proxy cuts it (M9 plan section 2.3). The
// limits of the listener on a request must not end the stream.
// Omnigrex ends it when it stops, and stops without waiting for its reader.
func TestTheStreamLastsUntilOmnigrexStops(t *testing.T) {
	t.Parallel()
	// silence is longer than the 15 seconds after which the contract promises a line,
	// and than the 15 seconds that the listener has to read a request.
	const silence = 18 * time.Second
	uiScenario(t, "the-stream-lasts-until-omnigrex-stops", inboxFiles(), func(t *testing.T, run *uiRun) {
		free, err := net.Listen("tcp", "127.0.0.1:0")
		run.must(err)
		address := free.Addr().String()
		run.must(free.Close())
		ctx, stop := context.WithCancel(t.Context())
		stopped := make(chan error, 1)
		go func() {
			stopped <- server.RunHandlerForPeople(ctx, address, 30*time.Second, slog.New(slog.DiscardHandler), "ui", run.core.UI(proxied, nil))
		}()
		t.Cleanup(stop)
		if !eventually(func() bool {
			connection, err := net.Dial("tcp", address)
			if err == nil {
				_ = connection.Close()
			}
			return err == nil
		}) {
			t.Fatalf("nothing listens at %s", address)
		}

		open := run.hears("http://"+address, nil)
		open.wantTurns("at first")
		open.mutex.Lock()
		before := len(open.lines)
		open.mutex.Unlock()
		time.Sleep(silence)
		open.mutex.Lock()
		if open.ended || len(open.lines) == before {
			t.Errorf("after %s without an event the stream ended: %t, and %d lines came, want it open and at least one", silence, open.ended, len(open.lines)-before)
		}
		open.mutex.Unlock()

		stop()
		select {
		case err := <-stopped:
			if err != nil {
				t.Errorf("the listener stopped with %v, want nil", err)
			}
		case <-time.After(aFewSeconds):
			t.Errorf("the listener still waits %s after Omnigrex was stopped, want the open stream not to hold it up", aFewSeconds)
		}
		if !eventually(func() bool {
			open.mutex.Lock()
			defer open.mutex.Unlock()
			return open.ended
		}) {
			t.Error("the stream did not end when Omnigrex stopped")
		}
	})
}

// stuckReader is the connection of a reader who takes nothing until released.
type stuckReader struct {
	header   http.Header
	stuck    chan struct{}
	released chan struct{}

	once   sync.Once
	mutex  sync.Mutex
	status int
	took   bytes.Buffer
}

func (reader *stuckReader) Header() http.Header { return reader.header }

func (reader *stuckReader) WriteHeader(status int) {
	reader.mutex.Lock()
	defer reader.mutex.Unlock()
	if reader.status == 0 {
		reader.status = status
	}
}

func (reader *stuckReader) Write(content []byte) (int, error) {
	reader.WriteHeader(http.StatusOK)
	reader.once.Do(func() { close(reader.stuck) })
	<-reader.released
	reader.mutex.Lock()
	defer reader.mutex.Unlock()
	return reader.took.Write(content)
}

func (*stuckReader) Flush()                           {}
func (*stuckReader) SetReadDeadline(time.Time) error  { return nil }
func (*stuckReader) SetWriteDeadline(time.Time) error { return nil }

// A reader who takes nothing holds up neither the agent nor Omnigrex, and Omnigrex does
// not remember all that it missed: it leaves the reader, or tells it at most what is
// true now. The agent's 5000 tool calls are far more than any reader may be behind.
func TestASlowReaderHoldsNothingUp(t *testing.T) {
	t.Parallel()
	const calls, behind = 5000, 500
	uiScenario(t, "a-slow-reader-holds-nothing-up", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.creates(ann, unlinkedTitle)
		ctx, leave := context.WithCancel(t.Context())
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://omnigrex.example"+eventsPath, nil)
		for name, value := range annSigned {
			request.Header.Set(name, value)
		}
		reader, left := &stuckReader{header: http.Header{}, stuck: make(chan struct{}), released: make(chan struct{})}, make(chan struct{})
		release := sync.OnceFunc(func() { close(reader.released) })
		go func() {
			defer close(left)
			run.core.UI(proxied, nil).ServeHTTP(reader, request)
		}()
		t.Cleanup(func() {
			leave()
			release()
			<-left
		})
		if !eventually(func() bool {
			select {
			case <-reader.stuck:
				return true
			default:
				return false
			}
		}) {
			t.Fatal("the stream begins with nothing, want the running Turns")
		}
		reader.mutex.Lock()
		status := reader.status
		reader.mutex.Unlock()
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200 with the event stream (UI-Q36)", eventsPath, status)
		}

		var many []agentevent.AgentEvent
		for call := range calls {
			many = append(many, toolStarts([]string{"bash", "read"}[call%2]).Events...)
		}
		var began time.Time
		late := time.AfterFunc(aFewSeconds, release)
		run.starts(ann, "W-1", "survey",
			whileLive(func() { began = time.Now() }), scriptedagent.Report(many...),
			whileLive(func() {
				if took := time.Since(began); !late.Stop() || took > aFewSeconds {
					t.Errorf("the agent waited %s for a reader who takes nothing, want it not held up", took)
				}
			}), scriptedagent.Finish("noted", "Looked at it."))

		release()
		time.Sleep(time.Second)
		reader.mutex.Lock()
		told := strings.Count(reader.took.String(), "running_turns")
		reader.mutex.Unlock()
		if told > behind {
			t.Errorf("Omnigrex remembered %d events for a reader who took none, want at most %d", told, behind)
		}
		leave()
		if !eventually(func() bool {
			select {
			case <-left:
				return true
			default:
				return false
			}
		}) {
			t.Error("Omnigrex still serves a reader who left")
		}
	})
}

// Each open application hears the same: two that are open at once both show the message
// that somebody else wrote.
func TestEveryOpenApplicationHearsAChange(t *testing.T) {
	t.Parallel()
	uiScenario(t, "every-open-application-hears-a-change", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.creates(ann, unlinkedTitle)
		open := []*openApplication{run.opens(), run.opens()}
		run.accepts(written(configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "Dora", ExternalID: "dora"}, toComment, "comment-1", map[string]string{"text": "Please go on."}),
			configurabletarget.Person{Name: "Dora"})
		for index, application := range open {
			application.wantCurrent(fmt.Sprintf("a message, for the application %d,", index+1))
		}
	})
}
