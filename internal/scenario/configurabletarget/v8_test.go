package configurabletarget_test

// Phase-two slice V8 (plan sections 3.7, 3.8, 3.10, and 3.15 LL3; Q5, Q13,
// Q14, Q18; decided 2026-12-10 and 2026-12-11): outcome guidance and
// published output. The scenarios run on every target (memory, and postgres
// in the integration tier); a scenario that reads the Work Item runs on
// every readable target. They are written from the plan before the
// implementation, and assert comments and prompts semantically: what a
// comment or a prompt holds, never its exact wording.
//
// The Definition vocabulary is the one of
// internal/coordinator/definition/v8_test.go: an outcome's description, and
// github_comment's object form with text, include_agent_output,
// include_handoff_cause, and redact.
//
// Expected behaviour of the targets:
//
//   - The prompt of an agent Stage's Turn lists every outcome of the Stage
//     on one line each, with its name, its kind, and, when it has one, its
//     description; an outcome without a description is listed as before,
//     "- name (kind)".
//   - At acceptance the summary of complete_stage is bounded and stripped of
//     control characters other than newline and tab, and stored as written
//     after that (decision 0080).
//   - include_agent_output appends the summary of the declared outcome
//     whose actions the comment belongs to, after the comment's text; in
//     on_handoff it appends the summary of the blocked declaration that
//     caused the Human Handoff, and nothing for any other cause.
//     include_handoff_cause appends a human-readable explanation of the
//     built-in Human Handoff cause with its detail.
//   - Whatever Omnigrex publishes from agent output or a Handoff detail
//     renders as quoted Markdown (each of its lines starts with ">"),
//     mentions no user or team, and forms no /omnigrex command line.
//   - The deployment's model provider credential
//     (scenario.ProviderCredential, whose API key is scenario.ProviderAPIKey)
//     is a secret: the agent text a comment publishes and the summary an
//     event carries to the next Stage's prompt leave it out unless the
//     action sets redact: false, while the stored summary keeps what the
//     agent wrote (LL3). A target gives the coordinator the same provider
//     credential it gives its execution platform.
//   - The actions of a needs_human_input outcome run in order once its
//     activation starts waiting, after the question was published, once per
//     wait; an exhausted one hands the Work Item off as any action does
//     unless it sets ignore_failure (Q13, Q14).

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	githubapi "github.com/jozala/omnigrex/internal/github"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	publishedDescription = "Declare once the Change Proposal implements the whole Issue."
	blockedDescription   = "Declare when the Issue needs a decision only a maintainer can make."
	approvedDescription  = "Declare after approving the current head of the Change Proposal."

	// readyComment is the text of the comment that includes the agent's
	// output, and plainNote the text of one that does not.
	readyComment = "The Change Proposal is ready for review."
	plainNote    = "Omnigrex finished the development Stage."
	// v8Summary is a summary of two lines.
	v8Summary = "Added the greeting.\nIt welcomes new contributors."
	// waitingComment is the text of the waiting state's comment.
	waitingComment = "Omnigrex waits for an answer to its question on this Issue."
	waitingLabel8  = "work:waiting"
	secondQuestion = "Which file should hold the greeting?"
	secondAnswer   = "/omnigrex answer R2\nUse greeting.md."
)

// secretSummary is a summary in which the agent leaks the deployment's
// model provider credential.
var secretSummary = "Configured the client with the key " + scenario.ProviderAPIKey + " from the environment."

// commentWith returns a github_comment action in object form, indented for
// an outcome's actions, with text and the options members, such as
// "include_agent_output: true".
func commentWith(indent, text string, options ...string) string {
	action := indent + "- github_comment:\n" + indent + "    text: " + text + "\n"
	for _, option := range options {
		action += indent + "    " + option + "\n"
	}
	return action
}

const (
	outcomeIndent8 = "          "
	includeOutput  = "include_agent_output: true"
	includeCause   = "include_handoff_cause: true"
	unredacted     = "redact: false"
)

