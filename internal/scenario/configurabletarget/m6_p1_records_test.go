package configurabletarget_test

import (
	"context"
	"log/slog"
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

// The repository records of a published plan (M6-Q5, M6-Q6, decision
// 0092), on each tier: the declaration keeps the Stage output as written
// with its redacted copy, the plan revision's number in the Work Item, and
// the default-branch commit its Turn investigated.
func TestPublishedPlanRecordsItsOutputAndRevision(t *testing.T) {
	t.Parallel()
	leaked := plan + "\n\nThe client reads the key " + scenario.ProviderAPIKey + "."
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, planWorkflow)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, leaked))
		bind(run, maintainer, issue)
		wantBound(t, run)

		checkouts := run.AgentCheckouts()
		if len(checkouts) != 1 {
			t.Fatalf("Planner Turn checkouts = %q, want one", checkouts)
		}
		declared := plannedActivation(t, read)
		if declared.OutcomeOutput != leaked {
			t.Errorf("recorded output = %q, want the output as written %q", declared.OutcomeOutput, leaked)
		}
		if redacted := declared.RedactedOutcomeOutput; redacted == "" || strings.Contains(redacted, scenario.ProviderAPIKey) || !strings.Contains(redacted, "Link it from the README.") {
			t.Errorf("recorded redacted output = %q, want the output without the provider credential", redacted)
		}
		if declared.PlanRevision != 1 || declared.InvestigatedCommit != checkouts[0] {
			t.Errorf("recorded plan revision = (P%d, %q), want (P1, %q)", declared.PlanRevision, declared.InvestigatedCommit, checkouts[0])
		}
	})
}

// A Planner Turn that refreshes the default branch to a newer commit before
// it declares its plan investigated that commit, not the one its workspace
// started from (M6-Q6): the commit of the Turn's latest refresh is recorded
// with the plan revision and logged. The memory target refreshes scripted
// workspaces.
func TestPlanRevisionRecordsTheRefreshedCommit(t *testing.T) {
	t.Parallel()
	logged := &recordedLog{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
	}}
	run, maintainer, issue := composedRun(t, composed, map[string]string{".omnigrex/workflows/x.yaml": planWorkflow, ".omnigrex/team/planner.md": plannerProfile})
	var newer string
	run.Script(planner,
		scriptedagent.Hook(func(context.Context) error {
			newer = run.CommitDefaultBranch(maintainer, map[string]string{"docs/greeting-notes.md": "Prefer a short greeting.\n"})
			return nil
		}),
		scriptedagent.Invoke("refresh_default_branch", map[string]any{}),
		scriptedagent.FinishWithOutput("planned", planSummary, plan))
	bind(run, maintainer, issue)
	wantBound(t, run)

	checkouts, refreshes := run.AgentCheckouts(), run.AgentRefreshes()
	if len(checkouts) != 1 || newer == "" || newer == checkouts[0] || !slices.Equal(refreshes, []string{newer}) {
		t.Fatalf("Planner checkouts = %q and refreshes = %q, want one checkout and one refresh to the newer commit %q", checkouts, refreshes, newer)
	}
	item, err := composed.items.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	declared := plannedOf(t, item)
	if declared.PlanRevision != 1 || declared.InvestigatedCommit != newer {
		t.Errorf("recorded plan revision = (P%d, %q), want (P1, %q), the refreshed commit and not the checkout %q", declared.PlanRevision, declared.InvestigatedCommit, newer, checkouts[0])
	}
	logged.mutex.Lock()
	lines := logged.buffer.String()
	logged.mutex.Unlock()
	if !strings.Contains(lines, "investigated_commit="+newer) {
		t.Errorf("the coordinator's log does not name the refreshed commit %s as investigated:\n%s", newer, lines)
	}
}

// plannedActivation is the stored planning activation that declared
// planned.
func plannedActivation(t *testing.T, read workItemReader) repository.Activation {
	t.Helper()
	item, err := read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return plannedOf(t, item)
}

// plannedOf is the activation of item that declared planned.
func plannedOf(t *testing.T, item repository.WorkItem) repository.Activation {
	t.Helper()
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.Outcome == "planned" {
				return activation
			}
		}
	}
	t.Fatalf("the Work Item has no activation that declared planned: %+v", item.Attempts)
	return repository.Activation{}
}

