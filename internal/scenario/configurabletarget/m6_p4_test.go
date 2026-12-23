package configurabletarget_test

// M6 slice P4 (M6 plan section 2: M6-Q2, Q4, Q9, Q12, Q13, Q15, Q16, Q26;
// design sections 3.4 and 3.7): same-Issue planning. The scenarios run on
// every readable target (memory, and postgres in the integration tier).
// They are written from the plan before the implementation.
//
// The shipped template is this repository's own
// .omnigrex/workflows/planned-development.yaml, bound by
// omnigrex:workflow:planned-development, which the scenarios read from the
// repository root and never from a copy, so the file a repository owner
// adopts is the file they prove (M6-Q16: each template is the acceptance
// test of its new action). They rely on what the plan names for it:
//
//   - The binding starts planning, a Stage of the planner Profile with
//     max_activations_per_attempt: 5, its status omnigrex:planning, and
//     its plan outcome planned of kind plan_published, whose actions
//     replace the Issue description with the plan
//     (github_issue_description_update with include_agent_output) and then
//     comment how to continue: /omnigrex implement, or feedback and
//     /omnigrex replan. The outcome neither emits an event nor ends the
//     Attempt, so the Attempt is then idle, shown by
//     idle: {github_label: omnigrex:plan-ready} (M6-Q16, Q17, section 3.7).
//   - A /omnigrex replan command runs planning again; a /omnigrex implement
//     command, the human gate of M6-Q2 with the default write-or-above
//     actor policy, starts development, which with ci, ci_fix, review, and
//     review_fix runs as in development.yaml, with its legacy labels.
//
// Expected behaviour of github_issue_description_update (M6-Q4, Q19, Q20,
// Q24, Q26, section 3.4):
//
//   - It replaces the Issue body with the rendered output and a hidden
//     Omnigrex marker, with no header, through an Omnigrex App, without
//     comparing the body with an earlier read: a human edit made meanwhile
//     is overwritten.
//   - The output renders as Markdown with the mentions of the Issue's human
//     participants live and every other mention broken, /omnigrex lines
//     escaped, and HTML comments stripped. It is published whole, never
//     cut: complete_stage refuses an output that would not fit GitHub's
//     body once rendered under the action, so the agent shortens it.
//   - Without an output it publishes the summary, quoted as summaries are;
//     it may stand wherever github_comment may.
//   - It runs as an ordered durable effect job with bounded retries; a
//     retry writes the same body, and exhaustion hands off.
//
// What the work_item input says about a description that Omnigrex rewrote:
// the plan settles only that the plan reaches the Developer through the
// work_item input (M6-Q13) and that the Stage instructions name it as the
// requirement (section 3.6), which the template's development instructions
// do (internal/coordinator/definition/planned_template_test.go). It adds no
// attribution of the Issue body, so the scenarios pin that the work_item input
// reports the current description whole, without the hidden marker, which
// only GitHub holds (M8 slice S2), and nothing about who it names as the
// description's author.

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// plannedTemplate is the same-Issue planning template's single source,
	// and plannedBindingLabel its binding label.
	plannedTemplate     = ".omnigrex/workflows/planned-development.yaml"
	plannedBindingLabel = "omnigrex:workflow:planned-development"

	// The template's planning status and idle indicator (section 3.7), and
	// its COMPLETED indicator, as in development.yaml.
	planningIndicator  = "omnigrex:planning"
	planReadyIndicator = "omnigrex:plan-ready"
	prReadyIndicator   = "omnigrex:pr-ready"

	// planOutcome is the template's plan_published outcome.
	planOutcome   = "planned"
	replanCommand = "/omnigrex replan"

	// originalRequest is the body of the readable Run's Issue.
	originalRequest = "Add a file with a friendly greeting for new contributors."

	// replannedPlan is the plan's second revision, after feedback.
	replannedPlan = "## Requirements\n\n- Add a one-line greeting file.\n\n## Approach\n\n1. Write `GREETING.md` in one line.\n\n## Acceptance criteria\n\n- The greeting has one line."
	replanSummary = "Planned the one-line greeting."
	feedback      = "Please keep the greeting to one line."

	// descriptionUpdate is how omnigrexMutations renders an Omnigrex App's
	// update of the Work Item Issue's body with a valid Omnigrex marker.
	descriptionUpdate = `PATCH /repos/acme/widgets/issues/1 class="omnigrex"`
	// continueText is a fragment of the template's continue comment.
	continueText = "/omnigrex implement"
)

// plannedRun starts a readable Run of the shipped planned-development
// template, read from this repository, with the scripted planner Profile.
func plannedRun(t *testing.T, target readableTarget) (*scenario.Run, fakegithub.User, int, workItemReader) {
	t.Helper()
	template, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(plannedTemplate)))
	if err != nil {
		t.Fatalf("read the same-Issue planning template %s from the repository: %v", plannedTemplate, err)
	}
	return readableRun(t, target, map[string]string{
		plannedTemplate:             string(template),
		".omnigrex/team/planner.md": plannerProfile,
	})
}

