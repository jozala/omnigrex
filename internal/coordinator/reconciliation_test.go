package coordinator_test

// Round-2 review fixes R1 and R2: complete_stage through the ports the
// coordinator registers for a Turn, with the memory repositories, the real
// MCP gateway, and the fake GitHub behind the real API client.
//
// R1: a reservation of complete_stage is reconciled from the declaration the
// coordinator recorded on the Turn's activation. It is FOUND, with the result
// its execution returned, when its own operation recorded the declaration;
// it DEFINITELY_FAILED when another operation recorded it or none was
// recorded; and a record that cannot be read proves nothing.
//
// R2: the Change Proposal evidence of change_proposal_published holds only
// for the Pull Request this Turn opened, while it is open and not merged.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// stageTool is the complete_stage capability with the gateway hooks it
// implements.
type stageTool interface {
	mcp.Capability
	mcp.MutationPlanner
	mcp.MutationReplayRestorer
	mcp.MutationReconciler
	mcp.FailureRecordRenderer
}

// stageSpy is complete_stage as composed, which keeps the scope and the
// ports of the last invocation the gateway planned: the ports the
// coordinator registered for the Turn.
type stageSpy struct {
	stageTool

	mutex   sync.Mutex
	planned *mcp.Invocation
}

func (spy *stageSpy) PlanMutation(ctx context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	spy.mutex.Lock()
	spy.planned = &invocation
	spy.mutex.Unlock()
	return spy.stageTool.PlanMutation(ctx, invocation)
}

func (spy *stageSpy) registered(t *testing.T) (mcp.ToolScope, mcp.TurnPorts) {
	t.Helper()
	spy.mutex.Lock()
	defer spy.mutex.Unlock()
	if spy.planned == nil {
		t.Fatal("the gateway planned no complete_stage call")
	}
	return spy.planned.Scope, spy.planned.Ports
}

// observedPullRequests is the GitHub API of the capability group; observe,
// when set, changes how GitHub reports a Pull Request.
type observedPullRequests struct {
	mcpgithub.GitHubAPI

	mutex   sync.Mutex
	observe func(*githubapi.PullRequest)
}

func (reads *observedPullRequests) GetPullRequest(ctx context.Context, credential, owner, name string, number int) (githubapi.PullRequest, error) {
	pullRequest, err := reads.GitHubAPI.GetPullRequest(ctx, credential, owner, name, number)
	reads.mutex.Lock()
	observe := reads.observe
	reads.mutex.Unlock()
	if err == nil && observe != nil {
		observe(&pullRequest)
	}
	return pullRequest, err
}

func (reads *observedPullRequests) set(observe func(*githubapi.PullRequest)) {
	reads.mutex.Lock()
	reads.observe = observe
	reads.mutex.Unlock()
}

// readableWorkItems are the memory Work Items, whose reads fail while
// unreadable is set. While ambiguous is set, a fenced write reports an
// unknown commit outcome (repository.ErrOutcomeUnknown) after it stored the
// change, when committed, or without storing it.
type readableWorkItems struct {
	repository.WorkItems

	mutex      sync.Mutex
	unreadable bool
	ambiguous  bool
	committed  bool
}

func (items *readableWorkItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	items.mutex.Lock()
	ambiguous, committed := items.ambiguous, items.committed
	items.mutex.Unlock()
	if !ambiguous {
		return items.WorkItems.SaveFenced(ctx, item, fence)
	}
	if committed {
		if _, err := items.WorkItems.SaveFenced(ctx, item, fence); err != nil {
			return repository.WorkItem{}, err
		}
	}
	return repository.WorkItem{}, fmt.Errorf("commit Work Item %s: connection lost: %w", item.ID, repository.ErrOutcomeUnknown)
}

func (items *readableWorkItems) setAmbiguous(ambiguous, committed bool) {
	items.mutex.Lock()
	items.ambiguous, items.committed = ambiguous, committed
	items.mutex.Unlock()
}

