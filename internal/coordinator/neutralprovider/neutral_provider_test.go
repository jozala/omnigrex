// Package neutralprovider_test composes the coordinator core with a provider
// that is not the GitHub provider (phase-two slice F2e-3b, plan section
// 3.14, Q29): the core defines neutral contracts, so a standalone provider
// that implements them, and embeds nothing of GitHub, binds a Work Item,
// starts its Attempt, and has its first Turn requested. This package holds
// only tests, so that it composes the core without anything that imports a
// GitHub package (TestThisCompositionImportsNoGitHubPackage).
//
// Expected API, written before it exists:
//
//	// integration.Provider gains the collaboration channel of a Work
//	// Item's subject, which the core opens before the Work Item's first
//	// Turn (decision 0055), and loses Interim:
//	CollaborationChannel(ctx context.Context, workItem integration.WorkItemReference) (repository.CollaborationChannel, error)
//
//	// coordinator.Config loses RemoteBase, the Git remote of GitHub
//	// repositories, which the GitHub provider's configuration holds
//	// (githubprovider.Config.RemoteBase).
//
//	// The Turn request's intent names the Work Item by its number, its
//	// repository, and its Linked Issue, as the provider named them (M8
//	// slice S1).
//
// Presentation (phase-two slice V12, plan section 3.11, Q31): a provider
// registers its own indicator kinds against the core's neutral presentation
// contract (definition.RegisterIndicatorKind), as the GitHub provider
// registers github_label, and a Definition declares its states' and Stages'
// indicators of those kinds. An Attempt records no presentation labels any
// more, and a provider declares none (definition.Provider has no
// PresentationLabels), so the core composes with a provider that knows
// nothing of labels.
package neutralprovider_test

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	commit = "0123456789abcdef0123456789abcdef01234567"

	developerProfile = "---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n  edit: allow\n  write: allow\n  bash: allow\n---\nAct as the Developer of the repository.\n"

	// workflow uses only core kinds, the workflow.started event and the
	// done outcome, whose evidence the fake provider declares it verifies,
	// and the fake provider's own indicator kind fake_badge.
	workflow = `version: 1
states:
  completed: {fake_badge: done}
  human_handoff: {fake_badge: stuck}
stages:
  development:
    profile: developer
    instructions: Do the work the subject asks for.
    status: {fake_badge: working}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      finished:
        kind: done
        ends_attempt: true
`
)

// The fake provider registers its indicator kind, a badge of its tracker,
// against the core's neutral presentation contract, as a provider package
// registers its kinds when it is imported.
func init() {
	definition.RegisterIndicatorKind(definition.IndicatorKind{
		Name: "fake_badge",
		Value: func() map[string]any {
			return map[string]any{"description": "The badge the fake tracker shows.", "type": "string", "minLength": 1}
		},
	})
}

// home and thread are the fake Code Host's repository and Issue of the Work
// Item, which are none of GitHub's.
var (
	home   = repository.CodeRepository{ID: 3, Owner: "fake", Name: "home"}
	thread = repository.LinkedIssue{ID: 70, Number: 7}
)

// channel is the collaboration channel the fake provider names for the
// Issue.
var channel = repository.CollaborationChannel{Provider: "fake", ID: "thread-7"}

// level is a permission the fake provider knows up front.
type level string

func (permission level) Resolve(context.Context) (string, error) { return string(permission), nil }

// fakeProvider is a standalone neutral provider. The methods that binding
// and the first Turn request call are its own; any other is the nil
// embedded contract's, so a call to one fails the test.
type fakeProvider struct {
	integration.Provider

	mutex     sync.Mutex
	acted     []integration.ActionRequest
	presented []integration.Presentation
	refused   []integration.Refusal
	channels  []integration.WorkItemReference
	closed    bool
}

// The Issues of this provider show every text as it is.
func (*fakeProvider) IsTitle(text integration.IssueText, shown string) bool {
	return text.Text == shown
}

func (*fakeProvider) IsDescription(text integration.IssueText, shown string) bool {
	return text.Text == shown
}

func (provider *fakeProvider) DefinitionProvider() definition.Provider {
	return definition.Provider{
		Name:     "fake",
		Evidence: []string{"blocked", "change_proposal_published", "done", "needs_human_input", "review_approved", "review_changes_requested"},
	}
}

func (provider *fakeProvider) Act(_ context.Context, request integration.ActionRequest) (integration.Published, error) {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	provider.acted = append(provider.acted, request)
	return integration.Published{}, nil
}

