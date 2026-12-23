package configurabletarget_test

// Phase-two slice V8, the action context (plan sections 3.10 and 3.15 LL3,
// Q14; decided 2026-12-10): the neutral context the core hands its provider
// with every action, and what the GitHub provider publishes from it. These
// tests run on the composed memory target, whose provider a spy wraps or
// whose provider a test calls directly.
//
// The V8 API these tests expect, read and set by reflection so that the
// package compiles and each test fails for the member it misses:
//
//	type ActionRequest struct {
//		... // Key, WorkItem, Kind, Value, Delivery as before
//		// The github_comment options (Q14, LL3): what of Context the
//		// comment appends, and Unredacted for redact: false.
//		IncludeAgentOutput, IncludeHandoffCause, Unredacted bool
//		// Context is the action context, neutral, filled for every action.
//		Context ActionContext
//	}
//
//	type ActionContext struct {
//		// Event is the event or trigger that activated the activation the
//		// action belongs to, such as workflow.started.
//		Event string
//		// Outcome and OutcomeKind are the declared outcome whose actions
//		// run, or "" outside an outcome's actions.
//		Outcome, OutcomeKind string
//		// AgentOutput is the agent text the action may append: the
//		// outcome's summary, or in on_handoff the summary of the blocked
//		// declaration that caused the Human Handoff, else "".
//		// RedactedAgentOutput is the same text without the deployment's
//		// credentials, which the core redacts (LL3).
//		AgentOutput, RedactedAgentOutput string
//		// HandoffCause and HandoffDetail are the built-in cause and detail
//		// of the Human Handoff that on_handoff runs for, else empty;
//		// RedactedHandoffDetail is the detail without the deployment's
//		// credentials. HandoffCause has string kind, such as
//		// repository.HandoffCause.
//		HandoffCause                        string-kinded
//		HandoffDetail, RedactedHandoffDetail string
//	}
//
// The core decides the redaction, as only it holds the deployment's secrets;
// the provider chooses the redacted or the written text by Unredacted, and
// renders, bounds, and neutralizes what it publishes.

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// maxGitHubComment is GitHub's bound of a comment body, in characters.
const maxGitHubComment = 65536

// actionSpy records every action request the core sends its provider.
type actionSpy struct {
	integration.Provider
	mutex    sync.Mutex
	requests []integration.ActionRequest
}

func (spy *actionSpy) Act(ctx context.Context, request integration.ActionRequest) (integration.Published, error) {
	spy.mutex.Lock()
	spy.requests = append(spy.requests, request)
	spy.mutex.Unlock()
	return spy.Provider.Act(ctx, request)
}

// request returns the last request of kind whose value is value.
func (spy *actionSpy) request(t *testing.T, kind, value string) integration.ActionRequest {
	t.Helper()
	spy.mutex.Lock()
	defer spy.mutex.Unlock()
	for _, request := range slices.Backward(spy.requests) {
		if request.Kind == kind && request.Value == value {
			return request
		}
	}
	t.Fatalf("no action request %s %q among %+v", kind, value, spy.requests)
	return integration.ActionRequest{}
}

// spiedRun composes the memory target with an action spy, and returns a
// function that binds the Issue to Workflow x.
func spiedRun(t *testing.T, files map[string]string) (*scenario.Run, *actionSpy, func()) {
	t.Helper()
	spy := &actionSpy{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.WrapProvider = func(provider integration.Provider) integration.Provider {
			spy.Provider = provider
			return spy
		}
	}}
	run, maintainer, issue := composedRun(t, composed, files)
	return run, spy, func() { run.AddLabel(maintainer, issue, bindingLabelX) }
}

// member returns the named member of value, a struct, or stops the test:
// the V8 API lacks it.
func member(t *testing.T, value reflect.Value, name string) reflect.Value {
	t.Helper()
	field := value.FieldByName(name)
	if !field.IsValid() {
		t.Fatalf("%s has no member %s (the V8 action context)", value.Type(), name)
	}
	return field
}

