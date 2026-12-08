package execution

import (
	"context"
	"errors"
)

// TurnAuthority is the credential-free identity of one live Turn execution.
// It never contains an owner token, job lease token, or Workflow interpretation.
type TurnAuthority struct {
	Key             Key   // Participant, Session, Turn, execution epoch, Runtime Profile
	ControlRevision int64 // Session control revision the execution was admitted under
}

// AuthorityFence validates one bound TurnAuthority. The adapter that claimed
// execution constructs it with the secret lease material captured privately;
// core packages only hold the interface. Validate checks the complete current
// authority chain (lease, epoch, control revision, and the Participant and
// Session eligibility enforced by the PostgreSQL adapter).
//
// Validate is only for standalone checks that write nothing. Mutating
// operations bound to the same authority re-check it inside their own
// transaction; a prior Validate call is never a substitute.
type AuthorityFence interface {
	Authority() TurnAuthority
	Validate(context.Context) error
}

// ErrAuthorityLost reports that the bound authority is stale, revoked, or
// expired. Adapters wrap their concrete fence errors with it. It is definite
// loss of authority, never an uncertain dependency failure.
var ErrAuthorityLost = errors.New("execution authority lost")
