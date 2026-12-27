// Package memoryledger is the in-memory binding of the neutral MCP mutation
// ledger. It implements the same port contract as the PostgreSQL binding
// without a Workflow graph, Store, or GitHub identity. It establishes matching
// port behavior only, not database isolation or durability.
package memoryledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// ErrInvalidTurn reports a Turn that cannot be admitted or is unknown.
var ErrInvalidTurn = errors.New("invalid memory ledger Turn")

// Turn admits one live Turn execution. RetryOfTurnID names the Turn it
// retries; a successor shares that Turn's Session and operation lineage.
type Turn struct {
	Authority     execution.TurnAuthority
	RetryOfTurnID string
}

type turnState struct {
	authority execution.TurnAuthority
	retryOf   string
	lineage   string
	live      bool
	admission bool
	reads     []mcp.ReadEvidence
	replays   map[string]bool
	// returned are the reservations this Turn's ledger returned, its own
	// and those of its retry lineage, which its replays restore from.
	returned map[string]bool
}

// Ledgers owns every Turn and mutation of one in-memory ledger.
type Ledgers struct {
	mutex     sync.Mutex
	turns     map[string]*turnState
	mutations map[string]*mcp.MutationReservation
	byOp      map[string]string
	next      int
}

// New returns an empty in-memory ledger.
func New() *Ledgers {
	return &Ledgers{turns: map[string]*turnState{}, mutations: map[string]*mcp.MutationReservation{}, byOp: map[string]string{}}
}

// Admit binds a ledger to one new live Turn execution with mutation admission open.
func (ledgers *Ledgers) Admit(turn Turn) (mcp.Ledger, error) {
	key := turn.Authority.Key
	if key.AgentSessionID == "" || key.AgentTurnID == "" || key.AssignmentID == "" || key.ExecutionEpoch <= 0 {
		return nil, fmt.Errorf("%w: incomplete authority", ErrInvalidTurn)
	}
	ledgers.mutex.Lock()
	defer ledgers.mutex.Unlock()
	if ledgers.turns[key.AgentTurnID] != nil {
		return nil, fmt.Errorf("%w: duplicate Turn", ErrInvalidTurn)
	}
	lineage := key.AgentTurnID
	if turn.RetryOfTurnID != "" {
		parent := ledgers.turns[turn.RetryOfTurnID]
		if parent == nil || parent.authority.Key.AgentSessionID != key.AgentSessionID || parent.live {
			return nil, fmt.Errorf("%w: retry parent", ErrInvalidTurn)
		}
		lineage = parent.lineage
	}
	ledgers.turns[key.AgentTurnID] = &turnState{
		authority: turn.Authority, retryOf: turn.RetryOfTurnID, lineage: lineage, live: true, admission: true,
		replays: map[string]bool{}, returned: map[string]bool{},
	}
	return &bound{ledgers: ledgers, turnID: key.AgentTurnID}, nil
}

// CloseAdmission stops new mutation admission while authority stays live.
func (ledgers *Ledgers) CloseAdmission(key execution.Key) error {
	ledgers.mutex.Lock()
	defer ledgers.mutex.Unlock()
	turn, err := ledgers.exact(key)
	if err != nil {
		return err
	}
	turn.admission = false
	return nil
}

// Revoke makes the Turn execution's authority stale.
func (ledgers *Ledgers) Revoke(key execution.Key) error {
	ledgers.mutex.Lock()
	defer ledgers.mutex.Unlock()
	turn, err := ledgers.exact(key)
	if err != nil {
		return err
	}
	turn.live, turn.admission = false, false
	return nil
}

// Reads returns the recorded read evidence of one Turn execution in recording order.
func (ledgers *Ledgers) Reads(key execution.Key) []mcp.ReadEvidence {
	ledgers.mutex.Lock()
	defer ledgers.mutex.Unlock()
	turn, err := ledgers.exact(key)
	if err != nil {
		return nil
	}
	reads := make([]mcp.ReadEvidence, len(turn.reads))
	for index, read := range turn.reads {
		read.Request = bytes.Clone(read.Request)
		read.Result = bytes.Clone(read.Result)
		reads[index] = read
	}
	return reads
}

