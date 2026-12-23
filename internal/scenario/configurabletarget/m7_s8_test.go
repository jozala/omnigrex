package configurabletarget_test

// M7 slice S8 (M7 plan section 2: M7-Q61, with M7-Q59; design section 3.10):
// the feedback for an unknown /omnigrex command on an Issue keeps naming the
// collaboration commands answer, amend, and steer, and also lists the trigger
// commands that the Work Item's Workflow subscribes to, each with its Stage.
// The scenarios run on every readable target (memory, and postgres in the
// integration tier). They are written from the plan before the
// implementation.
//
// The wording of the feedback is not settled, so the scenarios check its
// meaningful parts: the collaboration command names, and each trigger
// command named on one line with its Stage, as one item of a list. They
// never check the commands of another Workflow of the repository, which the
// Work Item's Workflow does not subscribe to.
//
// An Issue that no Workflow is bound to gets no feedback for any /omnigrex
// command before M7, and M7-Q61 adds none, so no scenario covers it.

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// s8Commands is a Workflow whose development Stage starts the Attempt, and
// whose notes and polish Stages run on trigger commands named unlike them:
// notes on /omnigrex changelog, polish on /omnigrex tidy and on
// /omnigrex lint-fix.
const s8Commands = "version: 1\n" + formerDefaultStates + `stages:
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
  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_action: changelog
        description: Runs changelog.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_action: tidy
        description: Runs tidy.
      - omnigrex_action: lint-fix
        description: Runs lint-fix.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// s8Other is another Workflow of the repository, y, which the Issue is not
// bound to: its preview Stage runs on /omnigrex deploy-preview.
const s8Other = "version: 1\n" + formerDefaultStates + `stages:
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
  preview:
    profile: developer
    instructions: Deploy a preview of the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_action: deploy-preview
        description: Runs deploy-preview.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// unknownCommandFeedback binds the Issue to Workflow x of definition, in a
// repository that also holds Workflow y (s8Other), and posts
// "/omnigrex frobnicate", which no Stage of either Workflow subscribes to,
// while the Attempt's development Turn is live. It returns the Developer
// App's one new comment on the Issue after the command: its feedback.
func unknownCommandFeedback(t *testing.T, target readableTarget, definition string) string {
	t.Helper()
	files := workflowFile(definition)
	files[".omnigrex/workflows/y.yaml"] = s8Other
	run, maintainer, issue, _ := readableRun(t, target, files)
	var feedback []string
	scriptProposal(run, scriptedagent.Hook(func(ctx context.Context) error {
		before := len(developerComments(t, run, ""))
		run.Comment(maintainer, issue, "/omnigrex frobnicate")
		if err := run.StepOthers(ctx); err != nil {
			return err
		}
		feedback = developerComments(t, run, "")[before:]
		return nil
	}))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	if len(feedback) != 1 {
		t.Fatalf("Developer App comments after /omnigrex frobnicate = %q, want one feedback comment", feedback)
	}
	return feedback[0]
}

// namesWord reports whether text has word as a whole word.
func namesWord(text, word string) bool {
	return regexp.MustCompile(`(^|[^a-z0-9-])` + regexp.QuoteMeta(word) + `($|[^a-z0-9-])`).MatchString(text)
}

// wantCollaborationCommands checks that feedback names the collaboration
// commands answer, amend, and steer.
func wantCollaborationCommands(t *testing.T, feedback string) {
	t.Helper()
	for _, command := range []string{"answer", "amend", "steer"} {
		if !namesWord(feedback, command) {
			t.Errorf("feedback to /omnigrex frobnicate does not name the collaboration command %s:\n%s", command, feedback)
		}
	}
}

// wantNoOtherWorkflowCommands checks that feedback names neither the trigger
// command nor the Stage of Workflow y, which the Work Item's Workflow does
// not subscribe to.
func wantNoOtherWorkflowCommands(t *testing.T, feedback string) {
	t.Helper()
	for _, name := range []string{"deploy-preview", "preview"} {
		if namesWord(feedback, name) {
			t.Errorf("feedback to /omnigrex frobnicate names %s of Workflow y, which the Work Item's Workflow x does not subscribe to:\n%s", name, feedback)
		}
	}
}

// unknown-command-lists-workflow-commands (M7-Q61, design section 3.10): a
// maintainer's unknown /omnigrex command on the Issue of a Work Item gets
// the collaboration feedback, which also lists every trigger command of the
// Work Item's Workflow with the Stage it runs, and nothing of another
// Workflow. A Workflow without trigger commands keeps the feedback it got
// before M7, with nothing listed.
func TestUnknownCommandListsWorkflowCommands(t *testing.T) {
	t.Parallel()
	t.Run("workflow-with-trigger-commands", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			feedback := unknownCommandFeedback(t, target, s8Commands)

			wantCollaborationCommands(t, feedback)
			for _, listed := range []struct{ command, stage string }{
				{"changelog", "notes"},
				{"tidy", "polish"},
				{"lint-fix", "polish"},
			} {
				found := false
				for line := range strings.Lines(feedback) {
					if namesWord(line, listed.command) && namesWord(line, listed.stage) {
						found = true
					}
				}
				if !found {
					t.Errorf("feedback to /omnigrex frobnicate has no line naming the trigger command %s with its Stage %s:\n%s", listed.command, listed.stage, feedback)
				}
			}
			wantNoOtherWorkflowCommands(t, feedback)
		})
	})
	t.Run("workflow-without-trigger-commands", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			feedback := unknownCommandFeedback(t, target, walkingSkeleton)

			wantCollaborationCommands(t, feedback)
			if namesWord(feedback, "development") {
				t.Errorf("feedback to /omnigrex frobnicate names the Stage development, though Workflow x has no trigger command:\n%s", feedback)
			}
			wantNoOtherWorkflowCommands(t, feedback)
		})
	})
}
