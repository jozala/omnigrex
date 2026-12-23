package configurabletarget_test

// M6 slice P1 (M6 plan section 2: M6-Q1, Q3, Q4 comment variant, Q5, Q6,
// Q7, Q19, Q20, Q21, Q22, Q24; design sections 3.1 to 3.3 and the
// github_comment part of 3.4): the Stage output of complete_stage and the
// plan_published outcome kind. The scenarios run on every readable target
// (memory, and postgres in the integration tier), except the one that reads
// the coordinator's log, which only the composed memory target configures.
// They are written from the plan before the implementation.
//
// Expected behaviour of the targets:
//
//   - complete_stage accepts an optional output, a Markdown document of at
//     most 60,000 bytes of UTF-8; a longer one fails the call and nothing is
//     recorded (M6-Q5). An output that would not fit GitHub's 65,536-byte
//     body once rendered under an action of the declared outcome, with the
//     action's own text, fails the call with the reason, so the agent
//     shortens it in the same Turn; nothing is ever cut (M6-Q24).
//   - plan_published requires a non-empty output, and only the PLANNER Role
//     may declare it; PLANNER may also declare needs_human_input and
//     blocked, never done (M6-Q5, Q21). A Definition whose Stage binds a
//     Profile whose Role may not declare an outcome kind fails to load.
//   - include_agent_output shows the output when the declaration has one,
//     and the summary otherwise (M6-Q20). An output renders as Markdown,
//     not quoted, with mentions broken, /omnigrex lines escaped, HTML
//     comments stripped, and control characters other than line feeds and
//     tabs removed; summaries keep the quoted rendering (M6-Q19).
//   - The output gets the default redaction of a summary (decision 0080,
//     LL3), and an omnigrex_event carries it to the event input of the Stage
//     it starts (M6-Q22).
//   - The coordinator numbers plan revisions per Work Item (P1, P2, ...)
//     and records and logs each with the default-branch commit the
//     Planner's Turn investigated (M6-Q6, section 3.2).

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// planner is the scenario's Planner Agent Profile.
	planner        = "planner"
	plannerProfile = "---\nname: planner\nrole: PLANNER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n  edit: allow\n---\nAct as the Planner of the scenario repository.\n"

	// planComment is the text of the plan outcome's comment, and
	// reportComment the text of a Developer report's comment.
	planComment   = "The plan for this Issue."
	reportComment = "The agent's report."
	followComment = "The follow-up Stage finished."

	planSummary   = "Planned the greeting."
	reportSummary = "Reported on the greeting."

	// maxOutputBytes is the Stage output limit (M6-Q5) and maxBodyBytes
	// GitHub's body limit (M6-Q24).
	maxOutputBytes = 60_000
	maxBodyBytes   = 65_536
)

// plan is a Markdown plan, which renders as Markdown, not as a quote.
const plan = "## Requirements\n\n- Add a greeting file for new contributors.\n\n## Approach\n\n1. Write `GREETING.md`.\n2. Link it from the README.\n\n## Acceptance criteria\n\n- The README links the greeting."

// planWorkflow is one planning Stage of the planner Profile whose plan
// outcome comments with the plan and ends the Attempt, and which may ask a
// human or hand off as blocked.
var planWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  planning:
    profile: planner
    instructions: Investigate the Issue and write an implementation plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        description: Declare when your output is the complete plan.
        ends_attempt: true
        actions:
          - github_comment:
              text: ` + planComment + `
              include_agent_output: true
      needs_input:
        kind: needs_human_input
      blocked:
        kind: blocked
`

// replanWorkflow is a planning Stage that a /omnigrex replan command
// activates again in the same Attempt, whose plan outcome does not end it.
var replanWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  planning:
    profile: planner
    instructions: Investigate the Issue and write an implementation plan.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_action: replan
        description: Runs replan.
    outcomes:
      planned:
        kind: plan_published
        actions:
          - github_comment:
              text: ` + planComment + `
              include_agent_output: true
`

// reportWorkflow is a Developer Stage whose done outcome comments with the
// agent's output and ends the Attempt: any Stage may use an output
// (M6-Q5), so the output's rendering and limits are reached without the
// plan_published kind.
func reportWorkflow(commentOptions ...string) string {
	return "version: 1\n" + formerDefaultStates + `stages:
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
` + commentWith(outcomeIndent8, reportComment, append([]string{includeOutput}, commentOptions...)...)
}

