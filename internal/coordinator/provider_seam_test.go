package coordinator_test

// Phase-two slice F2e-2 (plan section 3.14, Q29, Q33): the coordinator core
// acts through its integration provider and the provider through the core,
// only by the neutral contracts of internal/coordinator/integration.
//
//   - coordinator.Config holds the provider, as cmd/omnigrex composes it
//     (Config.Provider integration.Provider), and none of what the GitHub
//     provider owns: GitHub, the Apps' credentials and bot logins, and the
//     webhook deliveries. coordinator.New rejects a Config without a
//     provider and no longer picks one itself: the Definition loader
//     validates every Definition for the composed provider's
//     DefinitionProvider (Q33).
//   - The GitHub provider, not the core, is the webhook.Coordinator: its
//     intake decodes deliveries into neutral triggers for the core
//     (integration.Core), which *coordinator.Coordinator implements.
//   - Every label and comment action of a Definition reaches GitHub only as
//     an integration.ActionRequest that the core gives its provider's Act,
//     under the coordinator's deterministic key, which a retry of the same
//     action keeps (Q14).
//   - The core projects its states only through its provider's Present
//     (Q19, Q31, decision 0069).
//
// The tests compose the coordinator with a spy that wraps the real GitHub
// provider (configurabletarget.Composition.WrapProvider).

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/github/webhook"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
)

// providerSpy wraps the provider the core acts through: it records every
// action request and presentation, and runs them on the wrapped provider
// unless act or present replaces it. evidence, if set, changes the
// evidence the provider declares it can verify.
type providerSpy struct {
	integration.Provider

	mutex     sync.Mutex
	actions   []integration.ActionRequest
	presented int
	act       func(ctx context.Context, request integration.ActionRequest) (integration.Published, error)
	present   func(ctx context.Context, presentation integration.Presentation) error
	evidence  func(evidence []string) []string
}

func (spy *providerSpy) DefinitionProvider() definition.Provider {
	provider := spy.Provider.DefinitionProvider()
	if spy.evidence != nil {
		provider.Evidence = spy.evidence(slices.Clone(provider.Evidence))
	}
	return provider
}

func (spy *providerSpy) Act(ctx context.Context, request integration.ActionRequest) (integration.Published, error) {
	spy.mutex.Lock()
	spy.actions = append(spy.actions, request)
	act := spy.act
	spy.mutex.Unlock()
	if act != nil {
		return act(ctx, request)
	}
	return spy.Provider.Act(ctx, request)
}

func (spy *providerSpy) Present(ctx context.Context, presentation integration.Presentation) error {
	spy.mutex.Lock()
	spy.presented++
	present := spy.present
	spy.mutex.Unlock()
	if present != nil {
		return present(ctx, presentation)
	}
	return spy.Provider.Present(ctx, presentation)
}

// requests returns the recorded action requests of the label and comment
// action kinds.
func (spy *providerSpy) requests() []integration.ActionRequest {
	spy.mutex.Lock()
	defer spy.mutex.Unlock()
	var requests []integration.ActionRequest
	for _, request := range spy.actions {
		switch request.Kind {
		case githubprovider.ActionLabelAdd, githubprovider.ActionLabelRemove, githubprovider.ActionComment:
			requests = append(requests, request)
		}
	}
	return requests
}

func (spy *providerSpy) presentations() int {
	spy.mutex.Lock()
	defer spy.mutex.Unlock()
	return spy.presented
}

// spied composes the harness's coordinator with spy around the GitHub
// provider, with the harness configuration changed by configure.
func (h *harness) spied(spy *providerSpy, configure func(*configurabletarget.Composition)) {
	h.t.Helper()
	config := h.config
	config.WrapProvider = func(provider integration.Provider) integration.Provider {
		spy.Provider = provider
		return spy
	}
	if configure != nil {
		configure(&config)
	}
	if err := h.recompose(config); err != nil {
		h.t.Fatalf("compose the coordinator with the spied GitHub provider: %v", err)
	}
}

// commitWorkflow commits the Workflow x on the default branch.
func (h *harness) commitWorkflow(content string) {
	h.t.Helper()
	if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/workflows/x.yaml": content}); err != nil {
		h.t.Fatal(err)
	}
}

// issueLabelsOf returns the labels of Issue number.
func (h *harness) issueLabelsOf(number int) []string {
	for _, issue := range h.github.Projection().Issues {
		if issue.Number == number {
			return slices.Clone(issue.Labels)
		}
	}
	h.t.Fatalf("no Issue #%d", number)
	return nil
}

