package configurabletarget_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// What the implementation of M9 slice U3 decided beside its acceptance tests.

// inInbox are the references of Ann's inbox, in its order.
func (run *uiRun) inInbox() []string {
	run.t.Helper()
	response := run.request(proxied, nil, http.MethodGet, inboxPath, signedIn(ann))
	var inbox struct {
		Entries []inboxItem `json:"entries"`
	}
	run.must(json.Unmarshal(response.Body.Bytes(), &inbox))
	references := []string{}
	for _, entry := range inbox.Entries {
		references = append(references, entry.WorkItem.Reference)
	}
	return references
}

// The inbox lists first what waits longest for a person, whatever its number, its
// state, and the start of its work.
func TestTheInboxListsTheLongestWaitingFirst(t *testing.T) {
	t.Parallel()
	uiScenario(t, "the-inbox-lists-the-longest-waiting-first", inboxFiles(), func(t *testing.T, run *uiRun) {
		for _, title := range []string{"One", "Two", "Three"} {
			run.creates(ann, title)
		}
		run.starts(ann, "W-2", "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked."))
		run.AdvanceClock(time.Minute)
		run.starts(ann, "W-3", "survey", scriptedagent.Finish("noted", "Fine."))
		run.AdvanceClock(time.Minute)
		run.starts(ann, "W-1", "survey", scriptedagent.Finish("blocked", "Stuck."))
		if got := run.inInbox(); !slices.Equal(got, []string{"W-2", "W-3", "W-1"}) {
			t.Errorf("the inbox lists %q, want W-2, W-3, W-1, the longest waiting first", got)
		}
		run.AdvanceClock(time.Minute)
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read it."), scriptedagent.Finish("noted", "Noted."))
		run.accepts(written(ann, toSteer, "steer-1", map[string]string{"text": "Go on."}).on("W-2"), ann)
		run.Step()
		if got := run.inInbox(); !slices.Equal(got, []string{"W-3", "W-1", "W-2"}) {
			t.Errorf("the inbox lists %q after W-2 went on, want it last", got)
		}
	})
}

// on is write to the Work Item reference instead of W-1.
func (write writing) on(reference string) writing {
	write.to = reference + write.to[len("W-1"):]
	return write
}

// A question round is no longer open once somebody answered it, also before the
// agent goes on, so nobody is asked for the answer twice.
func TestAnAnsweredRoundIsClosedBeforeTheAgentGoesOn(t *testing.T) {
	t.Parallel()
	uiScenario(t, "an-answered-round-is-closed-at-once", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		run.accepts(written(ann, toAnswer, "answer-1", map[string]any{"target": "R1", "answers": []questionAnswer{{Question: "q-file", Text: "a.txt"}}}), ann)
		if rounds := run.asked("W-1"); rounds["R1"] {
			t.Error("the page has R1 open after its answer was accepted")
		}
		if item, found := run.inboxOf(ann, "")["W-1"]; found && len(item.Needed) != 0 {
			t.Errorf("the inbox says that W-1 needs %+v after its answer was accepted", item.Needed)
		}
	})
}

// A completed Work Item leaves the inbox when its Change Proposal is closed, comes
// back when that is reopened, and is in it again with another Change Proposal
// after the first one was closed.
func TestAReopenedOrReplacedChangeProposalIsOpen(t *testing.T) {
	t.Parallel()
	uiScenario(t, "a-reopened-or-replaced-change-proposal-is-open", inboxFiles(), func(t *testing.T, run *uiRun) {
		propose := func(title string) []scriptedagent.Intent {
			return []scriptedagent.Intent{scriptedagent.OpenChangeProposal(title, "Implements it."), scriptedagent.Finish("published", "Added it.")}
		}
		wantInbox := func(when string, want ...string) {
			t.Helper()
			if got := run.inInbox(); !slices.Equal(got, want) {
				t.Errorf("the inbox %s lists %q, want %q (UI-Q22)", when, got, want)
			}
		}
		run.starts(ann, run.creates(ann, "a farewell"), "proposal", propose("a farewell")...)
		number := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Number
		wantInbox("with an open Change Proposal", "W-1")
		run.ClosePullRequest(run.bob, number)
		run.Step()
		wantInbox("after it was closed")
		run.ReopenPullRequest(run.bob, number)
		run.Step()
		wantInbox("after it was reopened", "W-1")
		run.ClosePullRequest(run.bob, number)
		run.Step()
		run.Script(baseline.Developer, propose("another farewell")...)
		resumed, err := run.core.Act(t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: ann, Key: "resume-1"})
		if run.must(err); !resumed.Accepted {
			t.Fatalf("resuming W-1 = %+v, want it accepted", resumed)
		}
		run.Step()
		if listed := run.listed("?state=completed"); listed["W-1"].ChangeProposal.URL == "" || strings.HasSuffix(listed["W-1"].ChangeProposal.URL, fmt.Sprintf("/%d", number)) {
			t.Fatalf("the Work Items %+v are completed, want W-1 with its second Change Proposal", listed)
		}
		wantInbox("after another one replaced it", "W-1")
	})
}

// A repeated key tells whether the person who repeats it acted first, or somebody
// else, who may have the same name.
func TestARepeatedWriteTellsThePersonFromANamesake(t *testing.T) {
	t.Parallel()
	uiScenario(t, "a-repeated-write-tells-the-person-from-a-namesake", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		namesake := ann
		namesake.ExternalID = "ann.other"
		for _, given := range []struct {
			to   string
			body any
		}{
			{toComment, map[string]string{"text": "Thank you."}},
			{toAnswer, map[string]any{"target": "R1", "answers": []questionAnswer{{Question: "q-file", Text: "a.txt"}}}},
		} {
			for _, by := range []struct {
				person   configurabletarget.Person
				repeated string
			}{{ann, ""}, {ann, "by_you"}, {namesake, "by_somebody_else"}} {
				response := run.writes(written(by.person, given.to, "key-"+given.to, given.body))
				var result struct {
					Accepted bool   `json:"accepted"`
					Repeated string `json:"repeated"`
				}
				run.must(json.Unmarshal(response.Body.Bytes(), &result))
				if !result.Accepted || result.Repeated != by.repeated {
					t.Errorf("%s by %s = %s, want it accepted and repeated %q", given.to, by.person.ExternalID, response.Body, by.repeated)
				}
			}
		}
	})
}
