package configurabletarget_test

// Phase-two slice V4, review fix round 1: the poll of a github_checks
// activation as concurrent coordinators drain it (integrity gaps G1 and G2)
// and the refs its read verifies (I3). The test composes its own drains, each
// a configurable coordinator over the Run's repositories and fake GitHub
// with a clock of the test's, beside the Run's own coordinator, as
// production runs several replicas over one database.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// drainGitHub is the fake GitHub as one drain reads it: it records the refs
// of every test merge verification, counts the CI observations, and changes
// the Pull Request reads with pullRequest when it is set. With
// hold set, its first CI observation reads GitHub, closes entered, and
// returns what it read only once hold is closed, as a drain stalled
// mid-poll.
type drainGitHub struct {
	*githubapi.APIClient
	hold, entered chan struct{}
	// pullRequest, when set, changes every read of a Pull Request, as a
	// GitHub whose Pull Request differs from what Omnigrex recorded.
	pullRequest func(*githubapi.PullRequest)

	mutex    sync.Mutex
	verified [][2]string
	observed int
	// discovered are the branches whose required checks the drain read.
	discovered []string
}

func (github *drainGitHub) DiscoverRequiredCI(ctx context.Context, credential, owner, repository, branch string) githubapi.CIInventory {
	github.mutex.Lock()
	github.discovered = append(github.discovered, branch)
	github.mutex.Unlock()
	return github.APIClient.DiscoverRequiredCI(ctx, credential, owner, repository, branch)
}

// discoveries returns the branches whose required checks the drain read.
func (github *drainGitHub) discoveries() []string {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return slices.Clone(github.discovered)
}

func (github *drainGitHub) VerifyCITarget(ctx context.Context, credential, owner, repository string, repositoryID, pullRequestID int64, number int, head, headRef, baseRef string) githubapi.CITargetMapping {
	github.mutex.Lock()
	github.verified = append(github.verified, [2]string{headRef, baseRef})
	github.mutex.Unlock()
	return github.APIClient.VerifyCITarget(ctx, credential, owner, repository, repositoryID, pullRequestID, number, head, headRef, baseRef)
}

func (github *drainGitHub) GetPullRequest(ctx context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	pullRequest, err := github.APIClient.GetPullRequest(ctx, credential, owner, repository, number)
	if err == nil && github.pullRequest != nil {
		github.pullRequest(&pullRequest)
	}
	return pullRequest, err
}

func (github *drainGitHub) ObserveCI(ctx context.Context, credential, owner, repository, head string, repositoryID int64) githubapi.CIObservation {
	observed := github.APIClient.ObserveCI(ctx, credential, owner, repository, head, repositoryID)
	github.mutex.Lock()
	github.observed++
	held := github.hold != nil && github.observed == 1
	github.mutex.Unlock()
	if held {
		close(github.entered)
		<-github.hold
	}
	return observed
}

// reads returns the test merge verifications, one per poll that read
// GitHub, with their head and base refs.
func (github *drainGitHub) reads() [][2]string {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return slices.Clone(github.verified)
}

// unusedPorts are the execution platform ports of a drain, which a poll
// never uses.
type unusedPorts struct{ t *testing.T }

var errUnusedPort = errors.New("a drain used an execution platform port")

func (ports unusedPorts) CompleteDelivery(context.Context, string, string) error {
	ports.t.Error(errUnusedPort)
	return errUnusedPort
}

func (ports unusedPorts) ProvisionSession(context.Context, coordinator.ParticipantSession) error {
	ports.t.Error(errUnusedPort)
	return errUnusedPort
}

func (ports unusedPorts) Submit(context.Context, turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	ports.t.Error(errUnusedPort)
	return turnexecution.TurnAcceptance{}, errUnusedPort
}

func (ports unusedPorts) Cancel(context.Context, string) (turnexecution.TurnCancellation, error) {
	ports.t.Error(errUnusedPort)
	return turnexecution.TurnCancellation{}, errUnusedPort
}

func (ports unusedPorts) ClaimResult(context.Context, turnexecution.ResultRoute, string, time.Duration) (turnexecution.ResultDelivery, bool, error) {
	ports.t.Error(errUnusedPort)
	return nil, false, errUnusedPort
}

func (ports unusedPorts) RecordProposedPublicationTip(context.Context, execution.Key, string, string) error {
	ports.t.Error(errUnusedPort)
	return errUnusedPort
}

// drainOption changes the configuration of a drain.
type drainOption func(*coordinator.Config)

