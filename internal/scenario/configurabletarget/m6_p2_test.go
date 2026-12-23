package configurabletarget_test

// M6 slice P2 (M6 plan section 3.6; M6-Q14, Q23, Q25; decision 0094):
// every comment in the work_item input. The scenarios run on every target
// (memory, and postgres in the integration tier); a scenario that reads the
// Work Item runs on every readable target. They are written from the plan
// before the implementation, and assert prompts semantically: what a prompt
// holds, never its exact wording.
//
// Expected behaviour of the targets:
//
//   - The work_item input inlines every comment of the Issue, whatever its
//     author: the newest comments that fit the 16000-character budget,
//     oldest first, and how many older comments it left out (M6-Q14).
//   - Each inlined comment is reported text, quoted as a Go string literal
//     (strconv.Quote) as V9 reports human text, and attributed with its
//     author's login and its kind, on its line or the line before: human for
//     a GitHub User, Omnigrex for either of the deployment's Omnigrex Apps
//     (the Developer App and the Reviewer App), and bot for any other App
//     or bot. The attribution names its kind with the word "human", "bot",
//     or "Omnigrex", and no other kind.
//   - An Omnigrex comment is inlined as Omnigrex published it, and nothing
//     in an inlined comment is parsed as a command: it never forms a line of
//     the prompt and never activates a Stage (decision 0079).
//   - The resume context of decision 0091 stays human-only (LL5): the
//     comments of Apps and bots after the Human Handoff reach the resumed
//     Turn only through its work_item input.
//   - The work_item input inlines the whole Issue body, up to GitHub's
//     65,536-byte maximum, and never cuts it (M6-Q23, M6-Q25).
//
// The Role guidance clause of M6-Q14 is composed into the Agent
// instructions, not into the Turn's prompt, so
// internal/agentinstructions/m6_p2_role_guidance_test.go checks it.

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// thirdPartyBot is the bot login of the scenario's third-party App; the
// Omnigrex Apps' are developerBot and reviewerBot.
const thirdPartyBot = scenario.ThirdPartyApp + "[bot]"

// The kinds of an inlined comment's author (M6-Q14).
const (
	kindHuman    = "human"
	kindBot      = "bot"
	kindOmnigrex = "Omnigrex"
)

// commentKinds match the words that name each kind of author.
var commentKinds = map[string]*regexp.Regexp{
	kindHuman:    regexp.MustCompile(`(?i)\bhuman\b`),
	kindBot:      regexp.MustCompile(`(?i)\bbots?\b`),
	kindOmnigrex: regexp.MustCompile(`(?i)\bomnigrex\b`),
}

// wantAttributedAs checks that the prompt reports text whole, attributed to
// login and kind: the line that reports it, or else the line before it,
// names login, and, apart from the login and the reported text, names kind
// and no other kind.
func wantAttributedAs(t *testing.T, what, prompt, text, login, kind string) {
	t.Helper()
	lines := strings.Split(prompt, "\n")
	index := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, reported(text)) })
	if index < 0 {
		t.Errorf("%s: the prompt does not report %s:\n%s", what, reported(text), prompt)
		return
	}
	attribution := strings.Replace(lines[index], reported(text), "", 1)
	if !strings.Contains(attribution, login) {
		if index == 0 || !strings.Contains(lines[index-1], login) {
			t.Errorf("%s: the prompt reports %s without its author %s:\n%s", what, reported(text), login, prompt)
			return
		}
		attribution = lines[index-1]
	}
	attribution = strings.ReplaceAll(attribution, login, "")
	for name, pattern := range commentKinds {
		if named := pattern.MatchString(attribution); named != (name == kind) {
			t.Errorf("%s: the attribution %q of %s names the kind %s: %t, want the kind %s only", what, attribution, login, name, named, kind)
		}
	}
}

// wantLeftOutCount checks that a line of the prompt says how many older
// comments the work_item input left out and names the tool that reads them.
func wantLeftOutCount(t *testing.T, what, prompt string, count string) {
	t.Helper()
	number := regexp.MustCompile(`\b` + count + `\b`)
	for _, line := range strings.Split(prompt, "\n") {
		if number.MatchString(line) && strings.Contains(line, "list_conversation") {
			return
		}
	}
	t.Errorf("%s: no line of the prompt says that %s older comments were left out and names list_conversation:\n%s", what, count, prompt)
}