// bindPlanned binds the Issue to the template and runs the Attempt to
// quiescence, and stops the test unless the binding started planning.
func bindPlanned(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int) {
	t.Helper()
	run.AddLabel(maintainer, issue, plannedBindingLabel)
	run.Step()
	settle(run)
	if stages := admittedStages(run); len(stages) == 0 || stages[0] != "planning" {
		t.Fatalf("admitted Stages = %q, want the binding to start planning; Omnigrex reported %q", stages, omnigrexCommentBodies(t, run))
	}
}

// planFirst binds the Issue to the template and lets planning publish
// plan, so the Attempt is idle with the plan in the description.
func planFirst(t *testing.T, run *scenario.Run, maintainer fakegithub.User, issue int) {
	t.Helper()
	run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, planSummary, plan))
	bindPlanned(t, run, maintainer, issue)
}

// command comments text on the Issue as user and runs the Attempt to
// quiescence.
func command(run *scenario.Run, user fakegithub.User, issue int, text string) {
	run.Comment(user, issue, text)
	run.Step()
	settle(run)
}

// issueBody reads the Work Item Issue's body through the REST API.
func issueBody(t *testing.T, run *scenario.Run) string {
	t.Helper()
	client, token := developerClient(t, run)
	issue, err := client.GetIssue(t.Context(), token, scenario.Owner, scenario.Repository, workItem)
	if err != nil {
		t.Fatal(err)
	}
	return issue.Body
}

// wantDescription checks that the Issue description is the rendered output
// markdown and a hidden Omnigrex marker, with no header: its published part
// starts with the output's first line and ends with its last, every line of
// the output is a whole line of it, unquoted, and the original request is
// gone. It returns the raw description.
func wantDescription(t *testing.T, what string, run *scenario.Run, markdown string) string {
	t.Helper()
	raw := issueBody(t, run)
	if strings.Count(raw, "<!--") != 1 || !strings.Contains(raw, "<!-- omnigrex") {
		t.Errorf("%s holds %d HTML comment openers, want only its hidden Omnigrex marker:\n%s", what, strings.Count(raw, "<!--"), raw)
	}
	body := published(raw)
	lines := strings.Split(strings.TrimSpace(markdown), "\n")
	if !strings.HasPrefix(body, lines[0]) || !strings.HasSuffix(body, lines[len(lines)-1]) {
		t.Errorf("%s does not start with the output's first line %q and end with its last %q, want the output with no header:\n%s", what, lines[0], lines[len(lines)-1], body)
	}
	wantMarkdownLines(t, what, body, markdown)
	if strings.Contains(body, originalRequest) {
		t.Errorf("%s still holds the original request, want it replaced:\n%s", what, body)
	}
	return raw
}

// descriptionUpdates counts the Omnigrex Apps' updates of the Issue body.
func descriptionUpdates(run *scenario.Run) int {
	return countLines(omnigrexMutations(run.Effects()), descriptionUpdate)
}

// wantAttemptActive checks that the Work Item's one Attempt is ACTIVE.
func wantAttemptActive(t *testing.T, item repository.WorkItem) {
	t.Helper()
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive {
		t.Errorf("Attempts = %s, want the one Attempt ACTIVE", described(item.Attempts))
	}
}

// scriptDevelopment scripts a Developer Turn of development that opens the
// Change Proposal and declares published, after hooks.
func scriptDevelopment(run *scenario.Run, hooks ...scriptedagent.Intent) {
	intents := append(slices.Clone(hooks),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting the plan describes."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting the plan describes."))
	run.Script(baseline.Developer, intents...)
}