// reportChain is a Developer report Stage whose done outcome emits
// report.done, with eventOptions as the members of its omnigrex_event
// action, which activates a follow Stage of the developer Profile with
// inputs, whose done outcome comments with its own agent output and ends
// the Attempt. When commented, the report outcome first comments with the
// agent's output; a scenario that reads the follow Stage's prompt leaves
// that comment out, since the work_item input may inline it (M6-Q14).
func reportChain(inputs string, commented bool, eventOptions ...string) string {
	var actions string
	if commented {
		actions = commentWith(outcomeIndent8, reportComment, includeOutput)
	}
	actions += outcomeIndent8 + "- omnigrex_event: report.done\n"
	for _, option := range eventOptions {
		actions += outcomeIndent8 + "  " + option + "\n"
	}
	return "version: 1\n" + formerDefaultStates + `stages:
  report:
    profile: developer
    instructions: Investigate the Issue and report what it needs.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      reported:
        kind: done
        actions:
` + actions + `  follow:
    profile: developer
    instructions: Follow up on the report.
    inputs: ` + inputs + `
    triggers:
      - omnigrex_event: report.done
    outcomes:
      finished:
        kind: done
        ends_attempt: true
        actions:
` + commentWith(outcomeIndent8, followComment, includeOutput)
}

// m6Run starts a readable Run of definition whose repository also holds the
// planner Profile.
func m6Run(t *testing.T, target readableTarget, definition string) (*scenario.Run, fakegithub.User, int, workItemReader) {
	t.Helper()
	return readableRun(t, target, map[string]string{".omnigrex/workflows/x.yaml": definition, ".omnigrex/team/planner.md": plannerProfile})
}

// bind adds the binding label and runs the Attempt to quiescence.
func bind(run *scenario.Run, maintainer fakegithub.User, issue int) {
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
}

// declarations returns the answers to the complete_stage calls of profile,
// in order: each call's status and result text.
func declarations(run *scenario.Run, profile string) ([]scriptedagent.Status, []string) {
	var statuses []scriptedagent.Status
	var texts []string
	results := run.AgentResults()
	for index, call := range run.AgentCalls() {
		if call.Profile == profile && call.Tool == completestage.ToolName {
			statuses, texts = append(statuses, call.Status), append(texts, results[index])
		}
	}
	return statuses, texts
}

// wantDeclarations checks that the complete_stage calls of profile were
// refused for each refusal and then accepted, in that order, and that each
// refusal's answer matches its reason.
func wantDeclarations(t *testing.T, run *scenario.Run, profile string, refusals ...*regexp.Regexp) {
	t.Helper()
	statuses, texts := declarations(run, profile)
	if len(statuses) < len(refusals)+1 {
		t.Fatalf("complete_stage answers of %s = %q %q, want %d refusals and then an acceptance", profile, statuses, texts, len(refusals))
	}
	for index, reason := range refusals {
		if statuses[index] == scriptedagent.Succeeded {
			t.Errorf("complete_stage call %d of %s succeeded, want it refused", index, profile)
		} else if !reason.MatchString(texts[index]) {
			t.Errorf("complete_stage call %d of %s was refused with %q, want a reason matching %s", index, profile, texts[index], reason)
		}
	}
	if accepted := statuses[len(refusals)]; accepted != scriptedagent.Succeeded {
		t.Errorf("complete_stage call %d of %s = %s %q, want it accepted", len(refusals), profile, accepted, texts[len(refusals)])
	}
}

// declare is an Invoke of complete_stage that declares outcome with
// summary and, unless it is nil, output, under a fresh operation, or under
// operation when it is not "".
func declare(operation, outcome, summary string, output *string) scriptedagent.Intent {
	arguments := map[string]any{"outcome": outcome, "summary": summary}
	if output != nil {
		arguments["output"] = *output
	}
	if operation != "" {
		arguments["operation_id"] = operation
	}
	return scriptedagent.Invoke(completestage.ToolName, arguments)
}

// wantMarkdownLines checks that each line of want is a whole line of body:
// the output renders as Markdown, not as a quote (M6-Q19).
func wantMarkdownLines(t *testing.T, what, body string, want string) {
	t.Helper()
	lines := strings.Split(body, "\n")
	for _, line := range strings.Split(want, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !slices.Contains(lines, line) {
			t.Errorf("%s: no line %q, want the output rendered as Markdown, unquoted:\n%s", what, line, body)
		}
	}
}

// wantAttemptCompleted checks that the Run's one Attempt is COMPLETED.
func wantAttemptCompleted(t *testing.T, item repository.WorkItem) {
	t.Helper()
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
		t.Errorf("Attempts = %s, want the one Attempt COMPLETED", described(item.Attempts))
	}
}

// outputOf returns Markdown text of exactly size bytes, line after line.
func outputOf(size int) string {
	var text strings.Builder
	for line := 1; text.Len() < size; line++ {
		fmt.Fprintf(&text, "Plan line %05d: keep the greeting short and friendly.\n", line)
	}
	return text.String()[:size]
}

