package configurabletarget_test

// Round-2 review fix R5: the memory target must not drop a delivery that
// the webhook Processor fails permanently without a trace. Every Run of
// these tests checks, when the test ends, that no delivery failed
// permanently; the scenario that expects one checks exactly that one.
//
// Expected API of package configurabletarget beside MemoryWith (K4):
//
//	// Intake observes the webhook intake of the memory targets built over
//	// it. Its zero value is ready to use, and it is safe for concurrent use.
//	type Intake struct{ ... }
//
//	// PermanentFailures returns the deliveries the webhook Processor
//	// acknowledged as failed and not retryable, in the order it failed them.
//	func (*Intake) PermanentFailures() []PermanentFailure
//
//	// PermanentFailure is one delivery that failed permanently: its
//	// delivery ID, event name, and action, and the text of the cause the
//	// Processor acknowledged.
//	type PermanentFailure struct {
//		DeliveryID, Event, Action string
//		Cause                     string
//	}
//
//	// MemoryObserved is MemoryWith whose targets record their webhook
//	// intake in intake. MemoryWith(repositories) is MemoryObserved with an
//	// Intake nobody reads.
//	func MemoryObserved(repositories repository.Repositories, intake *Intake) scenario.TargetFactory

import (
	"encoding/json"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// observed is the memory target over repositories. When the test ends, it
// fails for every delivery that failed permanently.
func observed(t *testing.T, repositories repository.Repositories) scenario.TargetFactory {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	return configurabletarget.MemoryObserved(repositories, intake)
}

// R5, C6: a binding label without its sender can never be applied, so its
// delivery fails permanently, and the intake records that failure. It has
// no Omnigrex effect. The read-only collaborator's well-formed binding
// label that it copies is ignored, which is no failure.
func TestMalformedBindingFailsPermanently(t *testing.T) {
	intake := &configurabletarget.Intake{}
	run := scenario.New(t, scenario.Config{
		Target: configurabletarget.MemoryObserved(repositorymemory.New(), intake),
		Files:  repositoryFiles(map[string]string{"x": walkingSkeleton}),
	})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	issue := run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
	reader := run.User("rob", fakegithub.Read)
	run.AddLabel(reader, issue, bindingLabelX)
	run.Step()
	if failures := intake.PermanentFailures(); len(failures) != 0 {
		t.Fatalf("permanent failures after the read-only binding label = %+v, want none", failures)
	}

	deliveries := run.GitHub().Deliveries()
	labeled := deliveries[len(deliveries)-1]
	if labeled.Event != "issues" || labeled.Action != "labeled" {
		t.Fatalf("last delivery = %s.%s, want the binding label's issues.labeled", labeled.Event, labeled.Action)
	}
	var payload map[string]any
	if err := json.Unmarshal(labeled.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	delete(payload, "sender")
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	malformed := fakegithub.Delivery{ID: "e0000000-0000-4000-8000-000000000001", Event: "issues", Action: "labeled", Payload: encoded}
	run.Deliver(malformed)
	run.Step()

	failures := intake.PermanentFailures()
	if len(failures) != 1 || failures[0].DeliveryID != malformed.ID || failures[0].Event != "issues" || failures[0].Action != "labeled" || failures[0].Cause == "" {
		t.Errorf("permanent failures = %+v, want the malformed binding's delivery %s with its cause", failures, malformed.ID)
	}
	wantNoOmnigrexEffect(t, run)
}