func (items *readableWorkItems) Get(ctx context.Context, id string) (repository.WorkItem, error) {
	items.mutex.Lock()
	unreadable := items.unreadable
	items.mutex.Unlock()
	if unreadable {
		return repository.WorkItem{}, errors.New("the Work Item store is unavailable")
	}
	return items.WorkItems.Get(ctx, id)
}

func (items *readableWorkItems) setUnreadable(unreadable bool) {
	items.mutex.Lock()
	items.unreadable = unreadable
	items.mutex.Unlock()
}

// recordingLedger is a live execution's ledger that keeps every
// reservation. An operation in lost never starts: its execution was lost
// after the reservation and before it ran.
type recordingLedger struct {
	authority execution.TurnAuthority

	mutex        sync.Mutex
	reservations []*mcp.MutationReservation
	lost         map[string]bool
}

func newRecordingLedger(authority execution.TurnAuthority) *recordingLedger {
	return &recordingLedger{authority: authority, lost: map[string]bool{}}
}

func (ledger *recordingLedger) Authority() execution.TurnAuthority { return ledger.authority }
func (*recordingLedger) Validate(context.Context) error            { return nil }

func (ledger *recordingLedger) ReserveMutation(_ context.Context, request mcp.MutationRequest) (mcp.MutationReservation, error) {
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	for _, reservation := range ledger.reservations {
		if reservation.OperationID == request.OperationID {
			return *reservation, nil
		}
	}
	reservation := &mcp.MutationReservation{
		ID:          fmt.Sprintf("20000000-0000-4000-8000-%012d", len(ledger.reservations)+1),
		Provenance:  mcp.MutationProvenance{AgentTurnID: ledger.authority.Key.AgentTurnID, ExecutionEpoch: ledger.authority.Key.ExecutionEpoch},
		OperationID: request.OperationID, ToolName: request.ToolName, Arguments: append(json.RawMessage(nil), request.Arguments...),
		Metadata: request.Metadata, State: mcp.MutationReserved,
	}
	ledger.reservations = append(ledger.reservations, reservation)
	return *reservation, nil
}

func (*recordingLedger) AcknowledgeReplay(context.Context, string, mcp.MutationRequest) error {
	return nil
}

func (ledger *recordingLedger) StartMutation(_ context.Context, id string) error {
	return ledger.update(id, func(reservation *mcp.MutationReservation) error {
		if ledger.lost[reservation.OperationID] {
			return errors.New("the execution was lost before the operation started")
		}
		reservation.State = mcp.MutationInFlight
		return nil
	})
}

func (ledger *recordingLedger) CompleteMutation(_ context.Context, id string, result json.RawMessage) error {
	return ledger.update(id, func(reservation *mcp.MutationReservation) error {
		reservation.State, reservation.Result = mcp.MutationSucceeded, append(json.RawMessage(nil), result...)
		return nil
	})
}

func (ledger *recordingLedger) FailMutation(_ context.Context, id string, cause error) error {
	return ledger.update(id, func(reservation *mcp.MutationReservation) error {
		reservation.State, reservation.LastError = mcp.MutationFailed, cause.Error()
		return nil
	})
}

func (ledger *recordingLedger) MarkMutationUnknown(_ context.Context, id string, cause error) error {
	return ledger.update(id, func(reservation *mcp.MutationReservation) error {
		reservation.State, reservation.LastError = mcp.MutationUnknown, cause.Error()
		return nil
	})
}

func (*recordingLedger) RecordRead(context.Context, mcp.ReadEvidence) error { return nil }

func (ledger *recordingLedger) update(id string, change func(*mcp.MutationReservation) error) error {
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	for _, reservation := range ledger.reservations {
		if reservation.ID == id {
			return change(reservation)
		}
	}
	return fmt.Errorf("no reservation %s", id)
}

