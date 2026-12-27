package configurabletarget_test

// Phase-two slice V6 (plan sections 3.7, 3.10, 3.11, and 3.12; Q13, Q15,
// Q18, Q19, Q22, Q26; decisions 0055, 0062, and 0069): an agent Stage asks a
// human on the Issue through the clarification group and declares a
// needs_human_input outcome; a human with write permission answers on the
// Issue; the same Stage continues in the same Agent Session with the answer,
// and the Workflow proceeds. The scenarios run on every target (memory, and
// postgres in the integration tier); a scenario that composes the
// coordinator itself runs on memory only. They are written from the plan and
// decision 0055 before the implementation.
//
// The Definition vocabulary is the one of
// internal/coordinator/definition/v6_test.go: an outcome of kind
// needs_human_input, such as needs_input: { kind: needs_human_input }.
//
// Continuation semantics these scenarios assume (the V6 brief's recommended
// design, decision 0055: waiting is a successful Turn settlement in the same
// Stage):
//
//   - A Turn that asks and declares needs_human_input ends the Turn, not the
//     activation: the activation waits, keeps its Stage status label, and
//     consumes no Stage budget. No Turn runs and no Runtime Process is kept
//     while it waits.
//   - An accepted answer ends the wait. The waiting activation then resumes
//     with a new Turn request (a new request identity) in the same
//     Participant and the same Agent Session (Q22), with the answer among
//     the Turn's inputs; it is not a new activation, so V2's
//     once-per-Stage-per-Attempt bound does not refuse it and the Work Item
//     keeps at most one active activation (Q15).
//   - The continued Turn may ask again (another round) or declare any other
//     outcome of its Stage.
//
// Expected behaviour of the targets, beside V2's (v2_test.go):
//
//   - The intent binding maps Finish(baseline.OutcomeNeedsInput, summary),
//     the portable needs_input outcome, to request_clarification with one
//     question {id: "question-1", body: summary} followed by
//     complete_stage(needs_input, summary), so the declaration has its
//     evidence (Q18). Any other outcome name still maps to complete_stage
//     alone, also an outcome of kind needs_human_input under another name.
//   - The intent binding maps AssessInput(explanation) to
//     assess_human_input of every human input delivered to the Turn and
//     resolve_clarification of the question of the round they answer
//     (DIVERGENCES entry 8).
//   - An admission reports a continued Turn's delivered answers as
//     scenario.AnswerInput of the answering Issue comment's id, after the
//     Stage's own inputs.
//   - The question is one Omnigrex comment on the Issue by the Developer
//     App, published by request_clarification.
//   - While an activation waits for an answer, the Developer App projects
//     omnigrex:waiting-for-input on the Issue, level-based (decision 0069,
//     plan section 3.11), and removes it when an accepted answer ends the
//     wait, before the continued Turn starts.
//   - An answer is a newly created Issue comment whose first nonblank line is
//     /omnigrex answer R<n> (decision 0062), by a User (never a bot or an
//     App) with write permission or above. Each accepted answer gets one
//     Omnigrex acknowledgement receipt comment on the Issue by the Developer
//     App. A comment by a non-User, or by an actor below write permission,
//     is not an answer: it causes no Omnigrex mutation, no admission, and
//     the activation keeps waiting (Q16's write-or-above default; V1's
//     unauthorized actors cause no Omnigrex effect).
//   - A redelivered answer (the same delivery id) and a duplicate delivery
//     of the same comment under a new delivery id add nothing: one input,
//     one receipt, one continued Turn.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	waitingLabel = "omnigrex:waiting-for-input"

	// clarifyingWorkflow is the walking skeleton with the development
	// Stage's status label, whose development Stage may wait for a human
	// answer before it publishes.
	clarifyingWorkflow = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    status: {github_label: omnigrex:developing}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      needs_input:
        kind: needs_human_input
`

	// clarifyingChain is the V2 development and review chain whose
	// development and review Stages may each wait for a human answer.
	clarifyingChain = "version: 1\n" + formerDefaultStates + `stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
      needs_input:
        kind: needs_human_input
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it when it is right.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      needs_input:
        kind: needs_human_input
