// Package scriptedagent is the scripted agent of the phase-two scenario
// driver. It is test support and never imported by production code.
//
// Scenarios script what an agent does in one Turn with the portable intent
// vocabulary (Comment, OpenChangeProposal, PublishChanges, Ask,
// AssessInput, AssessInputUncertain, Declare), the Hook intent that acts while the Turn is live, and one
// terminal intent (Finish, Hang, Crash, WorkerLost). A target binds the
// vocabulary to MCP tool calls of its own coordinator (Binding), given the
// Turn's Agent Profile and prompt. The Runtime replaces Pi as the Runtime
// Process backend below the real Launcher: when a Turn is
// prompted, its connection takes the next script queued for the Turn's Agent
// Profile, issues each bound tool call through the real MCP gateway with the
// Turn's own registered credential, records each call's outcome, and ends the
// prompt as the terminal intent says.
package scriptedagent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
)

// Kind is the kind of one intent.
type Kind string

const (
	KindComment            Kind = "comment"
	KindOpenChangeProposal Kind = "open_change_proposal"
	KindPublishChanges     Kind = "publish_changes"
	KindAsk                Kind = "ask"
	KindAssessInput        Kind = "assess_input"
	KindDeclare            Kind = "declare"
	KindHook               Kind = "hook"
	KindFinish             Kind = "finish"
	KindHang               Kind = "hang"
	KindCrash              Kind = "crash"
	KindWorkerLost         Kind = "worker_lost"
	KindExhaustStepBudget  Kind = "exhaust_step_budget"
	KindReview             Kind = "review"
	KindRetry              Kind = "retry"
	KindOutlastStop        Kind = "outlast_stop"
	KindInvoke             Kind = "invoke"
	KindRead               Kind = "read"
	KindReport             Kind = "report"
	KindModelCall          Kind = "model_call"
)

// Intent is one portable step of a scripted Turn. Action is the action of
// a Hook, Steps the step budget an ExhaustStepBudget ending used up,
// Question the question identity of an Ask, and Disposition the disposition
// of an assessment, "" for the default "changed". Output is the long Stage
// output a Finish declares with its outcome, "" for none (M6-Q5), and
// Compose, when set, returns the Finish's outcome, summary, and output when
// it runs, for a declaration built from what the Turn read. Tool and
// Arguments are the tool call of an Invoke, Events what a Report reports, and
// Usage what a ModelCall used.
type Intent struct {
	Kind                          Kind
	Body, Title, Outcome, Summary string
	Question, Disposition         string
	Output                        string
	Compose                       func() (outcome, summary, output string)
	Action                        func(context.Context) error
	Steps                         uint32
	Tool                          string
	Arguments                     map[string]any
	Events                        []agentevent.AgentEvent
	Usage                         agentevent.ModelUsage
}

// Report reports events of the live Turn to the execution platform, as the
// connection to a real agent does. The Runtime adds whose they are.
func Report(events ...agentevent.AgentEvent) Intent { return Intent{Kind: KindReport, Events: events} }

// Comment comments body on the Turn's Work Item.
func Comment(body string) Intent { return Intent{Kind: KindComment, Body: body} }

// OpenChangeProposal opens a Change Proposal with title and body.
func OpenChangeProposal(title, body string) Intent {
	return Intent{Kind: KindOpenChangeProposal, Title: title, Body: body}
}

// PublishChanges publishes the Turn's workspace changes to its Change
// Proposal branch again, with message.
func PublishChanges(message string) Intent { return Intent{Kind: KindPublishChanges, Body: message} }

// Ask asks body as the one question, identified by question, of a
// clarification round and goes on with the intents after it, without
// declaring any outcome: the Turn may wait for the answer later (Declare or
// Finish of an outcome of kind needs_human_input) or go on without waiting.
func Ask(question, body string) Intent { return Intent{Kind: KindAsk, Question: question, Body: body} }

