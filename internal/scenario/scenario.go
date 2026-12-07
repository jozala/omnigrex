// Package scenario is the phase-two scenario driver: a target-neutral DSL
// that plays scenarios against a target and observes only their effects. It
// is test support and never imported by production code.
//
// A Run owns a fake GitHub (package fakegithub) for one repository with the
// DeveloperApp and ReviewerApp installed, a deterministic Clock, and a
// scripted agent (package scriptedagent), and builds its Target from them.
// Human actions mutate the fake, which emits signed webhook deliveries.
// Step delivers them through the target's real webhook endpoint and runs the
// target's workers to quiescence without sleeping. Scenarios assert only
// Effects: the semantic projection of the fake, its ordered mutation log, and
// the Turn admissions of the target, serialized canonically by Transcript.
// An admission's inputs are digested by the driver over their symbolized,
// canonical references, never by the target.
package scenario

import (
	"context"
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
)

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
	apps          = []fakegithub.App{
		{Slug: DeveloperApp, ID: 101, InstallationID: 501},
		{Slug: ReviewerApp, ID: 102, InstallationID: 502},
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

// Clock is the scenario clock. It moves only when the driver advances it.
type Clock struct {
	mutex sync.Mutex
	now   time.Time
}

// Now returns the current scenario instant.
func (clock *Clock) Now() time.Time {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	return clock.now
}

// Advance moves the clock forward by d.
func (clock *Clock) Advance(d time.Duration) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = clock.now.Add(d)
}

// Admission describes one Turn a target admitted: its Agent Profile, Role,
// Stage, and references to its inputs. The driver, not the target, digests
// the inputs (see Transcript), so coordinators whose Turns name the same
// inputs produce equal digests.
type Admission struct {
	Profile, Role, Stage string
	Inputs               []Input
}

// InputKind is the kind of one Turn input reference.
type InputKind string

const (
	InputIssue       InputKind = "issue"
	InputPullRequest InputKind = "pull_request"
	InputReview      InputKind = "review"
	InputAnswer      InputKind = "answer"
)

// Input references one input of an admitted Turn: an Issue or Pull Request
// by number, a Pull Request at its head commit, or a review or human answer
// by its GitHub id. Build it with IssueInput, PullRequestInput, ReviewInput,
// or AnswerInput.
type Input struct {
	Kind   InputKind
	Number int
	Commit string
	ID     int64
}

// IssueInput references the Issue number.
func IssueInput(number int) Input { return Input{Kind: InputIssue, Number: number} }

// PullRequestInput references the Pull Request number at head, a commit SHA.
func PullRequestInput(number int, head string) Input {
	return Input{Kind: InputPullRequest, Number: number, Commit: head}
}

// ReviewInput references the submitted review with GitHub id.
func ReviewInput(id int64) Input { return Input{Kind: InputReview, ID: id} }

// AnswerInput references the human answer comment with GitHub id.
func AnswerInput(id int64) Input { return Input{Kind: InputAnswer, ID: id} }

// Target is a system under test. Webhooks is its real webhook endpoint,
// Workers its deterministic units of work in stepping order, Admissions its
// admitted Turns in order, and Close releases it when the test ends.
// AdvanceClock is called after the scenario clock moved forward by d, so a
// target that keeps its own durable times, such as PostgreSQL lease and
// availability times, can shift them by d.
type Target interface {
	Webhooks() http.Handler
	Workers() []Worker
	Admissions() []Admission
	AdvanceClock(d time.Duration) error
	Close() error
}

// Environment is what a target is built from.
type Environment struct {
	GitHub        *fakegithub.Server
	WebhookSecret []byte
	Clock         *Clock
	Agent         *scriptedagent.Agent
}

// TargetFactory builds a target in an environment.
type TargetFactory func(Environment) (Target, error)

// Config configures one Run: its target and the files of the initial
// default-branch commit.
type Config struct {
	Target TargetFactory
	Files  map[string]string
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
}

// New starts a Run on the target of config and closes it when the test ends.
func New(t testing.TB, config Config) *Run {
	t.Helper()
	if config.Target == nil {
		t.Fatal("scenario: a Run needs a target")
	}
	clock := &Clock{now: start}
	github, err := fakegithub.New(fakegithub.Config{
		Owner: Owner, Repository: Repository, RepositoryID: repositoryID, DefaultBranch: "main",
		Files: maps.Clone(config.Files), Apps: apps, WebhookSecret: webhookSecret, Now: clock.Now,
	})
	if err != nil {
		t.Fatalf("scenario: start fake GitHub: %v", err)
	}
	t.Cleanup(github.Close)
	agent := scriptedagent.New()
	target, err := config.Target(Environment{GitHub: github, WebhookSecret: webhookSecret, Clock: clock, Agent: agent})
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
		workers: append([]Worker{github}, target.Workers()...),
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

// Comment comments on the Issue or Pull Request number as user.
func (run *Run) Comment(user fakegithub.User, number int, body string) {
	run.t.Helper()
	if err := run.github.Comment(user, number, body); err != nil {
		run.t.Fatalf("scenario: comment: %v", err)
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

// SetCheckRun creates or updates the check run name of commit headSHA as the
// CI bot; conclusion is set exactly when status is completed.
func (run *Run) SetCheckRun(headSHA, name, status, conclusion string) {
	run.t.Helper()
	if err := run.github.SetCheckRun(headSHA, name, status, conclusion); err != nil {
		run.t.Fatalf("scenario: set check run: %v", err)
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

// Step runs rounds until one processes nothing. A round calls ProcessNext
// once on the fake GitHub webhook dispatcher and then once on every target
// worker in order.
func (run *Run) Step() {
	run.t.Helper()
	for range maximumRounds {
		processed := false
		for index, worker := range run.workers {
			done, err := worker.ProcessNext(run.t.Context())
			if err != nil {
				run.t.Fatalf("scenario: step worker %d: %v", index, err)
			}
			processed = processed || done
		}
		if err := run.agent.Err(); err != nil {
			run.t.Fatalf("scenario: scripted agent: %v", err)
		}
		if !processed {
			return
		}
	}
	run.t.Fatalf("scenario: the target did not quiesce within %d rounds", maximumRounds)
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

// Transcript is the canonical serialization of Effects.
func (run *Run) Transcript() []byte { return transcript(run.Effects()) }
