package scenario_test

// Inbox receipts (F0b review). A replayed delivery may leave the effects
// unchanged for two different reasons: the target's inbox deduplicated it by
// delivery ID, or the target processed it again and its Workflow absorbed it.
// Effects cannot tell them apart, so every target reports its inbox
// decisions through the neutral Target.Receipts method, and Run.Receipts
// returns them:
//
//   - One scenario.Receipt per delivery that the target's webhook endpoint
//     authenticated and offered to its inbox, in arrival order, with the
//     delivery ID and Accepted, which is false when the inbox already held
//     that delivery ID and stored nothing.
//   - A delivery the endpoint rejects, such as one with a forged signature,
//     reaches no inbox and has no receipt.
//
// Receipts are no transcript effect, so goldens do not change with them.

import (
	"net/http"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func TestTargetReportsInboxReceiptsPerDelivery(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	activate(run, scriptedagent.Comment("Probe agent reporting."), scriptedagent.Finish("done", "Probe finished."))
	delivery := labeledDelivery(t, run, "omnigrex:run")

	if status := run.DeliverWithSignature(delivery, "sha256=forged"); status != http.StatusUnauthorized {
		t.Fatalf("forged delivery status = %d, want %d", status, http.StatusUnauthorized)
	}
	run.Redeliver(delivery.ID)
	run.Redeliver(delivery.ID)
	run.Step()

	var want []scenario.Receipt
	for _, sent := range run.GitHub().Deliveries() {
		want = append(want, scenario.Receipt{DeliveryID: sent.ID, Accepted: true})
	}
	want = append(want, scenario.Receipt{DeliveryID: delivery.ID}, scenario.Receipt{DeliveryID: delivery.ID})
	if got := run.Receipts(); !slices.Equal(got, want) {
		t.Fatalf("receipts = %+v, want each fake delivery accepted once and both replays deduplicated %+v", got, want)
	}
}