// AskNothing calls the clarification request with no question: it asks
// nothing and goes on with the intents after it.
func AskNothing() Intent { return Intent{Kind: KindAsk} }

// AssessInput assesses every human input delivered to the Turn with
// explanation and resolves the clarification questions those inputs answer.
// The target's binding learns the inputs from the Turn's prompt.
func AssessInput(explanation string) Intent { return Intent{Kind: KindAssessInput, Body: explanation} }

// AssessInputUncertain assesses every human input delivered to the Turn as
// uncertain with explanation (decision 0062: material uncertainty), and
// resolves no clarification question.
func AssessInputUncertain(explanation string) Intent {
	return Intent{Kind: KindAssessInput, Body: explanation, Disposition: "uncertain"}
}

// AssessInputUnresolved assesses every human input delivered to the Turn
// as changed with explanation, like AssessInput, but resolves no
// clarification question: the rounds the inputs answer stay unresolved.
func AssessInputUnresolved(explanation string) Intent {
	return Intent{Kind: KindAssessInput, Body: explanation, Disposition: DispositionChangedUnresolved}
}

// DispositionChangedUnresolved is the disposition of AssessInputUnresolved.
const DispositionChangedUnresolved = "changed-unresolved"

// Declare declares outcome with summary in the middle of the Turn, which
// goes on with the intents after it whatever the declaration's result, such
// as a declaration the coordinator refuses before the Turn establishes the
// evidence it needs. Unlike Finish, it does not end the prompt.
func Declare(outcome, summary string) Intent {
	return Intent{Kind: KindDeclare, Outcome: outcome, Summary: summary}
}

// Review submits the native review of the portable verdict outcome, such
// as approved, with body, and goes on with the intents after it without
// declaring the outcome.
func Review(outcome, body string) Intent {
	return Intent{Kind: KindReview, Outcome: outcome, Body: body}
}

// Retry sends the Turn's previous tool call again, with the same arguments
// and operation identity, as an agent does after it lost the response.
func Retry() Intent { return Intent{Kind: KindRetry} }

// Invoke calls tool with arguments and goes on with the intents after it
// whatever the call's result. The target's binding adds a fresh operation
// identity unless arguments name one, so a scenario can replay a call
// under the same operation with the same or with changed arguments.
func Invoke(tool string, arguments map[string]any) Intent {
	return Intent{Kind: KindInvoke, Tool: tool, Arguments: maps.Clone(arguments)}
}

// Read invokes a read tool without a mutation operation identity. Without
// arguments, nil, the call names none.
func Read(tool string, arguments map[string]any) Intent {
	if arguments == nil {
		arguments = map[string]any{}
	}
	return Intent{Kind: KindRead, Tool: tool, Arguments: maps.Clone(arguments)}
}

// ModelCall is a finished model call that used usage: the agent runtime
// observes it live, as the Pi adapter does, and the Turn goes on with the
// intents after it. It binds to no tool call. The same usage twice is a call
// that is observed again.
func ModelCall(usage agentevent.ModelUsage) Intent { return Intent{Kind: KindModelCall, Usage: usage} }

// Hook runs action while the Turn is live, between the intents around it,
// such as a human closing the Issue in the middle of a Turn. It binds to no
// tool call: the scripted agent runs action itself. A failing action fails
// the prompt as a script failure, and the intents after it do not run.
func Hook(action func(context.Context) error) Intent { return Intent{Kind: KindHook, Action: action} }

// OutlastStop, as the first intent of a script, is a Turn whose stop has
// not landed yet: the platform's cancellation of its Turn (Cancel and
// RuntimeConfig.Cancelled) does not reach its prompt, which goes on with
// every intent after it, as a real Turn goes on until its worker observes
// the stop. Without it, a script honours the cancellation before its next
// intent. Only a scenario that proves the coordinator refuses the
// mutations of a Turn whose activation already ended uses it; a stop of
// the Runtime Process itself (Runtime.EnsureKeyStopped, StopLiveTurn)
// still ends the prompt.
func OutlastStop() Intent { return Intent{Kind: KindOutlastStop} }

