package configurabletarget_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// What the reviews of M9 slice U2 found.

// actedWorkflow has a Stage for each way in which a person makes Omnigrex work.
const actedWorkflow = `version: 1
` + startedByHuman + `stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  respond:
    profile: developer
    instructions: Respond to the Review.
    inputs: [change_proposal, review]
    triggers:
      - review: changes_requested
    outcomes:
      responded:
        kind: done
  look:
    profile: planner
    instructions: Look at it again.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_action: again
        description: Looks at it again.
      - github_label: omnigrex:look
    outcomes:
      planned:
        kind: plan_published
      stuck:
        kind: blocked
`

// causes are what a person did that changes the state. Each has the time of its
// change, so it comes before everything that it caused.
func (run *pageRun) wantCauses(state string, want ...string) {
	run.t.Helper()
	page, served := run.page(state)
	if !served {
		return
	}
	var told []string
	for index, entry := range page.Timeline {
		told = append(told, strings.TrimSpace(entry.Kind+" "+entry.Stage))
		// The note of a resume and its action are one cause.
		caused := index + 1
		for caused < len(page.Timeline) && page.Timeline[caused].Author != nil {
			caused++
		}
		byPerson := entry.Author != nil && (entry.Author.Kind == "user" || entry.Author.Kind == "code_host_user")
		if byPerson && caused < len(page.Timeline) && !entry.At.Equal(page.Timeline[caused].At) {
			run.t.Errorf("%s %q is at %s, want the time of the %s %s that it caused, %s",
				entry.Kind, entry.Text, entry.At, page.Timeline[caused].Kind, page.Timeline[caused].Stage, page.Timeline[caused].At)
		}
	}
	if !slices.Equal(told, want) {
		run.t.Errorf("the timeline tells\n%s\nwant\n%s", strings.Join(told, "\n"), strings.Join(want, "\n"))
	}
}

func TestTheTimelineTellsAnActionBeforeWhatItCaused(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/delivery.yaml": actedWorkflow}
	publishes := []scriptedagent.Intent{scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added.")}
	started := []string{"human_action", "attempt_started", "stage_started develop", "outcome develop", "stage_ended develop"}
	pageScenario(t, "in Omnigrex", files, func(t *testing.T, run *pageRun) {
		run.ClockRuns()
		run.create()
		run.Script(baseline.Developer, publishes...)
		run.acts(configurabletarget.ActionStart, "delivery", "")
		run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
		_, err := run.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{
			Person: ann, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: "Shorten it.",
		})
		run.must(err)
		run.Step()
		run.Script(planner, scriptedagent.Finish("stuck", "Blocked."))
		run.acts(configurabletarget.ActionDeclared, "again", "")
		run.Script(planner, planned("The plan."))
		run.acts(configurabletarget.ActionResume, "", "Go on.")
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.wantCauses("closed", append(slices.Clone(started),
			"review", "stage_started respond", "outcome respond", "stage_ended respond",
			"human_action", "stage_started look", "outcome look", "stage_ended look", "human_handoff",
			"human_action", "message", "attempt_started", "stage_started look", "outcome look", "stage_output look", "stage_ended look",
			"human_action", "attempt_cancelled")...)
	})
	for name, ends := range map[string]func(run *pageRun, issue int){
		"by closing the Linked Issue":    func(run *pageRun, issue int) { run.CloseIssue(run.bob, issue) },
		"by merging the Change Proposal": func(run *pageRun, issue int) { run.MergePullRequest(run.bob, issue+1) },
	} {
		pageScenario(t, "on GitHub and ended "+name, files, func(t *testing.T, run *pageRun) {
			run.ClockRuns()
			issue := run.openIssueAfter(run.GitHub(), 0, unlinkedTitle, unlinkedDescription)
			run.Script(baseline.Developer, publishes...)
			run.bind(run.GitHub(), issue, "omnigrex:workflow:delivery")
			run.Script(planner, planned("The plan."))
			run.must(run.GitHub().AddLabel(run.bob, issue, "omnigrex:look"))
			run.Step()
			ends(run, issue)
			run.Step()
			run.wantCauses("closed", append(slices.Clone(started),
				"human_action", "stage_started look", "outcome look", "stage_output look", "stage_ended look",
				"human_action", "attempt_cancelled")...)
		})
	}
}