// developerComments returns the bodies of the Developer App's comments on
// Issue number.
func (h *harness) developerComments(number int) []string {
	h.t.Helper()
	token, err := appCredentials{harness: h}.token(context.Background(), scenario.DeveloperApp)
	if err != nil {
		h.t.Fatal(err)
	}
	comments, err := h.client.ListIssueComments(context.Background(), token, owner, name, number)
	if err != nil {
		h.t.Fatal(err)
	}
	var bodies []string
	for _, comment := range comments {
		if comment.User.Login == developerBot {
			bodies = append(bodies, comment.Body)
		}
	}
	return bodies
}

// onStartActions is the walking skeleton whose development Stage adds a
// label and posts a comment when it starts.
var onStartActions = strings.Replace(walkingSkeleton, "    profile: developer\n",
	"    profile: developer\n    on_start:\n      - github_label_add: "+startedLabel+"\n      - github_comment: Started the work.\n", 1)

// The core holds its provider and none of what the GitHub provider owns
// (Q29), and New rejects a Config without a provider.
func TestTheCoreConfigurationLeavesGitHubToItsProvider(t *testing.T) {
	config := reflect.TypeFor[coordinator.Config]()
	for _, owned := range []string{"GitHub", "Credential", "ReviewerCredential", "Apps", "DeveloperLogin", "ReviewerLogin", "Deliveries"} {
		if _, found := config.FieldByName(owned); found {
			t.Errorf("coordinator.Config has the field %s, which the GitHub provider owns", owned)
		}
	}
	provider, found := config.FieldByName("Provider")
	if !found || provider.Type != reflect.TypeFor[integration.Provider]() {
		t.Errorf("coordinator.Config.Provider = %v, want the field of type integration.Provider", provider.Type)
	}
	h := newHarness(t)
	if _, err := coordinator.New(h.config.Core); err == nil {
		t.Error("coordinator.New() accepted a Config without a provider")
	}
}

// The GitHub provider's intake, not the core, is the webhook.Coordinator and
// decides the trigger commands of the Issue collaboration; the core is what
// a provider delivers its triggers to.
func TestTheProviderNotTheCoreIsTheWebhookCoordinator(t *testing.T) {
	h := newHarness(t)
	var core any = h.coordinator
	if _, webhooks := core.(webhook.Coordinator); webhooks {
		t.Error("*coordinator.Coordinator is a webhook.Coordinator; the GitHub provider's intake is")
	}
	if _, commands := core.(webhook.TriggerCommands); commands {
		t.Error("*coordinator.Coordinator decides webhook trigger commands; the GitHub provider's intake does")
	}
	if _, receives := core.(integration.Core); !receives {
		t.Error("*coordinator.Coordinator is no integration.Core")
	}
}

// Q33 through the composition: the core validates Definitions for the
// provider it is composed with, not one it picks itself. A provider that
// cannot verify change_proposal_published evidence makes the walking
// skeleton invalid, so its binding label is rejected: removed with a report
// that names the kind, and no Turn.
func TestTheCoreValidatesDefinitionsForItsComposedProvider(t *testing.T) {
	h := newHarness(t)
	h.spied(&providerSpy{evidence: func(evidence []string) []string {
		return slices.DeleteFunc(evidence, func(kind string) bool { return kind == "change_proposal_published" })
	}}, nil)
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if requests := h.turns.submitted(); len(requests) != 0 {
		t.Errorf("submitted Turn requests = %+v, want none for a Definition the provider cannot verify", requests)
	}
	if labels := h.issueLabelsOf(issue); slices.Contains(labels, "omnigrex:workflow:x") {
		t.Errorf("Issue labels = %q, want the rejected binding label removed", labels)
	}
	comments := h.developerComments(issue)
	if len(comments) != 1 || !strings.Contains(comments[0], "change_proposal_published") {
		t.Errorf("Developer App comments = %q, want one rejection report naming change_proposal_published", comments)
	}
}

