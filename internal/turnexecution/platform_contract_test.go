package turnexecution_test

// Phase-one plan sections 6.1-6.5, 7, 8, WP5 exit, slice S10, and 11.2: a
// small non-legacy coordinator drives the real execution platform (the
// ExecutionWorker and Launcher of internal/turnexecution), real Session
// coordination (internal/runtime/session, constructed by the platform), and
// the real generic gateway (internal/mcp) with a trivial test capability that
// includes a mutation, over neutral memory ports. It constructs no Workflow
// Definition, raw application Profile, Role, or GitHub identity. These tests
// prove core/contract neutrality, not a provider-neutral PostgreSQL owner
// schema, and not database isolation or durability.
//
// Assumed API, named from the plan and written before it exists:
//
// internal/turnexecution (section 6.3, "Submission must be durable and
// idempotent"; sections 6.4 and 7 for the result protocol):
//
//	type ResultRoute string
//	type TurnRequest struct {
//		ID           string          // stable request identity, chosen by the coordinator
//		SessionID    string          // the Agent Session the Turn runs in
//		Intent       json.RawMessage // canonical logical intent: opaque application input references and provenance (a JSON object)
//		Capabilities []string        // explicit requested capability grant
//		Route        ResultRoute     // registered result route, bound at admission
//	}
//	type TurnAcceptance struct { RequestID, AgentTurnID string; Existing bool }
//	type TurnRequests interface {
//		Submit(context.Context, TurnRequest) (TurnAcceptance, error)
//		Cancel(ctx context.Context, requestID string) (TurnCancellation, error) // section 6.5 cancellation request
//		Queued(ctx context.Context, requestIDs []string) (map[string]bool, error)
//	}
//	type TurnCancellation struct { RequestID, AgentTurnID string }
//	var ErrTurnRequestConflict, ErrTurnRequestInvalid, ErrResultRouteUnregistered, ErrResultConflict, ErrSessionBusy error
//	type RecoveryEnding struct {
//		RuntimeOOM, MutationReconciliationExhausted bool
//		MutationReconciliationDiagnostic          string
//	}
//	// TechnicalResult gains Recovery *RecoveryEnding: the technical ending of
//	// an execution that fenced recovery stopped and reconciled.
//	type PublishedResult struct {
//		RequestID, AgentTurnID string
//		ExecutionEpoch         int64
//		Route                  ResultRoute
//		Digest                 string
//		Technical              TechnicalResult
//	}
//	type ResultDeliveries interface {
//		ClaimResult(ctx context.Context, route ResultRoute, owner string, leaseDuration time.Duration) (ResultDelivery, bool, error)
//	}
//	type ResultDelivery interface {
//		Result() PublishedResult
//		Heartbeat(context.Context, time.Duration) error
//		Release(ctx context.Context, cause error, retryDelay time.Duration) error // failed attempt; not consumed
//		Acknowledge(context.Context, ConsumptionReceipt) error                     // final consumption commit
//	}
//	type ConsumptionReceipt struct { ID string }
//
// Same identity and canonically equal intent resolve to the existing request
// (Existing is true); the same identity with any other Session, intent,
// capability list, or route is ErrTurnRequestConflict. Phase one keeps the
// current one-unfinished-Turn-per-Session serialization (plan sections 6.3
// and 7.6), and queueing is the coordinator's job: a new request identity for
// a Session that has an unfinished Turn (accepted and not yet claimed,
// executing, recovering, or with its result pending consumption) is
// ErrSessionBusy, creates nothing, and may be retried; once the result is
// consumed a new request is accepted and runs with a strictly newer execution
// epoch. Request validation, route registration, and identity replay or
// conflict are decided before Session availability, so a replay of an
// existing identity still resolves while the Session is busy. Lost delivery
// authority is execution.ErrAuthorityLost; a replayed publication or
// acknowledgment that differs is ErrResultConflict.
//
// Cancel records a cancellation request; its acceptance is not proof of
// completion (section 6.5). It is idempotent per request identity, and an
// unknown identity is ErrTurnRequestInvalid. A request cancelled before it
// is claimed is never launched: the platform publishes its cancelled result
// (PromptErrorCancellation) without a claim. A request cancelled while it
// executes ends its prompt, drains every admitted mutation, and publishes
// the cancelled result. A cancellation after publication leaves the
// published result unchanged.
//
// internal/turnexecution/memory (the neutral memory bindings; the S9
// dependency rules already name this package):
//
//	func New(Config) (*Platform, error)
//	type Config struct {
//		Routes       []turnexecution.ResultRoute // result routes registered by composition
//		Applications Applications                // binds the coordinator's trusted hooks to each claimed Turn
//	}
//	type Applications interface {
//		Bind(Execution) (turnexecution.TurnApplication, error)
//	}
//	type Execution struct {
//		Request turnexecution.TurnRequest
//		Key     execution.Key
//		Runtime runtimeprofile.Binding
//		Ledger  mcp.Ledger                                    // registration-bound mutation ledger of this execution
//		Session func(context.Context) (session.Record, error) // fenced read of the current durable Session
//	}
//	type Session struct { ParticipantID, SessionID string; Runtime runtimeprofile.Binding }
//	func (*Platform) ProvisionSession(Session) error // owner record, outside the port contract
//	// *Platform implements turnexecution.TurnRequests, turnexecution.TurnSource,
//	// turnexecution.ResultDeliveries, turnexecution.ExpiredExecutions, and
//	// turnexecution.StopJobs: recovery fences an expired execution, the real
//	// StopWorker stops and reconciles it, and its stop acknowledgment
//	// publishes exactly one recovered result.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

var (
	_ turnexecution.TurnRequests      = (*memory.Platform)(nil)
	_ turnexecution.TurnSource        = (*memory.Platform)(nil)
	_ turnexecution.ResultDeliveries  = (*memory.Platform)(nil)
	_ turnexecution.ExpiredExecutions = (*memory.Platform)(nil)
	_ turnexecution.StopJobs          = (*memory.Platform)(nil)
	_ memory.Applications             = (*contractCoordinator)(nil)
)