// failingCredential makes the drain fail to acquire the Developer App
// credential.
func failingCredential(config *coordinator.Config) {
	config.Credential = func(context.Context, string, string) (string, error) {
		return "", errors.New("the installation token could not be minted")
	}
}

// newDrain composes a configurable coordinator over the Run's repositories
// that reads the fake GitHub through a drainGitHub, at the time at, with
// options applied.
func newDrain(t *testing.T, run *scenario.Run, repositories repository.Repositories, at time.Time, options ...drainOption) (*coordinator.Coordinator, *drainGitHub) {
	t.Helper()
	client, err := githubapi.NewAPIClient(nil, run.GitHub().URL())
	if err != nil {
		t.Fatal(err)
	}
	github := &drainGitHub{APIClient: client}
	credential := func(ctx context.Context, slug string) (string, error) {
		app, found := run.GitHub().App(slug)
		if !found {
			return "", errors.New("unknown App " + slug)
		}
		minted, err := client.CreateInstallationToken(ctx, run.GitHub().AppJWT(slug), app.InstallationID)
		return minted.Token, err
	}
	catalog, err := configurabletarget.Policies()
	if err != nil {
		t.Fatal(err)
	}
	remote, err := gitremote.ParseBaseURL("https://github.test")
	if err != nil {
		t.Fatal(err)
	}
	ports := unusedPorts{t: t}
	config := coordinator.Config{
		Repositories: repositories, Policies: catalog, Roles: role.BuiltinCatalog(), GitHub: github,
		Credential: func(ctx context.Context, _, _ string) (string, error) { return credential(ctx, scenario.DeveloperApp) },
		ReviewerCredential: func(ctx context.Context, _, _ string) (string, error) {
			return credential(ctx, scenario.ReviewerApp)
		},
		Apps: func(context.Context) ([]string, error) {
			return []string{scenario.DeveloperApp + "[bot]", scenario.ReviewerApp + "[bot]"}, nil
		},
		DeveloperLogin: func(context.Context) (string, error) { return scenario.DeveloperApp + "[bot]", nil },
		ReviewerLogin:  func(context.Context) (string, error) { return scenario.ReviewerApp + "[bot]", nil },
		Deliveries:     ports, Sessions: ports, Turns: ports, Results: ports, Route: coordinator.ResultRoute,
		Gateway: &mcp.Gateway{}, Publications: ports, RemoteBase: remote, Now: func() time.Time { return at },
	}
	for _, option := range options {
		option(&config)
	}
	drain, err := coordinator.New(config)
	if err != nil {
		t.Fatal(err)
	}
	return drain, github
}

// drainResult is what a drain's ProcessEffects returned.
type drainResult struct {
	processed bool
	err       error
}

// startHeld runs drain's ProcessEffects on its own goroutine and waits until
// its held CI observation has read GitHub, failing the test when the drain
// returns without reading.
func startHeld(t *testing.T, drain *coordinator.Coordinator, github *drainGitHub) <-chan drainResult {
	t.Helper()
	github.hold, github.entered = make(chan struct{}), make(chan struct{})
	done := make(chan drainResult, 1)
	go func() {
		processed, err := drain.ProcessEffects(t.Context())
		done <- drainResult{processed: processed, err: err}
	}()
	select {
	case <-github.entered:
		return done
	case result := <-done:
		t.Fatalf("the held drain's ProcessEffects() = %t, %v without reading the checks, want it to poll them", result.processed, result.err)
		return nil
	}
}

// G1 (legacy TestCIRepairConcurrentObserversCommitOnce): the poll of a
// github_checks activation is claimed before GitHub is read, so of two
// drains that find it due at once, exactly one reads the checks and records
// its read; the other finds nothing due while the claim holds.
func TestOneOfTwoConcurrentDrainsPollsTheChecks(t *testing.T) {
	onSharedTargets(t, func(t *testing.T, target sharedTarget) {
		run, maintainer, issue, repositories, read, now := sharedRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
		due := now().Add(baseline.CIPollInterval)
		first, firstGitHub := newDrain(t, run, repositories, due)
		second, secondGitHub := newDrain(t, run, repositories, due)
		polled := startHeld(t, first, firstGitHub)
		processed, err := second.ProcessEffects(t.Context())
		close(firstGitHub.hold)
		if result := <-polled; result.err != nil || !result.processed {
			t.Fatalf("the first drain's ProcessEffects() = %t, %v, want the poll processed", result.processed, result.err)
		}
		if err != nil || processed {
			t.Fatalf("the second drain's ProcessEffects() = %t, %v while the first held the poll, want nothing processed", processed, err)
		}
		if reads := secondGitHub.reads(); len(reads) != 0 {
			t.Errorf("the second drain read the checks %d times while the first held the poll", len(reads))
		}
		if reads := firstGitHub.reads(); len(reads) != 1 {
			t.Errorf("the first drain read the checks %d times, want once", len(reads))
		}
		ci := activeChecks(t, mustRead(t, read))
		if ci.State != repository.ActivationActive || ci.Checks == nil || !ci.Checks.ClaimedUntil.IsZero() || !ci.Checks.NextPoll.After(due) {
			t.Fatalf("ci activation = %+v, want the first drain's read recorded: its claim released and the next poll after %v", ci, due)
		}
	})
}