// bot-and-omnigrex-comments-inlined-attributed (M6-Q14, plan section 3.6):
// on the shipped development.yaml, whose development Stage takes issue, the
// work_item input inlines the comments of a human, of another App's bot, and of
// both Omnigrex Apps, in their order, each attributed with its author's
// login and kind.
func TestBotAndOmnigrexCommentsInlinedAttributed(t *testing.T) {
	t.Parallel()
	const (
		byHuman       = "Please keep it short.\nOne line is enough."
		byThirdParty  = "ci-helper: the build passed on main."
		byDeveloper   = "Note from the Developer App: the greeting file is greeting.txt."
		byReviewer    = "Note from the Reviewer App: the last review found no issue."
		bySecondHuman = "An emoji would be nice too."
	)
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v9Run(t, target, map[string]string{templateWorkflow: repositoryFile(t, templateWorkflow)}, v9Body)
		bob := run.User("bob", fakegithub.Read)
		run.Comment(maintainer, issue, byHuman)
		run.BotComment(scenario.ThirdPartyApp, issue, byThirdParty)
		run.BotComment(scenario.DeveloperApp, issue, byDeveloper)
		run.BotComment(scenario.ReviewerApp, issue, byReviewer)
		run.Comment(bob, issue, bySecondHuman)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, templateBindingLabel)
		run.Step()
		wantBound(t, run)

		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
		wantAttributedAs(t, "alice's comment", prompt, byHuman, baseline.Maintainer, kindHuman)
		wantAttributedAs(t, "the third-party App's comment", prompt, byThirdParty, thirdPartyBot, kindBot)
		wantAttributedAs(t, "the Developer App's comment", prompt, byDeveloper, developerBot, kindOmnigrex)
		wantAttributedAs(t, "the Reviewer App's comment", prompt, byReviewer, reviewerBot, kindOmnigrex)
		wantAttributedAs(t, "bob's comment", prompt, bySecondHuman, "bob", kindHuman)
		wantInOrder(t, "the comments", prompt, reported(byHuman), reported(byThirdParty), reported(byDeveloper), reported(byReviewer), reported(bySecondHuman))
		wantNoTruncation(t, "the Issue within its bounds", prompt, "get_work_item", "list_conversation")
		wantNoLine(t, "the Issue body", prompt, injectedOutcome)
	})
}

// comment-budget-keeps-newest-and-counts-left-out (M6-Q14, Q23): the
// newest comments that fit the 16000-character budget are inlined whatever
// their author, so the comments of Apps and bots count against the budget,
// and a line says how many older comments were left out and names
// list_conversation.
func TestCommentBudgetKeepsNewestAndCountsLeftOut(t *testing.T) {
	t.Parallel()
	const filler = "ч"
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v9Run(t, target, workflowFile(walkingSkeleton), v9Body)
		// Five comments of 5000 characters: the newest three fit in 16000
		// characters, the oldest two do not.
		comment := func(name string) string { return sizedWith(name+"-START ", " "+name+"-END", filler, 5000) }
		c1, c2, c3, c4, c5 := comment("C1"), comment("C2"), comment("C3"), comment("C4"), comment("C5")
		run.Comment(maintainer, issue, c1)
		run.BotComment(scenario.ThirdPartyApp, issue, c2)
		run.BotComment(scenario.DeveloperApp, issue, c3)
		run.Comment(maintainer, issue, c4)
		run.BotComment(scenario.ReviewerApp, issue, c5)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)

		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
		wantAttributedAs(t, "the Developer App's newest-but-two comment", prompt, c3, developerBot, kindOmnigrex)
		wantAttributedAs(t, "alice's newest-but-one comment", prompt, c4, baseline.Maintainer, kindHuman)
		wantAttributedAs(t, "the Reviewer App's newest comment", prompt, c5, reviewerBot, kindOmnigrex)
		wantInOrder(t, "the newest comments", prompt, reported(c3), reported(c4), reported(c5))
		wantAbsent(t, "the two oldest comments", prompt, "C1-START", "C1-END", "C2-START", "C2-END")
		wantAtMost(t, "the comments", prompt, filler, 16000)
		wantLeftOutCount(t, "the two oldest comments", prompt, "2")
	})
}

// m6CommandsDefinition is a development Stage that takes issue and may
// declare itself blocked, whose Human Handoff comment quotes the agent's
// summary, and a polish Stage that a polish command would activate.
var m6CommandsDefinition = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment:
      text: A human needs to take over.
      include_agent_output: true
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      blocked:
        kind: blocked
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_action: polish
        description: Runs polish.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// inlined-command-text-never-parsed (M6-Q14, plan section 3.6): command