// planner-publishes-plan-as-comment (M6-Q1, Q4 comment variant, Q5, Q6,
// Q20): a configurable planning Stage of the planner Profile runs like any
// other Stage, its Turn declares plan_published with the plan as its
// output, and the outcome's github_comment with include_agent_output
// publishes the whole plan, as Markdown, instead of the summary. A plan at
// the output limit is published whole in one comment, never cut.
func TestPlannerPublishesPlanAsComment(t *testing.T) {
	t.Parallel()
	t.Run("a plan", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := m6Run(t, target, planWorkflow)
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
			bind(run, maintainer, issue)
			wantBound(t, run)

			admissions := run.Effects().Admissions
			if len(admissions) != 1 || admissions[0].Stage != "planning" || admissions[0].Role != "PLANNER" || admissions[0].Profile != planner {
				t.Errorf("admissions = %+v, want the one planning Turn of the planner Profile with Role PLANNER", admissions)
			}
			prompt := onlyPrompt(t, profilePrompts(run, planner), 0, "Planner")
			if line := outcomeLine(t, prompt, "planned"); !strings.HasPrefix(line, "- planned (plan_published)") {
				t.Errorf("outcome line %q, want planned of kind plan_published", line)
			}
			wantDeclarations(t, run, planner)
			body := onlyComment(t, run, planComment)
			wantMarkdownLines(t, "the plan comment", body, plan)
			if strings.Contains(body, planSummary) {
				t.Errorf("the plan comment holds the summary %q, want only the output it has (M6-Q20):\n%s", planSummary, body)
			}
			wantAttemptCompleted(t, mustRead(t, read))
		})
	})
	t.Run("a plan at the output limit", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := m6Run(t, target, planWorkflow)
			long := outputOf(maxOutputBytes)
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, long))
			bind(run, maintainer, issue)
			wantBound(t, run)

			wantDeclarations(t, run, planner)
			body := onlyComment(t, run, planComment)
			if !strings.Contains(body, strings.TrimSpace(long)) {
				t.Errorf("the plan comment of %d bytes does not hold the whole plan of %d bytes; it ends:\n%s", len(body), len(long), body[max(0, len(body)-300):])
			}
			if strings.Contains(strings.ToLower(body), "truncated") {
				t.Error("the plan comment was truncated, want the whole plan (M6-Q4, Q24)")
			}
		})
	})
}

// recordedRevision matches a log line that names plan revision number of
// the declaration, P<number>.
func recordedRevision(number int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`(?i)\bP%d\b|revision\W{0,3}(P)?%d\b`, number, number))
}

// plan-revisions-numbered-with-investigated-commit (M6-Q6, section 3.2):
// each plan revision is numbered per Work Item, P1 then P2, and recorded
// with the default-branch commit its Planner Turn investigated, the
// workspace base the Turn checked out; the coordinator logs both. GitHub
// does not show them (M6 adds no text variables to actions), so the
// coordinator's log is the observable surface: it is configured only on
// the composed memory target.
func TestPlanRevisionsNumberedWithInvestigatedCommit(t *testing.T) {
	t.Parallel()
	logged := &recordedLog{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
	}}
	run, maintainer, issue := composedRun(t, composed, map[string]string{".omnigrex/workflows/x.yaml": replanWorkflow, ".omnigrex/team/planner.md": plannerProfile})
	run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
	bind(run, maintainer, issue)
	wantBound(t, run)

	run.CommitDefaultBranch(maintainer, map[string]string{"docs/greeting-notes.md": "Prefer a short greeting.\n"})
	const replanned = "## Requirements\n\n- Add a short greeting file.\n\n## Approach\n\n1. Write `GREETING.md` as the notes suggest."
	run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the shorter greeting.", replanned))
	run.Comment(maintainer, issue, "/omnigrex replan\nPlease keep it short.")
	run.Step()
	settle(run)

	checkouts := run.AgentCheckouts()
	if len(checkouts) != 2 || checkouts[0] == "" || checkouts[1] == "" {
		t.Fatalf("Planner Turn checkouts = %q, want two, one per revision", checkouts)
	}
	if bodies := developerComments(t, run, planComment); len(bodies) != 2 || !strings.Contains(bodies[0], "Link it from the README.") || !strings.Contains(bodies[1], "as the notes suggest.") {
		t.Errorf("plan comments = %q, want P1's plan and then P2's", bodies)
	}
	logged.mutex.Lock()
	lines := logged.buffer.String()
	logged.mutex.Unlock()
	for index, commit := range checkouts {
		revision := recordedRevision(index + 1)
		found := false
		for line := range strings.Lines(lines) {
			if strings.Contains(strings.ToLower(line), "plan") && strings.Contains(line, commit) && revision.MatchString(line) {
				found = true
			}
		}
		if !found {
			t.Errorf("the coordinator's log has no plan line that names revision P%d with its investigated commit %s:\n%s", index+1, commit, lines)
		}
	}
}

