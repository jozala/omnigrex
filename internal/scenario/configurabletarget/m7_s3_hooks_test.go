package configurabletarget_test

// M7 slice S3 fix round 1 (M7-Q24, Q36, Q39, Q63; design section 3.5),
// beside the acceptance scenarios of m7_s3_test.go: a Work Item without a
// source sends from a waiting outcome and from on_handoff, which only logs;
// the event that on_handoff sends carries the Handoff's cause, its detail
// without the deployment's credential, and the sender's Stage, as the one
// that on_cancel sends carries the Stage; and an event that a source
// refuses logs its refusal.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	noSourceMessage   = "an event sent to the Source Work Item starts nothing: no Dispatcher started this Work Item"
	failedForGood     = "an effect of a Work Item failed for good"
	refusedMessage    = "an emitted event activated no Stage"
	unsubscribedEvent = "an event from a Started Work Item started nothing: no Stage of its Source Work Item subscribes to it with from: started"
)

// records returns the coordinator's log records with message whose name
// attribute is name, or every one with message when name is empty.
func records(intake *configurabletarget.Intake, message, name string) []configurabletarget.LogRecord {
	var found []configurabletarget.LogRecord
	for _, record := range intake.CoordinatorLogs() {
		if record.Message == message && (name == "" || record.Attrs["name"] == name) {
			found = append(found, record)
		}
	}
	return found
}

// A human binds the slice Workflow, so its Work Item has no source. Its
// waiting asks outcome and its on_handoff each send an event to the source:
// the delivery logs it, starts nothing, and fails nothing, so the waiting
// Work Item is not handed off and the handed-off one keeps its BLOCKED
// Handoff.
func TestHookAndWaitingEventsWithoutSourceAreLogged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, outcome, summary, event string
		handoffs                      int
	}{
		{name: "a waiting outcome", outcome: "asks", summary: baseline.Question, event: sliceAsks},
		{name: "on_handoff", outcome: "blocked", summary: "The greeting file is locked.", event: sliceStopped, handoffs: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue, intake := eventRun(t, target, s3Files(s3Milestone(5, sliceFinished), s3Slice(startedBy(byLabel, byMilestone)), nil))
				run.Script(baseline.Developer, scriptedagent.Finish(tc.outcome, tc.summary))
				run.AddLabel(maintainer, issue, sliceLabel)
				run.Step()
				wantBound(t, run)
				settleForADay(run)

				wantIssueAdmissions(t, run, fmt.Sprintf("implement DEVELOPER #%d", issue))
				if got := records(intake, noSourceMessage, tc.event); len(got) != 1 {
					t.Errorf("coordinator log records %q of %s = %+v, want one", noSourceMessage, tc.event, got)
				}
				if got := records(intake, failedForGood, ""); len(got) != 0 {
					t.Errorf("coordinator log records %q = %+v, want none: an event without a source fails nothing", failedForGood, got)
				}
				if got := countLines(omnigrexMutations(run.Effects()), labelAddition(humanHandoffLabel)); got != tc.handoffs {
					t.Errorf("Human Handoff label additions = %d, want %d", got, tc.handoffs)
				}
			})
		})
	}
}

// S1's blocked summary names the deployment's credential. The source's
// Dispatcher wakes with slice.stopped from on_handoff, which names the
// sender's Stage and the Handoff's cause, BLOCKED, and carries its detail
// with the credential redacted.
func TestHandoffEventCarriesTheRedactedDetail(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, sliceStopped), s3Slice(startedBy(byMilestone)), nil))
		dispatchOne(run, "dispatched", 1)
		run.Script(baseline.Developer, scriptedagent.Finish("blocked", "The token "+scenario.ProviderAPIKey+" was refused."))
		startMilestone(t, run, maintainer, source)

		started := wantOneIssueCreatedAndLinked(t, run).Number
		section := wantSourceWoken(t, run, source, sliceStopped, started, "slice", "implement", "BLOCKED")
		if strings.Contains(section, scenario.ProviderAPIKey) || !strings.Contains(section, "[REDACTED]") {
			t.Errorf("the rendered event = %q, want the blocked summary with the credential redacted", section)
		}
		if !strings.Contains(section, "was refused") {
			t.Errorf("the rendered event = %q, want the Handoff's detail", section)
		}
		if !strings.Contains(section, senderStage) {
			t.Errorf("the rendered event = %q, want it from the sender's Stage: %q", section, senderStage)
		}
	})
}

// senderStage is how the rendered event names the Stage implement of the
// Started Work Item that sent it.
const senderStage = "from Stage implement of"

// A human closes S1's Issue while S1 waits for an answer. The source's
// Dispatcher wakes with slice.cancelled from on_cancel, which names the
// Stage of S1's latest activation.
func TestCancelEventNamesTheSendersStage(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, sliceCancelled), s3Slice(startedBy(byMilestone)), nil))
		dispatchOne(run, "dispatched", 1)
		run.Script(baseline.Developer, scriptedagent.Finish("asks", baseline.Question))
		startMilestone(t, run, maintainer, source)
		started := wantOneIssueCreatedAndLinked(t, run).Number
		run.CloseIssue(maintainer, started)
		run.Step()
		settle(run)

		section := wantSourceWoken(t, run, source, sliceCancelled, started, "slice", "implement")
		if !strings.Contains(section, senderStage) {
			t.Errorf("the rendered event = %q, want it from the sender's Stage: %q", section, senderStage)
		}
	})
}

// The source is in Human Handoff when S1 sends slice.finished, which it
// subscribes to: the event is refused ATTEMPT_INACTIVE and logged as
// refused, not as an event that no Stage subscribes to.
func TestRefusedEventFromAStartedWorkItemLogsItsRefusal(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source, intake := eventRun(t, target, s3Files(s3Milestone(5, sliceFinished), s3Slice(startedBy(byMilestone)), nil))
		dispatchOne(run, "blocked", 1)
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
		startMilestone(t, run, maintainer, source)
		wantOneIssueCreatedAndLinked(t, run)

		refused := records(intake, refusedMessage, sliceFinished)
		if len(refused) != 1 || refused[0].Attrs["refusal"] != "ATTEMPT_INACTIVE" || refused[0].Attrs["sender"] == "" {
			t.Errorf("coordinator log records %q = %+v, want one refused ATTEMPT_INACTIVE naming the sender", refusedMessage, refused)
		}
		if got := records(intake, unsubscribedEvent, sliceFinished); len(got) != 0 {
			t.Errorf("coordinator log records %q = %+v, want none: the source subscribes to the event", unsubscribedEvent, got)
		}
	})
}