// contextOf returns the request's member path, such as "Context.Outcome",
// rendered as a string.
func contextOf(t *testing.T, request integration.ActionRequest, path string) string {
	t.Helper()
	value := reflect.ValueOf(request)
	for _, name := range strings.Split(path, ".") {
		value = member(t, value, name)
	}
	return fmt.Sprint(value.Interface())
}

// wantContext checks the request's members, by path, against want.
func wantContext(t *testing.T, what string, request integration.ActionRequest, want map[string]string) {
	t.Helper()
	for _, path := range slices.Sorted(maps.Keys(want)) {
		if got := contextOf(t, request, path); got != want[path] {
			t.Errorf("%s: %s = %q, want %q", what, path, got, want[path])
		}
	}
}

// action-receives-context (Q14): every action of an activation receives the
// action context, whatever its kind: the event that activated the
// activation, and in an outcome's actions the outcome and its summary; a
// comment receives its options.
func TestActionReceivesContext(t *testing.T) {
	t.Parallel()
	files := workflowFile(strings.Replace(outputWorkflow, "    profile: developer\n", "    profile: developer\n    on_start:\n      - github_label_add: work:started\n", 1))
	run, spy, bind := spiedRun(t, files)
	run.Script(baseline.Developer,
		scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
		scriptedagent.Finish(baseline.OutcomePublished, v8Summary))
	bind()
	run.Step()
	wantBound(t, run)
	settle(run)

	wantContext(t, "the on_start label action", spy.request(t, githubprovider.ActionLabelAdd, "work:started"), map[string]string{
		"Context.Event": "workflow.started", "Context.Outcome": "", "Context.AgentOutput": "", "IncludeAgentOutput": "false",
	})
	outcome := map[string]string{
		"Context.Event": "workflow.started", "Context.Outcome": baseline.OutcomePublished, "Context.OutcomeKind": "change_proposal_published",
		"Context.AgentOutput": v8Summary, "Context.RedactedAgentOutput": v8Summary, "Context.HandoffCause": "", "Context.HandoffDetail": "",
	}
	withOutput := map[string]string{"IncludeAgentOutput": "true", "IncludeHandoffCause": "false", "Unredacted": "false"}
	for path, value := range outcome {
		withOutput[path] = value
	}
	wantContext(t, "the comment with the agent's output", spy.request(t, githubprovider.ActionComment, readyComment), withOutput)
	outcome["IncludeAgentOutput"] = "false"
	wantContext(t, "the plain comment", spy.request(t, githubprovider.ActionComment, plainNote), outcome)
}

// Q14, LL3, decided 2026-12-10: the on_handoff actions receive the built-in
// cause and detail of the Human Handoff, and the agent output only when a
// blocked declaration caused it; the core redacts the deployment's
// credentials in the redacted texts, and keeps the written ones.
func TestTheHandoffActionsReceiveTheCause(t *testing.T) {
	t.Parallel()
	t.Run("a blocked declaration", func(t *testing.T) {
		run, spy, bind := spiedRun(t, workflowFile(v8BlockedWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, secretSummary))
		bind()
		run.Step()
		wantBound(t, run)
		settle(run)

		request := spy.request(t, githubprovider.ActionComment, handoffComment)
		wantContext(t, "the on_handoff comment", request, map[string]string{
			"IncludeAgentOutput": "true", "IncludeHandoffCause": "true", "Unredacted": "false",
			"Context.HandoffCause": string(repository.HandoffBlocked), "Context.AgentOutput": secretSummary,
		})
		for _, path := range []string{"Context.RedactedAgentOutput", "Context.RedactedHandoffDetail"} {
			if redacted := contextOf(t, request, path); strings.Contains(redacted, scenario.ProviderAPIKey) || !strings.Contains(redacted, "from the environment.") {
				t.Errorf("%s = %q, want the blocked summary without the provider credential", path, redacted)
			}
		}
		if detail := contextOf(t, request, "Context.HandoffDetail"); !strings.Contains(detail, "development") || !strings.Contains(detail, secretSummary) {
			t.Errorf("Context.HandoffDetail = %q, want the Handoff's detail as written", detail)
		}
	})
	t.Run("an exhausted limit", func(t *testing.T) {
		run, spy, bind := spiedRun(t, v3Files(onHandoffWith(v3Workflow, includeCause, includeOutput)))
		scriptLoop(run, slices.Repeat([]string{baseline.OutcomeChangesRequested}, 3), 2)
		bind()
		run.Step()
		wantBound(t, run)
		settle(run)

		request := spy.request(t, githubprovider.ActionComment, handoffComment)
		wantContext(t, "the on_handoff comment", request, map[string]string{
			"Context.HandoffCause": string(repository.HandoffLimitExhausted), "Context.AgentOutput": "", "Context.RedactedAgentOutput": "",
		})
		if detail := contextOf(t, request, "Context.HandoffDetail"); !strings.Contains(detail, "review_fix") {
			t.Errorf("Context.HandoffDetail = %q, want the exhausted Stage review_fix", detail)
		}
	})
}