// Finish completes the prompt; the Turn's result is its response.
func Finish(outcome, summary string) Intent {
	return Intent{Kind: KindFinish, Outcome: outcome, Summary: summary}
}

// FinishWithOutput is Finish whose declaration also carries output, the
// long Stage output of complete_stage (M6-Q5).
func FinishWithOutput(outcome, summary, output string) Intent {
	return Intent{Kind: KindFinish, Outcome: outcome, Summary: summary, Output: output}
}

// FinishComposed is FinishWithOutput whose outcome, summary, and output
// compose returns when the Finish runs, such as a relay of what an earlier
// read of the Turn returned.
func FinishComposed(compose func() (outcome, summary, output string)) Intent {
	return Intent{Kind: KindFinish, Compose: compose}
}

// Hang is an agent that never answers. The prompt ends at once with ErrHung,
// which wraps context.DeadlineExceeded as the worker's Turn deadline does,
// so the real ExecutionWorker takes its deadline path and publishes a result
// classified as a deadline, without any wall clock.
func Hang() Intent { return Intent{Kind: KindHang} }

// Crash is a Runtime Process whose transport fails. The prompt ends with
// ErrCrashed, which wraps agent.ErrTransport, and the worker publishes a
// failure result.
func Crash() Intent { return Intent{Kind: KindCrash} }

// WorkerLost is a worker that loses the Turn's execution. The prompt ends
// with ErrWorkerLost, which wraps execution.ErrAuthorityLost, so the worker
// abandons the execution as one whose lease it lost: it cleans up the
// Runtime Process but neither publishes a result nor hands the Turn to
// recovery. Only recovery after the lease expires ends the Turn.
func WorkerLost() Intent { return Intent{Kind: KindWorkerLost} }

// ExhaustStepBudget is an agent that used up its step budget of steps
// model iterations before it declared an outcome: the prompt completes, as
// Pi's does when its budget extension forces the final summary-only
// response, and reports the step budget observation of a budget that was
// exhausted and stopped the Turn (Used and Responses equal to the limit,
// Summary and Stopped set). The scenario sets the Agent Profile's max_steps
// to the same steps, so the observation is the Turn's own.
func ExhaustStepBudget(steps uint32) Intent { return Intent{Kind: KindExhaustStepBudget, Steps: steps} }

// The prompt errors of the scripted endings other than Finish.
var (
	ErrHung       = fmt.Errorf("scriptedagent: the agent never answered: %w", context.DeadlineExceeded)
	ErrCrashed    = fmt.Errorf("scriptedagent: the Runtime Process crashed: %w", agent.ErrTransport)
	ErrWorkerLost = fmt.Errorf("scriptedagent: the worker lost the execution: %w", execution.ErrAuthorityLost)
	// ErrStopped ends the prompt of a live Turn whose Runtime Process was
	// stopped or removed: by the target, through Runtime.EnsureKeyStopped or
	// Runtime.EnsureKeyAbsent, or from outside, through StopLiveTurn. Like
	// Pi, whose transport closes with its process, the agent performs none of
	// its remaining intents. It wraps agent.ErrTransport and is no script
	// failure, but neither is it a scripted ending on its own: only the
	// target knows whether it caused the stop (see Runtime.StoppedByTarget).
	ErrStopped = fmt.Errorf("scriptedagent: the Runtime Process was stopped: %w", agent.ErrTransport)
	// ErrCancelled ends a live prompt whose Turn the platform cancelled
	// (RuntimeConfig.Cancelled) or whose context was cancelled, as a real
	// backend aborts it: it performs none of its remaining intents. It is
	// a scripted ending (OnlyScriptedEnding).
	ErrCancelled = fmt.Errorf("scriptedagent: the prompt was cancelled: %w", context.Canceled)
)

