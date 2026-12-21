package configurabletarget_test

// The Dispatcher relays a slice again when it waits or stops a second time
// (M7-Q28, Q58, Q63). list_work_items reports, with the state of a Started
// Work Item's latest Attempt, its state_since: since when it waits for an
// answer, is in Human Handoff, or is idle. A second wait or stop of the same
// Stage, even with the same cause, has another state_since, so a Dispatcher
// that relays from state tells it from the first, also when a newer event
// replaced the one the slice sent. The scripted Dispatcher (stateRelayer)
// follows the dispatcher Profile: it relays every listed slice that waits,
// is stopped, or is idle, unless it already relayed that slice with the
// same state and state_since, and it quotes nothing that list_work_items
// does not show, since it cannot read a slice's Issue.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// listedAttempt is a Started Work Item as the latest list_work_items result
// of the Dispatcher shows it.
type listedAttempt struct {
	Key, Issue                                   string
	State, HandoffCause, ActiveStage, StateSince string
}

// latestListed parses the Dispatcher's latest list_work_items result.
func (run *s9Run) latestListed() ([]listedAttempt, error) {
	results := toolResults(run.Run, dispatcher, toolListWorkItems)
	if len(results) == 0 {
		return nil, fmt.Errorf("the Dispatcher never called %s", toolListWorkItems)
	}
	var decoded struct {
		WorkItems []struct {
			Key      string `json:"key"`
			WorkItem string `json:"work_item"`
			Attempt  *struct {
				State        string `json:"state"`
				HandoffCause string `json:"handoff_cause"`
				ActiveStage  string `json:"active_stage"`
				StateSince   string `json:"state_since"`
			} `json:"attempt"`
		} `json:"work_items"`
	}
	if err := json.Unmarshal([]byte(results[len(results)-1].Text), &decoded); err != nil {
		return nil, fmt.Errorf("%s answered %q: %w", toolListWorkItems, results[len(results)-1].Text, err)
	}
	var listed []listedAttempt
	for _, item := range decoded.WorkItems {
		entry := listedAttempt{Key: item.Key, Issue: strings.TrimPrefix(item.WorkItem, "Issue ")}
		if item.Attempt != nil {
			entry.State, entry.HandoffCause, entry.ActiveStage, entry.StateSince = item.Attempt.State, item.Attempt.HandoffCause, item.Attempt.ActiveStage, item.Attempt.StateSince
		}
		listed = append(listed, entry)
	}
	return listed, nil
}

// stateRelayer is the scripted Dispatcher's memory of what it relayed: each
// slice by its key, state, and state_since; and of what it read: every
// slice of every list, with its state_since as a time on the scenario's
// clock (since).
type stateRelayer struct {
	run      *s9Run
	created  time.Time
	shifting bool
	relayed  map[string]bool
	read     []observation
}

// observation is a slice as one list_work_items call showed it, with its
// state_since on the scenario's clock.
type observation struct {
	listedAttempt
	since time.Time
}

// newStateRelayer is the relayer of run. A target that advances its clock
// by moving every stored time back (scenario.Run.ShiftsStoredTimes), as the
// PostgreSQL target does, shows a state_since that a later read reads
// earlier by the time the scenario advanced since; the relayer adds that
// time back, so one wait or stop keeps one state_since, as it does in
// production, where no stored time moves.
func newStateRelayer(run *s9Run) *stateRelayer {
	return &stateRelayer{run: run, created: run.Now(), shifting: run.ShiftsStoredTimes(), relayed: map[string]bool{}}
}

// since is the listed state_since on the scenario's clock, zero for none.
func (relayer *stateRelayer) since(listed string) (time.Time, error) {
	if listed == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339Nano, listed)
	if err != nil {
		return time.Time{}, fmt.Errorf("state_since %q is no RFC 3339 time: %w", listed, err)
	}
	if relayer.shifting {
		at = at.Add(relayer.run.Now().Sub(relayer.created))
	}
	return at, nil
}

// observed are the observations of the slice key, in the order of the
// lists that showed it.
func (relayer *stateRelayer) observed(key string) []observation {
	var found []observation
	for _, seen := range relayer.read {
		if seen.Key == key {
			found = append(found, seen)
		}
	}
	return found
}