// plan-output-over-limit-rejected (M6-Q5): an output over 60,000 bytes of
// UTF-8 fails complete_stage with a clear error, counted in bytes and not
// characters, and nothing is recorded or published; the agent shortens it
// in the same Turn and the output at the limit is accepted.
func TestPlanOutputOverLimitRejected(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, reportWorkflow())
		tooLong := strings.Repeat("x", maxOutputBytes+1)
		// 15,001 characters of four bytes each: within 60,000 characters,
		// over 60,000 bytes.
		wide := strings.Repeat("😀", maxOutputBytes/4+1)
		fits := outputOf(maxOutputBytes)
		run.Script(baseline.Developer,
			declare("", "reported", reportSummary, &tooLong),
			declare("", "reported", reportSummary, &wide),
			scriptedagent.FinishWithOutput("reported", reportSummary, fits))
		bind(run, maintainer, issue)
		wantBound(t, run)

		limit := regexp.MustCompile(`(?i)60[,.]?000|bytes?|too (long|large)|limit`)
		wantDeclarations(t, run, baseline.Developer, limit, limit)
		bodies := developerComments(t, run, reportComment)
		if len(bodies) != 1 {
			t.Fatalf("report comments = %d, want the one of the accepted output", len(bodies))
		}
		if strings.Contains(bodies[0], "😀") || strings.Contains(bodies[0], strings.Repeat("x", 100)) {
			t.Error("the report comment holds a refused output, want only the accepted one")
		}
		if !strings.Contains(bodies[0], strings.TrimSpace(fits)) {
			t.Error("the report comment does not hold the whole accepted output")
		}
		wantAttemptCompleted(t, mustRead(t, read))
	})
}

// plan-published-without-output-rejected (M6-Q5, section 3.2): the
// evidence of plan_published is a non-empty output, so a declaration
// without one, or with only white space, fails complete_stage; the Planner
// then declares with the plan.
func TestPlanPublishedWithoutOutputRejected(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, planWorkflow)
		blank := " \n\t\n"
		run.Script(planner,
			declare("", "planned", planSummary, nil),
			declare("", "planned", planSummary, &blank),
			scriptedagent.FinishWithOutput("planned", planSummary, plan))
		bind(run, maintainer, issue)
		wantBound(t, run)

		missing := regexp.MustCompile(`(?i)output`)
		wantDeclarations(t, run, planner, missing, missing)
		bodies := developerComments(t, run, planComment)
		if len(bodies) != 1 {
			t.Fatalf("plan comments = %q, want the one of the plan", bodies)
		}
		wantMarkdownLines(t, "the plan comment", published(bodies[0]), plan)
		wantAttemptCompleted(t, mustRead(t, read))
	})
}

// reportedInvalid checks that binding the Issue to definition started no
// Turn and reported the invalid Definition with a reason that matches
// every pattern.
func reportedInvalid(t *testing.T, target readableTarget, definition string, patterns ...*regexp.Regexp) {
	t.Helper()
	run, maintainer, issue, _ := m6Run(t, target, definition)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if admissions := run.Effects().Admissions; len(admissions) != 0 {
		t.Errorf("admissions = %+v, want none for an invalid Definition", admissions)
	}
	reports := omnigrexCommentBodies(t, run)
	if len(reports) != 1 {
		t.Fatalf("Omnigrex comments = %q, want the one report of the invalid Definition", reports)
	}
	for _, pattern := range patterns {
		if !pattern.MatchString(reports[0]) {
			t.Errorf("report %q, want a reason matching %s", reports[0], pattern)
		}
	}
}

// loads checks that binding the Issue to definition starts its planning
// Turn: the Definition loads.
func loads(t *testing.T, target readableTarget, definition string) {
	t.Helper()
	run, maintainer, issue, _ := m6Run(t, target, definition)
	run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
	bind(run, maintainer, issue)
	wantBound(t, run)
}

// non-planner-cannot-declare-plan-published (M6-Q5, section 3.2): only the
// PLANNER Role declares plan_published, so a Definition whose
// plan_published Stage binds a Developer Profile fails to load and is
// reported with the Role that may not declare the kind, while the same
// Stage of the planner Profile loads.
func TestNonPlannerCannotDeclarePlanPublished(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		developerPlanning := strings.Replace(planWorkflow, "profile: planner", "profile: developer", 1)
		reportedInvalid(t, target, developerPlanning, regexp.MustCompile(`DEVELOPER`), regexp.MustCompile(`plan_published`))
		loads(t, target, planWorkflow)
	})
}

// planner-cannot-declare-done (M6-Q21): PLANNER may not declare done, so a
// planning Stage with a done outcome fails to load and is reported with the
// Role and the kind; the same Stage with blocked instead loads.
func TestPlannerCannotDeclareDone(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		withDone := strings.Replace(planWorkflow, "      blocked:\n        kind: blocked\n", "      finished:\n        kind: done\n", 1)
		reportedInvalid(t, target, withDone, regexp.MustCompile(`PLANNER`), regexp.MustCompile(`\bdone\b`))
		loads(t, target, planWorkflow)
	})
}

