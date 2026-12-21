package configurabletarget_test

// The Dispatcher relays from state, not from the event that woke it (M7-Q58,
// Q63). A newer request for the dispatch Stage drops a queued one as
// SUPERSEDED, so while the Dispatcher waits for its author's answer a
// slice's slice.asks can be replaced by another slice's slice.stopped. The
// dispatcher Profile relays, on every wake, each slice that list_work_items
// shows waiting for an answer or in Human Handoff and that it has not
// relayed yet; the scripted Dispatcher follows that rule.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	s9FirstQuestion  = "Should the greeting file be plain text?"
	s9SecondQuestion = "Should the README link the greeting file?"
	s9SliceStop      = "The greeting's translation is missing; a human must add it."
	s9AuthorQuestion = "Should I start S2 now?"
)

// wantSliceWaiting fails the Dispatcher's Turn unless the slice of number
// waits for an answer or, with handoff, is in Human Handoff: the state the
// Dispatcher relays from.
func (run *s9Run) wantSliceWaiting(number int, handoff bool) scriptedagent.Intent {
	return scriptedagent.Hook(func(ctx context.Context) error {
		item, err := run.read(ctx, number)
		if err != nil {
			return err
		}
		attempt := item.Attempts[len(item.Attempts)-1]
		waiting := slices.ContainsFunc(item.Waits, func(wait repository.Wait) bool { return wait.Open() })
		if handoff && attempt.State != repository.AttemptHumanHandoff || !handoff && !waiting {
			return fmt.Errorf("the slice #%d is %s with Waits %+v, not the state the Dispatcher relays", number, attempt.State, item.Waits)
		}
		return nil
	})
}

func TestDispatcherRelaysASupersededSliceQuestion(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		run.design(s9PlanOne)
		// Issue #2 is the plan's Side Pull Request, so the slices are #3,
		// #4, and #5 in the order the Dispatcher starts them.
		const s1, s3, s4 = 3, 4, 5
		run.Script(dispatcher, starting(s9Slice("S1"))...)
		run.Script(planner, append([]scriptedagent.Intent{getPlan(map[string]any{"level": 1})}, run.ask(run.sliceDefinition, "planning", s9FirstQuestion)...)...)
		// S1's question wakes the Dispatcher, which starts S3 and S4 and asks
		// its author, with S1's relay in its question.
		authorQuestion := fmt.Sprintf("@alice, S1 #%d asks: %s Please answer on #%d.\n\n%s", s1, s9FirstQuestion, s1, s9AuthorQuestion)
		run.Script(dispatcher, append([]scriptedagent.Intent{getPlan(nil), listWorkItems(), s9Slice("S3"), s9Slice("S4")},
			run.ask(run.milestoneDefinition, "dispatch", authorQuestion)...)...)
		// While the Dispatcher waits, S3 asks and S4 stops: S4's
		// slice.stopped supersedes S3's queued slice.asks.
		run.Script(planner, append([]scriptedagent.Intent{getPlan(map[string]any{"level": 1})}, run.ask(run.sliceDefinition, "planning", s9SecondQuestion)...)...)
		run.Script(planner, getPlan(map[string]any{"level": 1}), run.block(run.sliceDefinition, "planning", s9SliceStop))
		run.dispatch()
		for key, want := range map[string]int{"S1": s1, "S3": s3, "S4": s4} {
			if got := run.startedIssue(key); got != want {
				t.Fatalf("%s is #%d, want #%d", key, got, want)
			}
		}

		// The answer resumes the Dispatcher's Turn, still woken by S1's
		// question; it relays S3 and S4 from list_work_items. S4's
		// slice.stopped wakes it once more, and it has nothing new to relay.
		relay := fmt.Sprintf("@alice, S3 #%d asks: %s Please answer on #%d.\n\n@alice, S4 #%d stopped: %s Please resume it on #%d.",
			s3, s9SecondQuestion, s3, s4, s9SliceStop, s4)
		run.Script(dispatcher, scriptedagent.AssessInput("The author answered."), listWorkItems(),
			run.wantSliceWaiting(s3, false), run.wantSliceWaiting(s4, true),
			scriptedagent.FinishWithOutput("dispatched", "Relayed the slices that wait.", relay))
		run.Script(dispatcher, waitingTurn()...)
		run.comment(run.milestone, "/omnigrex answer R1\nNot yet.")

		dispatch := activationsOf(run.latest(run.milestone), "dispatch")
		if !slices.ContainsFunc(dispatch, func(activation repository.Activation) bool {
			return activation.Trigger == "slice.asks" && activation.Dropped == repository.DropSuperseded
		}) {
			t.Fatalf("dispatch activations = %+v, want a slice.asks dropped as SUPERSEDED", dispatch)
		}
		if outcomes := outcomesOf(run.latest(run.milestone), "dispatch"); !slices.Equal(outcomes, []string{"dispatched", "dispatched", "", "waiting"}) {
			t.Errorf("dispatch outcomes = %q, want the start, the relay after the answer, the superseded wake, and waiting on the last wake", outcomes)
		}
		comments := omnigrexCommentsOn(t, run.Run, run.milestone)
		relayed := func(number int, text string) []string {
			var found []string
			for _, body := range comments {
				if strings.Contains(body, fmt.Sprintf("#%d", number)) && strings.Contains(body, text) {
					found = append(found, body)
				}
			}
			return found
		}
		if questions := relayed(s1, s9FirstQuestion); len(questions) != 1 || !strings.Contains(questions[0], s9AuthorQuestion) {
			t.Errorf("S1's relay on the milestone = %q, want it once, in the Dispatcher's question to its author", questions)
		}
		for _, want := range []struct {
			number int
			text   string
		}{{s3, s9SecondQuestion}, {s4, s9SliceStop}} {
			bodies := relayed(want.number, want.text)
			if len(bodies) != 1 {
				t.Errorf("relays of #%d on the milestone = %q, want one", want.number, bodies)
				continue
			}
			if !strings.Contains(bodies[0], "The Dispatcher's update on the slices of this milestone.") || !strings.Contains(bodies[0], "@alice,") || strings.Contains(bodies[0], "@​alice") {
				t.Errorf("relay of #%d = %q, want it in the dispatched status comment with a live mention of the author", want.number, bodies[0])
			}
		}
		if waits := run.item(run.milestone).Waits; slices.ContainsFunc(waits, func(wait repository.Wait) bool { return wait.Open() }) {
			t.Errorf("milestone Waits = %+v, want the author's answer to have closed the Dispatcher's question", waits)
		}
		attempt := run.latest(run.milestone)
		if attempt.State != repository.AttemptActive || slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool {
			return activation.Outcome == "" && activation.Dropped == ""
		}) {
			t.Errorf("milestone Attempt %s with activations %+v, want it idle: every activation decided or dropped", attempt.State, attempt.Activations)
		}
	})
}
