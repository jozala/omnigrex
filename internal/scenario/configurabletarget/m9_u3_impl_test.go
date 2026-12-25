package configurabletarget_test

import (
	"context"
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
// agent goes on, so nobody is asked for the answer twice, and nobody waits for a
// person.
func TestAnAnsweredRoundIsClosedBeforeTheAgentGoesOn(t *testing.T) {
	t.Parallel()
	uiScenario(t, "an-answered-round-is-closed-at-once", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		run.accepts(written(ann, toAnswer, "answer-1", map[string]any{"target": "R1", "answers": []questionAnswer{{Question: "q-file", Text: "a.txt"}}}), ann)
		if rounds := run.asked("W-1"); rounds["R1"] {
			t.Error("the page has R1 open after its answer was accepted")
		}
		if inbox := run.inInbox(); len(inbox) != 0 {
			t.Errorf("the inbox lists %q after the answer was accepted, want nothing, since only the agent's next Turn is missing", inbox)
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

// resumes resumes the Work Item W-1 as Ann, and plays intents as the Developer's
// Turn.
func (run *uiRun) resumes(key string, intents ...scriptedagent.Intent) {
	run.t.Helper()
	run.Script(baseline.Developer, intents...)
	resumed, err := run.core.Act(run.t.Context(), "W-1", configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: ann, Key: key})
	if run.must(err); !resumed.Accepted {
		run.t.Fatalf("resuming W-1 = %+v, want it accepted", resumed)
	}
	run.Step()
}

// proposing is a Workflow whose agent can also stop with a Human Handoff, and end
// without publishing.
func proposing() map[string]string {
	files := inboxFiles()
	files[".omnigrex/workflows/proposal.yaml"] += "      blocked:\n        kind: blocked\n      fine:\n        kind: done\n        ends_attempt: true\n"
	return files
}

// publishesFarewell are the intents of a Turn that publishes a Change Proposal.
func publishesFarewell() []scriptedagent.Intent {
	return []scriptedagent.Intent{scriptedagent.OpenChangeProposal("a farewell", "Implements it."), scriptedagent.Finish("published", "Added it.")}
}

// wantInbox checks what the inbox lists, and the end of the Change Proposal of W-1
// that Omnigrex recorded.
func (run *uiRun) wantInbox(when, end string, want ...string) {
	run.t.Helper()
	if got := run.inInbox(); !slices.Equal(got, want) {
		run.t.Errorf("the inbox %s lists %q, want %q (UI-Q22)", when, got, want)
	}
	if got := run.item(1).ChangeProposalEnd.State; got != end {
		run.t.Errorf("%s the recorded end of the Change Proposal is %q, want %q", when, got, end)
	}
}

// Work that goes on with a Change Proposal which was closed and is open again is in
// the inbox once it completes, whether its agent publishes something more or not:
// also when the Change Proposal was reopened while no work had it, and when no event
// told that it was, before the work goes on or while its agent works.
func TestAChangeProposalThatIsTakenUpAgainIsOpen(t *testing.T) {
	t.Parallel()
	const handedOff, missed, working = "reopened while no work had it", "reopened without an event", "reopened without an event while the agent works"
	publishes := []scriptedagent.Intent{scriptedagent.PublishChanges("Say goodbye."), scriptedagent.Finish("published", "Changed it.")}
	leaves := []scriptedagent.Intent{scriptedagent.Finish("fine", "It is fine as it is.")}
	for name, ends := range map[string][]scriptedagent.Intent{handedOff: publishes, handedOff + ", and nothing published": leaves, missed: leaves, working: publishes} {
		uiScenario(t, "a-change-proposal-taken-up-again-is-open/"+name, proposing(), func(t *testing.T, run *uiRun) {
			run.starts(ann, run.creates(ann, "a farewell"), "proposal", publishesFarewell()...)
			number := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Number
			if name == working {
				ends = append([]scriptedagent.Intent{scriptedagent.Hook(func(ctx context.Context) error {
					if err := run.GitHub().ClosePullRequest(run.bob, number); err != nil {
						return err
					}
					if err := run.StepOthers(ctx); err != nil {
						return err
					}
					run.losesEvents()
					return run.GitHub().ReopenPullRequest(run.bob, number)
				})}, ends...)
			} else {
				run.ClosePullRequest(run.bob, number)
				run.Step()
				run.wantInbox("after the Change Proposal was closed", "closed")
				if name == missed {
					run.losesEvents()
				} else {
					run.resumes("resume-1", scriptedagent.Finish("blocked", "What now?"))
					run.wantInbox("in Human Handoff", "closed", "W-1")
				}
				run.ReopenPullRequest(run.bob, number)
				run.Step()
			}
			run.resumes("resume-2", ends...)
			if pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository); len(pulls) != 1 {
				t.Fatalf("%d Pull Requests are there, want the reopened one alone", len(pulls))
			}
			run.wantInbox("after the work completed with it again", "", "W-1")
		})
	}
}

// An action that works on a Change Proposal finds it open again, too.
func TestAnActionFindsAReopenedChangeProposalOpen(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/x.yaml": askingDefinition + "      fine:\n        kind: done\n        ends_attempt: true\n"}
	uiScenario(t, "an-action-finds-a-reopened-change-proposal-open", files, func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, "a farewell"), "x", scriptedagent.OpenChangeProposal("a farewell", "Implements it."), scriptedagent.Finish("opened", "Opened it."))
		number := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Number
		run.ClosePullRequest(run.bob, number)
		run.Step()
		run.losesEvents()
		run.ReopenPullRequest(run.bob, number)
		run.polishes("W-1", scriptedagent.Finish("fine", "It is fine as it is."))
		run.wantInbox("after the action completed the work", "", "W-1")
	})
}