// plan-replaces-description (M6-Q4 description variant, Q16, Q19, Q24,
// section 3.4): on the shipped template, the plan outcome replaces the
// Issue description with the plan, rendered as Markdown with a hidden
// Omnigrex marker and no header, through an Omnigrex App; the summary is
// not shown, the original request is gone, and the Attempt stays ACTIVE.
// A plan at the output limit is published whole. Only the Issue's human
// participants' mentions stay live, a /omnigrex line and an HTML comment
// cannot act, and an output that would not fit the description once
// rendered is refused at complete_stage, so the Planner shortens it.
func TestPlanReplacesDescription(t *testing.T) {
	t.Parallel()
	t.Run("a plan", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := plannedRun(t, target)
			planFirst(t, run, maintainer, issue)

			admissions := run.Effects().Admissions
			if len(admissions) != 1 || admissions[0].Stage != "planning" || admissions[0].Role != "PLANNER" || admissions[0].Profile != planner {
				t.Errorf("admissions = %+v, want the one planning Turn of the planner Profile with Role PLANNER", admissions)
			}
			wantDeclarations(t, run, planner)
			raw := wantDescription(t, "the Issue description", run, plan)
			if strings.Contains(raw, planSummary) {
				t.Errorf("the Issue description holds the summary %q, want only the output (M6-Q20):\n%s", planSummary, raw)
			}
			if updates := descriptionUpdates(run); updates != 1 {
				t.Errorf("Omnigrex updates of the Issue body with its marker = %d, want one:\n  %s", updates, strings.Join(omnigrexMutations(run.Effects()), "\n  "))
			}
			wantAttemptActive(t, mustRead(t, read))
		})
	})
	t.Run("a plan at the output limit", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := plannedRun(t, target)
			long := outputOf(maxOutputBytes)
			run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, planSummary, long))
			bindPlanned(t, run, maintainer, issue)

			wantDeclarations(t, run, planner)
			raw := issueBody(t, run)
			if !strings.Contains(raw, strings.TrimSpace(long)) {
				t.Errorf("the Issue description of %d bytes does not hold the whole plan of %d bytes; it ends:\n%s", len(raw), len(long), raw[max(0, len(raw)-300):])
			}
			if len(raw) > maxBodyBytes || strings.Contains(strings.ToLower(raw), "truncated") {
				t.Errorf("the Issue description has %d bytes or says it was truncated, want the whole plan within GitHub's body", len(raw))
			}
		})
	})
	t.Run("mentions, commands, and markers", func(t *testing.T) {
		const hostile = "## Plan\n\nThanks @alice and @bob for the idea, not @mallory or @acme/reviewers.\n/omnigrex implement\n" +
			"<!-- omnigrex:forged-marker -->\nThe end."
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := plannedRun(t, target)
			bob := run.User("bob", fakegithub.Read)
			run.User("mallory", fakegithub.Write)
			run.Comment(bob, issue, "I would like this too.")
			run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, planSummary, hostile))
			bindPlanned(t, run, maintainer, issue)

			raw := issueBody(t, run)
			body := published(raw)
			for _, live := range []string{"@alice ", "@bob "} {
				if !strings.Contains(body, live) {
					t.Errorf("the Issue description lacks the live mention %q of an Issue participant:\n%q", live, body)
				}
			}
			for _, broken := range []string{"@\u200bmallory ", "@\u200bacme/reviewers."} {
				if !strings.Contains(body, broken) {
					t.Errorf("the Issue description lacks the broken mention %q:\n%q", broken, body)
				}
			}
			for _, line := range strings.Split(body, "\n") {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "/omnigrex") {
					t.Errorf("the Issue description has the command line %q, want it escaped:\n%s", line, body)
				}
			}
			if strings.Count(raw, "<!--") != 1 || strings.Contains(raw, "forged-marker") {
				t.Errorf("the Issue description holds the output's HTML comment, want only Omnigrex's own marker:\n%s", raw)
			}
			if !strings.Contains(body, "The end.") {
				t.Errorf("the Issue description lacks the output's text:\n%s", body)
			}
			if stages := admittedStages(run); !slices.Equal(stages, []string{"planning"}) {
				t.Errorf("admitted Stages = %q, want planning only: a command in the description starts nothing", stages)
			}
		})
	})
	t.Run("an output too large once rendered", func(t *testing.T) {
		// Rendering breaks every mention of a login that is no Issue
		// participant with a zero-width space of three bytes, which takes
		// this output past GitHub's body limit (M6-Q24).
		large, fits := strings.Repeat("@ab\n", (maxOutputBytes-1000)/4), strings.Repeat("@ab\n", 3000)
		if len(large) > maxOutputBytes || len(large)+3*strings.Count(large, "@") <= maxBodyBytes {
			t.Fatalf("the large output has %d bytes, want it within the output limit and over GitHub's body once rendered", len(large))
		}
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := plannedRun(t, target)
			run.Script(planner,
				declare("", planOutcome, planSummary, &large),
				scriptedagent.FinishWithOutput(planOutcome, planSummary, fits))
			bindPlanned(t, run, maintainer, issue)

			wantDeclarations(t, run, planner, regexp.MustCompile(`(?i)github|65[,.]?536|description`))
			raw := issueBody(t, run)
			if len(raw) > maxBodyBytes || strings.Contains(strings.ToLower(raw), "truncated") {
				t.Errorf("the Issue description has %d bytes or says it was truncated, want the shortened plan whole", len(raw))
			}
			if count := strings.Count(raw, "@\u200bab"); count != 3000 {
				t.Errorf("the Issue description holds %d broken mentions, want the shortened plan's 3000", count)
			}
			if updates := descriptionUpdates(run); updates != 1 {
				t.Errorf("Omnigrex updates of the Issue body = %d, want one, of the shortened plan", updates)
			}
			wantAttemptActive(t, mustRead(t, read))
		})
	})
}