// onHandoffWith returns definition with the Workflow's on_handoff hook
// replaced by one github_comment in object form with options.
func onHandoffWith(definition string, options ...string) string {
	hook := "on_handoff:\n" + commentWith("  ", handoffComment, options...)
	if existing := regexp.MustCompile(`(?m)^on_handoff:\n(?:  .*\n)*`); existing.MatchString(definition) {
		return existing.ReplaceAllString(definition, hook)
	}
	return strings.Replace(definition, "version: 1\n", "version: 1\n"+hook, 1)
}

var (
	// describedWorkflow is reviewWorkflow whose development Stage may also
	// declare blocked and nothing_to_change, with descriptions on every
	// outcome but nothing_to_change.
	describedWorkflow = strings.NewReplacer(
		"        kind: change_proposal_published\n", "        kind: change_proposal_published\n        description: "+publishedDescription+"\n",
		"        kind: review_approved\n", "        kind: review_approved\n        description: "+approvedDescription+"\n",
		"  review:\n", "      blocked:\n        kind: blocked\n        description: "+blockedDescription+"\n      nothing_to_change:\n        kind: done\n        ends_attempt: true\n  review:\n",
	).Replace(reviewWorkflow)

	// outputWorkflow is the walking skeleton whose published outcome posts
	// a comment with the agent's output and a plain one.
	outputWorkflow = walkingSkeleton + "        actions:\n" +
		commentWith(outcomeIndent8, readyComment, includeOutput) +
		outcomeIndent8 + "- github_comment: " + plainNote + "\n"

	// v8BlockedWorkflow is the walking skeleton whose development Stage may
	// declare blocked, with an on_handoff comment that explains the cause
	// and includes the agent's output.
	v8BlockedWorkflow = onHandoffWith(walkingSkeleton+"      blocked:\n        kind: blocked\n", includeCause, includeOutput)
)

// outputChain is customChain whose built outcome comments with the agent's
// output before it emits build.done, whose summary the inspect Stage's
// prompt receives; options are the comment's further options, and event
// the build.done action.
func outputChain(event string, options ...string) string {
	return strings.Replace(customChain, "          - omnigrex_event: build.done\n",
		commentWith(outcomeIndent8, readyComment, append([]string{includeOutput}, options...)...)+event, 1)
}

const (
	buildDone           = "          - omnigrex_event: build.done\n"
	buildDoneUnredacted = "          - omnigrex_event: build.done\n            redact: false\n"
)

// scriptOutputChain scripts customChain's Developer, who builds with summary, and
// its Reviewer, who approves.
func scriptOutputChain(run *scenario.Run, summary string) {
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish("built", summary))
	run.Script(baseline.Reviewer,
		scriptedagent.Hook(func(context.Context) error {
			return reviewAsApp(run, scenario.ReviewerApp, githubapi.ReviewApprove, "")
		}),
		scriptedagent.Finish("accepted", "The build matches the Issue."))
}

// published returns a comment body without its Omnigrex marker.
func published(body string) string {
	if start := strings.Index(body, "<!-- omnigrex"); start >= 0 {
		if end := strings.Index(body[start:], "-->"); end >= 0 {
			body = body[:start] + body[start+end+len("-->"):]
		}
	}
	return strings.TrimSpace(body)
}

// onlyComment returns the published part of the one Developer App comment
// of the Issue that contains text, which must start with it.
func onlyComment(t *testing.T, run *scenario.Run, text string) string {
	t.Helper()
	bodies := developerComments(t, run, text)
	if len(bodies) != 1 {
		t.Fatalf("Developer App comments with %q = %q, want one", text, bodies)
	}
	body := published(bodies[0])
	if !strings.HasPrefix(body, text) {
		t.Errorf("comment %q, want it to start with its text %q", body, text)
	}
	return body
}

// wantQuoted checks that each fragment appears in body, and only on lines
// of quoted Markdown.
func wantQuoted(t *testing.T, what, body string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		found := false
		for _, line := range strings.Split(body, "\n") {
			if !strings.Contains(line, fragment) {
				continue
			}
			found = true
			if !strings.HasPrefix(strings.TrimLeft(line, " "), ">") {
				t.Errorf("%s: %q appears on the line %q, want it only in quoted text:\n%s", what, fragment, line, body)
			}
		}
		if !found {
			t.Errorf("%s: comment holds no %q:\n%s", what, fragment, body)
		}
	}
}