// Unsettled returns the reservations admitted by one Turn execution that have
// not reached a terminal state, in admission order.
func (ledgers *Ledgers) Unsettled(key execution.Key) []mcp.MutationReservation {
	ledgers.mutex.Lock()
	defer ledgers.mutex.Unlock()
	if _, err := ledgers.exact(key); err != nil {
		return nil
	}
	var unsettled []mcp.MutationReservation
	for index := 1; index <= ledgers.next; index++ {
		reservation := ledgers.mutations[fmt.Sprintf("memory-mutation-%d", index)]
		if reservation == nil || reservation.Provenance.AgentTurnID != key.AgentTurnID ||
			reservation.State == mcp.MutationSucceeded || reservation.State == mcp.MutationFailed {
			continue
		}
		unsettled = append(unsettled, clone(*reservation))
	}
	return unsettled
}

// Succeeded reports whether the Turn of key has a SUCCEEDED reservation of
// tool, in any of its execution epochs.
func (ledgers *Ledgers) Succeeded(key execution.Key, tool string) bool {
	ledgers.mutex.Lock()
	defer ledgers.mutex.Unlock()
	for _, reservation := range ledgers.mutations {
		if reservation.Provenance.AgentTurnID == key.AgentTurnID && reservation.ToolName == tool && reservation.State == mcp.MutationSucceeded {
			return true
		}
	}
	return false
}

// Published reports whether a SUCCEEDED publish_changes of the Turn turnID
// moved the branch to head.
func (ledgers *Ledgers) Published(turnID, head string) bool {
	ledgers.mutex.Lock()
	defer ledgers.mutex.Unlock()
	for _, reservation := range ledgers.mutations {
		if reservation.Provenance.AgentTurnID != turnID || reservation.ToolName != mcp.ToolPublishChanges || reservation.State != mcp.MutationSucceeded {
			continue
		}
		var result struct {
			Head    string `json:"head"`
			Changed bool   `json:"changed"`
		}
		if json.Unmarshal(reservation.Result, &result) == nil && result.Changed && result.Head == head {
			return true
		}
	}
	return false
}

// Returned returns a reservation that the ledger of the Turn execution of
// key returned to it, by ReserveMutation or FindMutation, as the PostgreSQL
// binding's ledger keeps the records it returned: the source a replay of an
// earlier Turn's mutation restores from.
func (ledgers *Ledgers) Returned(key execution.Key, id string) (mcp.MutationReservation, bool) {
	ledgers.mutex.Lock()
	defer ledgers.mutex.Unlock()
	turn, err := ledgers.exact(key)
	if err != nil || !turn.returned[id] {
		return mcp.MutationReservation{}, false
	}
	return clone(*ledgers.mutations[id]), true
}

func (ledgers *Ledgers) exact(key execution.Key) (*turnState, error) {
	turn := ledgers.turns[key.AgentTurnID]
	if turn == nil || turn.authority.Key != key {
		return nil, ErrInvalidTurn
	}
	return turn, nil
}

type bound struct {
	ledgers *Ledgers
	turnID  string
}

func (ledger *bound) Authority() execution.TurnAuthority {
	ledger.ledgers.mutex.Lock()
	defer ledger.ledgers.mutex.Unlock()
	return ledger.ledgers.turns[ledger.turnID].authority
}

// lock acquires the ledger and rechecks live authority, as the PostgreSQL
// binding does inside every transaction.
func (ledger *bound) lock(ctx context.Context) (*turnState, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("memory ledger: %w", err)
	}
	ledger.ledgers.mutex.Lock()
	turn := ledger.ledgers.turns[ledger.turnID]
	if !turn.live {
		ledger.ledgers.mutex.Unlock()
		return nil, nil, execution.ErrAuthorityLost
	}
	return turn, ledger.ledgers.mutex.Unlock, nil
}