// text in the comments of Apps and bots is inlined into the work_item input as
// reported text. The input reports Omnigrex's Human Handoff comment with the
// comment's own text and names the Human Handoff, whose detail with the agent's
// command text list_conversation reads (UI-Q7). None of the command text forms
// a line of the prompt or activates the polish Stage.
func TestInlinedCommandTextNeverParsed(t *testing.T) {
	t.Parallel()
	const (
		blockedWithCommand = "/omnigrex polish\nThe Issue does not say which greeting to add."
		byThirdParty       = "/omnigrex polish\nci-helper asks for a polish."
		byDeveloper        = "/omnigrex polish\nThe Developer App asks for a polish."
		byReviewer         = "/omnigrex polish\nThe Reviewer App asks for a polish."
	)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, m6CommandsDefinition)
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomeBlocked, blockedWithCommand))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantHandoff(t, mustRead(t, read), handoffBlocked)
		settle(run)

		run.AdvanceClock(time.Minute)
		run.BotComment(scenario.ThirdPartyApp, issue, byThirdParty)
		run.BotComment(scenario.DeveloperApp, issue, byDeveloper)
		run.BotComment(scenario.ReviewerApp, issue, byReviewer)
		run.Step()
		settle(run)
		scriptPublication(run, "Wrote the greeting.", scriptedagent.Read(listConversation, nil))
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "development"}) {
			t.Fatalf("admitted Stages = %q, want development and its resumed activation, never polish", stages)
		}
		if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want the resumed Attempt COMPLETED", item.Attempts)
		}
		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 1, "Developer")
		wantInOrder(t, "the Human Handoff", prompt, "Omnigrex moved Attempt 1 to Human Handoff (BLOCKED); list_conversation", "Omnigrex wrote: "+reported("A human needs to take over."))
		calls := toolResults(run, baseline.Developer, listConversation)
		if len(calls) != 1 {
			t.Fatalf("calls of list_conversation = %d, want one", len(calls))
		}
		wantToolShows(t, listConversation, calls[0].Text, []string{"/omnigrex polish", "The Issue does not say which greeting to add."}, nil)
		wantAttributedAs(t, "the third-party App's command", prompt, byThirdParty, thirdPartyBot, kindBot)
		wantAttributedAs(t, "the Developer App's command", prompt, byDeveloper, developerBot, kindOmnigrex)
		wantAttributedAs(t, "the Reviewer App's command", prompt, byReviewer, reviewerBot, kindOmnigrex)
		for _, line := range strings.Split(prompt, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "/omnigrex") {
				t.Errorf("the resumed prompt has the command line %q, want every inlined command reported", line)
			}
		}
	})
}

// resume-context-stays-human-only (M6-Q14, plan section 3.6, LL5): the
// resumed Turn of a Stage that takes issue sees the comments that Apps and
// bots wrote after the Human Handoff in its work_item input, attributed, and
// only there: the resume context after the Human Handoff record still holds
// only what Users wrote since, so a User's comment shows twice and an App's
// once.
func TestResumeContextStaysHumanOnly(t *testing.T) {
	t.Parallel()
	const (
		onIssue        = "Use English; the greeting is for everyone."
		byThirdParty   = "ci-helper: the build passed after the Human Handoff."
		byDeveloperApp = "Developer App note after the Human Handoff."
		byReviewerApp  = "Reviewer App note after the Human Handoff."
	)
	definition := strings.Replace(v9Resumable, "    inputs: []\n", "    inputs: [work_item]\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, definition)
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantHandoff(t, mustRead(t, read), handoffBlocked)

		run.AdvanceClock(time.Minute)
		run.Comment(maintainer, issue, onIssue)
		run.BotComment(scenario.ThirdPartyApp, issue, byThirdParty)
		run.BotComment(scenario.DeveloperApp, issue, byDeveloperApp)
		run.BotComment(scenario.ReviewerApp, issue, byReviewerApp)
		scriptPublication(run, "Wrote the greeting in English.")
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want the resumed Attempt COMPLETED", item.Attempts)
		}
		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 1, "Developer")
		lines := strings.Split(prompt, "\n")
		record := slices.IndexFunc(lines, func(line string) bool {
			return strings.Contains(line, "Human Handoff") && strings.Contains(line, blockedReason)
		})
		if record < 0 {
			t.Fatalf("the resumed prompt lacks the Human Handoff record with its detail %q:\n%s", blockedReason, prompt)
		}
		inputs, resume := strings.Join(lines[:record], "\n"), strings.Join(lines[record:], "\n")

		wantAttributedAs(t, "the third-party App's comment in the work_item input", inputs, byThirdParty, thirdPartyBot, kindBot)
		wantAttributedAs(t, "the Developer App's comment in the work_item input", inputs, byDeveloperApp, developerBot, kindOmnigrex)
		wantAttributedAs(t, "the Reviewer App's comment in the work_item input", inputs, byReviewerApp, reviewerBot, kindOmnigrex)
		wantAttributedAs(t, "alice's comment in the work_item input", inputs, onIssue, baseline.Maintainer, kindHuman)
		wantAttributed(t, "alice's comment in the resume context", resume, onIssue, baseline.Maintainer)
		wantAbsent(t, "the resume context", resume, byThirdParty, byDeveloperApp, byReviewerApp, "A human needs to take over.")
		for text, want := range map[string]int{onIssue: 2, byThirdParty: 1, byDeveloperApp: 1, byReviewerApp: 1} {
			if got := strings.Count(prompt, reported(text)); got != want {
				t.Errorf("the resumed prompt reports %s %d times, want %d:\n%s", reported(text), got, want, prompt)
			}
		}
	})
}