// Whoever wrote a credential of the deployment, and wherever, the API answers
// without it, as the comments of the mirroring do (UI-Q43). Each text of the
// scenario names its place before the credential.
func TestTheAPIAnswersNoCredential(t *testing.T) {
	t.Parallel()
	var places []string
	leaks := func(place string) string {
		places = append(places, place)
		return place + " " + scenario.ProviderAPIKey
	}
	workflow := strings.Replace(actedWorkflow, "    outcomes:\n      published:\n", "    outcomes:\n      waiting:\n        kind: needs_human_input\n      published:\n", 1)
	pageScenario(t, "no-credential-in-the-api", map[string]string{".omnigrex/workflows/delivery.yaml": workflow}, func(t *testing.T, run *pageRun) {
		places = nil
		run.create()
		run.must(run.core.EditTexts(t.Context(), ann, "W-1", leaks("title"), leaks("description")))
		question, option := leaks("question-id"), leaks("option-id")
		run.Script(baseline.Developer, scriptedagent.Invoke(postMessage, map[string]any{"body": leaks("message")}),
			scriptedagent.Invoke("request_clarification", map[string]any{"introduction": leaks("introduction"), "questions": []any{map[string]any{
				"id": question, "body": leaks("question"), "options": []any{map[string]any{"id": option, "label": leaks("option")}}, "recommended": option,
			}}}), scriptedagent.Finish("waiting", leaks("summary")))
		run.acts(configurabletarget.ActionStart, "delivery", "")
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read the answer."),
			scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.FinishWithOutput("published", "Added.", leaks("output")))
		answered, err := configurabletarget.AnswerRound(t.Context(), run.observed, "W-1", configurabletarget.RoundAnswer{
			Round: "R1", By: ann, Key: "answer-1", Questions: []configurabletarget.QuestionAnswer{{Question: question, Option: option, Text: leaks("answer")}},
		})
		if run.must(err); !answered.Accepted {
			t.Fatalf("the answer = %+v, want it accepted", answered)
		}
		run.Step()
		run.acts(configurabletarget.ActionComment, "", leaks("comment"))
		run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened."))
		_, err = run.observed.SubmitReview(t.Context(), "W-1", configurabletarget.ReviewSubmission{
			Person: ann, Key: "review-1", Verdict: configurabletarget.VerdictChangesRequested, Text: leaks("review"),
			Comments: []configurabletarget.InlineComment{{Path: leaks("path"), StartLine: 1, Line: 1, Side: "RIGHT", Text: leaks("inline")}},
		})
		run.must(err)
		run.Step()
		run.Script(planner, planned(leaks("plan")))
		run.acts(configurabletarget.ActionDeclared, "again", leaks("action"))
		run.Script(planner, scriptedagent.Finish("stuck", leaks("handoff")))
		run.acts(configurabletarget.ActionDeclared, "again", "")
		run.Script(planner, planned("The plan."))
		run.acts(configurabletarget.ActionResume, "", leaks("note"))

		answers := ""
		for _, path := range []string{workItemsPath, workItemsPath + "/W-1", planPath("P1")} {
			run.wantNoSecret(path)
			body := run.request(proxied, nil, http.MethodGet, path, annSigned).Body.String()
			answers += body
			if path != planPath("P1") && !strings.Contains(body, "title "+redacted) {
				t.Errorf("GET %s lacks the title without its credential: %s", path, body)
			}
		}
		for _, place := range places {
			if !strings.Contains(answers, place+" "+redacted) {
				t.Errorf("the API does not answer the %s without its credential", place)
			}
		}
		page, _ := run.page("idle")
		at := func(kind string) timelineEntry {
			index := slices.IndexFunc(page.Timeline, func(entry timelineEntry) bool { return entry.Kind == kind })
			if index < 0 {
				t.Fatalf("the timeline has no %s:\n%s", kind, describedTimeline(page.Timeline))
			}
			return page.Timeline[index]
		}
		round, answer, handoff := at("question_round"), at("answer"), at("human_handoff")
		if round.Text != "introduction "+redacted || round.Questions[0].Recommended != round.Questions[0].Options[0].ID ||
			answer.Answers[0].Question != round.Questions[0].ID || answer.Answers[0].Option != round.Questions[0].Options[0].ID {
			t.Errorf("the round is %+v with the answer %+v, want its introduction, and its option recommended and chosen for its question", round, answer)
		}
		if handoff.Cause != "The agent is blocked and needs a person." {
			t.Errorf("the cause of the Human Handoff is %q, want a sentence for a person", handoff.Cause)
		}
		if stored := run.item(1).Texts; !strings.Contains(stored[len(stored)-1].Description, scenario.ProviderAPIKey) {
			t.Errorf("the stored description is %q, want it as it was written", stored[len(stored)-1].Description)
		}
	})
}

