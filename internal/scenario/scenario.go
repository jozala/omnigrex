// Package scenario is the phase-two scenario driver: a target-neutral DSL
// that plays scenarios against a target and observes only their effects. It
// is test support and never imported by production code.
//
// A Run owns a fake GitHub (package fakegithub) for one repository with the
// DeveloperApp, ReviewerApp, and ThirdPartyApp installed, a deterministic
// Clock, and a scripted agent (package scriptedagent), and builds its Target
// from them.
// Human actions mutate the fake, which emits signed webhook deliveries.
// Step delivers them through the target's real webhook endpoint and runs the
// target's workers to quiescence without sleeping. Scenarios assert only
// Effects: the semantic projection of the fake, its ordered mutation log, and
// the Turn admissions of the target, serialized canonically by Transcript.
// An admission's inputs are rendered by the driver as their symbolized,
// canonical reference list, never by the target.
package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The repository and Apps of every Run.
const (
	Owner        = "acme"
	Repository   = "widgets"
	DeveloperApp = "omnigrex-developer"
	ReviewerApp  = "omnigrex-reviewer"
	// ThirdPartyApp is an installed App that is no Omnigrex App, such as a
	// CI helper, so a scenario can tell "the author is not a User" apart
	// from "the author is Omnigrex".
	ThirdPartyApp = "ci-helper"
)

// ProviderAPIKey is the API key in the model provider credential that every
// target's execution platform hands every Turn (ProviderCredential): a
// deployment secret, which Omnigrex leaves out of the agent text it
// publishes or logs (phase-two plan section 3.15, LL3). The scripted agent
// never uses it; a scenario writes it into a summary as a leaking agent
// would.
const ProviderAPIKey = "sk-scenario-provider-key-7Hq2v9Lw4Zx"

// ProviderCredential is the model provider credential bundle of every
// target, as the operator's OMNIGREX_PROVIDER_CREDENTIALS_FILE holds one.
var ProviderCredential = json.RawMessage(`{"scripted-agent":{"apiKey":"` + ProviderAPIKey + `"}}`)

const (
	repositoryID = 9123
	// maximumRounds bounds one Step, so a target that never quiesces fails
	// instead of hanging.
	maximumRounds = 10_000
)

var (
	// start is the deterministic instant every Run's clock starts at.
	start         = time.Date(2026, time.January, 5, 9, 0, 0, 0, time.UTC)
	webhookSecret = []byte("scenario-webhook-secret")
	// The Omnigrex Apps are installed with the exact permissions production
	// requires of them.
	apps = []fakegithub.App{
		{Slug: DeveloperApp, ID: 101, InstallationID: 501, Permissions: githubapi.DeveloperAppPermissions()},
		{Slug: ReviewerApp, ID: 102, InstallationID: 502, Permissions: githubapi.ReviewerAppPermissions()},
		{Slug: ThirdPartyApp, ID: 103, InstallationID: 503},
	}
)

// Worker is one unit of target work. ProcessNext performs at most one item
// and reports whether it did.
type Worker interface {
	ProcessNext(context.Context) (bool, error)
}

// WorkerFunc adapts a function to Worker.
type WorkerFunc func(context.Context) (bool, error)

// ProcessNext calls f.
func (f WorkerFunc) ProcessNext(ctx context.Context) (bool, error) { return f(ctx) }

// RunsTurns marks worker as one that runs Agent Turns. In production every
// worker polls on its own, about once a second, while a Turn takes minutes,
// so the work an event creates outside Turns completes before the agent of
// a Turn acts. Step and StepOthers therefore run the dispatcher and every
// unmarked worker to quiescence before each ProcessNext of a marked one.
func RunsTurns(worker Worker) Worker { return turnWorker{worker} }

// turnWorker is a worker marked by RunsTurns.
type turnWorker struct{ Worker }

func runsTurns(worker Worker) bool {
	_, marked := worker.(turnWorker)
	return marked
}