// relays are the relays of every listed slice that waits, is stopped, or is
// idle, that the Dispatcher has not relayed with the same state and
// state_since, each with what list_work_items shows and a mention of the
// author; it records them as relayed.
func (relayer *stateRelayer) relays() (string, error) {
	listed, err := relayer.run.latestListed()
	if err != nil {
		return "", err
	}
	var lines []string
	for _, slice := range slices.Backward(listed) {
		since, err := relayer.since(slice.StateSince)
		if err != nil {
			return "", err
		}
		relayer.read = append(relayer.read, observation{listedAttempt: slice, since: since})
		switch slice.State {
		case "waiting_for_input", "human_handoff", "idle":
		default:
			continue
		}
		seen := slice.Key + " " + slice.State + " " + since.String()
		if relayer.relayed[seen] {
			continue
		}
		relayer.relayed[seen] = true
		cause := ""
		if slice.HandoffCause != "" {
			cause = " (" + slice.HandoffCause + ")"
		}
		lines = append(lines, fmt.Sprintf("@alice, %s %s is %s%s at %s since %s; please look at %s.",
			slice.Key, slice.Issue, slice.State, cause, slice.ActiveStage, slice.StateSince, slice.Issue))
	}
	return strings.Join(lines, "\n\n"), nil
}

// turn is the Dispatcher's Turn that reads its slices and relays from
// state: with ask, it asks its author ask with the relays in the question;
// otherwise it declares dispatched with the relays, or waiting with none.
func (relayer *stateRelayer) turn(ask string, before ...scriptedagent.Intent) []scriptedagent.Intent {
	return append(before, listWorkItems(), relayer.finish(ask))
}

func (relayer *stateRelayer) finish(ask string) scriptedagent.Intent {
	return scriptedagent.FinishComposed(func() (string, string, string) {
		relays, err := relayer.relays()
		if err != nil {
			// The declaration names the failure, which the test reports.
			return "dispatched", "The relay failed.", err.Error()
		}
		switch {
		case ask != "":
			question := ask
			if relays != "" {
				question = relays + "\n\n" + ask
			}
			return relayer.run.outcomeOfKind(relayer.run.milestoneDefinition, "dispatch", "needs_human_input"), question, ""
		case relays != "":
			return "dispatched", "Relayed the slices that wait.", relays
		default:
			return "waiting", wokenSum, ""
		}
	})
}

// relaysOf are the Omnigrex comments on the milestone that relay the slice
// key, with the state_since each names.
func (run *s9Run) relaysOf(key string) []string {
	relay := regexp.MustCompile(`@alice, ` + regexp.QuoteMeta(key) + ` #\d+ is \S+(?: \(\S+\))? at \S* since (\S*);`)
	var since []string
	for _, body := range omnigrexCommentsOn(run.t, run.Run, run.milestone) {
		for _, match := range relay.FindAllStringSubmatch(body, -1) {
			since = append(since, match[1])
		}
	}
	return since
}

// supersededSenders are the Work Items whose events requested a dispatch
// activation that a newer request dropped as SUPERSEDED.
func (run *s9Run) supersededSenders(trigger string) []string {
	item := run.item(run.milestone)
	var senders []string
	for _, activation := range activationsOf(run.latest(run.milestone), "dispatch") {
		if activation.Trigger != trigger || activation.Dropped != repository.DropSuperseded {
			continue
		}
		for _, event := range item.Events {
			if event.Activation == activation.ID {
				senders = append(senders, event.Sender)
			}
		}
	}
	return senders
}

const (
	s9TranslationStop = "The greeting's translation is missing; a human must add it."
	s9OtherStop       = "The greeting file's location is undecided."
)