// Q14 through the provider boundary: the on_start label and comment actions
// reach GitHub as action requests the core gives its provider, in their
// order, each under its own deterministic key, with the Work Item's
// reference; a redelivered binding requests no action under a new key.
func TestTheCoreRequestsItsActionsFromItsProvider(t *testing.T) {
	h := newHarness(t)
	h.commitWorkflow(onStartActions)
	spy := &providerSpy{}
	items := &createdWorkItems{WorkItems: h.config.Core.Repositories.WorkItems}
	h.spied(spy, func(config *configurabletarget.Composition) { config.Core.Repositories.WorkItems = items })
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if requests := h.turns.submitted(); len(requests) != 1 {
		t.Fatalf("submitted Turn requests = %+v, want the development Turn after its on_start actions", requests)
	}
	item, err := h.config.Core.Repositories.WorkItems.Get(context.Background(), items.only())
	if err != nil {
		t.Fatalf("read the bound Work Item: %v", err)
	}

	requests := spy.requests()
	var got []string
	for _, request := range requests {
		got = append(got, request.Kind+" "+request.Value)
	}
	want := []string{githubprovider.ActionLabelAdd + " " + startedLabel, githubprovider.ActionComment + " Started the work."}
	if !slices.Equal(got, want) {
		t.Fatalf("action requests = %q, want %q in order", got, want)
	}
	if requests[0].Key == "" || requests[1].Key == "" || requests[0].Key == requests[1].Key {
		t.Errorf("action request keys = %q and %q, want two distinct keys", requests[0].Key, requests[1].Key)
	}
	for _, request := range requests {
		if (request.WorkItem != integration.WorkItemReference{ID: item.ID, Number: item.Number, Repository: item.Repository, Issue: item.Issue}) {
			t.Errorf("action request %s references the Work Item %+v, want that of %+v", request.Kind, request.WorkItem, item)
		}
	}
	if labels := h.issueLabelsOf(issue); !slices.Contains(labels, startedLabel) {
		t.Errorf("Issue labels = %q, want %s added through the provider", labels, startedLabel)
	}

	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("redelivered Complete() error = %v", err)
	}
	keys := map[string]bool{requests[0].Key: true, requests[1].Key: true}
	for _, request := range spy.requests()[2:] {
		if !keys[request.Key] {
			t.Errorf("the redelivered binding requested %s %s under the new key %s", request.Kind, request.Value, request.Key)
		}
	}
	if comments := h.developerComments(issue); len(comments) != 1 {
		t.Errorf("Developer App comments = %q, want the on_start comment once", comments)
	}
}

// The core has no other way to GitHub for an action: a provider that runs
// none of its action requests leaves the Issue without the on_start label
// and comment, though the Attempt goes on to its Turn.
func TestTheCoreActsOnGitHubOnlyThroughItsProvider(t *testing.T) {
	h := newHarness(t)
	h.commitWorkflow(onStartActions)
	h.spied(&providerSpy{act: func(context.Context, integration.ActionRequest) (integration.Published, error) {
		return integration.Published{}, nil
	}}, nil)
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if requests := h.turns.submitted(); len(requests) != 1 {
		t.Fatalf("submitted Turn requests = %+v, want the development Turn", requests)
	}
	if labels := h.issueLabelsOf(issue); slices.Contains(labels, startedLabel) {
		t.Errorf("Issue labels = %q, want no %s: the provider ran no action", labels, startedLabel)
	}
	for _, comment := range h.developerComments(issue) {
		if strings.Contains(comment, "Started the work.") {
			t.Errorf("the Developer App commented %q, though the provider ran no action", comment)
		}
	}
}

// Q14: an action request that failed is tried again under the same key,
// so the provider can run it idempotently, and the Attempt goes on once it
// succeeded.
func TestAFailedActionIsRequestedAgainUnderTheSameKey(t *testing.T) {
	h := newHarness(t)
	h.commitWorkflow(onStartLabel)
	clock := &testClock{at: time.Now()}
	failed := false
	spy := &providerSpy{}
	spy.act = func(ctx context.Context, request integration.ActionRequest) (integration.Published, error) {
		if request.Kind == githubprovider.ActionLabelAdd && !failed {
			failed = true
			return integration.Published{}, errors.New("GitHub is unavailable")
		}
		return spy.Provider.Act(ctx, request)
	}
	h.spied(spy, func(config *configurabletarget.Composition) { config.Core.Now = clock.now })
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	clock.advance(2 * time.Minute)
	for range 10 {
		processed, err := h.coordinator.ProcessEffects(context.Background())
		if err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			break
		}
	}

	var tries []integration.ActionRequest
	for _, request := range spy.requests() {
		if request.Kind == githubprovider.ActionLabelAdd {
			tries = append(tries, request)
		}
	}
	if len(tries) != 2 || tries[0].Key == "" || tries[0].Key != tries[1].Key || tries[0].Value != tries[1].Value {
		t.Fatalf("label action requests = %+v, want the failed try and its retry under one key", tries)
	}
	if labels := h.issueLabelsOf(issue); !slices.Contains(labels, startedLabel) {
		t.Errorf("Issue labels = %q, want %s once the retry succeeded", labels, startedLabel)
	}
	if requests := h.turns.submitted(); len(requests) != 1 {
		t.Errorf("submitted Turn requests = %+v, want the development Turn after the retried action", requests)
	}
}

