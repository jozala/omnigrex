package collaboration_test

// F2b (ledger carry-over from V6 r1 N3): the collaboration domain keeps no
// state that nothing decides on. Authorization of human input belongs to
// the GitHub intake, which ignores an actor below write permission before
// admission (Q16), so an Admission carries no authorization and Accept has
// no unauthorized branch. A wait for human input is the coordinator's
// activation state (repository.WorkItem.Waits), so the collaboration State
// keeps no waiting flag.

import (
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
)

func TestCollaborationKeepsNoDeadAdmissionOrWaitState(t *testing.T) {
	for _, tc := range []struct {
		value any
		field string
	}{
		{collaboration.Admission{}, "Authorized"},
		{collaboration.State{}, "Waiting"},
	} {
		if _, found := reflect.TypeOf(tc.value).FieldByName(tc.field); found {
			t.Errorf("%T still has the field %s, which nothing decides on", tc.value, tc.field)
		}
	}
}

// An input the Work Item admits is accepted on its lifecycle and routing
// alone: Accept asks for no authorization, which the intake already decided.
func TestAcceptAdmitsAnActiveWorkItemsInputWithoutAnAuthorizationFlag(t *testing.T) {
	var s collaboration.State
	receipt := s.Accept("A1", collaboration.Command{Kind: "steer", Body: "Keep the scope small."}, admission("steer"))
	if receipt.ResponseID != "A1" || len(s.Inputs) != 1 || s.Inputs[0].ID != "A1" {
		t.Fatalf("Accept() = %+v with inputs %+v, want A1 admitted", receipt, s.Inputs)
	}
}