// An action, a command on the Code Host, or a Review whose Stage used up its budget
// moves the Work Item to Human Handoff, and no agent read it. The resumed agent
// reads its text with what people wrote after it, and nothing from before, whatever
// the clock tells.
func TestTheResumedAgentReadsWhatCausedTheHumanHandoff(t *testing.T) {
	t.Parallel()
	const before, cause, after = "Before the Human Handoff.", "Greet them by name.", "After the Human Handoff."
	workflow := strings.Replace(actedWorkflow, "max_activations_per_attempt: 5", "max_activations_per_attempt: 1", 1)
	workflow = strings.Replace(workflow, "    inputs: [change_proposal, review]\n", "    inputs: [change_proposal]\n    max_activations_per_attempt: 1\n", 1)
	reviews := func(run *pageRun, key, text string) {
		_, err := run.observed.SubmitReview(run.t.Context(), "W-1", configurabletarget.ReviewSubmission{
			Person: ann, Key: key, Verdict: configurabletarget.VerdictChangesRequested, Text: text,
		})
		run.must(err)
		run.Step()
	}
	acts := func(run *pageRun, _, text string) { run.acts(configurabletarget.ActionDeclared, "again", text) }
	const issue = 1
	commands := func(run *pageRun, _, text string) {
		run.Comment(run.bob, issue, "/omnigrex again\n"+text)
		run.Step()
	}
	for name, tc := range map[string]struct {
		linked  bool
		profile string
		reply   scriptedagent.Intent
		act     func(run *pageRun, key, text string)
	}{
		"action":  {false, planner, planned("The plan."), acts},
		"command": {true, planner, planned("The plan."), commands},
		"Review":  {false, baseline.Developer, scriptedagent.Finish("responded", "Shortened."), reviews},
	} {
		for clock, starts := range map[string]func(run *pageRun){"frozen": func(*pageRun) {}, "running": func(run *pageRun) { run.ClockRuns() }} {
			pageScenario(t, name+" with a "+clock+" clock", map[string]string{".omnigrex/workflows/delivery.yaml": workflow}, func(t *testing.T, run *pageRun) {
				starts(run)
				run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added."))
				if tc.linked {
					if number := run.openIssueAfter(run.GitHub(), 0, unlinkedTitle, unlinkedDescription); number != issue {
						t.Fatalf("the Issue is #%d, want #%d", number, issue)
					}
					run.bind(run.GitHub(), issue, "omnigrex:workflow:delivery")
				} else {
					run.create()
					run.acts(configurabletarget.ActionStart, "delivery", "")
				}
				run.Script(tc.profile, tc.reply)
				tc.act(run, "first", "The first one.")
				run.acts(configurabletarget.ActionComment, "", before)
				tc.act(run, "second", cause)
				run.attemptsIn(repository.AttemptHumanHandoff)
				run.acts(configurabletarget.ActionComment, "", after)
				run.Script(tc.profile, tc.reply)
				run.acts(configurabletarget.ActionResume, "", "")

				prompts := profilePrompts(run.Run, tc.profile)
				_, written, found := strings.Cut(prompts[len(prompts)-1], "\nSince the Human Handoff, humans wrote in the Work Item's conversation, oldest first:\n")
				written, _, _ = strings.Cut(written, "\n\n")
				if !found || strings.Count(written, "\n  - ") != 1 {
					t.Fatalf("the resumed agent reads that humans wrote %q, want what caused the Human Handoff and the comment after it:\n%s", written, prompts[len(prompts)-1])
				}
				wantInOrder(t, "what humans wrote", written, cause, after)
			})
		}
	}
}