// human-edit-overwritten-by-plan (M6-Q4, Q9, section 3.4): the description
// update overwrites the description without comparing it with an earlier
// read, so a human edit made while the Planner works is overwritten by the
// plan, with no refusal and no Human Handoff. A human edit after the plan is
// what a replan reads, as the current Issue, and the new revision
// overwrites it in turn.
func TestHumanEditOverwrittenByPlan(t *testing.T) {
	t.Parallel()
	const humanEdit = "Add a greeting.\n\nalice: and use English, please."
	t.Run("an edit while the Planner works", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := plannedRun(t, target)
			run.Script(planner,
				meanwhile(run, func() { run.EditIssueBody(maintainer, issue, humanEdit) }),
				scriptedagent.FinishWithOutput(planOutcome, planSummary, plan))
			bindPlanned(t, run, maintainer, issue)

			wantDeclarations(t, run, planner)
			raw := wantDescription(t, "the Issue description after the edit", run, plan)
			if strings.Contains(raw, "use English") {
				t.Errorf("the Issue description keeps the human edit, want the plan to overwrite it:\n%s", raw)
			}
			wantAttemptActive(t, mustRead(t, read))
		})
	})
	t.Run("an edit before a replan", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := plannedRun(t, target)
			planFirst(t, run, maintainer, issue)
			run.EditIssueBody(maintainer, issue, humanEdit)
			run.Step()
			run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, replanSummary, replannedPlan))
			command(run, maintainer, issue, replanCommand+"\n"+feedback)

			prompt := onlyPrompt(t, profilePrompts(run, planner), 1, "Planner")
			if !strings.Contains(prompt, reported(humanEdit)) {
				t.Errorf("the replan's prompt does not report the edited description %s, want the current Issue (M6-Q9):\n%s", reported(humanEdit), prompt)
			}
			raw := wantDescription(t, "the Issue description after the replan", run, replannedPlan)
			if strings.Contains(raw, "use English") {
				t.Errorf("the Issue description keeps the human edit, want the new revision to overwrite it:\n%s", raw)
			}
			wantAttemptActive(t, mustRead(t, read))
		})
	})
}

// implement-command-starts-development-with-plan (M6-Q2 human gate, Q13,
// Q16): after the plan, a maintainer's /omnigrex implement starts
// development, whose Turn takes the work_item input and no event, and whose
// prompt reports the current description, the whole plan, as the Issue's
// body. development, ci, and review then run as in development.yaml, with
// its labels, to COMPLETED; the review reads the plan through issue too.
func TestImplementCommandStartsDevelopmentWithPlan(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := plannedRun(t, target)
		planFirst(t, run, maintainer, issue)
		description := wantDescription(t, "the Issue description", run, plan)
		if stages := admittedStages(run); !slices.Equal(stages, []string{"planning"}) {
			t.Fatalf("admitted Stages = %q, want planning only before the command: the template keeps the human gate", stages)
		}

		var developing []string
		scriptDevelopment(run, labelsDuring(run, &developing))
		scriptApproval(run)
		command(run, maintainer, issue, implementCommand)
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"planning", "development", "review"}) {
			t.Fatalf("admitted Stages = %q, want planning, then development on the command, then review once CI passed", stages)
		}
		development := run.Effects().Admissions[1]
		if development.Profile != baseline.Developer || development.Role != "DEVELOPER" || !slices.Contains(development.Inputs, scenario.IssueInput(workItem)) {
			t.Errorf("development admission = %+v, want the developer Profile's Turn with the work_item input", development)
		}
		for _, input := range development.Inputs {
			if input.Kind == scenario.InputEvent {
				t.Errorf("development admission inputs = %+v, want no event: the plan reaches it through work_item (M6-Q13)", development.Inputs)
			}
		}
		prompts := profilePrompts(run, baseline.Developer)
		if prompt := onlyPrompt(t, prompts, 0, "Developer"); !strings.Contains(prompt, reported(published(description))) {
			t.Errorf("the Developer's prompt does not report the description with the plan %s:\n%s", reported(published(description)), prompt)
		}
		if review := onlyPrompt(t, profilePrompts(run, baseline.Reviewer), 0, "Reviewer"); !strings.Contains(review, reported(published(description))) {
			t.Errorf("the Reviewer's prompt does not report the description with the plan:\n%s", review)
		}
		wantLabels(t, "while development runs", developing, plannedBindingLabel, developingLabel)
		wantAttemptCompleted(t, mustRead(t, read))
		wantLabels(t, "once COMPLETED", issueLabelsOf(run), plannedBindingLabel, prReadyIndicator)
	})
}