var (
	// codeSpans are the Markdown code blocks and spans, in which GitHub
	// links no mention.
	codeSpans = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`")
	// mention is a GitHub mention of a user or a team: @ after the start
	// or a character that cannot be part of a word or an e-mail address,
	// followed by a login.
	mention = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])@[A-Za-z0-9][A-Za-z0-9-]*(?:/[A-Za-z0-9_.-]+)?`)
)

// wantNeutral checks that body mentions nobody and forms no /omnigrex
// command line.
func wantNeutral(t *testing.T, what, body string) {
	t.Helper()
	if mentions := mention.FindAllString(codeSpans.ReplaceAllString(body, ""), -1); len(mentions) != 0 {
		t.Errorf("%s: comment mentions %q, want no mention:\n%s", what, mentions, body)
	}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "/omnigrex") {
			t.Errorf("%s: comment line %q is an /omnigrex command line:\n%s", what, line, body)
		}
		// Defence in depth (V8 r1): quoted agent text keeps no /omnigrex
		// command either, so removing the quote would not form one.
		if quoted := strings.TrimLeft(strings.TrimSpace(line), "> "); strings.HasPrefix(strings.ToLower(quoted), "/omnigrex") {
			t.Errorf("%s: quoted comment line %q starts an /omnigrex command, want it escaped:\n%s", what, line, body)
		}
	}
}

// wantNoControlCharacters checks that text holds no control character but
// newline and tab.
func wantNoControlCharacters(t *testing.T, what, text string) {
	t.Helper()
	for _, character := range text {
		if unicode.IsControl(character) && character != '\n' && character != '\t' {
			t.Errorf("%s holds the control character %U:\n%q", what, character, text)
		}
	}
}

// wantBound stops the test unless the binding label started an Attempt: a
// Definition that Omnigrex rejects starts nothing and is reported instead.
func wantBound(t *testing.T, run *scenario.Run) {
	t.Helper()
	if len(run.Effects().Admissions) == 0 {
		t.Fatalf("no admission: the binding label started no Attempt; Omnigrex reported %q", omnigrexCommentBodies(t, run))
	}
}

// outcomeLine returns the line of prompt that lists the outcome name.
func outcomeLine(t *testing.T, prompt, name string) string {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(line, "- "+name+" (") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("prompt lines listing the outcome %s = %q, want one:\n%s", name, lines, prompt)
	}
	return lines[0]
}

// outcome-descriptions-in-prompt (Q5, Q18): the prompt lists every outcome
// of the Stage with its kind and description, so custom names and
// descriptions guide the agent; an outcome without a description is listed
// as before.
func TestOutcomeDescriptionsInPrompt(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(describedWorkflow))
		scriptProposal(run)
		scriptApproval(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		settle(run)

		development := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
		for name, want := range map[string]struct{ kind, description string }{
			"published": {"change_proposal_published", publishedDescription},
			"blocked":   {"blocked", blockedDescription},
		} {
			line := outcomeLine(t, development, name)
			if !strings.HasPrefix(line, "- "+name+" ("+want.kind+")") || !strings.Contains(line, want.description) {
				t.Errorf("outcome line %q, want the outcome %s of kind %s with its description %q", line, name, want.kind, want.description)
			}
		}
		if line := outcomeLine(t, development, "nothing_to_change"); line != "- nothing_to_change (done)" {
			t.Errorf("outcome line %q of the undescribed outcome, want it listed as before", line)
		}
		review := onlyPrompt(t, profilePrompts(run, baseline.Reviewer), 0, "Reviewer")
		if line := outcomeLine(t, review, "approved"); !strings.HasPrefix(line, "- approved (review_approved)") || !strings.Contains(line, approvedDescription) {
			t.Errorf("Reviewer outcome line %q, want approved of kind review_approved with its description", line)
		}
		for _, description := range []string{publishedDescription, blockedDescription} {
			if strings.Contains(review, description) {
				t.Errorf("the Reviewer's prompt holds the development Stage's description %q, want only its own Stage's outcomes", description)
			}
		}
	})
}

