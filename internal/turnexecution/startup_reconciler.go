package turnexecution

import (
	"context"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

var ErrReconciliationUnstable = errors.New("startup reconciliation did not reach a stable point")

// ErrExecutionNotExpired means the execution's ownership has not expired, so
// it must not be fenced as expired.
var ErrExecutionNotExpired = errors.New("execution ownership is not expired")

// RuntimeDisposition is the durable authority's relationship between one
// execution and a Runtime Process carrying its exact identity.
type RuntimeDisposition string

const (
	// RuntimeActive is an execution that has not yet claimed live ownership.
	RuntimeActive RuntimeDisposition = "ACTIVE"
	// RuntimeLive is an execution whose owner currently holds live authority.
	RuntimeLive RuntimeDisposition = "LIVE"
	// RuntimeExpired is an execution whose owner's authority expired.
	RuntimeExpired RuntimeDisposition = "EXPIRED"
	// RuntimeRecovery is an execution already fenced into durable recovery.
	RuntimeRecovery RuntimeDisposition = "RECOVERY"
	// RuntimeTerminal is an execution that ended.
	RuntimeTerminal RuntimeDisposition = "TERMINAL"
)

// ExpiredExecutions fences executions whose owner's authority expired.
type ExpiredExecutions interface {
	// RecoverNextExpired atomically fences one currently expired execution
	// into durable recovery. False means none was claimable.
	RecoverNextExpired(context.Context) (bool, error)
}

// RuntimeAuthority is the durable authority over discovered Runtime
// Processes. It never inspects or adopts prompt state.
type RuntimeAuthority interface {
	ExpiredExecutions
	// HasRecoverableExpired reports whether any expired execution remains.
	HasRecoverableExpired(context.Context) (bool, error)
	// ClassifyRuntime classifies an exact discovered identity. False means no
	// durable execution has that complete identity.
	ClassifyRuntime(context.Context, execution.Key) (RuntimeDisposition, bool, error)
	// FenceDuplicateRuntime revokes a live exact identity and enters its
	// recovery. Lost authority is classified as execution.ErrAuthorityLost.
	FenceDuplicateRuntime(context.Context, execution.Key) error
	// RecoverExpired fences the exact expired execution into recovery. An
	// execution that has not expired returns ErrExecutionNotExpired.
	RecoverExpired(context.Context, execution.Key) error
}

// RuntimeInventory lists managed Runtime Processes.
type RuntimeInventory interface {
	List(context.Context) (execution.Snapshot, error)
}

// RuntimeCleaner must remove every Runtime Process carrying the supplied exact label identity.
type RuntimeCleaner interface {
	EnsureAbsent(context.Context, execution.Key) error
	execution.OrphanCleaner
}

// MalformedRuntimeCleaner must revalidate that a container is managed before removing it by ID.
type MalformedRuntimeCleaner interface {
	EnsureMalformedAbsent(context.Context, execution.MalformedProcess) error
}

type ReconcilerOptions struct {
	MaxPasses           int
	MaxRuntimeProcesses int
	MaxRecoveries       int
}

type ReconciliationResult struct {
	Passes                    int
	RecoveredAgentTurns       int
	RemovedRuntimeIdentities  int
	RemovedMalformedProcesses int
}

// Reconciler fences expired executions and removes Runtime Processes that the durable authority cannot authorize.
type Reconciler struct {
	turns            RuntimeAuthority
	inventory        RuntimeInventory
	cleaner          RuntimeCleaner
	malformedCleaner MalformedRuntimeCleaner
	options          ReconcilerOptions
}

func NewReconciler(turns RuntimeAuthority, inventory RuntimeInventory, cleaner RuntimeCleaner, malformedCleaner MalformedRuntimeCleaner, options ReconcilerOptions) (*Reconciler, error) {
	if turns == nil || inventory == nil || cleaner == nil || malformedCleaner == nil {
		return nil, errors.New("create startup reconciler: dependencies are required")
	}
	if options.MaxPasses < 2 || options.MaxPasses > 10_000 ||
		options.MaxRuntimeProcesses <= 0 || options.MaxRuntimeProcesses > 1_000_000 ||
		options.MaxRecoveries <= 0 || options.MaxRecoveries > 1_000_000 {
		return nil, errors.New("create startup reconciler: limits are invalid")
	}
	return &Reconciler{
		turns: turns, inventory: inventory, cleaner: cleaner,
		malformedCleaner: malformedCleaner, options: options,
	}, nil
}

// Reconcile returns after two consecutive action-free scans, or fails at a configured bound.
// Existing prompts are never adopted: only a currently live database lease can preserve a process.
func (reconciler *Reconciler) Reconcile(ctx context.Context) (ReconciliationResult, error) {
	var result ReconciliationResult
	actionFreePasses := 0
	for pass := 1; pass <= reconciler.options.MaxPasses; pass++ {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		result.Passes = pass
		actions := 0
		for {
			if result.RecoveredAgentTurns >= reconciler.options.MaxRecoveries {
				more, err := reconciler.turns.HasRecoverableExpired(ctx)
				if err != nil {
					return result, fmt.Errorf("inspect startup Agent Turn recovery bound: %w", err)
				}
				if more {
					return result, fmt.Errorf("%w: recovery limit reached", ErrReconciliationUnstable)
				}
				break
			}
			recovered, err := reconciler.turns.RecoverNextExpired(ctx)
			if err != nil {
				return result, fmt.Errorf("recover expired Agent Turn during startup: %w", err)
			}
			if !recovered {
				break
			}
			result.RecoveredAgentTurns++
			actions++
		}

		snapshot, err := reconciler.inventory.List(ctx)
		if err != nil {
			return result, fmt.Errorf("list managed Runtime Processes during startup: %w", err)
		}
		processCount := len(snapshot.Processes) + len(snapshot.Malformed)
		for _, duplicate := range snapshot.Duplicates {
			processCount += len(duplicate.Resources)
		}
		if processCount > reconciler.options.MaxRuntimeProcesses {
			return result, fmt.Errorf("%w: Runtime Process limit reached", ErrReconciliationUnstable)
		}

		type discoveredIdentity struct {
			duplicate bool
			resources []execution.Ref
		}
		identities := make(map[execution.Key]discoveredIdentity, len(snapshot.Processes)+len(snapshot.Duplicates))
		for _, process := range snapshot.Processes {
			observed := identities[process.Identity]
			observed.resources = append(observed.resources, process.Resource)
			identities[process.Identity] = observed
		}
		for _, duplicate := range snapshot.Duplicates {
			observed := identities[duplicate.Identity]
			observed.duplicate = true
			observed.resources = append(observed.resources, duplicate.Resources...)
			identities[duplicate.Identity] = observed
		}
		for identity, observed := range identities {
			acted, removed, err := reconciler.reconcileIdentity(ctx, identity, observed.duplicate, observed.resources)
			if err != nil {
				return result, err
			}
			if acted {
				actions++
			}
			if removed {
				result.RemovedRuntimeIdentities++
			}
		}
		for _, malformed := range snapshot.Malformed {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if err := reconciler.malformedCleaner.EnsureMalformedAbsent(ctx, malformed); err != nil {
				return result, fmt.Errorf("remove malformed managed Runtime Process %q: %w", malformed.Resource, err)
			}
			actions++
			result.RemovedMalformedProcesses++
		}

		if actions == 0 {
			actionFreePasses++
			if actionFreePasses == 2 {
				return result, nil
			}
		} else {
			actionFreePasses = 0
		}
	}
	return result, ErrReconciliationUnstable
}

func (reconciler *Reconciler) reconcileIdentity(ctx context.Context, identity execution.Key, duplicate bool, resources []execution.Ref) (bool, bool, error) {
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	disposition, found, err := reconciler.turns.ClassifyRuntime(ctx, identity)
	if err != nil {
		return false, false, fmt.Errorf("classify managed Runtime Process: %w", err)
	}
	if !found {
		// The same Turn/epoch may belong to a legitimate execution with another
		// full identity. Physical orphan removal must not create or change its
		// reservation or revocation barrier.
		if err := reconciler.cleaner.EnsureOrphansAbsent(ctx, identity, resources); err != nil {
			return false, false, fmt.Errorf("remove orphan Runtime Process resources: %w", err)
		}
		return true, true, nil
	}
	if found {
		switch disposition {
		case RuntimeLive:
			if duplicate {
				if err := reconciler.turns.FenceDuplicateRuntime(ctx, identity); err != nil {
					if errors.Is(err, execution.ErrAuthorityLost) {
						return true, false, nil
					}
					return false, false, fmt.Errorf("fence duplicate live Runtime Processes: %w", err)
				}
				break
			}
			return false, false, nil
		case RuntimeRecovery:
			if !duplicate {
				return false, false, nil
			}
		case RuntimeExpired:
			err := reconciler.turns.RecoverExpired(ctx, identity)
			if errors.Is(err, ErrExecutionNotExpired) {
				return duplicate, false, nil
			}
			if err != nil {
				return false, false, fmt.Errorf("fence discovered expired Agent Turn: %w", err)
			}
			if !duplicate {
				return true, false, nil
			}
		case RuntimeActive, RuntimeTerminal:
		default:
			return false, false, fmt.Errorf("classify managed Runtime Process: unknown disposition %q", disposition)
		}
	}
	if err := reconciler.cleaner.EnsureAbsent(ctx, identity); err != nil {
		return false, false, fmt.Errorf("remove unauthorized Runtime Process identity: %w", err)
	}
	return true, true, nil
}