`
)

// v6Setup is the clarification baselines' setup for the configurable
// coordinator.
var v6Setup = baseline.Setup{
	StartLabel:  bindingLabelX,
	ResumeLabel: legacyStartLabel,
	Files: map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
		".omnigrex/workflows/x.yaml":  clarifyingWorkflow,
	},
}

func v6BaselineScenario(t *testing.T, name string) scenario.Scenario {
	t.Helper()
	for _, defined := range baseline.Scenarios(v6Setup) {
		if defined.Name == name {
			return defined
		}
	}
	t.Fatalf("no baseline scenario %q", name)
	return scenario.Scenario{}
}

// askCalls are a Turn's calls that ask a human and wait for the answer.
func askCalls(profile string) []scriptedagent.Call {
	return []scriptedagent.Call{
		{Profile: profile, Tool: "request_clarification", Status: scriptedagent.Succeeded},
		{Profile: profile, Tool: "complete_stage", Status: scriptedagent.Succeeded},
	}
}

// assessCalls are a continued Turn's calls that assess the delivered answer
// and resolve the question it answers.
func assessCalls(profile string) []scriptedagent.Call {
	return []scriptedagent.Call{
		{Profile: profile, Tool: "assess_human_input", Status: scriptedagent.Succeeded},
		{Profile: profile, Tool: "resolve_clarification", Status: scriptedagent.Succeeded},
	}
}

// roundTripCalls are the Developer's calls of clarification-round-trip.
func roundTripCalls() []scriptedagent.Call {
	calls := append(askCalls(baseline.Developer), assessCalls(baseline.Developer)...)
	return append(calls, proposalCalls...)
}

// TestV6Baseline plays the clarification baselines on every target: V6's
// specified transcript, with the order of Omnigrex label changes relative
// to each other and to Omnigrex comments free (DIVERGENCES entry 6), and the
// legacy golden under the reviewed V6 scope rules of v6_parity_test.go.
func TestV6Baseline(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		specified string
		calls     []scriptedagent.Call
	}{
		"clarification-round-trip":       {v6ClarificationRoundTrip, roundTripCalls()},
		"non-user-comment-not-an-answer": {v6NonUserCommentNotAnAnswer, askCalls(baseline.Developer)},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run := scenario.Play(t, v6BaselineScenario(t, name), observedOn(t, target))
				if got, want := v6Scoped(t, "V6 replay", run.Transcript(), nil), v6Scoped(t, "V6 transcript", []byte(tc.specified), nil); string(got) != string(want) {
					t.Errorf("transcript, Omnigrex label changes after comments and canonical:\n%s\nwant:\n%s", got, want)
				}
				wantCalls(t, run, tc.calls...)
				compareClarificationWithLegacyGolden(t, name, run.Transcript())
			})
		})
	}
}

// v6Run is a Run of the Definition x with the maintainer's Issue, whose
// Developer asks the baseline question and, once answered, assesses the
// answer and publishes.
func v6Run(t *testing.T, target newTarget, definition string) (*scenario.Run, fakegithub.User, int) {
	t.Helper()
	run, maintainer, issue := v2Run(t, target, workflowFile(definition))
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
	return run, maintainer, issue
}

// commentDelivery is the delivery of the nth (from 0) created Issue comment
// by login, with the comment's id.
func commentDelivery(t *testing.T, run *scenario.Run, login string, nth int) (fakegithub.Delivery, int64) {
	t.Helper()
	seen := 0
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event != "issue_comment" || delivery.Action != "created" {
			continue
		}
		var payload struct {
			Comment struct {
				ID   int64 `json:"id"`
				User struct {
					Login string `json:"login"`
				} `json:"user"`
			} `json:"comment"`
		}
		if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Comment.User.Login != login {
			continue
		}
		if seen == nth {
			return delivery, payload.Comment.ID
		}
		seen++
	}
	t.Fatalf("no Issue comment %d by %s among the deliveries", nth, login)
	return fakegithub.Delivery{}, 0
}

// admissionLines are the transcript's admissions, canonical and with inputs
// symbolized, without their numbers.
func admissionLines(t *testing.T, run *scenario.Run) []string {
	t.Helper()
	return parseTranscript(t, run.Transcript()).admissions
}

// commentClasses are the Issue's comments as author and marker class.
func commentClasses(t *testing.T, run *scenario.Run) []string {
	t.Helper()
	var classes []string
	for _, comment := range projectedIssue(t, run.Effects()).Comments {
		classes = append(classes, comment.Author+" "+string(comment.Class))
	}
	return classes
}

// answer-by-read-only-actor-ignored: an answer from a collaborator with
// read permission is not accepted (Q16): no Omnigrex mutation responds to
// it, no Turn starts, and the activation keeps waiting with its waiting
// projection. The maintainer's later answer is the only answer delivered to
// the continued Turn.
func TestAnswerByReadOnlyActorIgnored(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v6Run(t, target, clarifyingWorkflow)
		reader := run.User("rob", fakegithub.Read)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		waiting := omnigrexMutations(run.Effects())

		run.Comment(reader, issue, baseline.Answer)
		run.Step()
		if got := omnigrexMutations(run.Effects()); !slices.Equal(got, waiting) {
			t.Errorf("Omnigrex mutations after the read-only answer:\n  %s\nwant those before it:\n  %s", strings.Join(got, "\n  "), strings.Join(waiting, "\n  "))
		}
		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Errorf("admissions after the read-only answer = %+v, want only the first Turn's", admissions)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Contains(labels, waitingLabel) {
			t.Errorf("Issue labels after the read-only answer = %q, want it still %s", labels, waitingLabel)
		}

		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		_, answer := commentDelivery(t, run, baseline.Maintainer, 0)
		admissions := run.Effects().Admissions
		want := []scenario.Input{scenario.IssueInput(workItem), scenario.AnswerInput(answer)}
		if len(admissions) != 2 || !sameInputs(admissions[1].Inputs, want) {
			t.Errorf("admissions = %+v, want the continued Turn with only the maintainer's answer %d", admissions, answer)
		}
		wantCalls(t, run, roundTripCalls()...)
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding", labels, completedLabel)
		}
		wantClasses := []string{developerBot + " omnigrex", "rob unmarked", baseline.Maintainer + " unmarked", developerBot + " omnigrex"}
		if got := commentClasses(t, run); !slices.Equal(got, wantClasses) {
			t.Errorf("Issue comments = %q, want the question, the two answers, and one receipt for the accepted answer", got)
		}
	})
}

func sameInputs(got, want []scenario.Input) bool {
	return len(got) == len(want) && !slices.ContainsFunc(want, func(input scenario.Input) bool { return !slices.Contains(got, input) })
}

// duplicate-answer-delivery: the maintainer's answer is redelivered under
// its delivery id, and delivered again under a new delivery id, before or
// after it was processed. The transcript is exactly the round trip's: one
// accepted input, one receipt, one continued Turn.
func TestDuplicateAnswerDeliveryIsIdempotent(t *testing.T) {
	t.Parallel()
	for _, processedFirst := range []bool{false, true} {
		name := "before processing"
		if processedFirst {
			name = "after processing"
		}
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v6Run(t, target, clarifyingWorkflow)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				run.Comment(maintainer, issue, baseline.Answer)
				if processedFirst {
					run.Step()
				}
				original, _ := commentDelivery(t, run, baseline.Maintainer, 0)
				run.Redeliver(original.ID)
				copied := original
				copied.ID = "duplicate-" + original.ID
				run.Deliver(copied)
				run.Step()

				if got, want := v6Scoped(t, "V6 replay", run.Transcript(), nil), v6Scoped(t, "V6 transcript", []byte(v6ClarificationRoundTrip), nil); string(got) != string(want) {
					t.Errorf("transcript after duplicate answer deliveries:\n%s\nwant the round trip's:\n%s", got, want)
				}
				wantCalls(t, run, roundTripCalls()...)
				deduplicated := map[string]int{}
				for _, receipt := range run.Receipts() {
					if !receipt.Accepted {
						deduplicated[receipt.DeliveryID]++
					}
				}
				if deduplicated[original.ID] != 1 {
					t.Errorf("inbox deduplications = %v, want the redelivery of %s", deduplicated, original.ID)
				}
			})
		})
	}
}

// needs-human-input-without-request-refused: a needs_human_input
// declaration without a durable clarification request of the activation is
// refused (Q18): complete_stage reports a tool error, no question is published
// on the Issue, the Issue never shows the waiting projection, and an answer
// to the question that was never asked starts no Turn. The outcome is named
// waiting, no portable verdict, so the binding declares it with
// complete_stage alone.
func TestNeedsHumanInputWithoutAClarificationRequestIsRefused(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(strings.Replace(clarifyingWorkflow, "      needs_input:\n", "      waiting:\n", 1)))
		run.Script(baseline.Developer, scriptedagent.Finish("waiting", baseline.Question))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantCalls(t, run, scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.ToolError})
		for _, mutation := range omnigrexMutations(run.Effects()) {
			if strings.Contains(mutation, waitingLabel) {
				t.Errorf("Omnigrex mutation %s after a refused needs_human_input, want no waiting projection", mutation)
			}
		}
		if bodies := omnigrexCommentBodies(t, run); len(bodies) != 1 || !strings.HasPrefix(bodies[0], handoffNotice) {
			t.Errorf("Omnigrex comments after a refused needs_human_input = %q, want no question, only the notice of the Human Handoff", bodies)
		}

		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		if admissions := run.Effects().Admissions; len(admissions) != 1 {
			t.Errorf("admissions = %+v, want no Turn for an answer to a question never asked", admissions)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; slices.Contains(labels, waitingLabel) || slices.Contains(labels, completedLabel) {
			t.Errorf("Issue labels = %q, want neither waiting nor completed", labels)
		}
	})
}

// developer-and-reviewer-each-ask: in the development and review chain, the
// Developer asks and continues with the answer, publishes, and the review
// Stage's Reviewer asks in its own Participant and Session, continues with
// its answer, and approves (Q13, Q18, Q22). The second question is the
// second round of the Work Item's conversation, R2 (decision 0062).
func TestDeveloperAndReviewerStagesEachAsk(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v6Run(t, target, clarifyingChain)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Should the greeting also mention the contributing guide?"))
		run.Script(baseline.Reviewer,
			scriptedagent.AssessInput("The maintainer does not want the guide mentioned."),
			scriptedagent.Finish(baseline.OutcomeApproved, "The English greeting matches the Issue."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Contains(labels, waitingLabel) {
			t.Errorf("Issue labels while the Reviewer waits = %q, want %s", labels, waitingLabel)
		}
		run.Comment(maintainer, issue, "/omnigrex answer R2\nNo, keep it short.")
		run.Step()

		want := []string{
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1]",
			"profile=developer role=DEVELOPER stage=development inputs=[issue #1, answer-1]",
			"profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1]",
			"profile=reviewer role=REVIEWER stage=review inputs=[issue #1, pull_request #2 at commit-1, answer-2]",
		}
		if got := admissionLines(t, run); !slices.Equal(got, want) {
			t.Errorf("admissions:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
		calls := roundTripCalls()
		calls = append(calls, askCalls(baseline.Reviewer)...)
		calls = append(calls, assessCalls(baseline.Reviewer)...)
		calls = append(calls, reviewCalls...)
		wantCalls(t, run, calls...)
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding, and no waiting projection", labels, completedLabel)
		}
		got := commentClasses(t, run)
		wantClasses := []string{"omnigrex", baseline.Maintainer + " unmarked", "omnigrex", "omnigrex", baseline.Maintainer + " unmarked", "omnigrex"}
		matches := len(got) == len(wantClasses)
		for index := 0; matches && index < len(got); index++ {
			if wantClasses[index] == "omnigrex" {
				author, class, _ := strings.Cut(got[index], " ")
				matches = omnigrexApp.MatchString(author) && class == "omnigrex"
			} else {
				matches = got[index] == wantClasses[index]
			}
		}
		if !matches {
			t.Errorf("Issue comments = %q, want each question and each receipt as an Omnigrex comment around the two answers", got)
		}
	})
}

// requestedTurns records every newly accepted Turn request.
type requestedTurns struct {
	turnexecution.TurnRequests

	mutex     sync.Mutex
	requested []turnexecution.TurnRequest
}

func (turns *requestedTurns) Submit(ctx context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	acceptance, err := turns.TurnRequests.Submit(ctx, request)
	if err == nil && !acceptance.Existing {
		turns.mutex.Lock()
		turns.requested = append(turns.requested, request)
		turns.mutex.Unlock()
	}
	return acceptance, err
}

func (turns *requestedTurns) list() []turnexecution.TurnRequest {
	turns.mutex.Lock()
	defer turns.mutex.Unlock()
	return slices.Clone(turns.requested)
}

// prompts records the distinct prompt of each scripted Turn, in order.
type prompts struct {
	mutex    sync.Mutex
	rendered []string
}

func (recorded *prompts) bind(adapter *configurabletarget.Adapter) scriptedagent.Binding {
	return func(turn scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
		recorded.mutex.Lock()
		if len(recorded.rendered) == 0 || recorded.rendered[len(recorded.rendered)-1] != turn.Prompt {
			recorded.rendered = append(recorded.rendered, turn.Prompt)
		}
		recorded.mutex.Unlock()
		return adapter.Intents()(turn, intent)
	}
}

// continued-turn-same-session: the answered activation continues (decision
// 0055, Q22): the continued Turn is a new Turn request of the same
// activation, in the same Participant and Agent Session as the Turn that
// asked, and its prompt carries the answer, while the asking Turn's did
// not. The Attempt has one development activation, which ends published.
func TestContinuedTurnRunsInTheSameSessionWithTheAnswer(t *testing.T) {
	t.Parallel()
	requests := &requestedTurns{}
	rendered := &prompts{}
	composed := &composition{
		turns: func(inner turnexecution.TurnRequests) turnexecution.TurnRequests {
			requests.TurnRequests = inner
			return requests
		},
		intents: rendered.bind,
	}
	run, maintainer, issue := composedRun(t, composed, workflowFile(clarifyingWorkflow))
	run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
	run.Script(baseline.Developer,
		scriptedagent.AssessInput("The maintainer chose English."),
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if got := len(requests.list()); got != 1 {
		t.Fatalf("Turn requests while waiting = %d, want only the asking Turn's", got)
	}
	run.Comment(maintainer, issue, baseline.Answer)
	run.Step()
	wantCalls(t, run, roundTripCalls()...)

	submitted := requests.list()
	if len(submitted) != 2 {
		t.Fatalf("Turn requests = %+v, want the asking and the continued Turn", submitted)
	}
	var turns []coordinator.Turn
	for _, request := range submitted {
		turn, err := coordinator.DecodeTurn(request.Intent)
		if err != nil {
			t.Fatal(err)
		}
		turns = append(turns, turn)
	}
	asked, continued := turns[0], turns[1]
	if submitted[0].ID == submitted[1].ID {
		t.Errorf("the continued Turn reuses request %s, want a new Turn request", submitted[0].ID)
	}
	if submitted[0].SessionID == "" || submitted[1].SessionID != submitted[0].SessionID {
		t.Errorf("Turn Sessions = %q then %q, want the asking Turn's Session continued", submitted[0].SessionID, submitted[1].SessionID)
	}
	if continued.Stage != "development" || continued.Activation != asked.Activation || continued.Attempt != asked.Attempt || continued.Profile != asked.Profile {
		t.Errorf("continued Turn = %+v, want the asking Turn's activation %s of Attempt %d", continued, asked.Activation, asked.Attempt)
	}

	item := composed.items.workItem(t)
	participant, found := item.Participant(baseline.Developer)
	if !found || len(item.Participants) != 1 || participant.SessionID != submitted[0].SessionID {
		t.Errorf("Participants = %+v, want the one developer Participant whose Session both Turns ran in", item.Participants)
	}
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
	}
	activations := item.Attempts[0].Activations
	if len(activations) != 1 || activations[0].ID != asked.Activation || activations[0].Stage != "development" || activations[0].Outcome != baseline.OutcomePublished || activations[0].State != repository.ActivationEnded {
		t.Errorf("activations = %+v, want the one development activation, which the continued Turn ended published", activations)
	}

	if len(rendered.rendered) != 2 {
		t.Fatalf("prompts = %d, want the asking and the continued Turn's", len(rendered.rendered))
	}
	first, second := rendered.rendered[0], rendered.rendered[1]
	for index, prompt := range rendered.rendered {
		if !strings.Contains(prompt, "\n- needs_input (needs_human_input)\n") {
			t.Errorf("prompt %d does not offer the needs_input outcome:\n%s", index+1, prompt)
		}
	}
	if strings.Contains(first, "Use English.") {
		t.Errorf("the asking Turn's prompt carries an answer not yet given:\n%s", first)
	}
	if !strings.Contains(second, "Use English.") && !(strings.Contains(second, "get_collaboration_record") && strings.Contains(second, "human_input")) {
		t.Errorf("the continued Turn's prompt neither carries the answer nor directs the agent to retrieve it:\n%s", second)
	}
}