// outcome-summary-in-comment (Q14): a github_comment with
// include_agent_output appends the declared outcome's summary to its text
// as quoted text; a comment without it is its text alone.
func TestOutcomeSummaryInComment(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(outputWorkflow))
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, v8Summary))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		settle(run)

		body := onlyComment(t, run, readyComment)
		wantQuoted(t, "the published outcome's comment", body, strings.Split(v8Summary, "\n")...)
		if plain := onlyComment(t, run, plainNote); plain != plainNote {
			t.Errorf("comment without include_agent_output = %q, want its text alone", plain)
		}
	})
}

// Q18, decision 0080: the summary is stripped of control characters other
// than newline and tab when complete_stage accepts it, and stored as
// written after that; the comment that publishes it and the next Stage's
// prompt, which receives it through the event, hold none either.
func TestTheSummaryIsSanitizedAtAcceptance(t *testing.T) {
	t.Parallel()
	const (
		dirty     = "Added the\a greeting.\r\nIt\x1b[1m welcomes\x00 contributors.\x7f\u0085\tReally."
		sanitized = "Added the greeting.\nIt[1m welcomes contributors.\tReally."
	)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(outputChain(buildDone)))
		scriptOutputChain(run, dirty)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) == 0 {
			t.Fatalf("Attempts = %+v, want one with the build activation", item.Attempts)
		}
		if build := item.Attempts[0].Activations[0]; build.Outcome != "built" || build.OutcomeSummary != sanitized {
			t.Errorf("build activation = %+v, want the summary %q stored without control characters", build, sanitized)
		}
		body := onlyComment(t, run, readyComment)
		wantNoControlCharacters(t, "the published comment", body)
		wantQuoted(t, "the published comment", body, "Added the greeting.", "welcomes contributors.")
		inspect := onlyPrompt(t, profilePrompts(run, baseline.Reviewer), 0, "Reviewer")
		wantNoControlCharacters(t, "the inspect Stage's prompt", inspect)
		for _, escaped := range []string{`\a`, `\x1b`, `\x00`, `\r`, `\x7f`, `\u0085`} {
			if strings.Contains(inspect, escaped) {
				t.Errorf("the inspect Stage's prompt holds the escaped control character %s:\n%s", escaped, inspect)
			}
		}
		if !strings.Contains(inspect, "Added the greeting.") {
			t.Errorf("the inspect Stage's prompt lacks the event's summary:\n%s", inspect)
		}
	})
}

// blocked-summary-in-handoff-cause (Q14, decided 2026-12-10): the
// on_handoff comment of a blocked declaration explains the cause, naming the
// Stage that declared it, and includes the agent's summary as quoted text.
func TestBlockedSummaryInHandoffCause(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(v8BlockedWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		settle(run)

		body := onlyComment(t, run, handoffComment)
		wantQuoted(t, "the on_handoff comment", body, blockedReason)
		if !strings.Contains(body, "development") {
			t.Errorf("on_handoff comment %q, want the cause naming the Stage development that declared blocked", body)
		}
		if body == handoffComment {
			t.Errorf("on_handoff comment %q, want the cause and the agent's output after the text", body)
		}
	})
}

// limit-exhausted-cause-on-handoff (Q11, Q14, decided 2026-12-10): the
// on_handoff comment of an exhausted limit explains the cause, naming the
// Stage whose budget was used up; the agent output is empty for a cause
// other than blocked, so no agent summary is appended.
func TestLimitExhaustedCauseOnHandoff(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, v3Files(onHandoffWith(v3Workflow, includeCause, includeOutput)))
		scriptLoop(run, slices.Repeat([]string{baseline.OutcomeChangesRequested}, 3), 2)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		settle(run)

		body := onlyComment(t, run, handoffComment)
		if !strings.Contains(body, "review_fix") {
			t.Errorf("on_handoff comment %q, want the cause naming the Stage review_fix whose budget was used up", body)
		}
		for _, summary := range []string{"The greeting needs another look.", "Addressed the review."} {
			if strings.Contains(body, summary) {
				t.Errorf("on_handoff comment %q holds the agent summary %q, want no agent output for an exhausted limit", body, summary)
			}
		}
	})
}