// implement-during-planning-waits-for-plan (M6-Q12): /omnigrex implement
// while planning runs queues development behind it; once the plan is
// published, development starts and implements the latest plan. The
// Attempt is never idle in between. During a replan, it implements the new
// revision, not the earlier one.
func TestImplementDuringPlanningWaitsForPlan(t *testing.T) {
	t.Parallel()
	t.Run("during the first planning", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := plannedRun(t, target)
			var queued repository.WorkItem
			run.Script(planner,
				meanwhile(run, func() { run.Comment(maintainer, issue, implementCommand) }),
				scriptedagent.Hook(func(ctx context.Context) error {
					item, err := read(ctx)
					queued = item
					return err
				}),
				scriptedagent.FinishWithOutput(planOutcome, planSummary, plan))
			scriptDevelopment(run)
			scriptApproval(run)
			bindPlanned(t, run, maintainer, issue)

			if len(queued.Attempts) != 1 {
				t.Fatalf("Attempts while planning ran = %+v, want one", queued.Attempts)
			}
			if activations := queued.Attempts[0].Activations; len(activations) != 2 || activations[1].Stage != "development" || activations[1].State != repository.ActivationPending {
				t.Errorf("activations while planning ran = %+v, want development queued behind planning", activations)
			}
			if stages := admittedStages(run); len(stages) < 2 || !slices.Equal(stages[:2], []string{"planning", "development"}) {
				t.Fatalf("admitted Stages = %q, want planning and then the queued development", stages)
			}
			description := wantDescription(t, "the Issue description", run, plan)
			if prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer"); !strings.Contains(prompt, reported(published(description))) {
				t.Errorf("the Developer's prompt does not report the published plan %s:\n%s", reported(published(description)), prompt)
			}
			if additions := countLines(omnigrexMutations(run.Effects()), addition(planReadyIndicator)); additions != 0 {
				t.Errorf("Omnigrex additions of %s = %d, want none: development was queued when the plan was published", planReadyIndicator, additions)
			}
		})
	})
	t.Run("during a replan", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := plannedRun(t, target)
			planFirst(t, run, maintainer, issue)
			run.Script(planner,
				meanwhile(run, func() { run.Comment(maintainer, issue, implementCommand) }),
				scriptedagent.FinishWithOutput(planOutcome, replanSummary, replannedPlan))
			scriptDevelopment(run)
			scriptApproval(run)
			command(run, maintainer, issue, replanCommand+"\n"+feedback)

			if stages := admittedStages(run); len(stages) < 3 || !slices.Equal(stages[:3], []string{"planning", "planning", "development"}) {
				t.Fatalf("admitted Stages = %q, want planning, the replan, and then the queued development", stages)
			}
			description := wantDescription(t, "the Issue description", run, replannedPlan)
			prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
			if !strings.Contains(prompt, reported(published(description))) {
				t.Errorf("the Developer's prompt does not report the latest plan %s:\n%s", reported(published(description)), prompt)
			}
			if strings.Contains(prompt, "Link it from the README.") {
				t.Errorf("the Developer's prompt holds the earlier plan, want only the latest:\n%s", prompt)
			}
		})
	})
}

// replan-command-publishes-new-revision (M6-Q9, Q15, Q16): after feedback,
// a maintainer's /omnigrex replan runs planning again in the same Attempt;
// its Turn reads the current Issue, whose description is the earlier plan,
// and the feedback comment, and its new revision replaces the description
// and comments again how to continue. The Attempt is idle again.
func TestReplanCommandPublishesNewRevision(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := plannedRun(t, target)
		planFirst(t, run, maintainer, issue)
		earlier := wantDescription(t, "the first revision", run, plan)

		run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, replanSummary, replannedPlan))
		command(run, maintainer, issue, replanCommand+"\n"+feedback)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"planning", "planning"}) {
			t.Fatalf("admitted Stages = %q, want planning again on the command", stages)
		}
		prompt := onlyPrompt(t, profilePrompts(run, planner), 1, "Planner")
		if !strings.Contains(prompt, reported(published(earlier))) {
			t.Errorf("the replan's prompt does not report the current description, the first revision %s:\n%s", reported(published(earlier)), prompt)
		}
		if !strings.Contains(prompt, feedback) {
			t.Errorf("the replan's prompt lacks the feedback %q:\n%s", feedback, prompt)
		}
		wantDeclarations(t, run, planner)
		raw := wantDescription(t, "the second revision", run, replannedPlan)
		if strings.Contains(raw, "Link it from the README.") {
			t.Errorf("the Issue description keeps the first revision, want the second only:\n%s", raw)
		}
		if updates := descriptionUpdates(run); updates != 2 {
			t.Errorf("Omnigrex updates of the Issue body = %d, want one per revision", updates)
		}
		if comments := developerComments(t, run, continueText); len(comments) != 2 {
			t.Errorf("continue comments = %d, want one per revision", len(comments))
		}
		wantAttemptActive(t, mustRead(t, read))
		wantLabels(t, "after the second revision", issueLabelsOf(run), plannedBindingLabel, planReadyIndicator)
	})
}

// replan-after-development-runs-between-stages (M6-Q12, Q15): a replan
// requested while the Developer works does not interrupt it; it waits in
// the queue, runs once development ended, before the ci Stage that
// development's outcome queued, and publishes the new revision, which the
// review then reads through issue.
func TestReplanAfterDevelopmentRunsBetweenStages(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := plannedRun(t, target)
		planFirst(t, run, maintainer, issue)

		var replanned []string
		scriptDevelopment(run, meanwhile(run, func() { run.Comment(maintainer, issue, replanCommand+"\n"+feedback) }))
		run.Script(planner, labelsDuring(run, &replanned), scriptedagent.FinishWithOutput(planOutcome, replanSummary, replannedPlan))
		scriptApproval(run)
		command(run, maintainer, issue, implementCommand)
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"planning", "development", "planning", "review"}) {
			t.Fatalf("admitted Stages = %q, want the replan once development ended, and the review once CI passed", stages)
		}
		wantDeclarations(t, run, baseline.Developer)
		wantLabels(t, "while the replan runs between Stages", replanned, plannedBindingLabel, planningIndicator)
		description := wantDescription(t, "the Issue description after the late replan", run, replannedPlan)
		if review := onlyPrompt(t, profilePrompts(run, baseline.Reviewer), 0, "Reviewer"); !strings.Contains(review, reported(published(description))) {
			t.Errorf("the Reviewer's prompt does not report the new revision %s:\n%s", reported(published(description)), review)
		}
		wantAttemptCompleted(t, mustRead(t, read))
	})
}