// planner-blocked-hands-off (M6-Q21): a Planner that cannot write a plan
// declares blocked with its reason, which hands the Work Item to a human:
// the Attempt moves to Human Handoff with cause BLOCKED, and the on_handoff
// comment carries the reason, quoted as a summary is.
func TestPlannerBlockedHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, onHandoffWith(planWorkflow, includeCause, includeOutput))
		run.Script(planner, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
		bind(run, maintainer, issue)
		wantBound(t, run)

		wantHandoff(t, mustRead(t, read), repository.HandoffBlocked)
		body := onlyComment(t, run, handoffComment)
		wantQuoted(t, "the on_handoff comment", body, blockedReason)
		if bodies := developerComments(t, run, planComment); len(bodies) != 0 {
			t.Errorf("plan comments = %q, want none from a blocked Planner", bodies)
		}
	})
}

// planner-asks-human-and-continues (M6-Q3, Q5, Q7, section 3.2): a Planner
// that needs an answer asks a human through clarification and declares
// needs_human_input, which PLANNER may declare; nothing of the plan shows
// before the Stage ends. The answer continues the planning Turn, which
// assesses it and publishes the plan.
func TestPlannerAsksHumanAndContinues(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, planWorkflow)
		run.Script(planner, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(planner,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.FinishWithOutput("planned", planSummary, plan))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)

		item := mustRead(t, read)
		if len(item.Waits) != 1 || !item.Waits[0].Open() {
			t.Fatalf("Waits = %+v, want the planning Stage waiting for the answer", item.Waits)
		}
		if questions := developerComments(t, run, baseline.Question); len(questions) != 1 {
			t.Errorf("question comments = %q, want the Planner's question published", questions)
		}
		if bodies := developerComments(t, run, planComment); len(bodies) != 0 {
			t.Errorf("plan comments while waiting = %q, want none before the Stage ends (M6-Q5)", bodies)
		}

		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		settle(run)
		wantMarkdownLines(t, "the plan comment", onlyComment(t, run, planComment), plan)
		for index, call := range run.AgentCalls() {
			if call.Profile == planner && call.Status != scriptedagent.Succeeded {
				t.Errorf("Planner call %d %s = %s %q, want every call accepted", index, call.Tool, call.Status, run.AgentResults()[index])
			}
		}
		wantAttemptCompleted(t, mustRead(t, read))
	})
}

// ungranted is the gateway's answer to a tool outside the Turn's grant.
const ungranted = "invalid tool call"

// planner-role-policy-grants-clarification-and-no-publication (M6-Q7,
// section 3.3): a Planner Turn is granted the clarification tools, so the
// gateway checks the arguments of each instead of refusing the tool, and is
// never granted publish_changes, open_pr, or submit_review, which the
// gateway refuses as outside its grant. The calls carry no valid
// arguments, so none acts. The Role Policy's exact tool list is checked in
// internal/role (m6_planner_policy_test.go).
func TestPlannerRolePolicyGrantsClarificationAndNoPublication(t *testing.T) {
	t.Parallel()
	granted := []string{mcp.ToolRequestClarification, mcp.ToolResolveClarification, mcp.ToolAssessHumanInput, mcp.ToolGetCollaborationRecord, mcp.ToolPostMessage}
	refused := []string{mcp.ToolPublishChanges, mcp.ToolOpenPR, mcp.ToolSubmitReview}
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, _ := m6Run(t, target, planWorkflow)
		var intents []scriptedagent.Intent
		for _, tool := range append(slices.Clone(granted), refused...) {
			intents = append(intents, scriptedagent.Invoke(tool, map[string]any{"invalid": true}))
		}
		run.Script(planner, append(intents, scriptedagent.FinishWithOutput("planned", planSummary, plan))...)
		bind(run, maintainer, issue)
		wantBound(t, run)

		answers := map[string]string{}
		results := run.AgentResults()
		for index, call := range run.AgentCalls() {
			if call.Profile == planner {
				answers[call.Tool] = results[index]
			}
		}
		for _, tool := range granted {
			if answer, called := answers[tool]; !called || answer == ungranted {
				t.Errorf("the Planner's %s call was answered %q, want the tool granted", tool, answer)
			}
		}
		for _, tool := range refused {
			if answer := answers[tool]; answer != ungranted {
				t.Errorf("the Planner's %s call was answered %q, want it refused as outside the grant", tool, answer)
			}
		}
		if pulls := run.Effects().GitHub.PullRequests; len(pulls) != 0 {
			t.Errorf("Pull Requests = %+v, want none from a Planner", pulls)
		}
		wantDeclarations(t, run, planner)
	})
}