// endings maps each terminal intent but Finish to its prompt error.
var endings = map[Kind]error{KindHang: ErrHung, KindCrash: ErrCrashed, KindWorkerLost: ErrWorkerLost}

// OnlyScriptedEnding reports whether err, an execution worker's error, is a
// scripted ending and nothing else. The worker joins every further failure,
// such as a failed Runtime Process cleanup, into its error, and a joined
// error renders one line per error, so the ending alone is an error that is
// the ending, renders as one line, and ends with the ending's own message.
func OnlyScriptedEnding(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	for _, ending := range append(slices.Collect(maps.Values(endings)), ErrCancelled) {
		if errors.Is(err, ending) && !strings.Contains(message, "\n") && strings.HasSuffix(message, ending.Error()) {
			return true
		}
	}
	return false
}

// ToolCall is one MCP tool call that an intent binds to.
type ToolCall struct {
	Name      string
	Arguments map[string]any
}

// Turn is the scripted Turn a Binding binds for: its Agent Profile and the
// exact prompt it was given. A real agent learns the identities it must
// name, such as the human inputs delivered to it, from its prompt; so does a
// binding. Runtime is the Runtime Profile contract that the Turn's Runtime
// Process was built from, which records the image, the platform, and the
// repository environment requirements the Turn ran on (decision 0012), or
// nil when no Runtime Process was built for it. Instructions are the composed
// instructions of the Turn's Agent Session: the built-in guidance, the Stage's
// instructions, and those of the Agent Profile.
type Turn struct {
	Profile      string
	Prompt       string
	Instructions string
	Runtime      *runtimeprofile.Contract
}

// Binding binds one intent of turn to the tool calls of a target's
// coordinator. An intent may bind to no call.
type Binding func(turn Turn, intent Intent) ([]ToolCall, error)

// Status is the gateway's answer to one tool call.
type Status string

const (
	// Succeeded is a tool result.
	Succeeded Status = "succeeded"
	// ToolError is a tool result that reports a tool failure.
	ToolError Status = "tool_error"
	// Rejected is a call the gateway refused with a JSON-RPC error, such as
	// a tool outside the Turn's grant.
	Rejected Status = "rejected"
	// Unanswered is a call that got no MCP answer: the transport or the
	// endpoint's authentication failed, such as an HTTP 401 for a revoked
	// credential.
	Unanswered Status = "unanswered"
)

// Call is one tool call the agent issued and the gateway's answer.
type Call struct {
	Profile, Tool string
	Status        Status
}

// Agent holds the queued scripts and records every call. Its methods are
// safe for concurrent use.
type Agent struct {
	mutex          sync.Mutex
	scripts        map[string][][]Intent
	calls          []Call
	turns          []Turn
	checkouts      []string
	results        []string
	failures       []error
	cleanupFailure error
	// stopsFail and stopFailures are the state of FailRuntimeStops
	// (stopfaults.go).
	stopsFail    bool
	stopFailures int
	// launches counts the workspace preparations of Runtime Process
	// launches (Launches).
	launches int
	// onLaunch is what the next launch runs first (OnNextLaunch).
	onLaunch func()
	// refreshes are the default-branch commits that refreshes installed
	// (snapshots.go).
	refreshes []string
}

// New returns an agent without scripts.
func New() *Agent { return &Agent{scripts: map[string][][]Intent{}} }