// A slice that stops a second time at the same Stage with the same cause,
// whose slice.stopped a newer event replaced while the Dispatcher waited
// for its author, is relayed again, since its state_since changed.
func TestDispatcherRelaysASecondStopWhoseEventWasSuperseded(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		relayer := newStateRelayer(run)
		run.design(s9PlanOne)
		// S1 asks and S3 stops; S1's question wakes the Dispatcher, which
		// relays both and asks its author, so S3's slice.stopped waits.
		run.Script(dispatcher, starting(s9Slice("S1"), s9Slice("S3"))...)
		run.Script(planner, append([]scriptedagent.Intent{getPlan(map[string]any{"level": 1})}, run.ask(run.sliceDefinition, "planning", s9FirstQuestion)...)...)
		run.Script(planner, getPlan(map[string]any{"level": 1}), run.block(run.sliceDefinition, "planning", s9TranslationStop))
		run.Script(dispatcher, relayer.turn(s9AuthorQuestion, getPlan(nil))...)
		run.dispatch()
		s1, s3 := run.startedIssue("S1"), run.startedIssue("S3")
		first := run.relaysOf("S3")
		if len(first) != 1 || first[0] == "" {
			t.Fatalf("relays of S3 = %q, want one in the Dispatcher's question with its state_since; Omnigrex reported %q", first, omnigrexCommentBodies(t, run.Run))
		}

		// A human resumes S3, which stops again at planning with the same
		// cause; then S1's answer makes S1 stop, whose slice.stopped
		// replaces S3's second one.
		run.Script(planner, getPlan(map[string]any{"level": 1}), run.block(run.sliceDefinition, "planning", s9TranslationStop))
		run.AddLabel(run.maintainer, s3, legacyStartLabel)
		run.Step()
		settle(run.Run)
		run.Script(planner, scriptedagent.AssessInput("The maintainer chose plain text."), run.block(run.sliceDefinition, "planning", s9OtherStop))
		run.comment(s1, baseline.Answer)
		if senders := run.supersededSenders("slice.stopped"); !slices.Contains(senders, run.item(s3).ID) || len(senders) != 2 {
			t.Fatalf("senders of the superseded slice.stopped = %q, want S3's first stop and its second, which S1's stop replaced", senders)
		}

		// The author's answer resumes the Dispatcher, which relays S1 and
		// S3 again from list_work_items; S1's stop then wakes it with
		// nothing new.
		run.Script(dispatcher, relayer.turn("", scriptedagent.AssessInput("The author answered."))...)
		run.Script(dispatcher, relayer.turn("")...)
		run.comment(run.milestone, "/omnigrex answer R1\nNot yet.")

		observed := relayer.observed("S3")
		if len(observed) < 2 {
			t.Fatalf("S3 in the Dispatcher's lists = %+v, want it in at least two", observed)
		}
		before, after := observed[0], observed[len(observed)-1]
		for _, entry := range []observation{before, after} {
			if entry.State != "human_handoff" || entry.HandoffCause != "BLOCKED" || entry.ActiveStage != "planning" || entry.StateSince == "" {
				t.Errorf("S3 listed as %+v, want human_handoff, BLOCKED, at planning, with its state_since", entry.listedAttempt)
			}
		}
		if !after.since.After(before.since) {
			t.Errorf("S3's state_since %s after its second stop, want later than %s", after.since, before.since)
		}
		if relays := run.relaysOf("S3"); !slices.Equal(relays, []string{before.StateSince, after.StateSince}) {
			t.Errorf("relays of S3 name state_since %q, want %q: one for each stop", relays, []string{before.StateSince, after.StateSince})
		}
		if outcomes := slices.DeleteFunc(outcomesOf(run.latest(run.milestone), "dispatch"), func(outcome string) bool { return outcome == "" }); !slices.Equal(outcomes, []string{"dispatched", "dispatched", "waiting"}) {
			t.Errorf("dispatch outcomes = %q, want the start, the relays after the answer, and waiting on S1's stop", outcomes)
		}
		for _, body := range omnigrexCommentsOn(t, run.Run, run.milestone) {
			if strings.Contains(body, s9TranslationStop) {
				t.Errorf("a relay on the milestone quotes S3's stop, which the Dispatcher cannot read:\n%s", body)
			}
		}
	})
}

// A slice that asks a second question at the same Stage is relayed again,
// since its state_since changed.
func TestDispatcherRelaysASecondQuestionAtTheSameStage(t *testing.T) {
	t.Parallel()
	onIssuesTargets(t, func(t *testing.T, target issuesTarget) {
		run := newS9Run(t, target)
		relayer := newStateRelayer(run)
		run.design(s9PlanOne)
		run.Script(dispatcher, starting(s9Slice("S3"))...)
		run.Script(planner, append([]scriptedagent.Intent{getPlan(map[string]any{"level": 1})}, run.ask(run.sliceDefinition, "planning", s9FirstQuestion)...)...)
		run.Script(dispatcher, relayer.turn("")...)
		run.dispatch()
		s3 := run.startedIssue("S3")

		run.Script(planner, scriptedagent.AssessInput("The maintainer chose plain text."), scriptedagent.Ask("question-2", s9SecondQuestion),
			scriptedagent.Finish(run.outcomeOfKind(run.sliceDefinition, "planning", "needs_human_input"), s9SecondQuestion))
		run.Script(dispatcher, relayer.turn("")...)
		run.comment(s3, baseline.Answer)

		listed := relayer.observed("S3")
		if len(listed) != 2 {
			t.Fatalf("S3 in the Dispatcher's lists = %+v, want it in two", listed)
		}
		for _, entry := range listed {
			if entry.State != "waiting_for_input" || entry.ActiveStage != "planning" || entry.StateSince == "" {
				t.Errorf("S3 listed as %+v, want waiting_for_input at planning with its state_since", entry.listedAttempt)
			}
		}
		if !listed[1].since.After(listed[0].since) {
			t.Errorf("S3's state_since %s at its second question, want later than %s", listed[1].since, listed[0].since)
		}
		if relays := run.relaysOf("S3"); !slices.Equal(relays, []string{listed[0].StateSince, listed[1].StateSince}) {
			t.Errorf("relays of S3 name state_since %q, want one for each question", relays)
		}
		if outcomes := outcomesOf(run.latest(run.milestone), "dispatch"); !slices.Equal(outcomes, []string{"dispatched", "dispatched", "dispatched"}) {
			t.Errorf("dispatch outcomes = %q, want the start and a relay of each question", outcomes)
		}
	})
}