// polishes runs the action polish on the Work Item reference as Ann, and plays
// intents as the Developer's Turn.
func (run *uiRun) polishes(reference string, intents ...scriptedagent.Intent) {
	run.t.Helper()
	run.Script(baseline.Developer, intents...)
	polished, err := run.core.Act(run.t.Context(), reference, configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "polish", By: ann, Key: "polish-1"})
	if run.must(err); !polished.Accepted {
		run.t.Fatalf("polishing %s = %+v, want it accepted", reference, polished)
	}
	run.Step()
}

// losesEvents loses every later event of GitHub.
func (run *uiRun) losesEvents() {
	run.GitHub().SetWebhookReceiver(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { response.WriteHeader(http.StatusAccepted) }))
}

// The merge of a Workflow's own Stage takes a Work Item that stays open out of the
// inbox, also when the event of the merge is lost.
func TestAMergeOfAStageNeedsNoEvent(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/x.yaml": mergingDefinition(staysOpen, mergedEnds)}
	uiScenario(t, "a-merge-of-a-stage-needs-no-event", files, func(t *testing.T, mirrored *uiRun) {
		run := &lifecycleRun{mirrored.mirrorRun}
		run.create(false)
		run.proposes("published")
		run.approves()
		run.GitHub().BeforeCall(http.MethodPut, fmt.Sprintf("/repos/%s/%s/pulls/1/merge", scenario.Owner, scenario.Repository), mirrored.losesEvents)
		run.start("x", ann)
		if pull := run.GitHub().Projection().PullRequests[0]; !pull.Merged || run.item(1).Closed {
			t.Fatalf("Pull Request = %+v, and W-1 is closed: %t, want it merged and W-1 open", pull, run.item(1).Closed)
		}
		mirrored.wantInbox("after the merge", "merged")
	})
}

// What became of a Change Proposal is recorded as it was, also on a Work Item that
// was closed before.
func TestTheEndOfAChangeProposalIsRecordedAsItWas(t *testing.T) {
	t.Parallel()
	for end, act := range map[string]func(run *uiRun, number int){
		"merged": func(run *uiRun, number int) { run.MergePullRequest(run.bob, number) },
		"closed": func(run *uiRun, number int) { run.ClosePullRequest(run.bob, number) },
	} {
		for name, closed := range map[string]bool{"": false, " of a closed Work Item": true} {
			uiScenario(t, "the-end-of-a-change-proposal/"+end+name, inboxFiles(), func(t *testing.T, run *uiRun) {
				run.starts(ann, run.creates(ann, "a farewell"), "proposal", publishesFarewell()...)
				if closed {
					run.must(run.core.Close(t.Context(), ann, "W-1"))
					run.Step()
				}
				act(run, run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Number)
				run.Step()
				run.wantInbox("after the Change Proposal was "+end, end)
			})
		}
	}
}

// The inbox tells what a person needs now: the last outcome of the Attempt, and
// nothing of a Human Handoff that somebody resumed.
func TestTheInboxTellsTheLatestAlone(t *testing.T) {
	t.Parallel()
	files := inboxFiles()
	files[".omnigrex/workflows/asking.yaml"] = askingDefinition
	needed := func(run *uiRun, reference string) string {
		run.t.Helper()
		var told []string
		for _, entry := range run.inboxOf(ann, "")[reference].Needed {
			told = append(told, entry.Kind+": "+entry.Text)
		}
		return strings.Join(told, "; ")
	}
	uiScenario(t, "the-inbox-tells-the-latest-alone", files, func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, "a licence"), "survey", scriptedagent.Finish("blocked", "Which licence?"))
		run.resumes("resume-1", scriptedagent.Finish("noted", "It is MIT."))
		if got, want := needed(run, "W-1"), "outcome: It is MIT."; got != want {
			t.Errorf("the idle W-1 needs %q, want %q", got, want)
		}
		run.starts(ann, run.creates(ann, "a farewell"), "asking", scriptedagent.OpenChangeProposal("a farewell", "Implements it."), scriptedagent.Finish("opened", "Opened it."))
		run.polishes("W-2", scriptedagent.PublishChanges("Polish it."), scriptedagent.Finish("polished", "Polished it."))
		if got, want := needed(run, "W-2"), "outcome: Polished it."; got != want {
			t.Errorf("the idle W-2 needs %q, want %q", got, want)
		}
	})
}

// told is what the page of W-1 says of the input that it takes now.
type told struct {
	SteeringRefusal string `json:"steering_refusal"`
	Timeline        []struct {
		Reference        string `json:"reference"`
		AmendmentRefusal string `json:"amendment_refusal"`
	} `json:"timeline"`
}