// providerRun composes the memory target, runs the walking skeleton to its
// end, and returns the run, the composed provider, and the reference of the
// Work Item to act on.
func providerRun(t *testing.T) (*scenario.Run, integration.Provider, integration.WorkItemReference) {
	t.Helper()
	var provider integration.Provider
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.WrapProvider = func(composed integration.Provider) integration.Provider {
			provider = composed
			return composed
		}
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(walkingSkeleton))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	item := composed.items.workItem(t)
	return run, provider, integration.WorkItemReference{ID: item.ID, Number: item.Number, Repository: item.Repository, Issue: item.Issue}
}

// commentRequest builds a github_comment request under key with text and
// the V8 members set, by path, from members.
func commentRequest(t *testing.T, reference integration.WorkItemReference, key, text string, members map[string]any) integration.ActionRequest {
	t.Helper()
	request := reflect.New(reflect.TypeFor[integration.ActionRequest]()).Elem()
	request.Set(reflect.ValueOf(integration.ActionRequest{Key: key, WorkItem: reference, Kind: githubprovider.ActionComment, Value: text}))
	for path, value := range members {
		field := request
		for _, name := range strings.Split(path, ".") {
			field = member(t, field, name)
		}
		switch value := value.(type) {
		case bool:
			field.SetBool(value)
		case string:
			field.SetString(value)
		default:
			t.Fatalf("no setter for %T", value)
		}
	}
	return request.Interface().(integration.ActionRequest)
}

// actedComment runs the request on provider and returns the published part
// of the Developer App comment it posted, the only one with text.
func actedComment(t *testing.T, run *scenario.Run, provider integration.Provider, request integration.ActionRequest) string {
	t.Helper()
	if _, err := provider.Act(t.Context(), request); err != nil {
		t.Fatalf("Act(%s) error = %v", request.Key, err)
	}
	return onlyComment(t, run, request.Value)
}