func (ledger *recordingLedger) loseBeforeStart(operation string) {
	ledger.mutex.Lock()
	ledger.lost[operation] = true
	ledger.mutex.Unlock()
}

// reservation is the reservation of operation.
func (ledger *recordingLedger) reservation(t *testing.T, operation string) mcp.MutationReservation {
	t.Helper()
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	for _, reservation := range ledger.reservations {
		if reservation.OperationID == operation {
			return *reservation
		}
	}
	t.Fatalf("operation %s was never reserved", operation)
	return mcp.MutationReservation{}
}

// liveTurn is the launched development Turn of a bound Issue with its
// registered MCP capabilities.
type liveTurn struct {
	h            *harness
	ledger       *recordingLedger
	registration mcp.Registration
	grant        []string
	workItem     string
	calls        int
	// claimed is the Turn's claimed execution, as recovery rebuilds it.
	claimed coordinator.ClaimedTurn
}

func newLiveTurn(t *testing.T) *liveTurn {
	t.Helper()
	h := newHarness(t)
	claimed := h.claimed(h.bind(h.openIssue()))
	ledger := newRecordingLedger(claimed.Ledger.Authority())
	claimed.Ledger = ledger
	hooks, err := h.launch(claimed)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := hooks.RegisterCapabilities(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("RegisterCapabilities() error = %v", err)
	}
	t.Cleanup(func() { h.gateway.Revoke(registered.Registration) })
	turn := &liveTurn{h: h, ledger: ledger, registration: registered.Registration, grant: registered.Grant, claimed: claimed}
	turn.post(t, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"coordinator-test","version":"1.0.0"}}}`, http.StatusOK)
	turn.post(t, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`, http.StatusAccepted)
	decoded, err := coordinator.DecodeTurn(claimed.Request.Intent)
	if err != nil {
		t.Fatal(err)
	}
	turn.workItem = decoded.WorkItem
	return turn
}

func (turn *liveTurn) post(t *testing.T, protocolVersion, body string, status int) []byte {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	request.Header.Set("Authorization", turn.registration.Server.Headers[0].Value)
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	if protocolVersion != "" {
		request.Header.Set("MCP-Protocol-Version", protocolVersion)
	}
	response := httptest.NewRecorder()
	turn.h.gateway.ServeHTTP(response, request)
	if response.Code != status {
		t.Fatalf("MCP %s: status = %d, body = %s", body, response.Code, response.Body.String())
	}
	return response.Body.Bytes()
}

// call calls tool with operation and arguments and returns the text of its
// result and whether it is a tool error.
func (turn *liveTurn) call(t *testing.T, tool, operation string, arguments map[string]any) (string, bool) {
	t.Helper()
	turn.calls++
	arguments["operation_id"] = operation
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": turn.calls + 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": arguments},
	})
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result *struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
		Error *struct{ Message string } `json:"error"`
	}
	if err := json.Unmarshal(turn.post(t, mcp.ProtocolVersion, string(body), http.StatusOK), &response); err != nil {
		t.Fatal(err)
	}
	if response.Error != nil || response.Result == nil || len(response.Result.Content) != 1 {
		t.Fatalf("%s: response = %+v, want one tool result", tool, response)
	}
	return response.Result.Content[0].Text, response.Result.IsError
}

// succeed calls tool and fails the test on a tool error.
func (turn *liveTurn) succeed(t *testing.T, tool, operation string, arguments map[string]any) string {
	t.Helper()
	text, failed := turn.call(t, tool, operation, arguments)
	if failed {
		t.Fatalf("%s %s failed: %s", tool, operation, text)
	}
	return text
}

// openChangeProposal publishes the Turn's change and opens its Pull Request.
func (turn *liveTurn) openChangeProposal(t *testing.T) {
	t.Helper()
	turn.succeed(t, mcp.ToolPublishChanges, "publish-1", map[string]any{"message": "Add the greeting"})
	turn.succeed(t, mcp.ToolOpenPR, "open-1", map[string]any{"title": "Add a greeting", "body": "Adds the greeting requested in the Issue."})
}