// Clock is the scenario clock. It moves only when the driver advances it, or
// also with every reading (Run.ClockRuns).
type Clock struct {
	mutex sync.Mutex
	now   time.Time
	// tick is how far a reading moves it.
	tick time.Duration
}

// Now returns the current scenario instant.
func (clock *Clock) Now() time.Time {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = clock.now.Add(clock.tick)
	return clock.now
}

// Advance moves the clock forward by d.
func (clock *Clock) Advance(d time.Duration) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = clock.now.Add(d)
}

// Admission describes one Turn a target admitted: its Agent Profile, Role,
// Stage, and references to its inputs. The driver, not the target, renders
// the inputs (see Transcript), so coordinators whose Turns name the same
// inputs render equal lists.
//
// ProfileSHA256 is the content hash of the Agent Profile that the admitted
// Turn's request records, the lowercase hex SHA-256 of the Profile file's
// bytes at the Attempt's commit, or "" when it records none (plan section
// 3.15, LL7). Transcripts do not render it.
type Admission struct {
	Profile, Role, Stage string
	Inputs               []Input
	ProfileSHA256        string
}

// InputKind is the kind of one Turn input reference.
type InputKind string

const (
	InputIssue       InputKind = "issue"
	InputPullRequest InputKind = "pull_request"
	InputReview      InputKind = "review"
	// InputComment is the comment of a trigger command whose text after the
	// command line a Turn's Stage takes (Q17).
	InputComment InputKind = "comment"
	InputAnswer  InputKind = "answer"
	InputEvent   InputKind = "event"
	// InputHandoff is the Human Handoff record of an earlier Attempt, which
	// a Turn resumed on a new Participant identity receives because its
	// fresh Agent Session holds none of the interrupted work (V5).
	InputHandoff InputKind = "handoff"
)

// Input references one input of an admitted Turn: an Issue or Pull Request
// by number, a Pull Request at its head commit, a review or human answer by
// its GitHub id, a trigger command's comment by its GitHub id, or the
// omnigrex_event that triggered the Turn's Stage by its
// name, the Stage that emitted it, and its revision reference. Build it with
// IssueInput, PullRequestInput, ReviewInput, CommentInput, AnswerInput,
// EventInput, or HandoffInput.
type Input struct {
	Kind   InputKind
	Number int
	Commit string
	ID     int64
	// Event and Source are the event name and the Stage that emitted it of
	// an event input.
	Event, Source string
}

// IssueInput references the Issue number.
func IssueInput(number int) Input { return Input{Kind: InputIssue, Number: number} }

// PullRequestInput references the Pull Request number at head, a commit SHA.
func PullRequestInput(number int, head string) Input {
	return Input{Kind: InputPullRequest, Number: number, Commit: head}
}

// ReviewInput references the submitted review with GitHub id.
func ReviewInput(id int64) Input { return Input{Kind: InputReview, ID: id} }

// CommentInput references the trigger command's comment with GitHub id,
// whose text after the command line the Turn takes.
func CommentInput(id int64) Input { return Input{Kind: InputComment, ID: id} }

// AnswerInput references the human answer comment with GitHub id.
func AnswerInput(id int64) Input { return Input{Kind: InputAnswer, ID: id} }

// EventInput references the triggering omnigrex_event named event, emitted
// by the activation of Stage source (provenance, Q18), with revision, a
// commit SHA, as its revision reference, or "" for an event without one
// (phase-two plan section 3.4, Q17).
func EventInput(event, source, revision string) Input {
	return Input{Kind: InputEvent, Event: event, Source: source, Commit: revision}
}

// HandoffInput references the Human Handoff record of Attempt number.
func HandoffInput(attempt int) Input { return Input{Kind: InputHandoff, Number: attempt} }

// Receipt is a target inbox's decision on one delivery that its webhook
// endpoint authenticated: Accepted is false when the inbox already held the
// delivery ID and stored nothing.
type Receipt struct {
	DeliveryID string
	Accepted   bool
}

