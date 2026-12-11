package webhook

// F2b (ledger carry-over from V6 r1 N3): the intake decides authorization
// itself. A command by an actor below write permission is ignored before
// admission (Q16, TestIssueCommandsIgnoreUnauthorizedActorsWithoutAReceipt),
// so the HumanInput it admits carries no authorization flag that every
// admission would only ever set to true.

import (
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
)

func TestHumanInputCarriesNoAuthorizationFlag(t *testing.T) {
	if _, found := reflect.TypeOf(collaboration.HumanInput{}).FieldByName("Authorized"); found {
		t.Error("HumanInput still has the field Authorized; the intake admits only authorized input, so nothing decides on it")
	}
}