func (ledger *bound) Validate(ctx context.Context) error {
	_, unlock, err := ledger.lock(ctx)
	if err != nil {
		return err
	}
	unlock()
	return nil
}

func (ledger *bound) ReserveMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, error) {
	if strings.TrimSpace(request.OperationID) == "" || strings.TrimSpace(request.ToolName) == "" {
		return mcp.MutationReservation{}, &mcp.MutationRejection{Cause: errors.New("reserve mutation: operation ID and tool name are required")}
	}
	arguments, err := canonical(request.Arguments)
	if err != nil {
		return mcp.MutationReservation{}, &mcp.MutationRejection{Cause: fmt.Errorf("reserve mutation: request: %w", err)}
	}
	turn, unlock, err := ledger.lock(ctx)
	if err != nil {
		return mcp.MutationReservation{}, err
	}
	defer unlock()
	key := operationKey(turn.lineage, request.ToolName, request.OperationID)
	if id, ok := ledger.ledgers.byOp[key]; ok {
		existing := ledger.ledgers.mutations[id]
		same := bytes.Equal(existing.Arguments, arguments)
		if existing.Provenance.AgentTurnID == ledger.turnID {
			same = same && existing.Metadata == request.Metadata
		} else {
			same = same && ledger.ancestor(turn, existing.Provenance.AgentTurnID)
		}
		if !same {
			return mcp.MutationReservation{}, &mcp.MutationRejection{Cause: mcp.ErrMutationOperationConflict}
		}
		turn.returned[id] = true
		return clone(*existing), nil
	}
	if !turn.admission {
		return mcp.MutationReservation{}, &mcp.MutationRejection{Cause: mcp.ErrMutationAdmissionClosed}
	}
	ledger.ledgers.next++
	reservation := &mcp.MutationReservation{
		ID:          fmt.Sprintf("memory-mutation-%d", ledger.ledgers.next),
		Provenance:  mcp.MutationProvenance{AgentTurnID: ledger.turnID, ExecutionEpoch: turn.authority.Key.ExecutionEpoch},
		OperationID: request.OperationID, ToolName: request.ToolName, Arguments: arguments,
		Metadata: request.Metadata, State: mcp.MutationReserved,
	}
	ledger.ledgers.mutations[reservation.ID] = reservation
	ledger.ledgers.byOp[key] = reservation.ID
	turn.returned[reservation.ID] = true
	return clone(*reservation), nil
}

// FindMutation implements mcp.MutationFinder: the existing reservation of
// the operation in the Turn's lineage, which ReserveMutation would return.
func (ledger *bound) FindMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, bool, error) {
	turn, unlock, err := ledger.lock(ctx)
	if err != nil {
		return mcp.MutationReservation{}, false, err
	}
	defer unlock()
	id, found := ledger.ledgers.byOp[operationKey(turn.lineage, request.ToolName, request.OperationID)]
	if !found {
		return mcp.MutationReservation{}, false, nil
	}
	turn.returned[id] = true
	return clone(*ledger.ledgers.mutations[id]), true, nil
}

func (ledger *bound) AcknowledgeReplay(ctx context.Context, id string, request mcp.MutationRequest) error {
	arguments, err := canonical(request.Arguments)
	if err != nil {
		return fmt.Errorf("acknowledge mutation replay: request: %w", err)
	}
	turn, unlock, err := ledger.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	source := ledger.ledgers.mutations[id]
	if source == nil || ledger.ledgers.byOp[operationKey(turn.lineage, request.ToolName, request.OperationID)] != id ||
		source.Provenance.AgentTurnID == ledger.turnID || !bytes.Equal(source.Arguments, arguments) ||
		source.State != mcp.MutationSucceeded && source.State != mcp.MutationFailed || !ledger.ancestor(turn, source.Provenance.AgentTurnID) {
		return mcp.ErrMutationOperationConflict
	}
	turn.replays[id] = true
	return nil
}