// G2 (legacy TestReviewGateSharedObserverPersistsAndFencesTargets): only the
// drain that holds the poll's claim records its read. A drain that stalls
// mid-poll past its lease loses the poll to another, which reads the head
// that moved meanwhile and records it; the stalled drain's late read of the
// old head, a failure, is then rejected, so ci neither fails nor forgets the
// moved head.
func TestALateReadOfALostPollIsRejected(t *testing.T) {
	onSharedTargets(t, func(t *testing.T, target sharedTarget) {
		run, maintainer, issue, repositories, read, now := sharedRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		old := proposalHead(t, run)
		run.SetCheckRun(old, baseline.CheckName, "completed", "failure")
		due := now().Add(baseline.CIPollInterval)
		stalled, stalledGitHub := newDrain(t, run, repositories, due)
		polled := startHeld(t, stalled, stalledGitHub)
		moved := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
		takeover, takeoverGitHub := newDrain(t, run, repositories, due.Add(2*time.Minute))
		if processed, err := takeover.ProcessEffects(t.Context()); err != nil || !processed {
			t.Fatalf("the takeover drain's ProcessEffects() = %t, %v after the stalled claim's lease, want the poll processed", processed, err)
		}
		if reads := takeoverGitHub.reads(); len(reads) != 1 {
			t.Fatalf("the takeover drain read the checks %d times, want once", len(reads))
		}
		close(stalledGitHub.hold)
		if result := <-polled; result.err != nil {
			t.Fatalf("the stalled drain's ProcessEffects() error = %v", result.err)
		}

		item := mustRead(t, read)
		ci := activeChecks(t, item)
		if ci.State != repository.ActivationActive || ci.Outcome != "" || ci.Checks == nil || ci.Checks.Head != moved {
			t.Fatalf("ci activation = %+v, want it still evaluating the moved head %s: the stalled drain's read of %s must not be recorded", ci, moved, old)
		}
		for _, event := range item.Events {
			if event.Name == "ci.failed" {
				t.Errorf("events = %+v, want no ci.failed from the stalled drain", item.Events)
			}
		}
	})
}

// I3: ci verifies the test merge of the head against the head and base refs
// the Change Proposal had when the evaluation started, the durable refs, not
// against what a later read of the Change Proposal reports; a retargeted
// Change Proposal hands the gate off instead of being verified onto its new
// base.
func TestTheChecksReadVerifiesTheDurableRefs(t *testing.T) {
	onSharedTargets(t, func(t *testing.T, target sharedTarget) {
		run, maintainer, issue, repositories, read, now := sharedRun(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "in_progress", "")
		at := now().Add(baseline.CIPollInterval)
		before, beforeGitHub := newDrain(t, run, repositories, at)
		if _, err := before.ProcessEffects(t.Context()); err != nil {
			t.Fatal(err)
		}
		run.PushBranch(maintainer, "release", map[string]string{"RELEASE.md": "1.0\n"})
		run.RetargetPullRequest(maintainer, pullRequest, "release")
		after, afterGitHub := newDrain(t, run, repositories, at.Add(baseline.CIPollInterval))
		if _, err := after.ProcessEffects(t.Context()); err != nil {
			t.Fatal(err)
		}

		reads := append(beforeGitHub.reads(), afterGitHub.reads()...)
		if len(reads) == 0 {
			t.Fatal("no drain verified the test merge")
		}
		for _, refs := range reads {
			if refs != [2]string{branch, "main"} {
				t.Errorf("VerifyCITarget() refs = %q, want the durable head and base refs %q", refs, [2]string{branch, "main"})
			}
		}
		wantHandoff(t, mustRead(t, read), handoffChangeProposalChanged)
	})
}