// effect-failure-cause-on-handoff (Q14, decided 2026-12-10): the on_handoff
// comment of an exhausted action explains the cause, naming the failed
// action, without any agent output.
func TestEffectFailureCauseOnHandoff(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(onHandoffWith(effectFailureWorkflow, includeCause, includeOutput)))
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: "work:published", Status: http.StatusBadGateway, Times: -1,
		})
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)
		for range 30 {
			run.AdvanceClock(10 * time.Minute)
			run.Step()
		}
		settle(run)

		body := onlyComment(t, run, handoffComment)
		if !strings.Contains(body, "github_label_add") {
			t.Errorf("on_handoff comment %q, want the cause naming the failed github_label_add action", body)
		}
		if strings.Contains(body, "Added the greeting.") {
			t.Errorf("on_handoff comment %q holds the agent summary, want no agent output for a failed action", body)
		}
	})
}

// published-summary-cannot-mention-or-command (Q14, Q18, decision 0080):
// what Omnigrex publishes from an agent's summary or a Handoff detail is
// quoted text that mentions no user or team and forms no /omnigrex command
// line, however the agent wrote it.
func TestPublishedSummaryCannotMentionOrCommand(t *testing.T) {
	t.Parallel()
	const hostile = "Thanks @octocat and @acme/reviewers for the idea.\n/omnigrex run\n   /omnigrex answer R1 Use English.\n/OMNIGREX steer\n@alice please merge."
	t.Run("an outcome's comment", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(outputWorkflow))
			run.Script(baseline.Developer,
				scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
				scriptedagent.Finish(baseline.OutcomePublished, hostile))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)

			body := onlyComment(t, run, readyComment)
			wantNeutral(t, "the published outcome's comment", body)
			wantQuoted(t, "the published outcome's comment", body, "for the idea.", "please merge.")
		})
	})
	t.Run("the Handoff cause of a blocked declaration", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(onHandoffWith(walkingSkeleton+"      blocked:\n        kind: blocked\n", includeCause)))
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, hostile))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)

			body := onlyComment(t, run, handoffComment)
			wantNeutral(t, "the on_handoff comment", body)
			wantQuoted(t, "the on_handoff comment", body, "please merge.")
		})
	})
}

// published-summary-redacts-credentials (LL3): the agent text a comment
// publishes, an outcome's summary or a blocked declaration's in on_handoff,
// and the summary an event carries to the next Stage's prompt leave out the
// deployment's provider credential by default, while the stored summary is
// what the agent wrote.
func TestPublishedSummaryRedactsCredentials(t *testing.T) {
	t.Parallel()
	t.Run("an outcome's comment and event", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, workflowFile(outputChain(buildDone)))
			scriptOutputChain(run, secretSummary)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)

			body := onlyComment(t, run, readyComment)
			if strings.Contains(body, scenario.ProviderAPIKey) {
				t.Errorf("published comment %q holds the provider credential, want it redacted", body)
			}
			wantQuoted(t, "the published comment", body, "Configured the client with the key", "from the environment.")
			inspect := onlyPrompt(t, profilePrompts(run, baseline.Reviewer), 0, "Reviewer")
			if strings.Contains(inspect, scenario.ProviderAPIKey) {
				t.Errorf("the inspect Stage's prompt holds the provider credential, want the event's summary redacted:\n%s", inspect)
			}
			if !strings.Contains(inspect, "Configured the client with the key") {
				t.Errorf("the inspect Stage's prompt lacks the event's summary:\n%s", inspect)
			}
			item := mustRead(t, read)
			if build := item.Attempts[0].Activations[0]; build.OutcomeSummary != secretSummary {
				t.Errorf("stored summary %q, want what the agent wrote (decision 0080)", build.OutcomeSummary)
			}
		})
	})
	t.Run("a blocked declaration's comment in on_handoff", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(v8BlockedWorkflow))
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, secretSummary))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)

			body := onlyComment(t, run, handoffComment)
			if strings.Contains(body, scenario.ProviderAPIKey) {
				t.Errorf("on_handoff comment %q holds the provider credential, want the agent output and the cause redacted", body)
			}
			wantQuoted(t, "the on_handoff comment", body, "from the environment.")
		})
	})
}