// Target is a system under test. Webhooks is its real webhook endpoint,
// Workers its deterministic units of work in stepping order, Admissions its
// admitted Turns in order, Receipts its inbox decisions in arrival order,
// one per authenticated delivery, and Close releases it when the test ends.
// Receipts are no transcript effect: they tell an inbox deduplication apart
// from a delivery the coordinator absorbed.
// AdvanceClock is called after the scenario clock moved forward by d, so a
// target that keeps its own durable times, such as PostgreSQL lease and
// availability times, can shift them by d.
type Target interface {
	Webhooks() http.Handler
	Workers() []Worker
	Admissions() []Admission
	Receipts() []Receipt
	AdvanceClock(d time.Duration) error
	Close() error
}

// StoredTimeShifter is a Target whose AdvanceClock moves every stored time
// back instead of moving its platform's clock forward, so a stored time
// that it reads later reads earlier by the time the scenario advanced.
type StoredTimeShifter interface {
	ShiftsStoredTimes() bool
}

// Environment is what a target is built from.
type Environment struct {
	GitHub        *fakegithub.Server
	WebhookSecret []byte
	Clock         *Clock
	Agent         *scriptedagent.Agent
	Deployment    Deployment
}

// Deployment is the deployment configuration that a target gives the system
// under test, as the operator's environment gives it to cmd/omnigrex. Its
// zero value is the configuration that the targets default to.
type Deployment struct {
	// InfrastructureRetryLimit is how many times a Turn that failed for an
	// infrastructure cause is retried before the Human Handoff
	// (OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT); 0 retries nothing.
	InfrastructureRetryLimit int
	// AgentTurnConcurrencyLimit is how many Agent Turns run at once
	// (OMNIGREX_AGENT_TURN_CONCURRENCY_LIMIT). Unlike that setting it is one
	// by default, so a play runs its Turns one after another. A Turn runs
	// beside another one only when a hook of that one steps the others
	// (StepOthers).
	AgentTurnConcurrencyLimit int
	// UIAddress is the address of the Omnigrex UI, which the mirrored
	// entries and the Issue of a Work Item link to (OMNIGREX_UI_URL,
	// UI-Q43); without it they carry no link.
	UIAddress string
	// GitHubCollaborationOff turns the GitHub collaboration integration off
	// for every repository of the deployment (OMNIGREX_GITHUB_COLLABORATION=off,
	// UI-Q13); it is on by default (UI-Q49).
	GitHubCollaborationOff bool
}

// TurnConcurrencyLimit is the AgentTurnConcurrencyLimit, or its default. A
// target has as many workers that run Turns, as cmd/omnigrex has.
func (deployment Deployment) TurnConcurrencyLimit() int {
	return max(deployment.AgentTurnConcurrencyLimit, 1)
}

// TargetFactory builds a target in an environment.
type TargetFactory func(Environment) (Target, error)

// Config configures one Run: its target, the files of the initial
// default-branch commit, and the deployment configuration.
type Config struct {
	Target     TargetFactory
	Files      map[string]string
	Deployment Deployment
	// DefaultBranch is the repository's default branch, main when empty.
	DefaultBranch string
}

// Scenario is a portable scenario: initial repository files and the play.
type Scenario struct {
	Name  string
	Files map[string]string
	Play  func(*Run)
}

// Effects are everything a scenario may assert.
type Effects struct {
	GitHub     fakegithub.Projection
	Mutations  []fakegithub.Mutation
	Admissions []Admission
}

// Run is one scenario run on one target. Its methods fail the test on error.
type Run struct {
	t       testing.TB
	clock   *Clock
	github  *fakegithub.Server
	agent   *scriptedagent.Agent
	target  Target
	workers []Worker
	// added counts the repositories that AddRepository added.
	added int

	// busy marks the workers inside ProcessNext, so StepOthers never
	// re-enters one.
	mutex sync.Mutex
	busy  map[int]bool
}