func (ledger *bound) StartMutation(ctx context.Context, id string) error {
	return ledger.transition(ctx, id, []mcp.MutationState{mcp.MutationReserved}, mcp.MutationInFlight, nil, nil)
}

func (ledger *bound) CompleteMutation(ctx context.Context, id string, result json.RawMessage) error {
	canonicalResult, err := canonical(result)
	if err != nil {
		return fmt.Errorf("complete mutation: result: %w", err)
	}
	return ledger.transition(ctx, id, []mcp.MutationState{mcp.MutationInFlight, mcp.MutationReconciling}, mcp.MutationSucceeded, canonicalResult, nil)
}

func (ledger *bound) FailMutation(ctx context.Context, id string, cause error) error {
	if cause == nil {
		return errors.New("fail mutation: cause is nil")
	}
	return ledger.transition(ctx, id, []mcp.MutationState{mcp.MutationReserved, mcp.MutationInFlight, mcp.MutationReconciling}, mcp.MutationFailed, nil, cause)
}

func (ledger *bound) MarkMutationUnknown(ctx context.Context, id string, cause error) error {
	if cause == nil {
		return errors.New("mark mutation unknown: cause is nil")
	}
	return ledger.transition(ctx, id, []mcp.MutationState{mcp.MutationInFlight}, mcp.MutationUnknown, nil, cause)
}

func (ledger *bound) RecordRead(ctx context.Context, read mcp.ReadEvidence) error {
	if strings.TrimSpace(read.ToolName) == "" || read.StartedAt.IsZero() || read.FinishedAt.Before(read.StartedAt) {
		return errors.New("record read invocation: invalid metadata")
	}
	request, err := canonical(read.Request)
	if err != nil {
		return fmt.Errorf("record read invocation: request: %w", err)
	}
	read.Request = request
	if read.LastError == "" {
		if read.Result, err = canonical(read.Result); err != nil {
			return fmt.Errorf("record read invocation: result: %w", err)
		}
	} else if strings.TrimSpace(read.LastError) == "" || len(read.Result) != 0 {
		return errors.New("record read invocation: failed read requires only an error")
	}
	turn, unlock, err := ledger.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	turn.reads = append(turn.reads, read)
	return nil
}

func (ledger *bound) transition(ctx context.Context, id string, from []mcp.MutationState, to mcp.MutationState, result json.RawMessage, cause error) error {
	_, unlock, err := ledger.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	reservation := ledger.ledgers.mutations[id]
	if reservation == nil || reservation.Provenance.AgentTurnID != ledger.turnID {
		return mcp.ErrMutationStateConflict
	}
	for _, state := range from {
		if reservation.State == state {
			reservation.State = to
			reservation.Result = result
			if cause != nil {
				reservation.LastError = cause.Error()
			}
			return nil
		}
	}
	return mcp.ErrMutationStateConflict
}

// ancestor reports whether source is a retry ancestor of turn. Callers hold the lock.
func (ledger *bound) ancestor(turn *turnState, source string) bool {
	for parent := turn.retryOf; parent != ""; parent = ledger.ledgers.turns[parent].retryOf {
		if parent == source {
			return true
		}
	}
	return false
}

func operationKey(lineage, tool, operationID string) string {
	return lineage + "\x00" + tool + "\x00" + operationID
}

func clone(reservation mcp.MutationReservation) mcp.MutationReservation {
	reservation.Arguments = bytes.Clone(reservation.Arguments)
	reservation.Result = bytes.Clone(reservation.Result)
	return reservation
}

func canonical(raw json.RawMessage) (json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, errors.New("invalid JSON")
	}
	return json.Marshal(value)
}