// unredacted-output-by-opt-out (LL3): redact: false beside
// include_agent_output or include_handoff_cause publishes the agent text as
// written, still quoted, and redact: false on omnigrex_event carries the
// summary as written to the next Stage's prompt.
func TestUnredactedOutputByOptOut(t *testing.T) {
	t.Parallel()
	t.Run("an outcome's comment and event", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(outputChain(buildDoneUnredacted, unredacted)))
			scriptOutputChain(run, secretSummary)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)

			body := onlyComment(t, run, readyComment)
			wantQuoted(t, "the unredacted comment", body, scenario.ProviderAPIKey)
			if inspect := onlyPrompt(t, profilePrompts(run, baseline.Reviewer), 0, "Reviewer"); !strings.Contains(inspect, scenario.ProviderAPIKey) {
				t.Errorf("the inspect Stage's prompt lacks the unredacted summary:\n%s", inspect)
			}
		})
	})
	t.Run("a blocked declaration's comment in on_handoff", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(onHandoffWith(walkingSkeleton+"      blocked:\n        kind: blocked\n", includeCause, includeOutput, unredacted)))
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, secretSummary))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			settle(run)

			body := onlyComment(t, run, handoffComment)
			wantQuoted(t, "the unredacted on_handoff comment", body, scenario.ProviderAPIKey)
		})
	})
}

// waitingActionsWorkflow is clarifyingWorkflow whose needs_input outcome
// adds the waiting label and comments with the question it asked, and whose
// published outcome removes the label (the wait has no end hook, Q13).
func waitingActionsWorkflow(labelOptions string) string {
	return strings.Replace(clarifyingWorkflow,
		"        ends_attempt: true\n",
		"        ends_attempt: true\n        actions:\n"+outcomeIndent8+"- github_label_remove: "+waitingLabel8+"\n", 1) +
		"        actions:\n" + outcomeIndent8 + "- github_label_add: " + waitingLabel8 + "\n" + labelOptions +
		commentWith(outcomeIndent8, waitingComment, includeOutput)
}

// waiting-state-actions (Q13, Q14): the label and comment actions of a
// needs_human_input outcome run, in order, once its activation starts
// waiting, after the question was published, and again on every further
// wait; the continuation's outcome removes the label.
func TestWaitingStateActions(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(waitingActionsWorkflow("")))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.Ask("question-2", secondQuestion),
			scriptedagent.Hook(func(ctx context.Context) error {
				err := run.StepOthers(ctx)
				if bodies := developerComments(t, run, waitingComment); len(bodies) != 1 {
					t.Errorf("waiting comments once the second question is published = %q, want the first wait's alone until the activation waits again", bodies)
				}
				return err
			}),
			scriptedagent.Finish(baseline.OutcomeNeedsInput, secondQuestion))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The maintainer chose greeting.md."),
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)

		if labels := issueLabelsOf(run); !slices.Contains(labels, waitingLabel8) {
			t.Errorf("Issue labels while waiting = %q, want the waiting outcome's label %s", labels, waitingLabel8)
		}
		first := onlyComment(t, run, waitingComment)
		wantQuoted(t, "the first waiting comment", first, baseline.Question)
		// The question is published in Omnigrex and mirrored on its own, so its
		// comment may come after the waiting one (UI-Q41).
		if questions := slices.DeleteFunc(developerComments(t, run, baseline.Question), func(body string) bool { return strings.Contains(body, waitingComment) }); len(questions) != 1 {
			t.Errorf("question comments = %q, want the one question", questions)
		}

		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		bodies := developerComments(t, run, waitingComment)
		if len(bodies) != 2 {
			t.Fatalf("waiting comments = %q, want one per wait", bodies)
		}
		wantQuoted(t, "the second waiting comment", published(bodies[1]), secondQuestion)
		if labels := issueLabelsOf(run); !slices.Contains(labels, waitingLabel8) {
			t.Errorf("Issue labels while waiting again = %q, want %s", labels, waitingLabel8)
		}

		run.Comment(maintainer, issue, secondAnswer)
		run.Step()
		settle(run)
		if labels := issueLabelsOf(run); slices.Contains(labels, waitingLabel8) || !slices.Contains(labels, completedLabel) {
			t.Errorf("Issue labels after the published outcome = %q, want %s removed and the Attempt completed", labels, waitingLabel8)
		}
	})
}