func TestNonLegacyCoordinatorRunsATrivialMutationThroughThePlatformAndGenericGateway(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	acceptance := fixture.submit(fixture.request("request-1", "alpha", contractIntent{Task: "increment", Actions: []contractAction{
		{Tool: contractIncrement, OperationID: "op-1", Amount: 2},
		{Tool: contractIncrement, OperationID: "op-1", Amount: 2},
		{Tool: contractIncrement, OperationID: "op-1", Amount: 3},
		{Tool: contractRead},
	}}, contractIncrement))
	if acceptance.Existing {
		t.Fatalf("first Submit() = %#v, want a new request", acceptance)
	}

	fixture.process(worker)

	prompts := fixture.runtime.promptRecords()
	if len(prompts) != 1 || prompts[0].Key.AgentTurnID != acceptance.AgentTurnID {
		t.Fatalf("prompts = %#v, want exactly one prompt of Turn %s", prompts, acceptance.AgentTurnID)
	}
	increments := toolResults(prompts[0], contractIncrement, "op-1")
	if len(increments) != 3 {
		t.Fatalf("increment results = %#v", increments)
	}
	if increments[0].IsError || increments[0].RPCError || counterValueOf(t, increments[0].Text) != 2 {
		t.Fatalf("first increment = %#v, want value 2", increments[0])
	}
	if increments[1].IsError || increments[1].RPCError || counterValueOf(t, increments[1].Text) != 2 {
		t.Fatalf("replayed increment = %#v, want the reserved result without another effect", increments[1])
	}
	if !increments[2].IsError || !strings.Contains(increments[2].Text, "mutation operation identity conflict") {
		t.Fatalf("conflicting increment = %#v, want the operation identity conflict", increments[2])
	}
	reads := toolResults(prompts[0], contractRead, "")
	if len(reads) != 1 || !(reads[0].RPCError || reads[0].IsError) {
		t.Fatalf("ungranted read = %#v, want a rejection outside the explicit grant", reads)
	}
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{"op-1"}) {
		t.Fatalf("counter executions = %v, want exactly one reserved execution of op-1", executed)
	}
	if value, readCount := fixture.counter.current(); value != 2 || readCount != 0 {
		t.Fatalf("counter = (%d, %d reads), want 2 with no ungranted read", value, readCount)
	}

	launches := fixture.runtime.launchRecords()
	if len(launches) != 1 || !slices.Equal(launches[0].Inputs.MCPTools, []string{contractIncrement}) {
		t.Fatalf("agent configurations = %#v, want the explicit request grant", launches)
	}
	if !strings.Contains(launches[0].Inputs.Instructions, "coordinator guidance generation 1") {
		t.Fatalf("agent instructions = %q, want the coordinator's materialized guidance", launches[0].Inputs.Instructions)
	}
	for _, launch := range launches {
		for _, header := range launch.MCP.Headers {
			if strings.Contains(header.Value, contractRepositorySecret) || strings.Contains(header.Value, contractFreshSecret) {
				t.Fatal("repository credential reached the agent's MCP configuration")
			}
		}
	}
	if !fixture.runtime.allProcessesRemoved() {
		t.Fatal("Runtime Process was not stopped and removed before publication")
	}

	result := fixture.consume()
	if result.RequestID != "request-1" || result.AgentTurnID != acceptance.AgentTurnID || result.ExecutionEpoch <= 0 ||
		result.Route != contractRoute || result.Digest == "" {
		t.Fatalf("published result = %#v, want the bound request, Turn/epoch, route, and digest", result)
	}
	response := result.Technical.PromptResponse
	if response == nil || !response.Admitted || response.Status != agent.Completed || result.Technical.PromptError != "" {
		t.Fatalf("technical result = %#v, want the admitted completed prompt", result.Technical)
	}
	capture := result.Technical.Capture
	if capture.Request.Workspace.Key.AgentTurnID != acceptance.AgentTurnID || capture.Request.Purpose != execution.TerminalCapture || len(capture.SHA256) != 64 {
		t.Fatalf("result capture = %#v, want the sealed terminal capture of the Turn", capture)
	}
	fixture.noResult("the only result was consumed")
	fixture.idle(worker, "the only request already ran")
}