// Queue appends the script of one Turn of profile. A script is a sequence of
// known intents that ends with its only terminal intent.
func (agent *Agent) Queue(profile string, intents []Intent) error {
	if profile == "" || len(intents) == 0 {
		return errors.New("scriptedagent: a script needs a profile and intents")
	}
	for index, intent := range intents {
		terminal := false
		switch intent.Kind {
		case KindComment, KindOpenChangeProposal, KindPublishChanges, KindAsk, KindAssessInput, KindDeclare, KindReview, KindRetry, KindReport:
		case KindInvoke, KindRead:
			if intent.Tool == "" {
				return errors.New("scriptedagent: an invoke needs a tool")
			}
		case KindModelCall:
			if intent.Usage.Call == "" || intent.Usage.Model == "" {
				return errors.New("scriptedagent: a model call needs its identity and a model")
			}
		case KindOutlastStop:
			if index != 0 {
				return errors.New("scriptedagent: OutlastStop is a script's first intent")
			}
		case KindHook:
			if intent.Action == nil {
				return errors.New("scriptedagent: a hook needs an action")
			}
		case KindFinish, KindHang, KindCrash, KindWorkerLost:
			terminal = true
		case KindExhaustStepBudget:
			if intent.Steps == 0 {
				return errors.New("scriptedagent: an exhausted step budget has at least one step")
			}
			terminal = true
		default:
			return fmt.Errorf("scriptedagent: unknown intent kind %q", intent.Kind)
		}
		if last := index == len(intents)-1; terminal != last {
			return errors.New("scriptedagent: a script ends with its only terminal intent")
		}
	}
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.scripts[profile] = append(agent.scripts[profile], slices.Clone(intents))
	return nil
}

// Calls returns every call the agent issued, in order.
func (agent *Agent) Calls() []Call {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return slices.Clone(agent.calls)
}

// Turns returns every Turn the agent was prompted for, with its exact
// prompt, in order.
func (agent *Agent) Turns() []Turn {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return slices.Clone(agent.turns)
}

// Launches returns how many Runtime Process launches began, on every
// runtime of the agent: each prepares the Turn's workspace first, before it
// builds the process and renders the prompt.
func (agent *Agent) Launches() int {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return agent.launches
}

// OnNextLaunch runs action once, when the next Runtime Process launch begins:
// the platform claimed the Turn, and nothing prepared its prompt yet, let alone
// prompted the agent. In production minutes can pass from there to the first
// thing that the agent does. The launch waits for action.
func (agent *Agent) OnNextLaunch(action func()) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.onLaunch = action
}

// launch counts a Runtime Process launch and runs what waits for one.
func (agent *Agent) launch() {
	agent.mutex.Lock()
	agent.launches++
	action := agent.onLaunch
	agent.onLaunch = nil
	agent.mutex.Unlock()
	if action != nil {
		action()
	}
}

// Checkouts returns the revision that the workspace of every Turn of Turns
// checked out, in the same order.
func (agent *Agent) Checkouts() []string {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return slices.Clone(agent.checkouts)
}

func (agent *Agent) recordTurn(turn Turn, checkout string) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.turns = append(agent.turns, turn)
	agent.checkouts = append(agent.checkouts, checkout)
}

// Results returns the text of the gateway's answer to every call, in the
// order of Calls: the text content of a tool result, or the message of a
// JSON-RPC error, "" for an unanswered call.
func (agent *Agent) Results() []string {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return slices.Clone(agent.results)
}

// Err reports every prompt the agent could not perform as scripted, such as
// a Turn without a queued script or an intent its target cannot bind.
func (agent *Agent) Err() error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return errors.Join(agent.failures...)
}

// FailCleanup makes stopping and removing the next launched Runtime Process
// fail with err.
func (agent *Agent) FailCleanup(err error) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.cleanupFailure = err
}

// takeCleanupFailure hands the pending cleanup failure to a launched process.
func (agent *Agent) takeCleanupFailure() error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	failure := agent.cleanupFailure
	agent.cleanupFailure = nil
	return failure
}

// next takes the next script queued for profile.
func (agent *Agent) next(profile string) ([]Intent, bool) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	queued := agent.scripts[profile]
	if len(queued) == 0 {
		return nil, false
	}
	agent.scripts[profile] = queued[1:]
	return queued[0], true
}

func (agent *Agent) record(call Call, result string) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.calls = append(agent.calls, call)
	agent.results = append(agent.results, result)
}

// fail records and returns a failure to perform a prompt as scripted.
func (agent *Agent) fail(err error) error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.failures = append(agent.failures, err)
	return err
}