// declare calls complete_stage with the published outcome.
func (turn *liveTurn) declare(t *testing.T, operation string) (string, bool) {
	t.Helper()
	return turn.call(t, completestage.ToolName, operation, map[string]any{"outcome": "published", "summary": "Added the greeting."})
}

// reconcile reconciles the reservation of operation through the gateway, as
// recovery does, with the scope and ports the coordinator registered for
// the Turn and the Turn's grant.
func (turn *liveTurn) reconcile(t *testing.T, operation string) (mcp.MutationReconciliation, error) {
	t.Helper()
	scope, ports := turn.h.stage.registered(t)
	return turn.h.gateway.ReconcileMutation(context.Background(), mcp.MutationRecovery{Scope: scope, Ports: ports, AllowedTools: turn.grant}, turn.ledger.reservation(t, operation))
}

// recordedOutcome is the outcome recorded on the Work Item's only
// activation.
func (turn *liveTurn) recordedOutcome(t *testing.T) repository.Activation {
	t.Helper()
	item, err := turn.h.workItems.WorkItems.Get(context.Background(), turn.workItem)
	if err != nil {
		t.Fatal(err)
	}
	if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 1 {
		t.Fatalf("Work Item = %+v, want one Attempt with one activation", item)
	}
	return item.Attempts[0].Activations[0]
}

func wantDefinitelyFailed(t *testing.T, reconciliation mcp.MutationReconciliation, err error) {
	t.Helper()
	if err != nil || reconciliation.Disposition != mcp.ReconciliationDefinitelyFailed || len(reconciliation.Result) != 0 || reconciliation.LastError == "" {
		t.Errorf("ReconcileMutation() = %+v, %v, want DEFINITELY_FAILED with its last error", reconciliation, err)
	}
}

// R1: the operation that recorded the declaration is FOUND with the result
// its execution returned.
func TestReconcileFindsTheDeclarationItsOperationRecorded(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	if text, failed := turn.declare(t, "declare-1"); failed {
		t.Fatalf("complete_stage failed: %s", text)
	}
	executed := turn.ledger.reservation(t, "declare-1")
	if executed.State != mcp.MutationSucceeded {
		t.Fatalf("declare-1 = %+v, want it SUCCEEDED", executed)
	}
	if activation := turn.recordedOutcome(t); activation.Outcome != "published" || activation.OutcomeOperation != executed.ID {
		t.Fatalf("activation = %+v, want published recorded by reservation %s", activation, executed.ID)
	}

	reconciliation, err := turn.reconcile(t, "declare-1")
	if err != nil || reconciliation.Disposition != mcp.ReconciliationFound || reconciliation.LastError != "" {
		t.Fatalf("ReconcileMutation() = %+v, %v, want FOUND", reconciliation, err)
	}
	if !equalJSON(t, reconciliation.Result, executed.Result) {
		t.Errorf("reconciled result = %s, want the executed result %s", reconciliation.Result, executed.Result)
	}
}