// Q13, Q14: an exhausted waiting-state action hands the Work Item off like
// any other action, closing the wait so no answer continues it; with
// ignore_failure the activation keeps waiting and the answer continues it.
func TestAnExhaustedWaitingStateActionHandsOffUnlessIgnored(t *testing.T) {
	t.Parallel()
	exhaust := func(run *scenario.Run) {
		run.GitHub().InjectFault(fakegithub.Fault{
			Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/labels", Body: waitingLabel8, Status: http.StatusBadGateway, Times: -1,
		})
	}
	t.Run("an exhausted action", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, workflowFile(waitingActionsWorkflow("")))
			exhaust(run)
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			for range 30 {
				run.AdvanceClock(10 * time.Minute)
				run.Step()
			}

			item := mustRead(t, read)
			wantHandoff(t, item, repository.HandoffEffectFailed)
			for _, wait := range item.Waits {
				if wait.Open() {
					t.Errorf("wait %+v is open, want the Human Handoff to close it", wait)
				}
			}
			admitted := len(run.Effects().Admissions)
			run.Comment(maintainer, issue, baseline.Answer)
			run.Step()
			if got := len(run.Effects().Admissions); got != admitted {
				t.Errorf("admissions after the answer = %d, want %d: no answer continues a closed wait", got, admitted)
			}
		})
	})
	t.Run("an ignored failure", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := readableRun(t, target, workflowFile(waitingActionsWorkflow(outcomeIndent8+"  ignore_failure: true\n")))
			exhaust(run)
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
			run.Script(baseline.Developer,
				scriptedagent.AssessInput("The maintainer chose English."),
				scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
				scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			wantBound(t, run)
			for range 30 {
				run.AdvanceClock(10 * time.Minute)
				run.Step()
			}
			if bodies := developerComments(t, run, waitingComment); len(bodies) != 1 {
				t.Errorf("waiting comments = %q, want the comment after the ignored label failure", bodies)
			}
			run.Comment(maintainer, issue, baseline.Answer)
			run.Step()
			settle(run)

			item := mustRead(t, read)
			if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
				t.Errorf("Attempts = %+v, want the answered activation to complete the Attempt", item.Attempts)
			}
		})
	})
}

// waiting-state-event-rejected (Q13): a needs_human_input outcome that
// emits an event is an invalid Definition: its binding starts nothing, and
// the report names the forbidden action.
func TestWaitingStateEventRejected(t *testing.T) {
	t.Parallel()
	invalid := clarifyingWorkflow + "        actions:\n" + outcomeIndent8 + "- github_label_add: " + waitingLabel8 + "\n" +
		outcomeIndent8 + "- omnigrex_event: work.waiting\n" +
		"  followup:\n    profile: developer\n    triggers:\n      - omnigrex_event: work.waiting\n    outcomes:\n      done:\n        kind: done\n"
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(invalid))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if admissions := run.Effects().Admissions; len(admissions) != 0 {
			t.Errorf("admissions = %+v, want none for an invalid Definition", admissions)
		}
		if reports := developerComments(t, run, "omnigrex_event"); len(reports) != 1 || !strings.Contains(reports[0], "needs_input") {
			t.Errorf("binding reports = %q, want one naming the needs_input outcome's omnigrex_event", reports)
		}
	})
}