// planning-budget-exhausted-hands-off (M6-Q16): the template's planning
// Stage runs at most five times per Attempt, the first plan and four
// replans; a sixth /omnigrex replan moves the Work Item to Human Handoff
// with cause LIMIT_EXHAUSTED and leaves the fifth revision in the
// description.
func TestPlanningBudgetExhaustedHandsOff(t *testing.T) {
	t.Parallel()
	revision := func(number int) string {
		return fmt.Sprintf("## Requirements\n\n- Revision P%d of the greeting plan.\n\n## Approach\n\n1. Write `GREETING.md`.", number)
	}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := plannedRun(t, target)
		run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, "Planned revision P1.", revision(1)))
		bindPlanned(t, run, maintainer, issue)
		for number := 2; number <= 5; number++ {
			run.Script(planner, scriptedagent.FinishWithOutput(planOutcome, fmt.Sprintf("Planned revision P%d.", number), revision(number)))
			command(run, maintainer, issue, replanCommand+"\n"+feedback)
		}
		if stages := admittedStages(run); !slices.Equal(stages, slices.Repeat([]string{"planning"}, 5)) {
			t.Fatalf("admitted Stages = %q, want planning five times", stages)
		}
		wantDescription(t, "the fifth revision", run, revision(5))

		command(run, maintainer, issue, replanCommand+"\n"+feedback)
		if stages := admittedStages(run); len(stages) != 5 {
			t.Errorf("admitted Stages = %q, want no sixth planning Turn", stages)
		}
		wantHandoff(t, mustRead(t, read), repository.HandoffLimitExhausted)
		wantLabels(t, "after the budget ran out", issueLabelsOf(run), plannedBindingLabel, needsHumanLabel)
		if comments := developerComments(t, run, "needs a human"); len(comments) != 1 {
			t.Errorf("on_handoff comments = %q, want one", comments)
		}
		wantDescription(t, "the description after the refused replan", run, revision(5))
	})
}

// wantIgnored checks that what act causes starts nothing and writes
// nothing as Omnigrex: no admission, no Omnigrex App mutation, and no new
// activation.
func wantIgnored(t *testing.T, run *scenario.Run, read workItemReader, what string, act func()) {
	t.Helper()
	admissions, written, before := len(run.Effects().Admissions), len(omnigrexMutations(run.Effects())), mustRead(t, read)
	act()
	run.Step()
	settle(run)
	if got := len(run.Effects().Admissions); got != admissions {
		t.Errorf("%s: admissions grew from %d to %d, want no Turn", what, admissions, got)
	}
	if got := omnigrexMutations(run.Effects()); len(got) != written {
		t.Errorf("%s: Omnigrex mutations grew from %d to %d, want none:\n  %s", what, written, len(got), strings.Join(got[written:], "\n  "))
	}
	after := mustRead(t, read)
	if len(after.Attempts) != len(before.Attempts) || len(after.Attempts[0].Activations) != len(before.Attempts[0].Activations) {
		t.Errorf("%s: Attempts %+v, want them as before %+v", what, after.Attempts, before.Attempts)
	}
}

// unauthorized-implement-ignored (M6-Q2, decision 0079): the template's
// implement command keeps the default write-or-above actor policy, so a
// reader's /omnigrex implement or /omnigrex replan, and another App's
// /omnigrex implement, are ignored: the Attempt stays idle with the plan.
// The maintainer's command then starts development.
func TestUnauthorizedImplementIgnored(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := plannedRun(t, target)
		planFirst(t, run, maintainer, issue)
		reader := run.User("rob", fakegithub.Read)

		wantIgnored(t, run, read, "a reader's implement", func() { run.Comment(reader, issue, implementCommand) })
		wantIgnored(t, run, read, "a reader's replan", func() { run.Comment(reader, issue, replanCommand) })
		wantIgnored(t, run, read, "another App's implement", func() { run.BotComment(scenario.ThirdPartyApp, issue, implementCommand) })
		wantLabels(t, "after the ignored commands", issueLabelsOf(run), plannedBindingLabel, planReadyIndicator)
		wantAttemptActive(t, mustRead(t, read))

		scriptDevelopment(run)
		scriptApproval(run)
		command(run, maintainer, issue, implementCommand)
		if stages := admittedStages(run); len(stages) < 2 || !slices.Equal(stages[:2], []string{"planning", "development"}) {
			t.Errorf("admitted Stages = %q, want the maintainer's command to start development", stages)
		}
	})
}