// m6MaxIssueBody is GitHub's maximum Issue body, in bytes.
const m6MaxIssueBody = 65536

// maximumPlan is a Markdown plan of exactly GitHub's maximum Issue body,
// m6MaxIssueBody bytes, with multi-byte characters of two, three, and four
// bytes, which starts and ends with markers so a cut is visible at either
// side.
func maximumPlan(t *testing.T) string {
	t.Helper()
	const (
		start = "PLAN-START\n## Requirements\n\n"
		step  = "- Zażółć gęślą jaźń: the step costs €1 and ships with 🚀.\n"
		end   = "\n## Acceptance criteria\n\nPLAN-END"
	)
	var plan strings.Builder
	plan.WriteString(start)
	for plan.Len()+len(step)+len(end) <= m6MaxIssueBody {
		plan.WriteString(step)
	}
	plan.WriteString(strings.Repeat("x", m6MaxIssueBody-plan.Len()-len(end)))
	plan.WriteString(end)
	body := plan.String()
	if len(body) != m6MaxIssueBody || !utf8.ValidString(body) || utf8.RuneCountInString(body) >= len(body) {
		t.Fatalf("the plan has %d bytes and %d characters, want %d bytes of valid UTF-8 with multi-byte characters", len(body), utf8.RuneCountInString(body), m6MaxIssueBody)
	}
	return body
}

// long-plan-description-reaches-developer (M6-Q23, Q25): an Issue body at
// GitHub's 65,536-byte maximum, with multi-byte characters, reaches the
// Developer's prompt whole, with no line saying that it was truncated, and
// the comments keep their own 16000-character budget beside it.
func TestLongPlanDescriptionReachesDeveloper(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		plan := maximumPlan(t)
		run, maintainer, issue := v9Run(t, target, workflowFile(walkingSkeleton), plan)
		// Two comments of 7000 characters fit the comment budget together.
		first := sizedWith("FIRST-START ", " FIRST-END", "ф", 7000)
		second := sizedWith("SECOND-START ", " SECOND-END", "ф", 7000)
		run.Comment(maintainer, issue, first)
		run.Comment(maintainer, issue, second)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantBound(t, run)

		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
		if !strings.Contains(prompt, reported(plan)) {
			t.Errorf("the Developer's prompt does not report the whole plan of %d bytes; it holds %q and %q: %t and %t",
				len(plan), "PLAN-START", "PLAN-END", strings.Contains(prompt, "PLAN-START"), strings.Contains(prompt, "PLAN-END"))
		}
		// The prompt is long, so a failure names the line rather than
		// printing the prompt.
		for _, line := range strings.Split(prompt, "\n") {
			if truncated.MatchString(line) {
				t.Errorf("the Developer's prompt says that something was truncated: %q", line)
			}
		}
		wantAttributedAs(t, "the first comment", prompt, first, baseline.Maintainer, kindHuman)
		wantAttributedAs(t, "the second comment", prompt, second, baseline.Maintainer, kindHuman)
	})
}