// stage-output-immutable-on-replay (M6-Q4, Q5, section 3.1): the output is
// recorded immutably with the declaration. A replayed complete_stage under
// the same operation with the same output returns the recorded result; one
// with a different output under the same operation is refused like any
// changed replay, and the published output is the recorded one.
func TestStageOutputImmutableOnReplay(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, reportWorkflow())
		recorded, changed := plan, "## Requirements\n\n- Something else entirely."
		run.Script(baseline.Developer,
			declare("report-declaration", "reported", reportSummary, &recorded),
			declare("report-declaration", "reported", reportSummary, &recorded),
			declare("report-declaration", "reported", reportSummary, &changed),
			scriptedagent.FinishWithOutput("reported", reportSummary, recorded))
		bind(run, maintainer, issue)
		wantBound(t, run)

		statuses, texts := declarations(run, baseline.Developer)
		if len(statuses) < 3 {
			t.Fatalf("complete_stage answers = %q, want the declaration and its two replays", statuses)
		}
		if statuses[0] != scriptedagent.Succeeded || statuses[1] != scriptedagent.Succeeded || texts[1] != texts[0] {
			t.Errorf("declaration and same replay = %q %q, want both accepted with the recorded result", statuses[:2], texts[:2])
		}
		if statuses[2] == scriptedagent.Succeeded {
			t.Errorf("the replay with a different output was accepted (%q), want it refused", texts[2])
		}
		body := onlyComment(t, run, reportComment)
		wantMarkdownLines(t, "the report comment", body, recorded)
		if strings.Contains(body, "Something else entirely.") {
			t.Errorf("the report comment holds the changed replay's output:\n%s", body)
		}
		wantAttemptCompleted(t, mustRead(t, read))
	})
}

// reviewer-output-shown-by-action (M6-Q5, Q20): any Stage may declare an
// output, such as a Reviewer's report with its approval, and
// include_agent_output shows the output of a declaration that has one and
// the summary of one that has none.
func TestReviewerOutputShownByAction(t *testing.T) {
	t.Parallel()
	const (
		published = "The Change Proposal is published."
		approved  = "The review is done."
		report    = "## Review report\n\n- The greeting file exists.\n- The README links it.\n\nNo findings."
	)
	workflow := strings.NewReplacer(
		"        actions:\n          - omnigrex_event: proposal.published\n",
		"        actions:\n"+commentWith(outcomeIndent8, published, includeOutput)+"          - omnigrex_event: proposal.published\n",
		"        kind: review_approved\n        ends_attempt: true\n",
		"        kind: review_approved\n        ends_attempt: true\n        actions:\n"+commentWith(outcomeIndent8, approved, includeOutput),
	).Replace(reviewWorkflow)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, workflow)
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.FinishWithOutput(baseline.OutcomeApproved, "The greeting matches the Issue.", report))
		bind(run, maintainer, issue)
		wantBound(t, run)

		wantQuoted(t, "the published outcome's comment, whose declaration has no output", onlyComment(t, run, published), "Added the greeting.")
		body := onlyComment(t, run, approved)
		wantMarkdownLines(t, "the approval's comment", body, report)
		if strings.Contains(body, "The greeting matches the Issue.") {
			t.Errorf("the approval's comment holds the summary, want only the output it has:\n%s", body)
		}
		wantAttemptCompleted(t, mustRead(t, read))
	})
}

// secretOutput is an output in which the agent leaks the deployment's model
// provider credential.
var secretOutput = "## Findings\n\n- The client reads the key " + scenario.ProviderAPIKey + " from the environment.\n- Rotate it."