// plan-ready-indicator-and-continue-comment-after-plan (M6-Q16, Q17,
// section 3.7): while planning runs, the Issue shows omnigrex:planning;
// once the plan replaced the description, the Attempt is idle and the Issue
// shows omnigrex:plan-ready, and one short comment after the description
// update says that the plan is in the description and how to continue:
// /omnigrex implement, or feedback and /omnigrex replan. It does not repeat
// the plan. /omnigrex implement then clears the idle indicator.
func TestPlanReadyIndicatorAndContinueCommentAfterPlan(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := plannedRun(t, target)
		var planning []string
		run.Script(planner, labelsDuring(run, &planning), scriptedagent.FinishWithOutput(planOutcome, planSummary, plan))
		bindPlanned(t, run, maintainer, issue)

		wantLabels(t, "while planning runs", planning, plannedBindingLabel, planningIndicator)
		wantLabels(t, "once the plan is published", issueLabelsOf(run), plannedBindingLabel, planReadyIndicator)
		wantAttemptActive(t, mustRead(t, read))

		comments := developerComments(t, run, continueText)
		if len(comments) != 1 {
			t.Fatalf("continue comments = %q, want one", comments)
		}
		body := published(comments[0])
		for _, want := range []*regexp.Regexp{regexp.MustCompile(`/omnigrex implement`), regexp.MustCompile(`/omnigrex replan`), regexp.MustCompile(`(?i)description`)} {
			if !want.MatchString(body) {
				t.Errorf("the continue comment does not match %s, want it to say where the plan is and how to continue:\n%s", want, body)
			}
		}
		for _, line := range []string{"Link it from the README.", "## Acceptance criteria", planSummary} {
			if strings.Contains(body, line) {
				t.Errorf("the continue comment repeats %q, want it short, without the plan:\n%s", line, body)
			}
		}
		written := omnigrexMutations(run.Effects())
		update := slices.Index(written, descriptionUpdate)
		comment := slices.Index(written, `POST /repos/acme/widgets/issues/1/comments class="omnigrex"`)
		if update < 0 || comment < update {
			t.Errorf("Omnigrex mutations:\n  %s\nwant the description update and then the continue comment", strings.Join(written, "\n  "))
		}

		var developing []string
		scriptDevelopment(run, labelsDuring(run, &developing))
		scriptApproval(run)
		command(run, maintainer, issue, implementCommand)
		wantLabels(t, "while development runs", developing, plannedBindingLabel, developingLabel)
		if removals := countLines(omnigrexMutations(run.Effects()), removal(planReadyIndicator)); removals != 1 {
			t.Errorf("Omnigrex removals of %s = %d, want one, when development started", planReadyIndicator, removals)
		}
	})
}

// summaryDescription is a Developer Stage whose done outcome replaces the
// Issue description with the agent's output, which its declaration does
// not have, and ends the Attempt; its blocked outcome hands off, and the
// on_handoff hook also replaces the description with the agent's output.
var summaryDescription = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_issue_description_update: {include_agent_output: true}
stages:
  report:
    profile: developer
    instructions: Investigate the Issue and report what it needs.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      reported:
        kind: done
        ends_attempt: true
        actions:
          - github_issue_description_update: {include_agent_output: true}
      blocked:
        kind: blocked
`

// description-update-publishes-summary-without-output (M6-Q20, Q26,
// section 3.4): github_issue_description_update is not limited to outcomes
// whose kind requires an output. With include_agent_output on a declaration
// without one it publishes the summary, quoted as summaries are, in an
// outcome's actions and in on_handoff alike; where no agent output exists,
// such as a Stage's on_start, include_agent_output is rejected as it is for
// github_comment.
func TestDescriptionUpdatePublishesSummaryWithoutOutput(t *testing.T) {
	t.Parallel()
	const summary = "Reported: a < b & c.\nNothing else."
	t.Run("a done outcome's summary", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := m6Run(t, target, summaryDescription)
			run.Script(baseline.Developer, scriptedagent.Finish("reported", summary))
			bind(run, maintainer, issue)
			wantBound(t, run)

			raw := issueBody(t, run)
			wantQuoted(t, "the Issue description", published(raw), "a &lt; b &amp; c.", "Nothing else.")
			if strings.Contains(raw, originalRequest) || !strings.Contains(raw, "<!-- omnigrex") {
				t.Errorf("the Issue description = %q, want the quoted summary with the hidden Omnigrex marker in place of the request", raw)
			}
			wantAttemptCompleted(t, mustRead(t, read))
		})
	})
	t.Run("the blocked reason in on_handoff", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := m6Run(t, target, summaryDescription)
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
			bind(run, maintainer, issue)
			wantBound(t, run)

			wantHandoff(t, mustRead(t, read), repository.HandoffBlocked)
			wantQuoted(t, "the Issue description", published(issueBody(t, run)), blockedReason)
		})
	})
	t.Run("include_agent_output where no agent output exists", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			onStart := strings.Replace(summaryDescription, "    inputs: [work_item]\n",
				"    inputs: [work_item]\n    on_start:\n      - github_issue_description_update: {include_agent_output: true}\n", 1)
			reportedInvalid(t, target, onStart, regexp.MustCompile(`include_agent_output`), regexp.MustCompile(`on_start`))
			// The same action in the outcome's actions loads.
			run, maintainer, issue, _ := m6Run(t, target, summaryDescription)
			run.Script(baseline.Developer, scriptedagent.Finish("reported", summary))
			bind(run, maintainer, issue)
			wantBound(t, run)
		})
	})
}

// chainedPlanning is a Definition that auto-chains: its plan outcome
// replaces the description and emits plan.published, which starts
// development without a human command (M6-Q2).
var chainedPlanning = "version: 1\n" + `states:
  completed: {github_label: work:done}
  human_handoff: {github_label: work:stuck}
  waiting_for_input: {github_label: work:asking}
  idle: {github_label: work:idle}
