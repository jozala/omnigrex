package github_test

// Phase-two slice F2e-3b (r1 correctness nit 1): the GitHub provider's
// recovery reconciles from a *PublicationRecord only, so only the pointer
// is mcp.PublishedMutation: a platform binding that passed a record by
// value would compile and then fail every GitHub tool reconciliation as a
// dependency error. Passing a value must not compile.

import (
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

var _ mcp.PublishedMutation = (*mcpgithub.PublicationRecord)(nil)

func TestOnlyAPublicationRecordPointerIsPublishedMutation(t *testing.T) {
	published := reflect.TypeFor[mcp.PublishedMutation]()
	if reflect.TypeFor[mcpgithub.PublicationRecord]().Implements(published) {
		t.Error("a PublicationRecord value is mcp.PublishedMutation; only the pointer, which recovery reconciles from, may be")
	}
	record := &mcpgithub.PublicationRecord{MutationReservation: mcp.MutationReservation{ID: "reservation-1"}}
	if got := record.PublishedReservation(); got.ID != "reservation-1" {
		t.Errorf("PublishedReservation() = %+v, want the record's reservation", got)
	}
}