// Q19, decision 0069: the core projects its states only through its
// provider. The status label of the active Stage is on the Issue when the
// provider presents the states, and missing when the provider presents
// nothing, though the core asked it to.
func TestTheCoreProjectsItsStatesThroughItsProvider(t *testing.T) {
	for name, tc := range map[string]struct {
		present func(context.Context, integration.Presentation) error
		shown   bool
	}{
		"the provider presents the states": {shown: true},
		"the provider presents nothing":    {present: func(context.Context, integration.Presentation) error { return nil }},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.commitWorkflow(developingSkeleton)
			spy := &providerSpy{present: tc.present}
			h.spied(spy, nil)
			issue := h.openIssue()
			delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
			if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			if presented := spy.presentations(); presented == 0 {
				t.Error("the core never asked its provider to present the Work Item's states")
			}
			if shown := slices.Contains(h.issueLabelsOf(issue), developingLabel); shown != tc.shown {
				t.Errorf("Issue has %s = %t, want %t", developingLabel, shown, tc.shown)
			}
		})
	}
}

// jsonEqual reports whether two JSON documents are the same value.
func jsonEqual(left, right json.RawMessage) bool {
	var leftValue, rightValue any
	if json.Unmarshal(left, &leftValue) != nil || json.Unmarshal(right, &rightValue) != nil {
		return false
	}
	return reflect.DeepEqual(leftValue, rightValue)
}

// permissionSpy wraps the core the provider delivers its triggers to and
// records, by trigger value, every permission level the core resolved.
type permissionSpy struct {
	integration.Core

	mutex    sync.Mutex
	resolved map[string][]string
}

func (spy *permissionSpy) Receive(ctx context.Context, trigger integration.Trigger) error {
	if trigger.Permission != nil {
		value := trigger.Value
		trigger.Permission = resolvedPermission{Permission: trigger.Permission, record: func(level string) {
			spy.mutex.Lock()
			spy.resolved[value] = append(spy.resolved[value], level)
			spy.mutex.Unlock()
		}}
	}
	return spy.Core.Receive(ctx, trigger)
}

func (spy *permissionSpy) levels(value string) []string {
	spy.mutex.Lock()
	defer spy.mutex.Unlock()
	return slices.Clone(spy.resolved[value])
}

// resolvedPermission records each level its permission resolves to.
type resolvedPermission struct {
	integration.Permission
	record func(level string)
}

func (permission resolvedPermission) Resolve(ctx context.Context) (string, error) {
	level, err := permission.Permission.Resolve(ctx)
	if err == nil {
		permission.record(level)
	}
	return level, err
}

// F2e-2 r2 (orchestrator decision 2): the core resolves the actor's
// permission lazily, after a subscription of the Work Item's Workflow
// matched, or for a binding: a label that matches no trigger never resolves
// it, and a maintainer's matching label and binding resolve write.
func TestTheCoreResolvesThePermissionOnlyOnceATriggerMatches(t *testing.T) {
	h := newHarness(t)
	h.commitWorkflow(baseReadsWorkflow)
	spy := &permissionSpy{resolved: map[string][]string{}}
	config := h.config
	config.WrapCore = func(core integration.Core) integration.Core {
		spy.Core = core
		return spy
	}
	if err := h.recompose(config); err != nil {
		t.Fatal(err)
	}
	issue := h.openIssue()
	h.bind(issue)
	for _, label := range []string{"work:unsubscribed", "work:notes"} {
		delivery := h.labelAsUser(h.maintainer, issue, label)
		if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
			t.Fatalf("Complete() of %s error = %v", label, err)
		}
	}
	if levels := spy.levels("work:unsubscribed"); len(levels) != 0 {
		t.Errorf("a label that matches no trigger resolved the permission %q, want it never resolved", levels)
	}
	for _, value := range []string{"x", "work:notes"} {
		if levels := spy.levels(value); len(levels) == 0 || slices.ContainsFunc(levels, func(level string) bool { return level != "write" }) {
			t.Errorf("trigger %s resolved the permission %q, want the maintainer's write", value, levels)
		}
	}
}
