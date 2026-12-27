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

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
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

// A Review and a label on a reopened Change Proposal that no work has any more give
// it back to the work as an open one, though no event told W-1 of the reopening.
func TestATriggerOnAReopenedChangeProposalFindsItOpen(t *testing.T) {
	t.Parallel()
	files := proposing()
	files[".omnigrex/workflows/proposal.yaml"] += `      noted:
        kind: done
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item]
    triggers:
      - review: changes_requested
      - github_label: ` + polishActionLabel + `
        on: change_proposal
    outcomes:
      fine:
        kind: done
        ends_attempt: true
`
	for name, triggers := range map[string]func(run *uiRun, number int){
		"a Review in Omnigrex": func(run *uiRun, _ int) {
			_, err := run.observed.SubmitReview(run.t.Context(), "W-1", configurabletarget.ReviewSubmission{Person: ann, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: "Shorten it."})
			run.must(err)
		},
		"a label on GitHub": func(run *uiRun, number int) { run.AddLabel(run.bob, number, polishActionLabel) },
	} {
		uiScenario(t, "a-trigger-on-a-reopened-change-proposal/"+name, files, func(t *testing.T, run *uiRun) {
			run.creates(ann, "a farewell")
			// Omnigrex ignores a label for a Work Item without an Issue.
			run.must(run.core.LinkIssue(t.Context(), ann, "W-1", run.openIssueAfter(run.GitHub(), 0, "a farewell", "Please.")))
			run.Step()
			run.starts(ann, "W-1", "proposal", publishesFarewell()...)
			number := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Number
			run.ClosePullRequest(run.bob, number)
			run.Step()
			run.resumes("resume-1", scriptedagent.Finish("noted", "What now?"))
			run.ReopenPullRequest(run.bob, number)
			run.Step()
			if item := run.item(1); len(item.ChangeProposal) != 0 || item.ChangeProposalEnd.State != "closed" {
				t.Fatalf("W-1 has the Change Proposal %s with the end %+v, want none, and the closed one as ended", item.ChangeProposal, item.ChangeProposalEnd)
			}
			run.Script(baseline.Developer, scriptedagent.Finish("fine", "It is fine as it is."))
			triggers(run, number)
			run.Step()
			run.wantInbox("after the work completed with it again", "", "W-1")
		})
	}
}