// New starts a Run on the target of config and closes it when the test ends.
func New(t testing.TB, config Config) *Run {
	t.Helper()
	if config.Target == nil {
		t.Fatal("scenario: a Run needs a target")
	}
	clock := &Clock{now: start}
	defaultBranch := config.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	github, err := fakegithub.New(fakegithub.Config{
		Owner: Owner, Repository: Repository, RepositoryID: repositoryID, DefaultBranch: defaultBranch,
		Files: maps.Clone(config.Files), Apps: apps, WebhookSecret: webhookSecret, Now: clock.Now,
	})
	if err != nil {
		t.Fatalf("scenario: start fake GitHub: %v", err)
	}
	t.Cleanup(github.Close)
	agent := scriptedagent.New()
	target, err := config.Target(Environment{GitHub: github, WebhookSecret: webhookSecret, Clock: clock, Agent: agent, Deployment: config.Deployment})
	if err != nil {
		t.Fatalf("scenario: build target: %v", err)
	}
	t.Cleanup(func() {
		if err := target.Close(); err != nil {
			t.Errorf("scenario: close target: %v", err)
		}
	})
	github.SetWebhookReceiver(target.Webhooks())
	return &Run{
		t: t, clock: clock, github: github, agent: agent, target: target,
		workers: append([]Worker{github}, target.Workers()...), busy: map[int]bool{},
	}
}

// Play runs s on a new Run of target and steps to quiescence.
func Play(t testing.TB, s Scenario, target TargetFactory) *Run {
	t.Helper()
	run := New(t, Config{Target: target, Files: s.Files})
	s.Play(run)
	run.Step()
	return run
}

// GitHub is the Run's fake GitHub.
func (run *Run) GitHub() *fakegithub.Server { return run.github }

// AddRepository adds the repository Owner/name with files to the Apps'
// installations and returns its fake GitHub (fakegithub.AddRepository). The
// users added so far are its collaborators. The Run's own actions and
// Effects stay those of Owner/Repository, so a scenario acts on the added
// repository, and observes it, through the returned Server; Step delivers
// its webhooks too.
func (run *Run) AddRepository(name string, files map[string]string) *fakegithub.Server {
	run.t.Helper()
	run.added++
	added, err := run.github.AddRepository(name, repositoryID+int64(run.added), files)
	if err != nil {
		run.t.Fatalf("scenario: add repository: %v", err)
	}
	return added
}

// User adds a human collaborator.
func (run *Run) User(login string, permission fakegithub.Permission) fakegithub.User {
	return run.github.AddUser(login, permission)
}

// OpenIssue opens an Issue as user and returns its number.
func (run *Run) OpenIssue(user fakegithub.User, title, body string) int {
	run.t.Helper()
	number, err := run.github.CreateIssue(user, title, body)
	if err != nil {
		run.t.Fatalf("scenario: open Issue: %v", err)
	}
	return number
}

// AddLabel labels the Issue or Pull Request number as user.
func (run *Run) AddLabel(user fakegithub.User, number int, label string) {
	run.t.Helper()
	if err := run.github.AddLabel(user, number, label); err != nil {
		run.t.Fatalf("scenario: add label: %v", err)
	}
}

// RemoveLabel removes label from the Issue or Pull Request number as user.
func (run *Run) RemoveLabel(user fakegithub.User, number int, label string) {
	run.t.Helper()
	if err := run.github.RemoveLabel(user, number, label); err != nil {
		run.t.Fatalf("scenario: remove label: %v", err)
	}
}

// Assign assigns the Issue or Pull Request number to assignee as user.
func (run *Run) Assign(user, assignee fakegithub.User, number int) {
	run.t.Helper()
	if err := run.github.Assign(user, assignee, number); err != nil {
		run.t.Fatalf("scenario: assign: %v", err)
	}
}

