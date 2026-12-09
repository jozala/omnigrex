package collaboration_test

// Phase-two slice V6 integrity review round 4: the refusal of human input
// for the running Participant (D8) and its hint.
//
//   - Scope: a refusal applies only to input for the Participant that runs.
//     An answer to another Participant's open round is queued until that
//     agent next runs, whether the running Stage cannot pause or no Stage
//     runs at all.
//   - Hint: a refused steer names the way out, answering another agent's
//     open question, exactly when another Participant has a published
//     current round whose answer would be queued; never for the running
//     Participant's own rounds, a replaced round, or a round whose
//     publication is not confirmed.

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
)

const (
	refusal = "Not queued: the current Stage cannot pause for human input."
	hint    = "You can still answer another agent's open question"
)

var queuedUntilNextRun = regexp.MustCompile(`queued as A\d+ for the agent it addresses.*next runs`)

// refusedAdmission is the admission of human input while running runs a Stage
// whose input is refused, as the bindings route it.
func refusedAdmission(running, refused string, source int) collaboration.Admission {
	return collaboration.Admission{
		Active: true, Authorized: true, ParticipantID: running, Refusal: refused, Routed: true,
		Actor: collaboration.Actor{ID: "alice"}, Source: collaboration.Source{Channel: "github_issue_comment", ID: fmt.Sprint(source)}, At: time.Now(),
	}
}

// ask records a round of participant, published unless publication is
// "pending" or "failed".
func ask(t *testing.T, state *collaboration.State, id, participant, publication string) collaboration.Round {
	t.Helper()
	round, err := state.Request(id, participant, "turn-"+id, "", []collaboration.Question{{ID: "question-1", Body: "Which greeting?"}})
	if err != nil {
		t.Fatalf("Request(%s) error = %v", id, err)
	}
	switch publication {
	case "pending":
	case "failed":
		if err := state.FailPublication(id); err != nil {
			t.Fatal(err)
		}
	default:
		if err := state.Publish(id, collaboration.Source{Channel: "github_issue_comment", ID: "published-" + id}); err != nil {
			t.Fatal(err)
		}
	}
	return round
}

func TestARefusalForTheRunningParticipantLeavesAnotherParticipantsRoundAnswerable(t *testing.T) {
	for name, running := range map[string]struct{ participant, refusal string }{
		"a running Stage that cannot pause": {"developer", refusal},
		"between activations":               {"", "Not queued: no Stage is running on this Work Item right now."},
	} {
		var state collaboration.State
		round := ask(t, &state, "round-1", "reviewer", "")
		receipt := state.Accept("input-1", collaboration.Command{Kind: "answer", Target: round.Reference, Body: "Keep it short."}, refusedAdmission(running.participant, running.refusal, 1))
		if receipt.ResponseID == "" || !queuedUntilNextRun.MatchString(receipt.Feedback) {
			t.Errorf("%s: answer to the Reviewer's %s = %+v, want it queued until the Reviewer next runs", name, round.Reference, receipt)
			continue
		}
		if len(state.Inputs) != 1 || state.Inputs[0].ParticipantID != "reviewer" {
			t.Errorf("%s: inputs = %+v, want the answer queued for the Reviewer", name, state.Inputs)
		}
		steer := state.Accept("input-2", collaboration.Command{Kind: "steer", Body: "Use English."}, refusedAdmission(running.participant, running.refusal, 2))
		if steer.ResponseID != "" || !strings.HasPrefix(steer.Feedback, running.refusal) {
			t.Errorf("%s: steer = %+v, want it refused with %q", name, steer, running.refusal)
		}
	}
}

func TestTheRefusalHintNamesOnlyAnotherParticipantsAnswerableRound(t *testing.T) {
	for name, tc := range map[string]struct {
		rounds func(*testing.T, *collaboration.State)
		want   bool
	}{
		"no round": {func(*testing.T, *collaboration.State) {}, false},
		"another Participant's published round": {func(t *testing.T, state *collaboration.State) {
			ask(t, state, "round-1", "reviewer", "")
		}, true},
		"another Participant's replaced round and its current one": {func(t *testing.T, state *collaboration.State) {
			ask(t, state, "round-1", "reviewer", "")
			ask(t, state, "round-2", "reviewer", "")
		}, true},
		"another Participant's round awaiting publication": {func(t *testing.T, state *collaboration.State) {
			ask(t, state, "round-1", "reviewer", "pending")
		}, false},
		"another Participant's failed publication": {func(t *testing.T, state *collaboration.State) {
			ask(t, state, "round-1", "reviewer", "failed")
		}, false},
		"the running Participant's own round": {func(t *testing.T, state *collaboration.State) {
			ask(t, state, "round-1", "developer", "")
		}, false},
		"the running Participant's own replaced round and its current one": {func(t *testing.T, state *collaboration.State) {
			ask(t, state, "round-1", "developer", "")
			ask(t, state, "round-2", "developer", "")
		}, false},
		"the running Participant's round and another's awaiting publication": {func(t *testing.T, state *collaboration.State) {
			ask(t, state, "round-1", "developer", "")
			ask(t, state, "round-2", "reviewer", "pending")
		}, false},
	} {
		var state collaboration.State
		tc.rounds(t, &state)
		steer := state.Accept("input-1", collaboration.Command{Kind: "steer", Body: "Use English."}, refusedAdmission("developer", refusal, 1))
		if steer.ResponseID != "" || !strings.HasPrefix(steer.Feedback, refusal) {
			t.Errorf("%s: steer = %+v, want it refused", name, steer)
			continue
		}
		if got := strings.Contains(steer.Feedback, hint); got != tc.want {
			t.Errorf("%s: refusal %q names answering another agent's question: %t, want %t", name, steer.Feedback, got, tc.want)
		}

		// The hint holds exactly when an answer to another Participant's
		// round would be queued.
		answerable := false
		for index, round := range state.Rounds {
			if round.ParticipantID == "developer" {
				continue
			}
			var again collaboration.State
			tc.rounds(t, &again)
			receipt := again.Accept(fmt.Sprintf("answer-%d", index), collaboration.Command{Kind: "answer", Target: round.Reference, Body: "Keep it short."}, refusedAdmission("developer", refusal, 100+index))
			if receipt.ResponseID != "" && again.Rounds[index].Published {
				answerable = true
			}
		}
		if answerable != tc.want {
			t.Errorf("%s: a published round of another Participant is answerable: %t, want %t as the hint says", name, answerable, tc.want)
		}
	}
}