// output-redacted-by-default (Also agreed, decision 0080 LL3, section 3.1):
// the output gets the default redaction of a summary. The comment that
// publishes it and the event that carries it to the next Stage's prompt
// leave the deployment's provider credential out unless the action sets
// redact: false, and the coordinator's log never carries the unredacted
// copy.
func TestOutputRedactedByDefault(t *testing.T) {
	t.Parallel()
	t.Run("the comment", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := m6Run(t, target, reportWorkflow())
			run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, secretOutput))
			bind(run, maintainer, issue)
			wantBound(t, run)

			body := onlyComment(t, run, reportComment)
			if strings.Contains(body, scenario.ProviderAPIKey) {
				t.Errorf("the report comment holds the provider credential, want the output redacted:\n%s", body)
			}
			wantMarkdownLines(t, "the report comment", body, "- Rotate it.")
		})
	})
	t.Run("the event", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := m6Run(t, target, reportChain("[work_item, event]", false))
			run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, secretOutput))
			run.Script(baseline.Developer, scriptedagent.Finish("finished", "Followed up."))
			bind(run, maintainer, issue)
			wantBound(t, run)

			follow := onlyPrompt(t, profilePrompts(run, baseline.Developer), 1, "follow Stage")
			if strings.Contains(follow, scenario.ProviderAPIKey) {
				t.Errorf("the follow Stage's prompt holds the provider credential, want the event's output redacted:\n%s", follow)
			}
			if !strings.Contains(follow, "Rotate it.") {
				t.Errorf("the follow Stage's prompt lacks the event's output:\n%s", follow)
			}
		})
	})
	t.Run("redact: false on the comment", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := m6Run(t, target, reportWorkflow(unredacted))
			run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, secretOutput))
			bind(run, maintainer, issue)
			wantBound(t, run)
			if body := onlyComment(t, run, reportComment); !strings.Contains(body, scenario.ProviderAPIKey) {
				t.Errorf("the unredacted report comment lacks the output as written:\n%s", body)
			}
		})
	})
	t.Run("redact: false on the event", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, _ := m6Run(t, target, reportChain("[work_item, event]", false, unredacted))
			run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, secretOutput))
			run.Script(baseline.Developer, scriptedagent.Finish("finished", "Followed up."))
			bind(run, maintainer, issue)
			wantBound(t, run)
			if follow := onlyPrompt(t, profilePrompts(run, baseline.Developer), 1, "follow Stage"); !strings.Contains(follow, scenario.ProviderAPIKey) {
				t.Errorf("the follow Stage's prompt lacks the unredacted output:\n%s", follow)
			}
		})
	})
	t.Run("the log", func(t *testing.T) {
		logged := &recordedLog{}
		composed := &composition{configure: func(config *configurabletarget.Composition) {
			config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
		}}
		run, maintainer, issue := composedRun(t, composed, workflowFile(reportWorkflow()))
		run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, secretOutput))
		bind(run, maintainer, issue)
		wantBound(t, run)

		wantDeclarations(t, run, baseline.Developer)
		logged.mutex.Lock()
		lines := logged.buffer.String()
		logged.mutex.Unlock()
		if strings.Contains(lines, scenario.ProviderAPIKey) {
			t.Errorf("the coordinator's log carries the unredacted output:\n%s", lines)
		}
	})
}

// output-too-large-once-rendered-rejected (M6-Q24, section 3.1): an output
// within 60,000 bytes that would exceed GitHub's 65,536-byte body once
// rendered under an action of the declared outcome, with the action's own
// text, fails complete_stage with the reason, so the agent shortens it in
// the same Turn; nothing is cut or handed off for size.
func TestOutputTooLargeOnceRenderedRejected(t *testing.T) {
	t.Parallel()
	// The action's own text of 4,096 characters of three bytes each.
	wideText := strings.Repeat("€", 4096)
	for name, tc := range map[string]struct {
		definition    string
		large, fits   string
		commentPrefix string
	}{
		// Rendering breaks every mention with a zero-width space of three
		// bytes, which takes this output past GitHub's body limit.
		"mentions that rendering breaks": {
			definition: reportWorkflow(), commentPrefix: reportComment,
			large: strings.Repeat("@ab\n", (maxOutputBytes-1000)/4), fits: strings.Repeat("@ab\n", 3000),
		},
		// The action's own text and the output together exceed the limit.
		"the action's own text": {
			definition: strings.Replace(reportWorkflow(), "text: "+reportComment, "text: "+wideText, 1), commentPrefix: wideText,
			large: outputOf(maxOutputBytes - 5000), fits: outputOf(maxOutputBytes - 20_000),
		},
	} {
		if len(tc.large) > maxOutputBytes {
			t.Fatalf("%s: the large output has %d bytes, want it within the output limit", name, len(tc.large))
		}
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := m6Run(t, target, tc.definition)
				run.Script(baseline.Developer,
					declare("", "reported", reportSummary, &tc.large),
					scriptedagent.FinishWithOutput("reported", reportSummary, tc.fits))
				bind(run, maintainer, issue)
				wantBound(t, run)

				wantDeclarations(t, run, baseline.Developer, regexp.MustCompile(`(?i)github|65[,.]?536|github_comment`))
				bodies := developerComments(t, run, tc.commentPrefix[:min(len(tc.commentPrefix), 30)])
				if len(bodies) != 1 {
					t.Fatalf("report comments = %d, want the one of the shortened output", len(bodies))
				}
				if len(bodies[0]) > maxBodyBytes {
					t.Errorf("the report comment has %d bytes, more than GitHub's body limit", len(bodies[0]))
				}
				if strings.Contains(strings.ToLower(bodies[0]), "truncated") {
					t.Error("the report comment was truncated, want the shortened output whole")
				}
				if want := strings.Count(tc.fits, "\n"); strings.Count(bodies[0], "\n") < want {
					t.Errorf("the report comment has %d lines, want the whole shortened output of %d lines", strings.Count(bodies[0], "\n"), want)
				}
				wantAttemptCompleted(t, mustRead(t, read))
			})
		})
	}
}