// Comment comments on the Issue or Pull Request number as user.
func (run *Run) Comment(user fakegithub.User, number int, body string) {
	run.t.Helper()
	if err := run.github.Comment(user, number, body); err != nil {
		run.t.Fatalf("scenario: comment: %v", err)
	}
}

// EditIssueBody replaces the description of the Issue number as user.
func (run *Run) EditIssueBody(user fakegithub.User, number int, body string) {
	run.t.Helper()
	if err := run.github.EditIssueBody(user, number, body); err != nil {
		run.t.Fatalf("scenario: edit the Issue body: %v", err)
	}
}

// CommitDefaultBranch pushes a commit that writes files onto the default
// branch as user, such as a Workflow Definition change, and returns its SHA.
func (run *Run) CommitDefaultBranch(user fakegithub.User, files map[string]string) string {
	run.t.Helper()
	sha, err := run.github.CommitDefaultBranch(user, files)
	if err != nil {
		run.t.Fatalf("scenario: commit the default branch: %v", err)
	}
	return sha
}

// RemoveDefaultBranchFiles pushes a commit that removes the files at paths
// from the default branch as user, such as a Workflow Definition, and
// returns its SHA.
func (run *Run) RemoveDefaultBranchFiles(user fakegithub.User, paths ...string) string {
	run.t.Helper()
	sha, err := run.github.RemoveDefaultBranchFiles(user, paths...)
	if err != nil {
		run.t.Fatalf("scenario: remove files from the default branch: %v", err)
	}
	return sha
}

// PushBranch pushes a commit that writes files onto branch as user and
// returns its SHA.
func (run *Run) PushBranch(user fakegithub.User, branch string, files map[string]string) string {
	run.t.Helper()
	sha, err := run.github.PushBranch(user, branch, files)
	if err != nil {
		run.t.Fatalf("scenario: push %s: %v", branch, err)
	}
	return sha
}

// CloseIssue closes the Issue number as user.
func (run *Run) CloseIssue(user fakegithub.User, number int) {
	run.t.Helper()
	if err := run.github.CloseIssue(user, number); err != nil {
		run.t.Fatalf("scenario: close Issue: %v", err)
	}
}

// ReopenIssue reopens the Issue number as user.
func (run *Run) ReopenIssue(user fakegithub.User, number int) {
	run.t.Helper()
	if err := run.github.ReopenIssue(user, number); err != nil {
		run.t.Fatalf("scenario: reopen Issue: %v", err)
	}
}

// BotComment comments on the Issue or Pull Request number as the bot of the
// App slug, such as an App's answer that is no human's.
func (run *Run) BotComment(app string, number int, body string) {
	run.t.Helper()
	if err := run.github.BotComment(app, number, body); err != nil {
		run.t.Fatalf("scenario: bot comment: %v", err)
	}
}

// SubmitReview submits a review of Pull Request number's head as user.
func (run *Run) SubmitReview(user fakegithub.User, number int, event githubapi.ReviewEvent, body string) {
	run.t.Helper()
	if err := run.github.SubmitReview(user, number, event, body); err != nil {
		run.t.Fatalf("scenario: submit review: %v", err)
	}
}

// SubmitInlineReview submits a review of Pull Request number's head as user,
// with its inline comments.
func (run *Run) SubmitInlineReview(user fakegithub.User, number int, event githubapi.ReviewEvent, body string, comments ...fakegithub.ReviewComment) {
	run.t.Helper()
	if err := run.github.SubmitInlineReview(user, number, event, body, comments...); err != nil {
		run.t.Fatalf("scenario: submit inline review: %v", err)
	}
}

// SetCheckRun creates or updates the check run name of commit headSHA as the
// CI bot; conclusion is set exactly when status is completed.
func (run *Run) SetCheckRun(headSHA, name, status, conclusion string) {
	run.t.Helper()
	if err := run.github.SetCheckRun(headSHA, name, status, conclusion); err != nil {
		run.t.Fatalf("scenario: set check run: %v", err)
	}
}