stages:
  planning:
    profile: planner
    instructions: Investigate the Issue and write an implementation plan.
    inputs: [work_item]
    status: {github_label: work:planning}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        actions:
          - github_issue_description_update: {include_agent_output: true}
          - omnigrex_event: plan.published
  development:
    profile: developer
    instructions: Implement the plan in the Issue description and open one Change Proposal.
    inputs: [work_item, event]
    status: {github_label: work:building}
    triggers:
      - omnigrex_event: plan.published
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// plan-outcome-event-starts-development (M6-Q2 auto-chain, Q22): a
// Definition may chain development to the plan: the plan outcome replaces
// the description and emits an omnigrex_event that starts development at
// once, with no human command; the Developer's prompt reports the plan in
// the description, and its event input carries the declaration's summary.
// The Attempt is never idle and completes with development.
func TestPlanOutcomeEventStartsDevelopment(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, chainedPlanning)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		scriptDevelopment(run)
		bind(run, maintainer, issue)
		wantBound(t, run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"planning", "development"}) {
			t.Fatalf("admitted Stages = %q, want development chained to the plan; Omnigrex reported %q", stages, omnigrexCommentBodies(t, run))
		}
		description := wantDescription(t, "the Issue description", run, plan)
		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
		if !strings.Contains(prompt, reported(published(description))) {
			t.Errorf("the Developer's prompt does not report the plan in the description %s:\n%s", reported(published(description)), prompt)
		}
		if !strings.Contains(prompt, planSummary) {
			t.Errorf("the Developer's prompt lacks the plan declaration's summary %q in its event input:\n%s", planSummary, prompt)
		}
		if additions := countLines(omnigrexMutations(run.Effects()), addition("work:idle")); additions != 0 {
			t.Errorf("Omnigrex additions of work:idle = %d, want none: development is chained to the plan", additions)
		}
		wantAttemptCompleted(t, mustRead(t, read))
	})
}

// description-update-retried-idempotently (section 3.4, added by the P4
// ATDD step): the description update runs as an ordered durable effect job
// with bounded retries. A response lost after GitHub applied it is retried
// and writes the same body, and the continue comment follows once; an
// update that fails for good moves the Work Item to Human Handoff with cause
// EFFECT_FAILED, and the continue comment queued after it never runs.
func TestDescriptionUpdateRetriedIdempotently(t *testing.T) {
	t.Parallel()
	t.Run("a lost response", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := plannedRun(t, target)
			hits := run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodPatch, Path: "/repos/acme/widgets/issues/1", Body: `"body"`, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
			})
			planFirst(t, run, maintainer, issue)

			if hits() != 1 {
				t.Errorf("lost update responses = %d, want the one injected", hits())
			}
			wantDescription(t, "the Issue description after the retry", run, plan)
			if comments := developerComments(t, run, continueText); len(comments) != 1 {
				t.Errorf("continue comments = %d, want one", len(comments))
			}
			wantAttemptActive(t, mustRead(t, read))
		})
	})
	t.Run("an update that fails for good", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := plannedRun(t, target)
			hits := run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodPatch, Path: "/repos/acme/widgets/issues/1", Body: `"body"`, Status: http.StatusBadGateway, Times: -1,
			})
			planFirst(t, run, maintainer, issue)
			for range 30 {
				run.AdvanceClock(10 * time.Minute)
				run.Step()
			}
			settle(run)

			if hits() < 2 {
				t.Errorf("update attempts = %d, want the update retried", hits())
			}
			wantHandoff(t, mustRead(t, read), repository.HandoffEffectFailed)
			if raw := issueBody(t, run); raw != originalRequest {
				t.Errorf("the Issue description = %q, want the original request", raw)
			}
			if comments := developerComments(t, run, continueText); len(comments) != 0 {
				t.Errorf("continue comments = %q, want none after the failed update", comments)
			}
		})
	})
}