// A Change Proposal that was closed while its agent works is no outcome of the
// Stage, and stays recorded as closed.
func TestAClosedChangeProposalIsNotDeclaredOpen(t *testing.T) {
	t.Parallel()
	uiScenario(t, "a-closed-change-proposal-is-not-declared-open", proposing(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, "a farewell"), "proposal", scriptedagent.OpenChangeProposal("a farewell", "Implements it."),
			scriptedagent.Declare("blocked", "Wait."), scriptedagent.Finish("blocked", "Wait."))
		number := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Number
		run.resumes("resume-1", scriptedagent.PublishChanges("Say goodbye."), scriptedagent.Hook(func(ctx context.Context) error {
			if err := run.GitHub().ClosePullRequest(run.bob, number); err != nil {
				return err
			}
			return run.StepOthers(ctx)
		}), scriptedagent.Declare("published", "Changed it."), scriptedagent.Finish("fine", "Somebody closed it."))
		run.wantInbox("after the work completed", "closed")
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

// A merge Stage that merged nothing ends no Change Proposal.
func TestAConflictOfAMergeStageEndsNoChangeProposal(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/x.yaml": mergingDefinition(staysOpen, mergedEnds)}
	uiScenario(t, "a-conflict-ends-no-change-proposal", files, func(t *testing.T, mirrored *uiRun) {
		run := &lifecycleRun{mirrored.mirrorRun}
		run.create(false)
		run.proposes("published")
		run.approves(scriptedagent.Hook(func(context.Context) error { return run.GitHub().SetMergeability(run.proposal(), "dirty") }))
		run.start("x", ann)
		if outcomes := outcomesOf(run.item(1).Attempts[0], "merge"); !slices.Equal(outcomes, []string{"conflicted"}) {
			t.Fatalf("the outcomes of the merge Stage are %q, want conflicted", outcomes)
		}
		mirrored.wantInbox("after the conflict", "", "W-1")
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

// answersText is an answer to the question about the file.
func answersText(text string) map[string]any {
	return map[string]any{"target": "R1", "answers": []questionAnswer{{Question: "q-file", Text: text}}}
}

// The page tells whether an instruction and an amendment of an input are accepted
// now, and why not, as the core then decides it (UI-Q12), without the Code Host.
func TestThePageTellsWhatInputIsRefused(t *testing.T) {
	t.Parallel()
	uiScenario(t, "the-page-tells-what-input-is-refused", inboxFiles(), func(t *testing.T, run *uiRun) {
		submissions := 0
		// decided checks what the page tells of steering, and of amending A1 unless
		// amends is "", against what the core decides, and returns the reasons.
		decided := func(when string, steers, amends bool) {
			t.Helper()
			var page told
			requests := len(run.GitHub().Requests())
			run.read(proxied, workItemsPath+"/W-1", signedIn(ann), &page)
			if asked := run.GitHub().Requests()[requests:]; len(asked) != 0 {
				t.Errorf("%s: the page asked GitHub %+v", when, asked)
			}
			refusals := map[string]string{toSteer: page.SteeringRefusal}
			for _, entry := range page.Timeline {
				if entry.Reference == "A1" {
					refusals[toAmend] = entry.AmendmentRefusal
				}
			}
			for to, accepted := range map[string]bool{toSteer: steers, toAmend: amends} {
				refusal, told := refusals[to]
				if to == toAmend && !told {
					continue
				}
				if (refusal == "") != accepted {
					t.Errorf("%s: the page refuses %s because %q, want it accepted: %t", when, to, refusal, accepted)
				}
				if accepted {
					continue
				}
				submissions++
				body := map[string]string{"text": "Be brief."}
				if to == toAmend {
					body["target"] = "A1"
				}
				if got := run.decides(written(ann, to, fmt.Sprintf("refused-%d", submissions), body)); got.Accepted || !strings.HasSuffix(got.Reason, refusal) {
					t.Errorf("%s: %s = %+v, want it refused as the page tells: %q", when, to, got, refusal)
				}
			}
		}
		run.creates(ann, unlinkedTitle)
		decided("before the start", false, false)
		run.starts(ann, "W-1", "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		decided("while the agent waits", true, false)
		run.accepts(written(ann, toAnswer, "answer-1", answersText("a.txt")), ann)
		decided("with an answer", true, true)
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read it."), scriptedagent.Finish("noted", "Noted."))
		run.Step()
		decided("while the work is idle", false, true)
		if reason := run.decides(written(ann, toSteer, "steer-idle", map[string]string{"text": "Be brief."})).Reason; strings.Contains(reason, "reference") || strings.Contains(reason, "another agent") {
			t.Errorf("steering is refused with %q, want nothing that the page has no form for", reason)
		}
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.Step()
		decided("once the Work Item is closed", false, false)
	})
}

// late is what Omnigrex decided about an input, with whether its agent has yet to
// run.
type late struct {
	Accepted       bool   `json:"accepted"`
	Reason         string `json:"reason"`
	DeliveredLater bool   `json:"delivered_later"`
}

func (run *uiRun) late(write writing) late {
	run.t.Helper()
	response := run.writes(write)
	run.wantStatus("an input", write, response, http.StatusOK)
	var result late
	run.must(json.Unmarshal(response.Body.Bytes(), &result))
	return result
}

// Two people who answer one round while its agent waits are both read. After the
// agent went on, an answer and an amendment are accepted, and say that the agent
// reads them when it next runs. Once the Attempt ended, nobody would read them, so
// they are refused, also while the agent of the next Attempt waits (UI-Q10).
func TestInputForAnAgentThatWentOn(t *testing.T) {
	t.Parallel()
	uiScenario(t, "input-for-an-agent-that-went-on", inboxFiles(), func(t *testing.T, run *uiRun) {
		amended := map[string]string{"target": "A1", "text": "Call it c.txt."}
		wants := func(when string, write writing, want late) {
			t.Helper()
			got := run.late(write)
			if (got.Reason == "") != want.Accepted {
				t.Errorf("%s: %s has the reason %q", when, write.to, got.Reason)
			}
			if got.Reason = ""; got != want {
				t.Errorf("%s: %s = %+v, want %+v", when, write.to, got, want)
			}
		}
		read, readLater := late{Accepted: true}, late{Accepted: true, DeliveredLater: true}

		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		wants("while the agent waits", written(ann, toAnswer, "answer-ann", answersText("ann.txt")), read)
		wants("while the agent waits", written(carl, toAnswer, "answer-carl", answersText("carl.txt")), read)
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read it."), scriptedagent.Finish("noted", "Noted."))
		run.Step()
		if prompt := run.wantTurns(2); !strings.Contains(prompt, "ann.txt") || !strings.Contains(prompt, "carl.txt") {
			t.Errorf("the agent does not get both answers:\n%s", prompt)
		}

		wants("after the agent went on", written(carl, toAnswer, "answer-late", answersText("b.txt")), readLater)
		wants("after the agent went on", written(carl, toAmend, "amend-late", amended), readLater)
		wants("after the agent went on, repeated", written(carl, toAmend, "amend-late", amended), readLater)

		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.Step()
		run.must(run.core.Reopen(t.Context(), ann, "W-1"))
		run.Step()
		run.resumes("resume-1", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked again."))
		if state := run.item(1).Attempts[1].State; state != repository.AttemptActive {
			t.Fatalf("the second Attempt is %s, want it to wait", state)
		}
		wants("in the next Attempt", written(carl, toAnswer, "answer-old", answersText("d.txt")), late{})
		wants("in the next Attempt", written(carl, toAmend, "amend-old", amended), late{})
	})
}

// An amendment of an instruction reaches its agent also after a resume of the same
// Workflow, and is not for later any more once it was read. After another Workflow
// started, that agent never runs again, so the amendment is refused, and the page
// says so before (UI-Q10, UI-Q12).
func TestAnAmendmentForAnAgentThatNeverRunsAgainIsRefused(t *testing.T) {
	t.Parallel()
	files := inboxFiles()
	files[".omnigrex/workflows/asking.yaml"] = askingDefinition
	uiScenario(t, "an-amendment-for-an-agent-that-never-runs-again", files, func(t *testing.T, run *uiRun) {
		amends := func(when, key string, want late) string {
			t.Helper()
			got := run.late(written(ann, toAmend, key, map[string]string{"target": "A1", "text": "Amended by " + key + "."}))
			reason := got.Reason
			if got.Reason = ""; got != want || (reason == "") != want.Accepted {
				t.Errorf("%s: an amendment = %+v with the reason %q, want %+v", when, got, reason, want)
			}
			return reason
		}
		reads := func(intents ...scriptedagent.Intent) []scriptedagent.Intent {
			return append([]scriptedagent.Intent{scriptedagent.AssessInputUnresolved("Read it.")}, intents...)
		}
		wantsRead := func(turn int, key string) {
			t.Helper()
			if prompt := run.wantTurns(turn); !strings.Contains(prompt, "Amended by "+key+".") {
				t.Errorf("the agent does not get the amendment %s:\n%s", key, prompt)
			}
		}
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		run.accepts(written(ann, toSteer, "steer-1", map[string]string{"text": "Be brief."}), ann)
		run.Script(baseline.Developer, reads(scriptedagent.Finish("noted", "Noted."))...)
		run.Step()
		amends("while the work is idle", "one", late{Accepted: true, DeliveredLater: true})
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.Step()
		run.must(run.core.Reopen(t.Context(), ann, "W-1"))
		run.Step()
		run.resumes("resume-1", reads(askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked again."))...)
		wantsRead(3, "one")
		amends("repeated after its agent read it", "one", late{Accepted: true})
		amends("while its agent waits in the next Attempt", "two", late{Accepted: true})
		run.Script(baseline.Developer, reads(scriptedagent.Finish("finished", "Finished."))...)
		run.Step()
		wantsRead(4, "two")

		run.starts(ann, "W-1", "asking", askRound(t, greetingRound), scriptedagent.Finish("needs_input", "Asked about the greeting."))
		reason := amends("while the agent of another Workflow waits", "three", late{})
		var page told
		run.read(proxied, workItemsPath+"/W-1", signedIn(ann), &page)
		for _, entry := range page.Timeline {
			if entry.Reference == "A1" && (reason == "" || entry.AmendmentRefusal != reason) {
				t.Errorf("the page refuses to amend A1 because %q, want %q, as Omnigrex does", entry.AmendmentRefusal, reason)
			}
		}
		if page.SteeringRefusal != "" {
			t.Errorf("the page refuses steering because %q, want the waiting agent to take it", page.SteeringRefusal)
		}
	})
}

// A refusal tells no credential of the deployment, and the log no key of a write.
func TestAWriteTellsNoSecret(t *testing.T) {
	t.Parallel()
	const key = "key-that-is-nobodys-matter"
	uiScenario(t, "a-write-tells-no-secret", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		refused := run.decides(written(ann, toAnswer, key, map[string]any{"target": "R1", "answers": []questionAnswer{{Question: "the " + scenario.ProviderAPIKey, Text: "a.txt"}}}))
		if refused.Accepted || !strings.Contains(refused.Reason, "no question") || strings.Contains(refused.Reason, scenario.ProviderAPIKey) {
			t.Errorf("an answer to an unknown question = %+v, want it refused without the credential", refused)
		}
		for to, body := range map[string]any{
			toComment: map[string]string{"text": "Hello."}, toAnswer: answersText("a.txt"),
			toAmend: map[string]string{"target": "A1", "text": "b.txt"}, toSteer: map[string]string{"text": "Be brief."},
		} {
			run.writes(written(ann, to, key, body))
		}
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read it."), scriptedagent.Finish("noted", "Noted."))
		run.Step()
		for _, record := range run.observed.CoordinatorLogs() {
			if line := fmt.Sprint(record); strings.Contains(line, key) {
				t.Errorf("the log tells the key of a write: %s", line)
			}
		}
	})
}

// action is the write by person of the action kind that the API lists for W-1 now.
func (run *uiRun) action(person configurabletarget.Person, kind string) writing {
	run.t.Helper()
	var listed struct {
		Actions []struct {
			Kind, Reason, Key string
			Admissible        bool
		} `json:"actions"`
	}
	run.read(proxied, workItemsPath+"/W-1/actions", signedIn(person), &listed)
	for _, action := range listed.Actions {
		if action.Kind == kind {
			if !action.Admissible {
				run.t.Errorf("%s is not possible because %q", kind, action.Reason)
			}
			return written(person, kind, action.Key, map[string]string{})
		}
	}
	run.t.Fatalf("the API lists %+v, want %s among them", listed.Actions, kind)
	return writing{}
}

// What people do with the actions of a Work Item meets what they write to its agents:
// closing it takes an open question round out of the inbox and refuses its answer, but
// no comment, and whoever moved the Work Item is involved in it from then on.
func TestMovingAWorkItemMeetsItsInboxAndItsAnswers(t *testing.T) {
	t.Parallel()
	uiScenario(t, "moving-a-work-item-meets-its-inbox-and-its-answers", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		wantInvolved := func(when string, want bool) {
			t.Helper()
			if _, involved := run.inboxOf(carl, "?involving_me=true")["W-1"]; involved != want {
				t.Errorf("%s the inbox of what involves Carl has W-1: %t, want %t", when, involved, want)
			}
		}
		wantInvolved("before he did something,", false)
		run.accepts(run.action(carl, "close"), carl)
		run.Step()
		if inbox := run.inInbox(); len(inbox) != 0 {
			t.Errorf("the inbox lists %q once W-1 is closed, want nothing", inbox)
		}
		if run.asked("W-1")["R1"] {
			t.Error("R1 is open though the Work Item is closed")
		}
		run.refuses(written(ann, toAnswer, "answer-1", answersText("a.txt")))
		run.accepts(written(ann, toComment, "comment-1", map[string]string{"text": "Greet them warmly."}), ann)

		run.accepts(run.action(carl, "reopen"), carl)
		run.Step()
		run.Script(baseline.Developer, askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked again."))
		run.accepts(run.action(carl, "resume"), carl)
		run.Step()
		if prompt := run.wantTurns(2); !strings.Contains(prompt, "Greet them warmly.") {
			t.Errorf("the agent does not get the comment that Ann wrote while W-1 was closed:\n%s", prompt)
		}
		wantInvolved("after he moved W-1,", true)
	})
}

// While GitHub cannot be read, the inbox is served, and people answer, comment, amend,
// and give instructions, which the agent reads once GitHub is back (UI-Q41).
func TestPeopleWriteToAgentsWhileTheCodeHostIsAway(t *testing.T) {
	t.Parallel()
	uiScenario(t, "people-write-to-agents-while-the-code-host-is-away", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		back := run.GitHub().InjectOutage(fakegithub.Fault{Status: http.StatusServiceUnavailable})
		if inbox := run.inInbox(); !slices.Equal(inbox, []string{"W-1"}) {
			t.Errorf("the inbox lists %q, want W-1", inbox)
		}
		texts := []string{"a.txt", "Greet them warmly.", "Call it c.txt.", "Be brief."}
		run.accepts(written(ann, toAnswer, "answer-1", answersText(texts[0])), ann)
		run.accepts(written(ann, toComment, "comment-1", map[string]string{"text": texts[1]}), ann)
		run.accepts(written(ann, toAmend, "amend-1", map[string]string{"target": "A1", "text": texts[2]}), ann)
		run.accepts(written(ann, toSteer, "steer-1", map[string]string{"text": texts[3]}), ann)
		back()
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read it."), scriptedagent.Finish("noted", "Noted."))
		run.Step()
		prompt := run.wantTurns(2)
		for _, text := range texts {
			if !strings.Contains(prompt, text) {
				t.Errorf("the agent does not get %q:\n%s", text, prompt)
			}
		}
	})
}