// SetCheckSuite creates or updates the GitHub Actions check suite of the run
// of workflow on commit headSHA as the CI bot; conclusion is set exactly
// when status is completed.
func (run *Run) SetCheckSuite(headSHA, workflow, status, conclusion string) {
	run.t.Helper()
	if err := run.github.SetCheckSuite(headSHA, workflow, status, conclusion); err != nil {
		run.t.Fatalf("scenario: set check suite: %v", err)
	}
}

// Now is the scenario clock's current time.
func (run *Run) Now() time.Time { return run.clock.Now() }

// ShiftsStoredTimes reports whether the target advances its clock by moving
// every stored time back (StoredTimeShifter).
func (run *Run) ShiftsStoredTimes() bool {
	shifter, ok := run.target.(StoredTimeShifter)
	return ok && shifter.ShiftsStoredTimes()
}

// ClosePullRequest closes the open Pull Request number as user.
func (run *Run) ClosePullRequest(user fakegithub.User, number int) {
	run.t.Helper()
	if err := run.github.ClosePullRequest(user, number); err != nil {
		run.t.Fatalf("scenario: close Pull Request: %v", err)
	}
}

// ReopenPullRequest reopens the Pull Request number as user, which was
// closed without being merged.
func (run *Run) ReopenPullRequest(user fakegithub.User, number int) {
	run.t.Helper()
	if err := run.github.ReopenPullRequest(user, number); err != nil {
		run.t.Fatalf("scenario: reopen Pull Request: %v", err)
	}
}

// MergePullRequest merges the open Pull Request number as user.
func (run *Run) MergePullRequest(user fakegithub.User, number int) {
	run.t.Helper()
	if err := run.github.MergePullRequest(user, number); err != nil {
		run.t.Fatalf("scenario: merge Pull Request: %v", err)
	}
}

// RetargetPullRequest changes the base branch of the open Pull Request
// number to base as user.
func (run *Run) RetargetPullRequest(user fakegithub.User, number int, base string) {
	run.t.Helper()
	if err := run.github.RetargetPullRequest(user, number, base); err != nil {
		run.t.Fatalf("scenario: retarget Pull Request: %v", err)
	}
}

// RenameBranch renames the branch from to to as user.
func (run *Run) RenameBranch(user fakegithub.User, from, to string) {
	run.t.Helper()
	if err := run.github.RenameBranch(user, from, to); err != nil {
		run.t.Fatalf("scenario: rename branch: %v", err)
	}
}

// TestMergeSHA returns the test merge commit of the open Pull Request
// number.
func (run *Run) TestMergeSHA(number int) string {
	run.t.Helper()
	sha, err := run.github.TestMergeSHA(number)
	if err != nil {
		run.t.Fatalf("scenario: test merge: %v", err)
	}
	return sha
}

// SetCommitStatus reports a commit status of context on commit sha as the CI
// bot, with an optional link.
func (run *Run) SetCommitStatus(sha, context, state, targetURL string) {
	run.t.Helper()
	if err := run.github.SetCommitStatus(sha, context, state, targetURL); err != nil {
		run.t.Fatalf("scenario: set commit status: %v", err)
	}
}

// ProtectBranch protects branch with exactly the required status checks.
func (run *Run) ProtectBranch(branch string, required ...fakegithub.RequiredCheck) {
	run.t.Helper()
	if err := run.github.ProtectBranch(branch, required...); err != nil {
		run.t.Fatalf("scenario: protect branch: %v", err)
	}
}

// Script queues the intents of the next Turn of profile.
func (run *Run) Script(profile string, intents ...scriptedagent.Intent) {
	run.t.Helper()
	if err := run.agent.Queue(profile, intents); err != nil {
		run.t.Fatalf("scenario: script: %v", err)
	}
}