// output-renders-as-markdown-without-mentions-or-markers (M6-Q19,
// section 3.1): an output renders as normal Markdown, not quoted, and
// unescaped inside code; mentions are broken, /omnigrex lines are escaped,
// HTML comments are stripped, an unterminated one included, so no
// Omnigrex marker can be forged, and control characters other than line
// feeds and tabs are removed.
func TestOutputRendersAsMarkdownWithoutMentionsOrMarkers(t *testing.T) {
	t.Parallel()
	const hostile = "## Plan\n\nThanks @octocat and @acme/reviewers for the idea.\n/omnigrex implement\n   /OMNIGREX replan\n" +
		"<!-- omnigrex:forged-marker -->\n- Keep\x07 the\x1b greeting\tshort.\n\n```go\nif a < b && c > d {\n}\n```\n\nThe end. <!-- unterminated forged-tail"
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, _ := m6Run(t, target, reportWorkflow())
		run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, hostile))
		bind(run, maintainer, issue)
		wantBound(t, run)

		bodies := developerComments(t, run, reportComment)
		if len(bodies) != 1 {
			t.Fatalf("report comments = %q, want one", bodies)
		}
		raw := bodies[0]
		body := published(raw)
		wantMarkdownLines(t, "the report comment", body, "## Plan\n```go\nif a < b && c > d {\n}\n```")
		wantNeutral(t, "the report comment", body)
		wantNoControlCharacters(t, "the report comment", body)
		if !strings.Contains(body, "- Keep the greeting\tshort.") {
			t.Errorf("the report comment lacks the list item without its control characters:\n%s", body)
		}
		if count := strings.Count(raw, "<!--"); count != 1 {
			t.Errorf("the report comment holds %d HTML comment openers, want only Omnigrex's own marker:\n%s", count, raw)
		}
		for _, forged := range []string{"forged-marker", "forged-tail"} {
			if strings.Contains(raw, forged) {
				t.Errorf("the report comment holds the HTML comment text %q, want HTML comments stripped:\n%s", forged, raw)
			}
		}
		if !strings.Contains(body, "for the idea.") || !strings.Contains(body, "The end.") {
			t.Errorf("the report comment lacks the output's text:\n%s", body)
		}
	})
}

// summary-still-quoted (M6-Q19): in a Work Item whose first declaration
// has an output, rendered as Markdown, a later declaration without one is
// published as today: its summary is quoted, with & and < escaped.
func TestSummaryStillQuoted(t *testing.T) {
	t.Parallel()
	const summary = "Followed up: a < b & c.\nNothing else."
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := m6Run(t, target, reportChain("[work_item]", true))
		run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, plan))
		run.Script(baseline.Developer, scriptedagent.Finish("finished", summary))
		bind(run, maintainer, issue)
		wantBound(t, run)

		wantMarkdownLines(t, "the report comment", onlyComment(t, run, reportComment), plan)
		follow := onlyComment(t, run, followComment)
		wantQuoted(t, "the follow comment", follow, "a &lt; b &amp; c.", "Nothing else.")
		wantAttemptCompleted(t, mustRead(t, read))
	})
}

// event-input-carries-output (M6-Q22, section 3.1): an omnigrex_event
// passes the whole declaration, the summary and the output, to the event
// input of the Stage it starts; a Stage that leaves event out of its inputs
// receives neither.
func TestEventInputCarriesOutput(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		inputs  string
		carried bool
	}{
		"a Stage that takes the event":      {"[work_item, event]", true},
		"a Stage that leaves the event out": {"[work_item]", false},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := m6Run(t, target, reportChain(tc.inputs, false))
				run.Script(baseline.Developer, scriptedagent.FinishWithOutput("reported", reportSummary, plan))
				run.Script(baseline.Developer, scriptedagent.Finish("finished", "Followed up."))
				bind(run, maintainer, issue)
				wantBound(t, run)

				follow := onlyPrompt(t, profilePrompts(run, baseline.Developer), 1, "follow Stage")
				for _, fragment := range []string{reportSummary, "Link it from the README.", "## Acceptance criteria"} {
					if strings.Contains(follow, fragment) != tc.carried {
						t.Errorf("the follow Stage's prompt holds %q: %t, want %t:\n%s", fragment, !tc.carried, tc.carried, follow)
					}
				}
				wantAttemptCompleted(t, mustRead(t, read))
			})
		})
	}
}

// The fixtures' sizes are what the scenarios state.
func TestM6P1FixtureSizes(t *testing.T) {
	t.Parallel()
	if size := len(outputOf(maxOutputBytes)); size != maxOutputBytes {
		t.Errorf("outputOf(%d) has %d bytes", maxOutputBytes, size)
	}
	if wide := strings.Repeat("😀", maxOutputBytes/4+1); len(wide) <= maxOutputBytes || utf8.RuneCountInString(wide) > maxOutputBytes {
		t.Errorf("the wide output has %d bytes and %d characters, want over the byte limit within the character count", len(wide), utf8.RuneCountInString(wide))
	}
	if text := strings.Repeat("€", 4096); len(text)+maxOutputBytes-5000 <= maxBodyBytes {
		t.Errorf("the wide action text and the large output fit GitHub's body limit, want them over it")
	}
}