// The Work Item is handed off again before an agent ran, so the agent that is resumed
// at last reads what caused the first Human Handoff, and all that people wrote since.
func TestTheResumedAgentReadsWhatCausedTheFirstOfTwoHumanHandoffs(t *testing.T) {
	t.Parallel()
	const before, cause, after, second = "Before the Human Handoff.", "Greet them by name.", "After the Human Handoff.", "Greet them twice."
	workflow := strings.Replace(actedWorkflow, "max_activations_per_attempt: 5", "max_activations_per_attempt: 1", 1)
	pageScenario(t, "two-human-handoffs", map[string]string{".omnigrex/workflows/delivery.yaml": workflow}, func(t *testing.T, run *pageRun) {
		run.create()
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added."))
		run.acts(configurabletarget.ActionStart, "delivery", "")
		run.Script(planner, planned("The plan."))
		run.acts(configurabletarget.ActionDeclared, "again", before)
		run.acts(configurabletarget.ActionDeclared, "again", cause)
		run.attemptsIn(repository.AttemptHumanHandoff)
		run.acts(configurabletarget.ActionComment, "", after)

		// The Turn of the resumed Stage waits for its second try when the action
		// over the budget hands the Work Item off again.
		hits := run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodGet, Path: "/repos/" + scenario.Owner + "/" + scenario.Repository + "/contents/.omnigrex", Status: http.StatusBadGateway, Times: 1,
		})
		for _, action := range []configurabletarget.HumanAction{
			{Kind: configurabletarget.ActionResume, By: ann, Key: run.keyOf(configurabletarget.ActionResume, "")},
			{Kind: configurabletarget.ActionDeclared, Name: "again", Text: second, By: ann, Key: "second"},
		} {
			if result, err := run.core.Act(t.Context(), "W-1", action); err != nil || !result.Accepted {
				t.Fatalf("%s = %+v, %v, want it accepted", describedAction(action), result, err)
			}
		}
		settle(run.Run)
		if turns := len(profilePrompts(run.Run, planner)); hits() != 1 || turns != 1 {
			t.Fatalf("after %d failed reads the Planner ran %d Turns, want no Turn of the resumed Stage", hits(), turns)
		}
		run.attemptsIn(repository.AttemptHumanHandoff, repository.AttemptHumanHandoff)
		run.Script(planner, planned("The plan."))
		run.acts(configurabletarget.ActionResume, "", "")

		prompts := profilePrompts(run.Run, planner)
		_, written, found := strings.Cut(prompts[len(prompts)-1], "\nSince the Human Handoff of Attempt 1, humans wrote in the Work Item's conversation, oldest first:\n")
		written, _, _ = strings.Cut(written, "\n\n")
		if !found || strings.Contains(written, before) {
			t.Fatalf("the resumed agent reads that humans wrote %q, want what caused the first Human Handoff and what followed:\n%s", written, prompts[len(prompts)-1])
		}
		wantInOrder(t, "what humans wrote", written, cause, after, second)
	})
}