// The GitHub provider publishes the redacted agent text by default and the
// written one for redact: false, as quoted text that mentions nobody and
// forms no command, and bounds the comment within GitHub's limit with a
// visible truncation (Q14, Q18, LL3).
func TestTheProviderPublishesTheChosenAgentText(t *testing.T) {
	t.Parallel()
	run, provider, reference := providerRun(t)
	const (
		written  = "Used the key sk-written-secret to build it."
		redacted = "Used the key [REDACTED] to build it."
	)
	output := map[string]any{"IncludeAgentOutput": true, "Context.AgentOutput": written, "Context.RedactedAgentOutput": redacted}

	body := actedComment(t, run, provider, commentRequest(t, reference, "v8-redacted", "The redacted output.", output))
	wantQuoted(t, "the default comment", body, redacted)
	if strings.Contains(body, "sk-written-secret") {
		t.Errorf("default comment %q publishes the written text, want the redacted one", body)
	}

	output["Unredacted"] = true
	body = actedComment(t, run, provider, commentRequest(t, reference, "v8-unredacted", "The written output.", output))
	wantQuoted(t, "the unredacted comment", body, written)

	hostile := "Ask @octocat or @acme/maintainers.\n/omnigrex run\n  /omnigrex steer\n/Omnigrex answer R1\nDone."
	body = actedComment(t, run, provider, commentRequest(t, reference, "v8-hostile", "The hostile output.", map[string]any{
		"IncludeAgentOutput": true, "IncludeHandoffCause": true, "Context.AgentOutput": hostile, "Context.RedactedAgentOutput": hostile,
		"Context.HandoffCause": string(repository.HandoffBlocked), "Context.HandoffDetail": hostile, "Context.RedactedHandoffDetail": hostile,
	}))
	wantNeutral(t, "the hostile comment", body)
	wantQuoted(t, "the hostile comment", body, "Done.")

	long := strings.Repeat("A long line of agent output.\n", maxGitHubComment/10)
	body = actedComment(t, run, provider, commentRequest(t, reference, "v8-long", "The long output.", map[string]any{
		"IncludeAgentOutput": true, "Context.AgentOutput": long, "Context.RedactedAgentOutput": long,
	}))
	if length := utf8.RuneCountInString(developerComments(t, run, "The long output.")[0]); length > maxGitHubComment {
		t.Errorf("long comment of %d characters, want at most GitHub's %d", length, maxGitHubComment)
	}
	if !strings.Contains(strings.ToLower(body), "truncated") {
		t.Errorf("long comment ends %q, want a visible truncation", body[max(0, len(body)-200):])
	}
}

// Q14, decided 2026-12-10: include_handoff_cause renders a human-readable
// explanation of each built-in cause, its own for every cause and never the
// raw cause code, followed by the Handoff's detail as quoted text.
func TestTheProviderExplainsEveryHandoffCause(t *testing.T) {
	t.Parallel()
	run, provider, reference := providerRun(t)
	causes := []repository.HandoffCause{
		repository.HandoffLimitExhausted, repository.HandoffEffectFailed, repository.HandoffNoOutcome,
		repository.HandoffStepBudgetExhausted, repository.HandoffPromptFailed, repository.HandoffTurnFailed,
		repository.HandoffMutationsUnreconciled, repository.HandoffBlocked, repository.HandoffChecksTimedOut,
		repository.HandoffChangeProposalChanged, repository.HandoffChecksUnreadable,
	}
	explanations := map[string]repository.HandoffCause{}
	for _, cause := range causes {
		text := "Handed off for cause " + strings.ToLower(strings.ReplaceAll(string(cause), "_", "-")) + "."
		detail := "The detail of this Human Handoff, numbered " + fmt.Sprint(len(explanations)) + "."
		body := actedComment(t, run, provider, commentRequest(t, reference, "v8-cause-"+string(cause), text, map[string]any{
			"IncludeHandoffCause": true, "Context.HandoffCause": string(cause), "Context.HandoffDetail": detail, "Context.RedactedHandoffDetail": detail,
		}))
		if strings.Contains(body, string(cause)) {
			t.Errorf("%s: comment %q shows the raw cause code, want a human-readable explanation", cause, body)
		}
		wantQuoted(t, string(cause), body, detail)
		explanation := strings.TrimSpace(strings.NewReplacer(text, "", detail, "", ">", "").Replace(body))
		if explanation == "" {
			t.Errorf("%s: comment %q explains nothing beside the text and the detail", cause, body)
			continue
		}
		if other, seen := explanations[explanation]; seen {
			t.Errorf("%s and %s share the explanation %q, want one for each cause", other, cause, explanation)
		}
		explanations[explanation] = cause
	}
}