func (provider *fakeProvider) Refuse(_ context.Context, refusal integration.Refusal) (string, error) {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	provider.refused = append(provider.refused, refusal)
	return "Refused.", nil
}

func (provider *fakeProvider) Present(_ context.Context, presentation integration.Presentation) error {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	provider.presented = append(provider.presented, presentation)
	return nil
}

func (provider *fakeProvider) Reads(context.Context, string, integration.WorkItemReference) (integration.Reads, error) {
	return fakeReads{closed: provider.closed}, nil
}

// CollaborationChannel names the subject's channel.
func (provider *fakeProvider) CollaborationChannel(_ context.Context, workItem integration.WorkItemReference) (repository.CollaborationChannel, error) {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	provider.channels = append(provider.channels, workItem)
	if workItem.Repository != home || workItem.Issue != thread {
		return repository.CollaborationChannel{}, errors.New("not the fake provider's subject")
	}
	return channel, nil
}

// fakeReads are the fake provider's reads of its subject: an open subject
// whose repository holds the Workflow and the Developer's Agent Profile at
// one commit, without a Change Proposal or a branch.
type fakeReads struct {
	integration.Reads
	closed bool
}

var files = map[string]string{
	".omnigrex/workflows/x.yaml":  workflow,
	".omnigrex/team/developer.md": developerProfile,
}

func (fakeReads) Texts(context.Context) (bool, repository.TextRevision, error) {
	return true, repository.TextRevision{
		Title: "Greet", Description: "Say hello.", At: time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC),
		Author: repository.Person{Kind: repository.PersonBot, Name: "tracker"},
	}, nil
}

func (fakeReads) Comments(context.Context) ([]integration.Comment, error) { return nil, nil }

func (fakeReads) DefaultBranchCommit(context.Context) (string, error) { return commit, nil }

func (fakeReads) ListDirectoryFiles(_ context.Context, directory, commitSHA string) ([]string, error) {
	if commitSHA != commit {
		return nil, errors.New("unknown commit " + commitSHA)
	}
	var listed []string
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if rest, found := strings.CutPrefix(path, directory+"/"); found && !strings.Contains(rest, "/") {
			listed = append(listed, path)
		}
	}
	return listed, nil
}

func (fakeReads) FetchFile(_ context.Context, path, commitSHA string) ([]byte, error) {
	content, found := files[path]
	if commitSHA != commit || !found {
		return nil, errors.New("no file " + path + " at " + commitSHA)
	}
	return []byte(content), nil
}

func (reads fakeReads) Open(context.Context) (bool, error) { return !reads.closed, nil }

func (fakeReads) Branch(context.Context) (integration.Branch, error) {
	return integration.Branch{}, nil
}

func (fakeReads) BranchHead(context.Context) (string, error) { return "", nil }

// platform is the execution platform's ports of the composition: it
// provisions Sessions and records the Turn requests it accepts.
type platform struct {
	mutex       sync.Mutex
	sessions    []coordinator.ParticipantSession
	submissions []turnexecution.TurnRequest
}

func (ports *platform) ProvisionSession(_ context.Context, session coordinator.ParticipantSession) error {
	ports.mutex.Lock()
	defer ports.mutex.Unlock()
	ports.sessions = append(ports.sessions, session)
	return nil
}

func (ports *platform) Submit(_ context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	ports.mutex.Lock()
	defer ports.mutex.Unlock()
	ports.submissions = append(ports.submissions, request)
	return turnexecution.TurnAcceptance{}, nil
}

func (*platform) Cancel(context.Context, string) (turnexecution.TurnCancellation, error) {
	return turnexecution.TurnCancellation{}, errors.New("no Turn is cancelled in this test")
}

func (*platform) Queued(context.Context, []string) (map[string]bool, error) { return nil, nil }

func (*platform) ClaimResult(context.Context, turnexecution.ResultRoute, string, time.Duration) (turnexecution.ResultDelivery, bool, error) {
	return nil, false, nil
}

// compose composes the core with provider, as a deployment of a provider
// other than GitHub would: no GitHub configuration at all.
func compose(provider integration.Provider, repositories repository.Repositories, ports *platform) (*coordinator.Coordinator, error) {
	return coordinator.New(coordinator.Config{
		Repositories: repositories, Policies: role.BuiltinPolicyCatalog(), Roles: role.BuiltinCatalog(),
		Provider: provider, Sessions: ports, Turns: ports, Results: ports, Route: coordinator.ResultRoute,
		Gateway: &mcp.Gateway{}, Now: time.Now,
	})
}