// AgentCalls returns every tool call the scripted agent issued.
func (run *Run) AgentCalls() []scriptedagent.Call { return run.agent.Calls() }

// AgentTurns returns every Turn the scripted agent was prompted for, with
// its Agent Profile and exact prompt, in order.
func (run *Run) AgentTurns() []scriptedagent.Turn { return run.agent.Turns() }

// RuntimeLaunches returns how many Runtime Process launches began
// (scriptedagent.Agent.Launches).
func (run *Run) RuntimeLaunches() int { return run.agent.Launches() }

// AgentCheckouts returns the revision that the workspace of every Turn of
// AgentTurns checked out, in the same order.
func (run *Run) AgentCheckouts() []string { return run.agent.Checkouts() }

// AgentRefreshes returns the default-branch commits that the scripted
// Turns' refresh_default_branch calls installed in their workspaces, in
// order, on a target that refreshes them (scriptedagent.Agent.Refreshes).
func (run *Run) AgentRefreshes() []string { return run.agent.Refreshes() }

// FailRuntimeStops makes the scripted runtime's exact-key Runtime Process
// stops, such as the platform's stale-runtime stop Jobs', fail while
// failing is true (scriptedagent.Agent.FailRuntimeStops).
func (run *Run) FailRuntimeStops(failing bool) { run.agent.FailRuntimeStops(failing) }

// OnNextLaunch runs action once, when the next Runtime Process launch begins
// (scriptedagent.Agent.OnNextLaunch).
func (run *Run) OnNextLaunch(action func()) { run.agent.OnNextLaunch(action) }

// RuntimeStopFailures returns how many exact-key stops FailRuntimeStops
// failed so far.
func (run *Run) RuntimeStopFailures() int { return run.agent.StopFailures() }

// AgentResults returns the text of the gateway's answer to every tool call
// of AgentCalls, in the same order.
func (run *Run) AgentResults() []string { return run.agent.Results() }

// Step runs rounds until one processes nothing. A round calls ProcessNext
// once on the fake GitHub webhook dispatcher and then once on every target
// worker in order, except that before a worker marked by RunsTurns it runs
// the dispatcher and every unmarked worker to quiescence, so a Turn starts
// only once nothing else is left to do.
func (run *Run) Step() {
	run.t.Helper()
	if err := run.rounds(run.t.Context()); err != nil {
		run.t.Fatal(err)
	}
}

// StepOthers runs Step's rounds over the dispatcher and every target worker
// that is not inside ProcessNext at the time, until a round processes
// nothing. It lets the target act while one of its workers is busy, such as
// from a scriptedagent.Hook while the execution worker runs the Turn, as a
// production coordinator acts concurrently with a Turn. A busy worker is
// skipped and never re-entered. StepOthers never fails the test: it returns
// an error, wrapping the worker's, when a worker fails, the scripted agent
// failed, or the target does not quiesce, so a hook may call it on any
// goroutine. Outside a Step it is Step returning its error.
func (run *Run) StepOthers(ctx context.Context) error { return run.rounds(ctx) }

func (run *Run) rounds(ctx context.Context) error {
	_, err := run.untilQuiescent(func() (bool, error) {
		processed := false
		for index, worker := range run.workers {
			if runsTurns(worker) {
				others, err := run.untilQuiescent(func() (bool, error) { return run.others(ctx) })
				if err != nil {
					return false, err
				}
				processed = processed || others
			}
			done, err := run.process(ctx, index)
			if err != nil {
				return false, err
			}
			processed = processed || done
		}
		return processed, nil
	})
	return err
}

// others calls ProcessNext once on the dispatcher and every unmarked worker
// that is not busy, and reports whether any processed an item.
func (run *Run) others(ctx context.Context) (bool, error) {
	processed := false
	for index, worker := range run.workers {
		if runsTurns(worker) {
			continue
		}
		done, err := run.process(ctx, index)
		if err != nil {
			return false, err
		}
		processed = processed || done
	}
	return processed, nil
}