// R1: an operation whose execution was lost before it ran is DEFINITELY_FAILED
// while no declaration is recorded, and stays so once another operation of
// the Turn records the declaration, which is FOUND.
func TestReconcileFailsAnOperationThatDidNotRecordTheDeclaration(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	turn.ledger.loseBeforeStart("declare-1")
	if text, failed := turn.declare(t, "declare-1"); !failed {
		t.Fatalf("complete_stage of a lost execution = %s, want a tool error", text)
	}
	if activation := turn.recordedOutcome(t); activation.Outcome != "" || activation.OutcomeOperation != "" {
		t.Fatalf("activation = %+v, want no declaration recorded", activation)
	}

	t.Run("none recorded", func(t *testing.T) {
		reconciliation, err := turn.reconcile(t, "declare-1")
		wantDefinitelyFailed(t, reconciliation, err)
	})

	if text, failed := turn.declare(t, "declare-2"); failed {
		t.Fatalf("complete_stage failed: %s", text)
	}
	t.Run("another operation recorded", func(t *testing.T) {
		reconciliation, err := turn.reconcile(t, "declare-1")
		wantDefinitelyFailed(t, reconciliation, err)
	})
	t.Run("the recording operation", func(t *testing.T) {
		reconciliation, err := turn.reconcile(t, "declare-2")
		if err != nil || reconciliation.Disposition != mcp.ReconciliationFound {
			t.Errorf("ReconcileMutation() = %+v, %v, want FOUND", reconciliation, err)
		}
	})
}

// R1: a declaration that cannot be read proves nothing either way.
func TestReconcileProvesNothingWhenTheDeclarationCannotBeRead(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	if text, failed := turn.declare(t, "declare-1"); failed {
		t.Fatalf("complete_stage failed: %s", text)
	}
	turn.h.workItems.setUnreadable(true)
	reconciliation, err := turn.reconcile(t, "declare-1")
	if err == nil || reconciliation.Disposition != "" {
		t.Errorf("ReconcileMutation() = %+v, %v, want an error and no disposition", reconciliation, err)
	}

	turn.h.workItems.setUnreadable(false)
	if reconciliation, err := turn.reconcile(t, "declare-1"); err != nil || reconciliation.Disposition != mcp.ReconciliationFound {
		t.Errorf("ReconcileMutation() once readable = %+v, %v, want FOUND", reconciliation, err)
	}
}

// R2: the Pull Request the Turn opened is no evidence of
// change_proposal_published once it is closed or merged, or when the Pull
// Request of its number is no longer the one the Turn opened. complete_stage
// fails with the evidence failure and records nothing; the same declaration
// holds once GitHub reports the Pull Request open again.
func TestDeclarationRefusesAPullRequestThatIsNotTheOpenOneTheTurnOpened(t *testing.T) {
	for name, observe := range map[string]func(*githubapi.PullRequest){
		"closed":                     func(pullRequest *githubapi.PullRequest) { pullRequest.State = "closed" },
		"merged":                     func(pullRequest *githubapi.PullRequest) { pullRequest.State, pullRequest.Merged = "closed", true },
		"merged while it reads open": func(pullRequest *githubapi.PullRequest) { pullRequest.Merged = true },
		"another Pull Request":       func(pullRequest *githubapi.PullRequest) { pullRequest.ID++ },
	} {
		t.Run(name, func(t *testing.T) {
			turn := newLiveTurn(t)
			turn.openChangeProposal(t)
			turn.h.reads.set(observe)
			text, failed := turn.declare(t, "declare-1")
			if !failed || !strings.Contains(text, "evidence does not hold") {
				t.Errorf("complete_stage = %q, %v, want the evidence failure", text, failed)
			}
			if reservation := turn.ledger.reservation(t, "declare-1"); reservation.State != mcp.MutationFailed || !strings.Contains(reservation.LastError, "stage_outcome_evidence_missing") {
				t.Errorf("declare-1 = %+v, want it FAILED with stage_outcome_evidence_missing", reservation)
			}
			if activation := turn.recordedOutcome(t); activation.Outcome != "" {
				t.Errorf("activation = %+v, want no declaration recorded", activation)
			}

			turn.h.reads.set(nil)
			if text, failed := turn.declare(t, "declare-2"); failed {
				t.Errorf("complete_stage with the open Pull Request failed: %s", text)
			}
		})
	}
}

func equalJSON(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var left, right any
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
		return false
	}
	encodedLeft, _ := json.Marshal(left)
	encodedRight, _ := json.Marshal(right)
	return string(encodedLeft) == string(encodedRight)
}