func TestTurnRequestSubmissionIsIdempotentAndRejectsConflictingIntent(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	request := fixture.request("request-1", "alpha", contractIntent{Task: "count", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-1", Amount: 1}}}, contractIncrement)
	first := fixture.submit(request)
	if first.Existing {
		t.Fatalf("first Submit() = %#v, want a new request", first)
	}

	// The same identity and the same canonical intent resolve to the
	// existing request, whatever its JSON formatting.
	reformatted := request
	reformatted.Intent = json.RawMessage(`{ "actions": [ {"amount": 1, "tool": "counter_increment", "operation_id": "op-1"} ], "task": "count" }`)
	again := fixture.submit(reformatted)
	if !again.Existing || again.AgentTurnID != first.AgentTurnID {
		t.Fatalf("repeated Submit() = %#v, want the existing request %#v", again, first)
	}

	otherIntent := request
	otherIntent.Intent = contractIntentJSON(t, contractIntent{Task: "count", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-1", Amount: 2}}})
	otherGrant := request
	otherGrant.Capabilities = []string{contractIncrement, contractRead}
	otherSession := request
	otherSession.SessionID = fixture.session("beta")
	otherRoute := request
	otherRoute.Route = contractOtherRoute
	for name, conflicting := range map[string]turnexecution.TurnRequest{
		"intent": otherIntent, "capabilities": otherGrant, "session": otherSession, "route": otherRoute,
	} {
		if acceptance, err := fixture.platform.Submit(context.Background(), conflicting); !errors.Is(err, turnexecution.ErrTurnRequestConflict) {
			t.Errorf("Submit() with conflicting %s = (%#v, %v), want ErrTurnRequestConflict", name, acceptance, err)
		}
	}

	// Rejected requests leave nothing behind: their identities stay free.
	unknownSession := fixture.request("request-2", "alpha", contractIntent{Task: "count"}, contractIncrement)
	unknownSession.SessionID = "70000000-0000-4000-8000-000000000099"
	unregistered := fixture.request("request-3", "alpha", contractIntent{Task: "count"}, contractIncrement)
	unregistered.Route = contractUnknownRoute
	notObject := fixture.request("request-4", "alpha", contractIntent{Task: "count"}, contractIncrement)
	notObject.Intent = json.RawMessage(`["count"]`)
	missingIdentity := fixture.request("", "alpha", contractIntent{Task: "count"}, contractIncrement)
	for name, rejected := range map[string]struct {
		request turnexecution.TurnRequest
		want    error
	}{
		"unknown Session":    {unknownSession, turnexecution.ErrTurnRequestInvalid},
		"unregistered route": {unregistered, turnexecution.ErrResultRouteUnregistered},
		"non-object intent":  {notObject, turnexecution.ErrTurnRequestInvalid},
		"missing identity":   {missingIdentity, turnexecution.ErrTurnRequestInvalid},
	} {
		if acceptance, err := fixture.platform.Submit(context.Background(), rejected.request); !errors.Is(err, rejected.want) {
			t.Errorf("Submit() with %s = (%#v, %v), want %v", name, acceptance, err, rejected.want)
		}
	}

	fixture.process(worker)
	fixture.idle(worker, "conflicting and rejected requests admit no Turn")
	if prompts := fixture.runtime.promptRecords(); len(prompts) != 1 || prompts[0].Key.AgentTurnID != first.AgentTurnID {
		t.Fatalf("prompts = %#v, want exactly one prompt of the accepted request", prompts)
	}
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{"op-1"}) {
		t.Fatalf("counter executions = %v, want the accepted intent only", executed)
	}
	fixture.consume()

	// A rejected identity was never recorded, so a valid request may use it.
	valid := fixture.request("request-3", "alpha", contractIntent{Task: "count"}, contractIncrement)
	if acceptance := fixture.submit(valid); acceptance.Existing {
		t.Fatalf("Submit() of a previously rejected identity = %#v, want a new request", acceptance)
	}
	// The consumed request's identity still resolves to its Turn.
	if replay := fixture.submit(request); !replay.Existing || replay.AgentTurnID != first.AgentTurnID {
		t.Fatalf("Submit() after consumption = %#v, want the existing request", replay)
	}
}

// lossySubmission commits each submission and then loses its first
// acknowledgment, as an uncertain response does.
type lossySubmission struct {
	inner turnexecution.TurnRequests
	mutex sync.Mutex
	lost  bool
}

func (submission *lossySubmission) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	acceptance, err := submission.inner.Submit(ctx, request)
	submission.mutex.Lock()
	defer submission.mutex.Unlock()
	if err == nil && !submission.lost {
		submission.lost = true
		return turnexecution.TurnAcceptance{}, errors.New("submission acknowledgment lost")
	}
	return acceptance, err
}

func TestUncertainSubmissionResponseNeverAuthorizesASecondPrompt(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	submission := &lossySubmission{inner: fixture.platform}
	request := fixture.request("request-1", "alpha", contractIntent{Task: "count", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-1", Amount: 1}}}, contractIncrement)
	if _, err := submission.Submit(context.Background(), request); err == nil {
		t.Fatal("lossy Submit() did not lose its acknowledgment")
	}
	// The coordinator resubmits the same identity and intent after the
	// uncertain response.
	retried, err := submission.Submit(context.Background(), request)
	if err != nil || !retried.Existing {
		t.Fatalf("resubmitted Submit() = (%#v, %v), want the existing request", retried, err)
	}

	fixture.process(worker)
	fixture.idle(worker, "the resubmission resolved to the same request")
	if prompts := fixture.runtime.promptRecords(); len(prompts) != 1 || prompts[0].Key.AgentTurnID != retried.AgentTurnID {
		t.Fatalf("prompts = %#v, want exactly one prompt", prompts)
	}
	if executed := fixture.counter.executed(); len(executed) != 1 {
		t.Fatalf("counter executions = %v, want one", executed)
	}
}

func TestPlatformSerializesTurnsOfOneSessionUntilTheirResultIsConsumed(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{ConcurrencyLimit: 4})
	release := fixture.counter.block("hold-a")
	firstRequest := fixture.request("request-a", "alpha", contractIntent{Task: "first", Actions: []contractAction{{Tool: contractIncrement, OperationID: "hold-a", Amount: 1}}}, contractIncrement)
	first := fixture.submit(firstRequest)
	secondRequest := fixture.request("request-b", "alpha", contractIntent{Task: "second", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-b", Amount: 1}}}, contractIncrement)
	// busy requires that the Session refuses a new request identity while
	// it has an unfinished Turn, and still resolves the existing one.
	busy := func(reason string) {
		t.Helper()
		if acceptance, err := fixture.platform.Submit(context.Background(), secondRequest); !errors.Is(err, turnexecution.ErrSessionBusy) {
			t.Fatalf("Submit() of a second request while %s = (%#v, %v), want ErrSessionBusy", reason, acceptance, err)
		}
		if replay := fixture.submit(firstRequest); !replay.Existing || replay.AgentTurnID != first.AgentTurnID {
			t.Fatalf("replayed Submit() while %s = %#v, want the existing request", reason, replay)
		}
		conflicting := firstRequest
		conflicting.Capabilities = []string{contractIncrement, contractRead}
		if _, err := fixture.platform.Submit(context.Background(), conflicting); !errors.Is(err, turnexecution.ErrTurnRequestConflict) {
			t.Fatalf("conflicting Submit() while %s error = %v, want ErrTurnRequestConflict", reason, err)
		}
	}
	busy("the first Turn is accepted and not yet claimed")
	other := fixture.submit(fixture.request("request-c", "beta", contractIntent{Task: "other", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-c", Amount: 1}}}, contractIncrement))

	running := fixture.background(context.Background(), worker)
	fixture.counter.awaitEntered(t, "hold-a")
	busy("the first Turn is executing")
	// Another Session is unaffected by the busy one.
	fixture.process(worker)
	if prompts := fixture.runtime.promptsOf(other.AgentTurnID); len(prompts) != 1 {
		t.Fatalf("prompts of the other Session's Turn = %#v, want it to run beside the busy Session", prompts)
	}
	fixture.idle(worker, "the busy Session's refused request admitted no Turn")

	close(release)
	awaitProcessed(t, running, false)
	// The first Turn's result is published but not yet consumed: the pending
	// result keeps the Session busy.
	busy("the first result is pending consumption")
	fixture.idle(worker, "the Session's first result is pending consumption")
	consumed := map[string]bool{}
	for range 2 {
		consumed[fixture.consume().AgentTurnID] = true
	}
	if !consumed[first.AgentTurnID] || !consumed[other.AgentTurnID] {
		t.Fatalf("consumed results = %v, want both executed Turns", consumed)
	}

	// The refused identity was never recorded, so the coordinator's retry
	// after consumption is a new request.
	second := fixture.submit(secondRequest)
	if second.Existing || second.AgentTurnID == first.AgentTurnID {
		t.Fatalf("second request after consumption = %#v, want its own new Turn", second)
	}
	fixture.process(worker)
	if prompts := fixture.runtime.promptsOf(second.AgentTurnID); len(prompts) != 1 {
		t.Fatalf("prompts of the second Turn = %#v, want one after the first result was consumed", prompts)
	}
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{"hold-a", "op-c", "op-b"}) {
		t.Fatalf("counter executions = %v, want the refused request to run only after its retry", executed)
	}
	// The second Turn continued the retained Agent Session rather than
	// replacing it with an empty conversation.
	identities := fixture.runtime.sessionIdentities()
	var alpha []agent.SessionIdentity
	for _, identity := range identities {
		if identity.AgentSessionID == fixture.session("alpha") {
			alpha = append(alpha, identity)
		}
	}
	if len(alpha) != 2 || alpha[0].MustExist || !alpha[1].MustExist || alpha[1].RuntimeSessionID != alpha[0].RuntimeSessionID {
		t.Fatalf("Session identities of the serialized Turns = %#v, want a created then retained runtime Session", alpha)
	}
	firstLaunch, secondLaunch := launchOf(t, fixture, first.AgentTurnID), launchOf(t, fixture, second.AgentTurnID)
	if secondLaunch.Key.ExecutionEpoch <= firstLaunch.Key.ExecutionEpoch {
		t.Fatalf("execution epochs = %d then %d, want a strictly newer epoch for the continuation", firstLaunch.Key.ExecutionEpoch, secondLaunch.Key.ExecutionEpoch)
	}
}

func launchOf(t *testing.T, fixture *contractPlatform, turnID string) contractLaunchRecord {
	t.Helper()
	for _, launch := range fixture.runtime.launchRecords() {
		if launch.Key.AgentTurnID == turnID {
			return launch
		}
	}
	t.Fatalf("Turn %s was never launched", turnID)
	return contractLaunchRecord{}
}

func TestPlatformCapacityCountsExecutingTurnsNotPendingResults(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{ConcurrencyLimit: 1})
	release := fixture.counter.block("hold-a")
	first := fixture.submit(fixture.request("request-a", "alpha", contractIntent{Task: "first", Actions: []contractAction{{Tool: contractIncrement, OperationID: "hold-a", Amount: 1}}}, contractIncrement))
	second := fixture.submit(fixture.request("request-c", "beta", contractIntent{Task: "second", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-c", Amount: 1}}}, contractIncrement))

	running := fixture.background(context.Background(), worker)
	fixture.counter.awaitEntered(t, "hold-a")
	fixture.idle(worker, "the only execution slot is occupied by a live Turn")
	close(release)
	awaitProcessed(t, running, false)

	// The first result is pending consumption, but its Runtime Process
	// stopped before publication: it holds no execution capacity.
	fixture.process(worker)
	if prompts := fixture.runtime.promptsOf(second.AgentTurnID); len(prompts) != 1 {
		t.Fatalf("prompts of the second Turn = %#v, want it to run while the first result is pending", prompts)
	}
	consumed := map[string]bool{}
	for range 2 {
		consumed[fixture.consume().AgentTurnID] = true
	}
	if !consumed[first.AgentTurnID] || !consumed[second.AgentTurnID] {
		t.Fatalf("consumed results = %v, want both Turns", consumed)
	}
}

func TestPlatformInvokesLaunchHooksOnEveryLaunchIncludingRetainedSessionContinuation(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	first := fixture.submit(fixture.request("request-a", "alpha", contractIntent{Task: "first"}, contractIncrement))
	fixture.process(worker)
	fixture.consume()

	// A new deployment of the coordinator's guidance lands between the two
	// launches of the same retained Session.
	fixture.coordinator.advanceGuidance()
	second := fixture.submit(fixture.request("request-b", "alpha", contractIntent{Task: "second"}, contractIncrement, contractRead))
	fixture.process(worker)
	fixture.consume()

	materializations := fixture.coordinator.materializationRecords()
	if len(materializations) != 2 || materializations[0].TurnID != first.AgentTurnID || materializations[1].TurnID != second.AgentTurnID {
		t.Fatalf("launch materializations = %#v, want one per launch", materializations)
	}
	if materializations[0].Generation != 1 || materializations[1].Generation != 2 {
		t.Fatalf("materialized guidance generations = %#v, want the then-current guidance at each launch", materializations)
	}
	if !slices.Equal(materializations[0].Grant, []string{contractIncrement}) || !slices.Equal(materializations[1].Grant, []string{contractIncrement, contractRead}) {
		t.Fatalf("materialized grants = %#v, want each launch's registered grant", materializations)
	}
	secondLaunch := launchOf(t, fixture, second.AgentTurnID)
	if secondLaunch.Inputs.Instructions != "coordinator guidance generation 2" ||
		!slices.Equal(secondLaunch.Inputs.MCPTools, []string{contractIncrement, contractRead}) {
		t.Fatalf("retained-Session launch inputs = %#v, want freshly materialized inputs, never a cached first launch", secondLaunch.Inputs)
	}

	refreshes := fixture.coordinator.refreshRecords()
	if !slices.Equal(refreshes, []string{first.AgentTurnID, second.AgentTurnID}) {
		t.Fatalf("prompt refreshes = %v, want one per launch", refreshes)
	}
	prompts := fixture.runtime.promptsOf(second.AgentTurnID)
	if len(prompts) != 1 {
		t.Fatalf("prompts of the continuation = %#v", prompts)
	}
	var rendered contractPrompt
	if err := json.Unmarshal([]byte(prompts[0].Text), &rendered); err != nil || rendered.RequestID != "request-b" || rendered.Refresh != 2 {
		t.Fatalf("continuation prompt = %q, want the renderer of its own fresh refresh", prompts[0].Text)
	}

	// Each launch calls the materializer after its Runtime Process started and
	// before the agent connection is configured, and refreshes the prompt
	// only after runtime readiness.
	for _, turnID := range []string{first.AgentTurnID, second.AgentTurnID} {
		operations := fixture.runtime.operationsOf(turnID)
		start, configure, connect, prompt := slices.Index(operations, "start"), slices.Index(operations, "configure"), slices.Index(operations, "connect"), slices.Index(operations, "prompt")
		if start < 0 || configure < start || connect < configure || prompt < connect {
			t.Fatalf("launch operations of %s = %v, want start, configure, connect, prompt", turnID, operations)
		}
	}
}

// lossyPublication commits the first technical result publication and then
// loses its acknowledgment.
type lossyPublication struct {
	turnexecution.Turn
	mutex     *sync.Mutex
	lost      *bool
	published *int
}

func (turn lossyPublication) PublishResult(ctx context.Context, technical turnexecution.TechnicalResult) error {
	err := turn.Turn.PublishResult(ctx, technical)
	turn.mutex.Lock()
	defer turn.mutex.Unlock()
	*turn.published++
	if err == nil && !*turn.lost {
		*turn.lost = true
		return errors.New("publication commit acknowledgment lost")
	}
	return err
}

type lossyPublicationSource struct {
	inner     turnexecution.TurnSource
	mutex     sync.Mutex
	lost      bool
	published int
}

func (source *lossyPublicationSource) Claim(ctx context.Context, owner string, lease time.Duration, limit int) (turnexecution.Claim, bool, error) {
	claim, acquired, err := source.inner.Claim(ctx, owner, lease, limit)
	if acquired {
		claim.Turn = lossyPublication{Turn: claim.Turn, mutex: &source.mutex, lost: &source.lost, published: &source.published}
	}
	return claim, acquired, err
}

func TestLostPublicationAcknowledgmentReplaysTheSameResultWithoutAnotherPrompt(t *testing.T) {
	fixture := newContractPlatform(t)
	source := &lossyPublicationSource{inner: fixture.platform}
	worker := fixture.worker(contractOptions{Turns: func(turnexecution.TurnSource) turnexecution.TurnSource { return source }})
	acceptance := fixture.submit(fixture.request("request-1", "alpha", contractIntent{Task: "count", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-1", Amount: 1}}}, contractIncrement))

	if _, err := worker.ProcessNext(context.Background()); err != nil {
		t.Fatalf("ProcessNext() error = %v, want the replayed publication to verify the committed result", err)
	}
	source.mutex.Lock()
	lost, published := source.lost, source.published
	source.mutex.Unlock()
	if !lost || published < 2 {
		t.Fatalf("publication attempts = %d (lost %t), want the lost acknowledgment replayed", published, lost)
	}
	delivery, claimed := fixture.claimResult("consumer-1", time.Minute)
	if !claimed || delivery.Result().AgentTurnID != acceptance.AgentTurnID {
		t.Fatal("no result-ready delivery after the replayed publication")
	}
	if _, again := fixture.claimResult("consumer-2", time.Minute); again {
		t.Fatal("replayed publication created a second result-ready delivery")
	}
	fixture.idle(worker, "a published Turn is never executed again")
	if prompts := fixture.runtime.promptRecords(); len(prompts) != 1 {
		t.Fatalf("prompts = %d, want exactly one", len(prompts))
	}
	if err := delivery.Acknowledge(context.Background(), turnexecution.ConsumptionReceipt{ID: "consumed-request-1"}); err != nil {
		t.Fatalf("Acknowledge() error = %v", err)
	}
	// A lost consumption acknowledgment is replayed by the same consumer.
	if err := delivery.Acknowledge(context.Background(), turnexecution.ConsumptionReceipt{ID: "consumed-request-1"}); err != nil {
		t.Fatalf("replayed Acknowledge() error = %v, want the recorded receipt", err)
	}
	if err := delivery.Acknowledge(context.Background(), turnexecution.ConsumptionReceipt{ID: "another-receipt"}); !errors.Is(err, turnexecution.ErrResultConflict) {
		t.Fatalf("conflicting Acknowledge() error = %v, want ErrResultConflict", err)
	}
	fixture.noResult("the result was consumed")
	fixture.idle(worker, "consumption never relaunches the Turn")
}

func TestPublishedResultSurvivesWorkerAndConsumerLoss(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	first := fixture.submit(fixture.request("request-a", "alpha", contractIntent{Task: "first"}, contractIncrement))
	secondRequest := fixture.request("request-b", "alpha", contractIntent{Task: "second"}, contractIncrement)
	fixture.process(worker)
	// The execution worker is not used again: the durable result-ready
	// delivery is discoverable without it or any callback.

	const lease = 300 * time.Millisecond
	lost, claimed := fixture.claimResult("consumer-1", lease)
	if !claimed || lost.Result().AgentTurnID != first.AgentTurnID {
		t.Fatal("published result is not claimable by a consumer")
	}
	if _, duplicate := fixture.claimResult("consumer-2", time.Minute); duplicate {
		t.Fatal("a second consumer claimed a delivery that is still leased")
	}
	// consumer-1 dies while reading external evidence; its delivery lease
	// expires and another consumer reclaims the same result.
	time.Sleep(3 * lease)
	recovered := fixture.awaitResult("consumer-2")
	if recovered.Result().AgentTurnID != first.AgentTurnID || recovered.Result().Digest != lost.Result().Digest {
		t.Fatalf("reclaimed result = %#v, want the same immutable checkpoint", recovered.Result())
	}
	if err := lost.Acknowledge(context.Background(), turnexecution.ConsumptionReceipt{ID: "stale"}); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("stale consumer Acknowledge() error = %v, want execution.ErrAuthorityLost", err)
	}
	if _, err := fixture.platform.Submit(context.Background(), secondRequest); !errors.Is(err, turnexecution.ErrSessionBusy) {
		t.Fatalf("Submit() after the stale acknowledgment error = %v, want ErrSessionBusy: the result is still pending", err)
	}
	if err := recovered.Acknowledge(context.Background(), turnexecution.ConsumptionReceipt{ID: "consumed-request-a"}); err != nil {
		t.Fatalf("Acknowledge() error = %v", err)
	}
	second := fixture.submit(secondRequest)
	replacement := fixture.worker(contractOptions{})
	fixture.process(replacement)
	if prompts := fixture.runtime.promptsOf(second.AgentTurnID); len(prompts) != 1 {
		t.Fatalf("prompts of the next Turn = %#v, want it after the recovered consumption", prompts)
	}
}

func TestPlatformDrainsAnAdmittedMutationBeforePublishingACancelledTurn(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	release := fixture.counter.block("slow")
	acceptance := fixture.submit(fixture.request("request-1", "alpha", contractIntent{Task: "slow", Actions: []contractAction{
		{Tool: contractIncrement, OperationID: "slow", Amount: 5},
		{Tool: contractIncrement, OperationID: "after-cancel", Amount: 1},
	}}, contractIncrement))

	ctx, cancel := context.WithCancel(context.Background())
	running := fixture.background(ctx, worker)
	fixture.counter.awaitEntered(t, "slow")
	// Shutdown cancels the Turn while its admitted mutation is running.
	cancel()
	time.Sleep(200 * time.Millisecond)
	fixture.noResult("the admitted mutation has not drained")
	select {
	case err := <-running:
		t.Fatalf("ProcessNext() returned %v before the admitted mutation drained", err)
	default:
	}

	close(release)
	awaitProcessed(t, running, true)
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{"slow"}) {
		t.Fatalf("counter executions = %v, want only the admitted mutation and none after cancellation", executed)
	}
	if value, _ := fixture.counter.current(); value != 5 {
		t.Fatalf("counter = %d, want the admitted mutation to survive cancellation", value)
	}
	result := fixture.consume()
	if result.AgentTurnID != acceptance.AgentTurnID || result.Technical.PromptResponse != nil ||
		result.Technical.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("published result = %#v, want a cancelled prompt after the drain", result.Technical)
	}
	if !fixture.runtime.allProcessesRemoved() {
		t.Fatal("Runtime Process was not stopped and removed")
	}
}

func TestPlatformCancellationBeforePromptAdmissionDispatchesNoPrompt(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	acceptance := fixture.submit(fixture.request("request-1", "alpha", contractIntent{Task: "blocked", BlockMaterializing: true}, contractIncrement))

	ctx, cancel := context.WithCancel(context.Background())
	running := fixture.background(ctx, worker)
	select {
	case turnID := <-fixture.coordinator.materializing:
		if turnID != acceptance.AgentTurnID {
			t.Fatalf("materializing Turn %s, want %s", turnID, acceptance.AgentTurnID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("launch never reached the materializer")
	}
	cancel()
	awaitProcessed(t, running, true)

	if prompts := fixture.runtime.promptRecords(); len(prompts) != 0 {
		t.Fatalf("prompts = %#v, want none after cancellation before prompt admission", prompts)
	}
	if refreshes := fixture.coordinator.refreshRecords(); len(refreshes) != 0 {
		t.Fatalf("prompt refreshes = %v, want none: a failed launch hook never opens prompt admission", refreshes)
	}
	result := fixture.consume()
	if result.AgentTurnID != acceptance.AgentTurnID || result.Technical.PromptResponse != nil ||
		result.Technical.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("published result = %#v, want the cancelled launch", result.Technical)
	}
	if !fixture.runtime.allProcessesRemoved() {
		t.Fatal("the created Runtime Process was not cleaned up")
	}
	fixture.idle(worker, "a cancelled Turn is not relaunched")
}

func TestGenericGatewaySerializesConcurrentMutationsOfOneSessionInsideAPlatformTurn(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	releases := map[string]chan struct{}{"first": fixture.counter.block("first"), "second": fixture.counter.block("second")}
	fixture.submit(fixture.request("request-1", "alpha", contractIntent{Task: "parallel", Actions: []contractAction{{Parallel: []contractAction{
		{Tool: contractIncrement, OperationID: "first", Amount: 1},
		{Tool: contractIncrement, OperationID: "second", Amount: 10},
	}}}}, contractIncrement))

	running := fixture.background(context.Background(), worker)
	// Either mutation may be admitted first; whichever runs holds the
	// Session's mutation serialization until it settles.
	var admitted string
	select {
	case admitted = <-fixture.counter.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("no mutation started")
	}
	time.Sleep(200 * time.Millisecond)
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{admitted}) {
		t.Fatalf("counter executions while %s runs = %v, want the Session's other mutation serialized behind it", admitted, executed)
	}
	close(releases[admitted])
	delete(releases, admitted)
	for operationID, release := range releases {
		fixture.counter.awaitEntered(t, operationID)
		close(release)
	}
	awaitProcessed(t, running, false)
	if executed := fixture.counter.executed(); len(executed) != 2 || executed[0] != admitted {
		t.Fatalf("counter executions = %v, want both mutations in admission order", executed)
	}
	if value, _ := fixture.counter.current(); value != 11 {
		t.Fatalf("counter = %d, want 11", value)
	}
	fixture.consume()
}

// leaseLosingTurn loses its execution lease renewal on demand, as a database
// partition does; the memory lease then expires on its own.
type leaseLosingTurn struct {
	turnexecution.Turn
	source *leaseLosingSource
}

func (turn leaseLosingTurn) Refresh(ctx context.Context, extension time.Duration) (time.Time, error) {
	turn.source.mutex.Lock()
	lose := turn.source.lose
	turn.source.mutex.Unlock()
	if lose {
		return time.Time{}, fmt.Errorf("%w: lease renewal lost", execution.ErrAuthorityLost)
	}
	return turn.Turn.Refresh(ctx, extension)
}

type leaseLosingSource struct {
	inner   turnexecution.TurnSource
	mutex   sync.Mutex
	lose    bool
	claimed []turnexecution.Turn
}

func (source *leaseLosingSource) Claim(ctx context.Context, owner string, lease time.Duration, limit int) (turnexecution.Claim, bool, error) {
	claim, acquired, err := source.inner.Claim(ctx, owner, lease, limit)
	if acquired {
		source.mutex.Lock()
		source.claimed = append(source.claimed, claim.Turn)
		source.mutex.Unlock()
		claim.Turn = leaseLosingTurn{Turn: claim.Turn, source: source}
	}
	return claim, acquired, err
}

func TestLeaseLossStopsTheTurnWithoutPublicationOrAnotherPrompt(t *testing.T) {
	fixture := newContractPlatform(t)
	source := &leaseLosingSource{inner: fixture.platform}
	const lease = time.Second
	worker := fixture.worker(contractOptions{LeaseDuration: lease, HeartbeatInterval: 100 * time.Millisecond, Turns: func(turnexecution.TurnSource) turnexecution.TurnSource { return source }})
	acceptance := fixture.submit(fixture.request("request-1", "alpha", contractIntent{Task: "lose", Actions: []contractAction{
		{Tool: contractIncrement, OperationID: "op-1", Amount: 1},
		{Wait: true},
	}}, contractIncrement))

	running := fixture.background(context.Background(), worker)
	fixture.runtime.awaitWaiting(t, acceptance.AgentTurnID)
	source.mutex.Lock()
	source.lose = true
	source.mutex.Unlock()
	awaitProcessed(t, running, true)

	fixture.noResult("a worker that lost its lease publishes no result")
	if !fixture.runtime.allProcessesRemoved() {
		t.Fatal("the Runtime Process of the lost execution was not cleaned up")
	}
	launch := launchOf(t, fixture, acceptance.AgentTurnID)
	// The stale registration admits no further mutation.
	if body, err := contractRPC(context.Background(), fixture.gateway, launch.MCP, mcp.ProtocolVersion,
		`{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"counter_increment","arguments":{"operation_id":"late","amount":1}}}`); err == nil && !strings.Contains(body, `"error"`) && !strings.Contains(body, `"isError":true`) {
		t.Fatalf("stale registration call = %s, want a rejection", body)
	}
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{"op-1"}) {
		t.Fatalf("counter executions = %v, want no mutation after lease loss", executed)
	}

	// The memory lease expires; the execution's authority is then revoked.
	time.Sleep(2 * lease)
	source.mutex.Lock()
	claimed := slices.Clone(source.claimed)
	source.mutex.Unlock()
	if len(claimed) != 1 {
		t.Fatalf("claims = %d, want one", len(claimed))
	}
	if err := claimed[0].Validate(context.Background()); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("expired execution Validate() error = %v, want execution.ErrAuthorityLost", err)
	}
	if err := claimed[0].PublishResult(context.Background(), turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure}); err == nil {
		t.Fatal("expired execution published a result")
	}
	fixture.noResult("an expired execution cannot publish")
	unaffected := fixture.worker(contractOptions{})
	fixture.idle(unaffected, "an expired execution is never adopted by another worker")

	recovered, err := fixture.platform.RecoverNextExpired(context.Background())
	if err != nil || !recovered {
		t.Fatalf("RecoverNextExpired() = (%t, %v), want the expired execution fenced into recovery", recovered, err)
	}
	if again, err := fixture.platform.RecoverNextExpired(context.Background()); err != nil || again {
		t.Fatalf("second RecoverNextExpired() = (%t, %v), want nothing left to recover", again, err)
	}
	fixture.idle(unaffected, "recovery never relaunches the prompt")
	if prompts := fixture.runtime.promptRecords(); len(prompts) != 1 {
		t.Fatalf("prompts = %d, want exactly one", len(prompts))
	}
}

func TestCancellationRequestBeforeClaimPublishesACancelledResultWithoutLaunch(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	request := fixture.request("request-1", "alpha", contractIntent{Task: "count", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-1", Amount: 1}}}, contractIncrement)
	acceptance := fixture.submit(request)
	if _, err := fixture.platform.Cancel(context.Background(), "request-unknown"); !errors.Is(err, turnexecution.ErrTurnRequestInvalid) {
		t.Fatalf("Cancel() of an unknown request error = %v, want ErrTurnRequestInvalid", err)
	}
	fixture.cancel(request.ID, acceptance.AgentTurnID)

	fixture.idle(worker, "a request cancelled before its claim is never launched")
	result := fixture.consume()
	if result.RequestID != request.ID || result.AgentTurnID != acceptance.AgentTurnID || result.Technical.PromptResponse != nil ||
		result.Technical.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("published result = %#v, want the cancelled ending of the unlaunched request", result)
	}
	if operations := fixture.runtime.operationsOf(acceptance.AgentTurnID); len(operations) != 0 {
		t.Fatalf("runtime operations of the cancelled request = %v, want no launch", operations)
	}
	if prompts, materializations := fixture.runtime.promptRecords(), fixture.coordinator.materializationRecords(); len(prompts) != 0 || len(materializations) != 0 {
		t.Fatalf("prompts %#v, materializations %#v, want none for a request cancelled before its claim", prompts, materializations)
	}
	if executed := fixture.counter.executed(); len(executed) != 0 {
		t.Fatalf("counter executions = %v, want none", executed)
	}
	// A cancellation after consumption changes nothing, and the Session is
	// free for the coordinator's next request.
	fixture.cancel(request.ID, acceptance.AgentTurnID)
	fixture.noResult("the cancelled result was consumed")
	next := fixture.submit(fixture.request("request-2", "alpha", contractIntent{Task: "next"}, contractIncrement))
	fixture.process(worker)
	if prompts := fixture.runtime.promptsOf(next.AgentTurnID); len(prompts) != 1 {
		t.Fatalf("prompts of the next request = %#v, want one", prompts)
	}
}

func TestCancellationRequestDrainsAnAdmittedMutationThenPublishesTheCancelledTurn(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{HeartbeatInterval: 50 * time.Millisecond})
	release := fixture.counter.block("slow")
	request := fixture.request("request-1", "alpha", contractIntent{Task: "slow", Actions: []contractAction{
		{Tool: contractIncrement, OperationID: "slow", Amount: 5},
		{Wait: true},
		{Tool: contractIncrement, OperationID: "after-cancel", Amount: 1},
	}}, contractIncrement)
	acceptance := fixture.submit(request)

	// The worker's own context is never cancelled: only the coordinator's
	// cancellation request ends the Turn.
	running := fixture.background(context.Background(), worker)
	fixture.counter.awaitEntered(t, "slow")
	fixture.cancel(request.ID, acceptance.AgentTurnID)
	time.Sleep(500 * time.Millisecond)
	fixture.noResult("the admitted mutation has not drained")
	select {
	case err := <-running:
		t.Fatalf("ProcessNext() returned %v before the admitted mutation drained", err)
	default:
	}

	close(release)
	awaitProcessed(t, running, true)
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{"slow"}) {
		t.Fatalf("counter executions = %v, want only the admitted mutation and none after cancellation", executed)
	}
	if value, _ := fixture.counter.current(); value != 5 {
		t.Fatalf("counter = %d, want the admitted mutation to survive cancellation", value)
	}
	result := fixture.consume()
	if result.AgentTurnID != acceptance.AgentTurnID || result.Technical.PromptResponse != nil ||
		result.Technical.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("published result = %#v, want a cancelled prompt after the drain", result.Technical)
	}
	if prompts := fixture.runtime.promptRecords(); len(prompts) != 1 {
		t.Fatalf("prompts = %d, want exactly one", len(prompts))
	}
	if !fixture.runtime.allProcessesRemoved() {
		t.Fatal("Runtime Process was not stopped and removed")
	}
	fixture.cancel(request.ID, acceptance.AgentTurnID)
	fixture.idle(worker, "a cancelled Turn is never relaunched")
	fixture.noResult("a cancelled Turn publishes one result")
}

func TestCancellationRequestAfterPublicationLeavesThePublishedResultUnchanged(t *testing.T) {
	fixture := newContractPlatform(t)
	worker := fixture.worker(contractOptions{})
	request := fixture.request("request-1", "alpha", contractIntent{Task: "count", Actions: []contractAction{{Tool: contractIncrement, OperationID: "op-1", Amount: 1}}}, contractIncrement)
	acceptance := fixture.submit(request)
	fixture.process(worker)

	fixture.cancel(request.ID, acceptance.AgentTurnID)
	result := fixture.consume()
	if response := result.Technical.PromptResponse; result.AgentTurnID != acceptance.AgentTurnID || response == nil ||
		!response.Admitted || response.Status != agent.Completed || result.Technical.PromptError != "" {
		t.Fatalf("published result after a late cancellation = %#v, want the unchanged completed result", result.Technical)
	}
	if value, _ := fixture.counter.current(); value != 1 {
		t.Fatalf("counter = %d, want the completed mutation", value)
	}
	fixture.cancel(request.ID, acceptance.AgentTurnID)
	fixture.noResult("a late cancellation publishes nothing")
	fixture.idle(worker, "a late cancellation relaunches nothing")
	if prompts := fixture.runtime.promptRecords(); len(prompts) != 1 {
		t.Fatalf("prompts = %d, want exactly one", len(prompts))
	}
}

func TestExpiredExecutionRecoveryPublishesExactlyOneRecoveredResult(t *testing.T) {
	fixture := newContractPlatform(t)
	source := &leaseLosingSource{inner: fixture.platform}
	const lease = time.Second
	worker := fixture.worker(contractOptions{LeaseDuration: lease, HeartbeatInterval: 100 * time.Millisecond, Turns: func(turnexecution.TurnSource) turnexecution.TurnSource { return source }})
	request := fixture.request("request-1", "alpha", contractIntent{Task: "lose", Actions: []contractAction{
		{Tool: contractIncrement, OperationID: "op-1", Amount: 1},
		{Wait: true},
	}}, contractIncrement)
	acceptance := fixture.submit(request)

	running := fixture.background(context.Background(), worker)
	fixture.runtime.awaitWaiting(t, acceptance.AgentTurnID)
	source.mutex.Lock()
	source.lose = true
	source.mutex.Unlock()
	awaitProcessed(t, running, true)
	time.Sleep(2 * lease)
	source.mutex.Lock()
	claimed := slices.Clone(source.claimed)
	source.mutex.Unlock()
	if len(claimed) != 1 {
		t.Fatalf("claims = %d, want one", len(claimed))
	}
	lost := claimed[0].Authority().Key

	stopWorker := fixture.stopWorker()
	if processed, err := stopWorker.ProcessNext(context.Background()); err != nil || processed {
		t.Fatalf("stop ProcessNext() before recovery = (%t, %v), want nothing to stop until recovery fences the execution", processed, err)
	}
	recovered, err := fixture.platform.RecoverNextExpired(context.Background())
	if err != nil || !recovered {
		t.Fatalf("RecoverNextExpired() = (%t, %v), want the expired execution fenced into recovery", recovered, err)
	}
	// The fenced epoch can no longer publish, and recovery keeps the
	// Session busy until its recovered result is consumed.
	if err := claimed[0].PublishResult(context.Background(), turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorFailure}); err == nil {
		t.Fatal("the fenced execution published a result")
	}
	fixture.noResult("recovery has not stopped the fenced execution")
	next := fixture.request("request-2", "alpha", contractIntent{Task: "next"}, contractIncrement)
	if _, err := fixture.platform.Submit(context.Background(), next); !errors.Is(err, turnexecution.ErrSessionBusy) {
		t.Fatalf("Submit() while the Session's Turn is recovering error = %v, want ErrSessionBusy", err)
	}

	if processed, err := stopWorker.ProcessNext(context.Background()); err != nil || !processed {
		t.Fatalf("stop ProcessNext() = (%t, %v), want the fenced execution stopped and recovered", processed, err)
	}
	if processed, err := stopWorker.ProcessNext(context.Background()); err != nil || processed {
		t.Fatalf("second stop ProcessNext() = (%t, %v), want nothing left to stop", processed, err)
	}
	if operations := fixture.runtime.operationsOf(acceptance.AgentTurnID); !slices.Contains(operations, "recovery-stop") || !slices.Contains(operations, "recovery-absent") {
		t.Fatalf("runtime operations = %v, want the exact-key recovery stop", operations)
	}
	delivery, found := fixture.claimResult("consumer-1", time.Minute)
	if !found {
		t.Fatal("no recovered result is claimable after the recovery stop")
	}
	if _, duplicate := fixture.claimResult("consumer-2", time.Minute); duplicate {
		t.Fatal("recovery published a second result-ready delivery")
	}
	result := delivery.Result()
	if result.RequestID != request.ID || result.AgentTurnID != acceptance.AgentTurnID || result.ExecutionEpoch != lost.ExecutionEpoch ||
		result.Technical.Recovery == nil || result.Technical.PromptResponse != nil || result.Technical.PromptError != "" {
		t.Fatalf("recovered result = %#v, want the recovery ending of the fenced epoch", result)
	}
	if err := delivery.Acknowledge(context.Background(), turnexecution.ConsumptionReceipt{ID: "consumed-request-1"}); err != nil {
		t.Fatalf("Acknowledge() error = %v", err)
	}
	fixture.noResult("the recovered result was consumed once")
	if prompts := fixture.runtime.promptRecords(); len(prompts) != 1 {
		t.Fatalf("prompts = %d, want exactly one: recovery never prompts again", len(prompts))
	}
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{"op-1"}) {
		t.Fatalf("counter executions = %v, want only the mutation before the lease loss", executed)
	}

	unaffected := fixture.worker(contractOptions{})
	successor := fixture.submit(next)
	fixture.process(unaffected)
	if launch := launchOf(t, fixture, successor.AgentTurnID); launch.Key.ExecutionEpoch <= lost.ExecutionEpoch {
		t.Fatalf("successor epoch = %d, want newer than the recovered epoch %d", launch.Key.ExecutionEpoch, lost.ExecutionEpoch)
	}
}