// untilQuiescent repeats round until it processes nothing, reporting
// whether any repetition processed an item. It checks the scripted agent
// after every repetition and bounds them by maximumRounds.
func (run *Run) untilQuiescent(round func() (bool, error)) (bool, error) {
	progressed := false
	for range maximumRounds {
		processed, err := round()
		if err != nil {
			return false, err
		}
		if err := run.agent.Err(); err != nil {
			return false, fmt.Errorf("scenario: scripted agent: %w", err)
		}
		if !processed {
			return progressed, nil
		}
		progressed = true
	}
	return false, fmt.Errorf("scenario: the target did not quiesce within %d rounds", maximumRounds)
}

// process calls ProcessNext on worker index unless it is busy.
func (run *Run) process(ctx context.Context, index int) (bool, error) {
	if !run.enter(index) {
		return false, nil
	}
	done, err := run.workers[index].ProcessNext(ctx)
	run.leave(index)
	if err != nil {
		return false, fmt.Errorf("scenario: step worker %d: %w", index, err)
	}
	return done, nil
}

// enter marks worker index busy, unless it already is.
func (run *Run) enter(index int) bool {
	run.mutex.Lock()
	defer run.mutex.Unlock()
	if run.busy[index] {
		return false
	}
	run.busy[index] = true
	return true
}

func (run *Run) leave(index int) {
	run.mutex.Lock()
	defer run.mutex.Unlock()
	delete(run.busy, index)
}

// ClockRuns lets every reading of the scenario clock find a later time, as those
// of a real clock do, so that a play sees what reads the time twice.
func (run *Run) ClockRuns() {
	run.clock.mutex.Lock()
	defer run.clock.mutex.Unlock()
	run.clock.tick = time.Millisecond
}

// AdvanceClock moves the scenario clock forward by d.
func (run *Run) AdvanceClock(d time.Duration) {
	run.t.Helper()
	if d < 0 {
		run.t.Fatalf("scenario: cannot move the clock back by %s", -d)
	}
	run.clock.Advance(d)
	if err := run.target.AdvanceClock(d); err != nil {
		run.t.Fatalf("scenario: advance the target clock by %s: %v", d, err)
	}
}

// Deliver posts delivery, signed with the webhook secret, to the target and
// returns the HTTP status of its webhook endpoint.
func (run *Run) Deliver(delivery fakegithub.Delivery) int {
	run.t.Helper()
	return run.DeliverWithSignature(delivery, run.github.Sign(delivery.Payload))
}

// DeliverWithSignature posts delivery with the given X-Hub-Signature-256
// value, omitted when empty, and returns the HTTP status.
func (run *Run) DeliverWithSignature(delivery fakegithub.Delivery, signature string) int {
	run.t.Helper()
	status, err := run.github.Send(delivery, signature)
	if err != nil {
		run.t.Fatalf("scenario: deliver %s: %v", delivery.ID, err)
	}
	return status
}

// Redeliver posts the fake's delivery id again, unchanged, and returns the
// HTTP status.
func (run *Run) Redeliver(id string) int {
	run.t.Helper()
	deliveries := run.github.Deliveries()
	index := slices.IndexFunc(deliveries, func(delivery fakegithub.Delivery) bool { return delivery.ID == id })
	if index < 0 {
		run.t.Fatalf("scenario: no delivery %s to redeliver", id)
	}
	return run.Deliver(deliveries[index])
}

// Effects returns the observable effects of the Run so far.
func (run *Run) Effects() Effects {
	return Effects{GitHub: run.github.Projection(), Mutations: run.github.Mutations(), Admissions: run.target.Admissions()}
}

// Receipts returns the target inbox's decisions on every authenticated
// delivery so far, in arrival order.
func (run *Run) Receipts() []Receipt { return run.target.Receipts() }

// Transcript is the canonical serialization of Effects.
func (run *Run) Transcript() []byte { return transcript(run.Effects()) }