// A new complete_stage operation that declares the recorded outcome again
// with another summary or output is refused with the reason, on each tier:
// the recorded declaration never changes, so the agent must not believe its
// new text was recorded. The same operation still replays the recorded
// result, a new operation with the same content returns it too, and the
// published output is the recorded one.
func TestRedeclarationWithOtherContentRefused(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, reportWorkflow())
		recorded, changed := plan, "## Requirements\n\n- Something else entirely."
		run.Script(baseline.Developer,
			declare("report-1", "reported", reportSummary, &recorded),
			declare("report-2", "reported", reportSummary, &changed),
			declare("report-3", "reported", "Reported something else.", &recorded),
			declare("report-4", "reported", reportSummary, nil),
			// The same operation as the first declaration.
			declare("report-1", "reported", reportSummary, &recorded),
			scriptedagent.FinishWithOutput("reported", reportSummary, recorded))
		bind(run, maintainer, issue)
		wantBound(t, run)

		statuses, texts := declarations(run, baseline.Developer)
		if len(statuses) != 6 {
			t.Fatalf("complete_stage answers = %q, want six", statuses)
		}
		for index := 1; index <= 3; index++ {
			if statuses[index] == scriptedagent.Succeeded || !strings.Contains(texts[index], "different summary or output") {
				t.Errorf("redeclaration %d with other content = %q %q, want it refused because the outcome is declared with other content", index, statuses[index], texts[index])
			}
		}
		for _, index := range []int{4, 5} {
			if statuses[index] != scriptedagent.Succeeded || texts[index] != texts[0] {
				t.Errorf("redeclaration %d with the recorded content = %q %q, want the recorded result %q", index, statuses[index], texts[index], texts[0])
			}
		}
		body := onlyComment(t, run, reportComment)
		wantMarkdownLines(t, "the report comment", body, recorded)
		if strings.Contains(body, "Something else entirely.") {
			t.Errorf("the report comment holds a refused redeclaration's output:\n%s", body)
		}
		item := mustRead(t, read)
		wantAttemptCompleted(t, item)
		if activation := item.Attempts[0].Activations[0]; activation.OutcomeSummary != reportSummary || activation.OutcomeOutput != recorded {
			t.Errorf("recorded declaration = (%q, %q), want the first one (%q, %q)", activation.OutcomeSummary, activation.OutcomeOutput, reportSummary, recorded)
		}
	})
}

// The event input carries the Stage output readably, as the Markdown the
// agent wrote, quoted line by line as reported text (M6-Q22): no line of it
// becomes a line of the prompt.
func TestEventInputQuotesTheOutputLineByLine(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, _ := m6Run(t, readableTargets["memory"], reportChain("[work_item, event]", false))
	run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, plan))
	run.Script(baseline.Developer, scriptedagent.Finish("finished", "Followed up."))
	bind(run, maintainer, issue)
	wantBound(t, run)

	follow := onlyPrompt(t, profilePrompts(run, baseline.Developer), 1, "follow Stage")
	for line := range strings.Lines(plan) {
		line = strings.TrimRight(line, "\n")
		want := strings.TrimRight("  > "+line, " ") + "\n"
		if !strings.Contains(follow, want) {
			t.Errorf("the follow Stage's prompt lacks the output line %q quoted as %q:\n%s", line, want, follow)
		}
		if line != "" && slices.Contains(strings.Split(follow, "\n"), line) {
			t.Errorf("the output line %q is a line of the follow Stage's prompt:\n%s", line, follow)
		}
	}
}

// A published Stage output keeps live the mentions of the Issue's human
// participants, its author, its assignees, and the Users who commented on
// it, in any case, and breaks every other mention, a team's included, in
// code too (decision 0093, amended 2026-12-15).
func TestPublishedOutputMentionsOnlyTheIssuesHumanParticipants(t *testing.T) {
	t.Parallel()
	const output = "Thanks @alice, @Bob and @carol.\n\nNot @octocat, @dave, or @alice/reviewers.\n\n```\n@octocat\n```"
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, _ := m6Run(t, target, reportWorkflow())
		bob, carol := run.User("bob", fakegithub.Read), run.User("carol", fakegithub.Write)
		run.User("dave", fakegithub.Write)
		run.Comment(bob, issue, "I would like this too.")
		run.Assign(maintainer, carol, issue)
		run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, output))
		bind(run, maintainer, issue)
		wantBound(t, run)

		body := onlyComment(t, run, reportComment)
		for _, live := range []string{"@alice,", "@Bob ", "@carol."} {
			if !strings.Contains(body, live) {
				t.Errorf("the report comment lacks the live mention %q:\n%q", live, body)
			}
		}
		for _, broken := range []string{"@\u200boctocat,", "@\u200bdave,", "@\u200balice/reviewers.", "```\n@\u200boctocat\n```"} {
			if !strings.Contains(body, broken) {
				t.Errorf("the report comment lacks the broken mention %q:\n%q", broken, body)
			}
		}
	})
}
