package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// TurnApplications binds the trusted application hooks of one claimed Turn.
// A coordinator implements it for the Turns of the owners it provisioned.
type TurnApplications interface {
	Bind(TurnExecution) (turnexecution.TurnApplication, error)
}

// TurnExecution is one claimed Turn execution as its coordinator sees it.
type TurnExecution struct {
	// Owner is the provisioned owner of the Turn's Participant.
	Owner   Owner
	Request turnexecution.TurnRequest
	Key     execution.Key
	// Runtime is the Participant's immutable Runtime Profile binding.
	Runtime runtimeprofile.Binding
	// Ledger is the registration-bound mutation ledger of this execution.
	Ledger mcp.Ledger
	// Ports is the capability view of Ledger that MCP registration binds:
	// it backs the GitHub and clarification ports and exposes no Ledger
	// method.
	Ports mcp.TurnPorts
	// Session is a fenced read of the current durable Session.
	Session func(context.Context) (session.Record, error)
}

var _ turnexecution.TurnSource = turnSource{}

// TurnSource binds the execution platform to claimed Turns of every owner:
// each claim is bound to its PostgreSQL authority and to the trusted hooks
// that applications bind to it.
func (store *Store) TurnSource(applications TurnApplications) turnexecution.TurnSource {
	return turnSource{store: store, applications: applications}
}

type turnSource struct {
	store        *Store
	applications TurnApplications
}

// Claim implements turnexecution.TurnSource. A binding that fails leaves the
// claim to expire into recovery, as a lost worker does.
func (source turnSource) Claim(ctx context.Context, owner string, leaseDuration time.Duration, concurrencyLimit int) (turnexecution.Claim, bool, error) {
	if source.applications == nil {
		return turnexecution.Claim{}, false, errors.New("claim Turn execution: no Turn applications")
	}
	lease, acquired, err := source.store.ClaimAndAcquireAgentTurn(ctx, owner, leaseDuration, concurrencyLimit)
	if err != nil || !acquired {
		return turnexecution.Claim{}, false, err
	}
	claimed, err := source.store.bindTurnExecution(ctx, lease)
	if err != nil {
		return turnexecution.Claim{}, false, fmt.Errorf("bind claimed Turn execution: %w", err)
	}
	application, err := source.applications.Bind(claimed.execution)
	if err != nil {
		return turnexecution.Claim{}, false, fmt.Errorf("bind claimed Turn application: %w", err)
	}
	if application == nil {
		return turnexecution.Claim{}, false, errors.New("bind claimed Turn application: no application")
	}
	return turnexecution.Claim{Turn: claimed.turn, Application: application}, true, nil
}

type boundTurnExecution struct {
	turn      turnexecution.Turn
	execution TurnExecution
}

// bindTurnExecution binds the platform authority, the MCP ledger, and the
// immutable request and Runtime Profile binding of one acquired lease.
func (store *Store) bindTurnExecution(ctx context.Context, lease AgentTurnLease) (boundTurnExecution, error) {
	turn, err := store.agentTurnExecution(lease)
	if err != nil {
		return boundTurnExecution{}, err
	}
	ledger, err := store.newTurnLedger(lease)
	if err != nil {
		return boundTurnExecution{}, err
	}
	tx, err := store.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return boundTurnExecution{}, fmt.Errorf("begin claimed Turn read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	request, err := readTurnRequestTx(ctx, tx, lease.ID)
	if err != nil {
		return boundTurnExecution{}, err
	}
	participant, err := scanAgentParticipant(tx.QueryRow(ctx, agentParticipantSelect+` WHERE id = $1`, lease.AgentParticipantID))
	if err != nil {
		return boundTurnExecution{}, fmt.Errorf("read claimed Turn Participant: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return boundTurnExecution{}, fmt.Errorf("commit claimed Turn read: %w", err)
	}
	return boundTurnExecution{turn: turn, execution: TurnExecution{
		Owner: lease.Owner, Request: request, Key: lease.ExecutionKey(), Runtime: participant.RuntimeBinding(),
		Ledger: ledger, Ports: ledger.ports(),
		Session: func(ctx context.Context) (session.Record, error) {
			record, err := store.currentAgentTurnSession(ctx, lease)
			return record, TurnExecutionError(err)
		},
	}}, nil
}

// currentAgentTurnSession reads the current durable Session under the live
// Turn fence, including the CREATING Session of a first launch.
func (store *Store) currentAgentTurnSession(ctx context.Context, lease AgentTurnLease) (session.Record, error) {
	var record session.Record
	err := store.withLockedAgentTurnLeaseOptions(ctx, lease, "read current Agent Session", true, true, func(tx pgx.Tx, _ lockedTurn) error {
		current, err := scanAgentSession(tx.QueryRow(ctx, agentSessionSelect+` WHERE id = $1`, lease.AgentSessionID))
		if err != nil {
			return fmt.Errorf("read current Agent Session: %w", err)
		}
		record = current.SessionRecord()
		return nil
	})
	return record, err
}
