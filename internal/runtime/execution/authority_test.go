package execution_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// staticFence is the smallest bound fence: an adapter captures its secret
// lease material privately and exposes only the neutral authority.
type staticFence struct {
	authority execution.TurnAuthority
	err       error
}

func (f staticFence) Authority() execution.TurnAuthority { return f.authority }
func (f staticFence) Validate(context.Context) error     { return f.err }

var _ execution.AuthorityFence = staticFence{}

func TestTurnAuthorityIsCredentialFreeExecutionIdentity(t *testing.T) {
	authority := reflect.TypeFor[execution.TurnAuthority]()
	var fields []string
	for field := range authority.Fields() {
		fields = append(fields, field.Name)
	}
	if !slices.Equal(fields, []string{"Key", "ControlRevision"}) {
		t.Fatalf("TurnAuthority fields = %v, want only the execution Key and control revision", fields)
	}
	if key, _ := authority.FieldByName("Key"); key.Type != reflect.TypeFor[execution.Key]() {
		t.Fatalf("TurnAuthority.Key type = %v, want execution.Key", key.Type)
	}
	if revision, _ := authority.FieldByName("ControlRevision"); revision.Type.Kind() != reflect.Int64 {
		t.Fatalf("TurnAuthority.ControlRevision type = %v, want int64", revision.Type)
	}
}

func TestAuthorityFenceReportsDefiniteLossNeutrally(t *testing.T) {
	want := execution.TurnAuthority{Key: execution.Key{AssignmentID: "participant", AgentSessionID: "session", AgentTurnID: "turn", ExecutionEpoch: 3, RuntimeProfileName: "pi", RuntimeProfileVersion: "2"}, ControlRevision: 7}
	var fence execution.AuthorityFence = staticFence{authority: want, err: fmt.Errorf("adapter fence lost: %w", execution.ErrAuthorityLost)}
	if got := fence.Authority(); got != want {
		t.Fatalf("Authority() = %#v, want %#v", got, want)
	}
	if err := fence.Validate(t.Context()); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("Validate() error = %v, want wrapped ErrAuthorityLost", err)
	}
	// Authority loss is definite. It must never be confused with an uncertain
	// effect, an identity conflict, or a missing resource.
	for _, other := range []error{execution.ErrUnknownEffect, execution.ErrConflict, execution.ErrNotFound, execution.ErrInvalidSpec} {
		if execution.ErrAuthorityLost == nil || errors.Is(execution.ErrAuthorityLost, other) || errors.Is(other, execution.ErrAuthorityLost) {
			t.Fatalf("ErrAuthorityLost is not distinct from %v", other)
		}
	}
}