// A standalone neutral provider binds a Work Item, starts its Attempt on
// the Workflow's Definition, whose indicators are the provider's own kind,
// presents it, and has the Attempt's first Turn requested: the core opens
// the Work Item's collaboration on the channel the provider names, and the
// Turn's intent names the Work Item's repository and Issue as the provider
// did.
func TestTheCoreRunsWithAStandaloneNeutralProvider(t *testing.T) {
	ctx := context.Background()
	provider := &fakeProvider{}
	repositories := repositorymemory.New()
	ports := &platform{}
	core, err := compose(provider, repositories, ports)
	if err != nil {
		t.Fatalf("compose the core with a neutral provider: %v", err)
	}
	workItem := integration.WorkItemReference{Repository: home, Issue: thread}
	if err := core.Receive(ctx, integration.Trigger{
		Delivery: "delivery-1", Kind: integration.TriggerBinding, Value: "x", Permission: level("write"), WorkItem: workItem,
	}); err != nil {
		t.Fatalf("Receive() of the binding error = %v", err)
	}
	for range 10 {
		processed, err := core.ProcessEffects(ctx)
		if err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			break
		}
	}

	id, err := repositories.WorkItems.Linked(ctx, thread.ID)
	if err != nil {
		t.Fatalf("the binding linked no Work Item to the Issue: %v", err)
	}
	item, err := repositories.WorkItems.Get(ctx, id)
	if err != nil {
		t.Fatalf("the binding created no Work Item: %v", err)
	}
	if item.Repository != home || item.Issue != thread || item.Workflow != "x" {
		t.Errorf("Work Item = repository %+v, Issue %+v, Workflow %q, want the fake Issue bound to x", item.Repository, item.Issue, item.Workflow)
	}
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive {
		t.Fatalf("Attempts = %+v, want Attempt 1 ACTIVE", item.Attempts)
	}
	provider.mutex.Lock()
	refused, presented := slices.Clone(provider.refused), len(provider.presented)
	provider.mutex.Unlock()
	if len(refused) != 0 || presented == 0 {
		t.Errorf("refusals %+v, presentations %d, want the Attempt presented and nothing refused", refused, presented)
	}

	ports.mutex.Lock()
	submissions := slices.Clone(ports.submissions)
	ports.mutex.Unlock()
	if len(submissions) != 1 {
		var effects []string
		for _, effect := range item.Effects {
			effects = append(effects, effect.Kind+" "+string(effect.State)+": "+effect.LastError)
		}
		t.Fatalf("Turn requests = %d, want the Attempt's first Turn requested once; effects %q", len(submissions), effects)
	}
	turn, err := coordinator.DecodeTurn(submissions[0].Intent)
	if err != nil || turn.WorkItem != id || turn.Number != 1 || turn.RepositoryID != home.ID || turn.Issue != thread || turn.Stage != "development" || turn.Profile != "developer" || turn.ChangeProposal != nil {
		t.Errorf("DecodeTurn() = %+v, %v, want the development Turn of the Work Item without a Change Proposal", turn, err)
	}
	opened, err := repositories.Collaboration.FindCollaborationWorkItem(ctx, channel)
	if err != nil || opened != id {
		t.Errorf("FindCollaborationWorkItem(%+v) = %q, %v, want the Work Item's collaboration opened on the provider's channel", channel, opened, err)
	}
}

// V12 (Q31): the fake provider's indicator kind is registered beside the
// core's kinds, and a Definition declares indicators of it.
func TestAProviderRegistersItsIndicatorKind(t *testing.T) {
	if indicators := definition.Registered().Indicators; !slices.Equal(indicators, []string{"fake_badge"}) {
		t.Errorf("Registered().Indicators = %q, want the fake provider's fake_badge only", indicators)
	}
	parsed, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workflow))
	if err != nil {
		t.Fatalf("Parse() of a Definition with the fake provider's indicators error = %v", err)
	}
	if indicator, declared := parsed.StateIndicator("completed"); !declared || indicator != (definition.Indicator{Kind: "fake_badge", Value: "done"}) {
		t.Errorf("StateIndicator(completed) = %+v, %t, want the fake_badge done", indicator, declared)
	}
}

// This package composes the core with the fake provider alone: none of its
// files imports a GitHub package or a provider package.
func TestThisCompositionImportsNoGitHubPackage(t *testing.T) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "neutral_provider_test.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, imported := range file.Imports {
		path, err := strconv.Unquote(imported.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"internal/github", "internal/provider", "internal/mcp/github", "internal/scenario"} {
			if strings.Contains(path, "/omnigrex/"+forbidden) {
				t.Errorf("the neutral composition imports %s", path)
			}
		}
	}
}
