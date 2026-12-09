//go:build integration

package store_test

// Phase-two plan section 6.6 (Pi gates between F1b and V1) and decision 1 of
// the F1b brief: the Pi workflow and recovery gates (Docker and Microsandbox)
// drive the real execution platform, the production Pi adapter and backend,
// the real MCP gateway with the GitHub and clarification capability groups,
// and PostgreSQL on the clean schema, through a test-only coordinator whose
// owner is not a Workflow. Every platform assertion of the legacy gates
// stays: Session continuity, the recovery matrix, retained state, mutation
// reconciliation, and slow bootstrap. Legacy business assertions (Workflow
// states, admission, settlement, corroboration, Human Handoff jobs) are
// covered by the F0b goldens; testdata/pi-gate-assertion-map.md maps every
// removed assertion to where it now lives. V1 rewires these gates to the
// configurable coordinator.
//
// Assumed test-coordinator API, written before it exists. The package is
// test support (listed in scripts/deadcode.sh, never imported by production
// code):
//
//	package testcoordinator // github.com/jozala/omnigrex/internal/store/testcoordinator
//
//	const OwnerKind = "test"
//	const Route turnexecution.ResultRoute = "TEST_COORDINATOR" // registered by the gate in store.Config.ResultRoutes
//
//	type Config struct {
//		Store            *store.Store
//		Owner            store.Owner          // zero: provision a new owner of kind OwnerKind; set: reattach after a restart
//		Repository       Repository
//		Runtime          profile.Profile      // the Participants' immutable Runtime Profile binding
//		Profiles         *agentprofile.Loader // Agent Profiles and the repository Turn configuration at Repository.DefaultRevision
//		Credentials      map[role.ID]string   // repository credential of each Role
//		GitHub           mcpgithub.GitHubAPI
//		Workspaces       *workspace.Lifecycle // publisher, snapshots, and publication reconciliation of the GitHub group
//		Installer        execution.SnapshotInstaller
//		EndpointURL      string               // MCP endpoint advertised in registrations
//		LifecycleContext context.Context
//		Now              func() time.Time     // MCP authority clock
//	}
//	type Repository struct {
//		ID                                         int64
//		Owner, Name, URL                           string
//		DefaultBranch, DefaultRevision             string
//		IssueID, IssueNumber                       int64
//	}
//	func New(Config) (*Coordinator, error)
//	func (*Coordinator) Owner() store.Owner
//	// AddOwner provisions another owner for repository, served by the same
//	// gateway, Bind, Recovery, and Route; the returned Coordinator shares
//	// them, and Tokens of either lists every registration in issue order.
//	func (*Coordinator) AddOwner(context.Context, Repository) (*Coordinator, error)
//	// Gateway is the real mcp.Gateway the coordinator composes from the
//	// GitHub group (mcpgithub.Provider.Capabilities) and the clarification
//	// group (clarification.Capabilities) with owner-keyed ports: the
//	// owner's Change Proposal (recorded from its succeeded open_pr), review
//	// handoffs, and owner-keyed collaboration persistence.
//	func (*Coordinator) Gateway() *mcp.Gateway
//	// Participant returns the one Participant of (owner, Agent Profile),
//	// provisioning it and its Agent Session on first use (Q22).
//	func (*Coordinator) Participant(ctx context.Context, profile string) (Participant, error)
//	type Participant struct{ ID, SessionID, Profile string; Role role.ID }
//	func (*Coordinator) Submit(context.Context, Turn) (turnexecution.TurnAcceptance, error)
//	type Turn struct {
//		Participant      Participant
//		Purpose          string            // rendered as triggering_event.turn_purpose
//		StepBudget       *stepbudget.Limit // nil: unbounded
//		DiscardWorkspace bool
//	}
//	// Bind implements store.TurnApplications: Describe, Prerequisites
//	// (repository URL, the Role's credential, default branch and revision,
//	// and the Issue branch), Launch (Checkout, RegisterCapabilities with the
//	// Role Policy grant on Gateway, RepositoryCredential, Materialize from
//	// the Agent Profile and Turn configuration), CurrentSession, and Refresh.
//	// The rendered prompt is the JSON envelope that
//	// agent/pi/qualification/turn.mjs reads: schema_version 2,
//	// agent_turn_id, agent_session_id, agent_participant_id,
//	// triggering_event{role, turn_purpose}, issue_number, current_head_sha,
//	// pull_request_context{status}, pull_request_number (absent without a
//	// Change Proposal), and the owner's bounded collaboration projection
//	// (human_input, clarification_history, collaboration_projection).
//	func (*Coordinator) Bind(store.TurnExecution) (turnexecution.TurnApplication, error)
//	// Recovery implements store.MutationRecoveries: the credential-free
//	// recovery scope of one fenced execution of the owner, with the grant
//	// mcpgithub.RecoveryGrant supplies for the Participant's Role.
//	func (*Coordinator) Recovery(context.Context, store.RecoveredExecution, mcp.MutationReservation) (mcp.MutationRecovery, error)
//	// Deliver claims, records, and acknowledges the next published result
//	// on Route; false when none is pending.
//	func (*Coordinator) Deliver(context.Context) (turnexecution.PublishedResult, bool, error)
//	func (*Coordinator) Collaboration(context.Context) (collaboration.State, error)
//	// UpdateCollaboration rewrites the owner's collaboration state; fixture
//	// seeding of already-delivered history only.
//	func (*Coordinator) UpdateCollaboration(context.Context, func(*collaboration.State)) error
//	// Answer admits one authorized human answer into the owner's
//	// collaboration and returns its response identity.
//	func (*Coordinator) Answer(ctx context.Context, target, body string) (string, error)
//	func (*Coordinator) Tokens() []string // bearer tokens of every MCP registration issued
//	func (*Coordinator) RevokeAll()
//	// ExpireExecution expires every lease of the execution's authority
//	// chain in PostgreSQL, as a lost process would leave it.
//	func ExpireExecution(context.Context, *pgxpool.Pool, execution.Key) error
//
// and on *store.Store, beside the bindings named in
// turn_platform_conformance_integration_test.go:
//
//	type RecoveredExecution struct { Owner Owner; Key execution.Key; Request turnexecution.TurnRequest }
//	type MutationRecoveries interface {
//		Recovery(context.Context, RecoveredExecution, mcp.MutationReservation) (mcp.MutationRecovery, error)
//	}
//	func (*Store) MutationReconciliationJobs(MutationRecoveries) turnexecution.MutationReconciliationJobs
//	// ExecutionLedger is the fenced ledger of one exact execution; it
//	// classifies a superseded or recovered execution as execution.ErrAuthorityLost.
//	func (*Store) ExecutionLedger(execution.Key) execution.Ledger
//	func (*Store) GetAgentSession(ctx context.Context, id string) (store.AgentSession, error) // ID, RuntimeSessionID
//	func (*Store) GetAgentParticipant(ctx context.Context, id string) (store.AgentParticipant, error) // RuntimeImageDigest, RuntimeProfileContentSHA256
//
// with the existing ExecutionRecovery (RecoverNextExpired), StopJobs, BindExecutionBackend,
// WithStateRecovery, LoadCapture, and Runtime Profile compatibility bindings.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/composition"
	"github.com/jozala/omnigrex/internal/runtime/docker"
	"github.com/jozala/omnigrex/internal/runtime/environment"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/pi"
	"github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/store/testcoordinator"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workspace"
)

const (
	piGateIssueID     = 98123
	piGateIssueNumber = 123
	piGateRepository  = 9123
	piGateProviderKey = "workflow-only-provider-key"
)

func TestPiControlledWorkflow(t *testing.T) {
	t.Run("no-pr-target", func(t *testing.T) {
		f := newPiWorkflowFixture(t, "no-pr-target")
		developer := f.submit(t, "developer", "INITIAL_DEVELOPMENT")
		f.runTurn(t)
		f.requireCompleted(t, developer)
		if f.github.openCalls != 1 {
			t.Fatalf("opened %d PRs", f.github.openCalls)
		}
		f.requireSecretFreeHistory(t, developer.participant)
		var absent, reads int
		if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FILTER (WHERE state='SUCCEEDED' AND result->>'status'='no_pr_target'),count(*) FILTER (WHERE state='SUCCEEDED' AND kind='READ') FROM tool_invocations WHERE agent_turn_id=$1`, developer.turnID).Scan(&absent, &reads); err != nil || absent != 3 || reads != 6 {
			t.Fatalf("scoped reads: absent=%d reads=%d err=%v; want 3 explicit absences before open_pr and 3 successful reads after", absent, reads, err)
		}
		f.requireStageCompleted(t, developer)
	})

	// V6 (plan section 6.6): the configurable coordinator drives the
	// clarification paths (pi_gate_clarification_integration_test.go).
	for _, largeHistory := range []bool{false, true} {
		name := "clarification"
		if largeHistory {
			name = "clarification-large-history"
		}
		t.Run(name, func(t *testing.T) {
			newPiWorkflowFixture(t, "clarification").testClarification(t, largeHistory)
		})
	}

	// V7 (plan section 6.6): the configurable coordinator drives every Turn
	// of the refresh gate on piGateRefreshDefinition. The long-idle source
	// Developer Turn ends its Stage with the done outcome, which needs no
	// Change Proposal and emits the event of the refresh Stage; that second
	// Developer Turn is a new activation in the same retained Participant
	// and Session, publishes, and declares published, which activates the
	// review Stage, whose approved outcome completes the Attempt.
	t.Run("default-branch-refresh", func(t *testing.T) {
		f := newPiWorkflowFixture(t, "long-idle")
		f.github.workflow = piGateRefreshWorkflow
		source := f.submit(t, "developer", "INITIAL_DEVELOPMENT")
		f.runTurn(t)
		f.requireCompleted(t, source)
		f.requireStageOutcome(t, source, "studied", false)
		retained := f.session(t, source.participant)
		f.fault.mode = "default-branch-refresh"
		f.github.advanceDefault = true
		for _, agentProfile := range []string{"developer", "reviewer"} {
			turn := f.requestedTurn(t, agentProfile)
			if agentProfile == "developer" {
				if turn.participant != source.participant {
					t.Fatal("refresh replaced retained Participant")
				}
				if current := f.session(t, turn.participant); current.ID != retained.ID || current.RuntimeSessionID != retained.RuntimeSessionID {
					t.Fatal("refresh replaced retained Session")
				}
				f.requireNewActivation(t, source, turn, "refresh")
			}
			f.runTurn(t)
			f.requireCompleted(t, turn)
			if agentProfile == "developer" {
				f.requireStageOutcome(t, turn, "published", false)
			} else {
				f.requireStageOutcome(t, turn, "approved", true)
			}
			var count int
			if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='refresh_default_branch' AND state='SUCCEEDED' AND result->>'status'='current'`, turn.turnID).Scan(&count); err != nil || count < 1 {
				t.Fatalf("refresh not reached through Pi MCP discovery: %d %v", count, err)
			}
		}
		for _, agentProfile := range []string{"developer", "reviewer"} {
			participant := f.participant(t, agentProfile)
			session := f.session(t, participant)
			if session.RuntimeSessionID != session.ID {
				t.Fatal("Session binding changed")
			}
			durable, err := f.database.GetAgentParticipant(f.ctx, participant.ID)
			if err != nil || durable.RuntimeImageDigest != f.runtime.Binding().Image {
				t.Fatal("snapshot capability rebound Runtime Profile", err)
			}
			f.requireSecretFreeHistory(t, participant)
		}
		if f.github.base == f.head {
			t.Fatal("default branch did not advance after preparation")
		}
		t.Log("PASS: on the configurable coordinator, the long-idle Developer Stage declared done and chained a new refresh activation in the same retained Participant and Session; it acquired the advanced default branch before its PR and after publication and merged it, and the review Stage verified the acquired ancestry read-only and declared approved")
	})

	// Phase-two V2 (plan 6.6): the main Reviewer path runs on the
	// configurable coordinator. The Issue is bound to the development and
	// review chain: the Developer's published outcome emits
	// proposal.published, which activates the review Stage in the
	// Reviewer's own Participant and Session, and the Reviewer's native
	// approval of the published head, declared as approved through
	// complete_stage, completes the Attempt.
	//
	// Phase-two V4 (carry-over 5): the chain runs behind the CI gate. While
	// the build is pending, the github_checks Stage ci polls without
	// admitting the Reviewer or allocating runtime work; once the build
	// passes, ci's passed outcome starts review, whose prompt carries the
	// CI result (turn.mjs checks the ci.passed event input).
	f := newPiWorkflowFixture(t, "")
	f.github.workflow = piGateCIWorkflow
	f.github.setCI("pending")
	reviewerCIReads := 0
	for _, agentProfile := range []string{"developer", "reviewer"} {
		turn := f.submit(t, agentProfile, "INITIAL_DEVELOPMENT")
		ciReads := f.github.ciReads
		f.runTurn(t)
		f.requireCompleted(t, turn)
		if agentProfile == "developer" {
			f.requireStageOutcome(t, turn, "published", false)
			for range 3 {
				f.pollCI(t)
				f.requireCIWaitAdmitsNothing(t, 1)
			}
			f.github.setCI("success")
			f.pollCI(t)
		}
		if agentProfile == "reviewer" {
			if head := f.requireStageOutcome(t, turn, "approved", true); head == "" || head != f.github.review.CommitID {
				t.Fatalf("the approved declaration verified head %q, want the native review's commit %q", head, f.github.review.CommitID)
			}
		}
		if agentProfile == "reviewer" {
			reviewerCIReads = f.github.ciReads - ciReads
		}
		toolRoot := filepath.Join(f.settings.MiseRoot, "assignment-"+turn.participant.ID, "tool-data")
		if _, err := os.Lstat(filepath.Join(toolRoot, "turn", turn.turnID)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Turn scratch was not cleaned: %v", err)
		}
		for _, name := range []string{"go-build-cache", "go-modules"} {
			info, err := os.Stat(filepath.Join(toolRoot, "assignment", name))
			if err != nil || !info.IsDir() {
				t.Fatalf("assignment cache lost: %s %v", name, err)
			}
		}
	}
	for _, agentProfile := range []string{"developer", "reviewer"} {
		participant := f.participant(t, agentProfile)
		durable := f.session(t, participant)
		if durable.RuntimeSessionID != durable.ID {
			t.Fatalf("durable Pi binding: %+v", durable)
		}
		bytes := f.history(t, participant)
		longMessages := 0
		for _, line := range strings.Split(strings.TrimSpace(string(bytes)), "\n") {
			if len(line) > 1<<20 {
				t.Fatal("fixture exceeded durable Session entry bound")
			}
			if strings.Contains(line, strings.Repeat("LONG_WORKFLOW_BODY", 32000)) {
				longMessages++
			}
		}
		if longMessages != 6 || len(bytes) < 2<<20 {
			t.Fatalf("complete long transcript was not retained: messages=%d bytes=%d", longMessages, len(bytes))
		}
		f.requireSecretFreeHistory(t, participant)
		if participant.Role == role.Reviewer {
			paths, _ := f.workspaces.Paths(participant.ID)
			if _, err := os.Lstat(paths.Workspace); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("Reviewer workspace was not discarded")
			}
		}
	}
	if reviewerCIReads != 1 {
		t.Fatalf("Reviewer CI read was not exercised exactly once: %d", reviewerCIReads)
	}
	if f.github.openCalls != 1 || f.github.reviewCalls != 1 || f.github.review.ID == 0 || f.github.review.State != "APPROVED" {
		t.Fatalf("publication/review counts: opened=%d submitted=%d %+v", f.github.openCalls, f.github.reviewCalls, f.github.review)
	}
	t.Log("PASS: production Pi launch, fenced MCP publication, native Reviewer review, retained long Sessions")
	// Phase-two V4 (carry-over 5): the legacy W ci-repair gate on the
	// configurable coordinator. The failed build ends ci with failed, which
	// starts ci_fix in the Developer's own Participant and Session, without
	// a Reviewer or another Turn; real Pi gets the failing check as the
	// ci.failed event input (turn.mjs checks it), repairs, and publishes to
	// the same Change Proposal; ci passes on the repaired head and review
	// completes the Attempt.
	t.Run("ci-repair", func(t *testing.T) {
		r := newPiWorkflowFixture(t, "")
		r.github.workflow = piGateCIWorkflow
		r.github.setCI("failure")
		developer := r.submit(t, "developer", "INITIAL_DEVELOPMENT")
		r.runTurn(t)
		r.requireCompleted(t, developer)
		r.requireStageOutcome(t, developer, "published", false)
		r.pollCI(t)
		turns := r.coordinatorTurnsInOrder(t)
		if len(turns) != 2 || turns[1].participant.Role != role.Developer {
			t.Fatalf("Turn requests after the failed build = %+v, want the Developer's CI repair after its development Turn", turns)
		}
		repair := turns[1]
		if repair.participant != developer.participant {
			t.Fatalf("CI repair Participant %+v, want the Developer's Participant and Session %+v", repair.participant, developer.participant)
		}
		item, err := r.database.CoordinatorRepositories().WorkItems.Get(r.ctx, repair.workItem)
		if err != nil {
			t.Fatal(err)
		}
		if _, found := item.Participant("reviewer"); found {
			t.Fatalf("Participants = %+v after the failed build, want no Reviewer", item.Participants)
		}
		// The fake reports one build state for every head, and ci reads the
		// repaired head as soon as the repair's published outcome activates
		// it: the repaired head's build is pending until it passes below.
		r.github.setCI("pending")
		r.runTurn(t)
		r.requireCompleted(t, repair)
		r.requireStageOutcome(t, repair, "published", false)
		if next, err := r.worker.ProcessNext(r.ctx); err != nil || next {
			t.Fatalf("the execution worker ran work before CI read the repaired head: %t %v", next, err)
		}
		r.github.setCI("success")
		r.pollCI(t)
		turns = r.coordinatorTurnsInOrder(t)
		if len(turns) != 3 || turns[2].participant.Role != role.Reviewer {
			t.Fatalf("Turn requests after the repaired build passed = %+v, want the Reviewer's last", turns)
		}
		reviewer := turns[2]
		r.runTurn(t)
		r.requireCompleted(t, reviewer)
		if head := r.requireStageOutcome(t, reviewer, "approved", true); head == "" || head != r.github.review.CommitID {
			t.Fatalf("the approved declaration verified head %q, want the native review's commit %q", head, r.github.review.CommitID)
		}
		if r.github.openCalls != 1 || r.github.reviewCalls != 1 {
			t.Fatalf("publication/review counts: opened=%d submitted=%d, want the repair published to the one Change Proposal", r.github.openCalls, r.github.reviewCalls)
		}
		t.Log("PASS: failed CI repaired in the Developer's Session with the failing check as input, then reviewed to COMPLETED")
	})
	// These subtests are deliberately part of the existing both-backend CI
	// selection, not a new test name omitted by qualification regex filters.
	for _, value := range []string{"1", "3", "5"} {
		t.Run("step-budget-"+value, func(t *testing.T) {
			bounded := newPiWorkflowFixture(t, "")
			limit, err := stepbudget.Parse(value)
			if err != nil {
				t.Fatal(err)
			}
			turn := bounded.submitTurn(t, "developer", "INITIAL_DEVELOPMENT", &limit)
			bounded.runTurn(t)
			result := bounded.requireCompleted(t, turn)
			budget := result.Technical.PromptResponse.StepBudget
			if budget == nil || budget.Used != uint64(limit.Steps()) || !budget.Summary || !budget.Stopped || !budget.Complete {
				t.Fatalf("budget evidence %+v", budget)
			}
			if next, err := bounded.worker.ProcessNext(bounded.ctx); err != nil || next {
				t.Fatalf("platform launched an unrequested Turn after the bounded one: %t %v", next, err)
			}
			// Phase-two V3 (carry-over 2): limits 1 and 3 stop the Developer
			// before it declares, which moves the Work Item to Human Handoff
			// with no retry; limit 5 leaves it the steps to declare
			// published, which completes the walking skeleton's Attempt.
			if value == "5" {
				bounded.requireStageCompleted(t, turn)
			} else {
				bounded.requireStageHandoff(t, turn, repository.HandoffStepBudgetExhausted)
			}
		})
	}
}

// Both backends run the real environment bootstrap from the working checkout.
// mise's postinstall hook spends longer than the ordinary 30s RPC deadline
// before Node is started, then the production Pi adapter admits a full Turn.
func TestPiSlowRepositoryBootstrap(t *testing.T) {
	f := newPiWorkflowFixture(t, "slow-bootstrap")
	turn := f.submit(t, "developer", "INITIAL_DEVELOPMENT")
	started := time.Now()
	f.runTurn(t)
	if time.Since(started) < 30*time.Second {
		t.Fatal("repository installation did not exceed ordinary RPC budget")
	}
	f.requireCompleted(t, turn)
	if _, err := os.Stat(filepath.Join(f.settings.MiseRoot, "assignment-"+turn.participant.ID, "tool-data", "assignment", "slow-bootstrap-complete")); err != nil {
		t.Fatalf("repository install hook did not finish: %v", err)
	}
	if f.github.openCalls != 1 {
		t.Fatalf("controlled prompt did not publish a Change Proposal: %d", f.github.openCalls)
	}
	f.requireStageCompleted(t, turn)
}

// piWorkflowFixture is one owner of the test coordinator and the
// configurable coordinator on the real platform: PostgreSQL on the clean
// schema, the selected backend, the production Pi adapter, workspaces, and
// the real gateway. In a coordinated mode the configurable coordinator
// drives the Developer (pi_gate_coordinator_integration_test.go).
type piWorkflowFixture struct {
	ctx                   context.Context
	database              *store.Store
	databaseURL, password string
	settings              config.Config
	runtime               profile.Profile
	backend               *composition.Backend
	fault                 *piWorkflowFault
	launcher              *turnexecution.Launcher
	coordinator           *testcoordinator.Coordinator
	worker                *turnexecution.ExecutionWorker
	workspaces            *workspace.Lifecycle
	github                *workflowQualificationGitHub
	repository            testcoordinator.Repository
	head, git, root       string

	// coordinated is set in the modes whose Developer the configurable
	// coordinator drives; developer is the Developer Turn it bound.
	coordinated  bool
	configurable *coordinator.Coordinator
	// checksClock is how far the configurable coordinator's clock runs
	// ahead of the fault clock: pollCI moves it past each checks poll
	// without moving the clock of the MCP gateway, which must stay within
	// the database-timed Turn lease it registers capabilities for.
	checksClock atomic.Int64
	webhooks    http.Handler
	processor   *webhook.Processor
	results     *observedResults
	developer   *piGateTurn
	// reviewer is the Reviewer Turn that the configurable coordinator
	// requested when the development Stage's published outcome activated
	// the review Stage (V2), in the main loop.
	reviewer *piGateTurn
	bearers  observedBearers
	// taken are the further Turns of the configurable coordinator that the
	// gate took (V6: the continuations of waiting activations), and
	// answers counts the maintainer's answers it posted.
	taken   []string
	answers int
}

// requireClarificationRejectionRound checks the rejection round that the
// clarification mode of agent/pi/qualification/turn.mjs adds in each
// Session (ported from the deleted pi_planning_integration_test.go). Through
// the real Pi bridge:
//
//   - A request with more questions than a round admits is rejected by the
//     Store's authoritative admission, not by Pi's schema validation, and
//     its identical replay returns the same recorded rejection
//     (question_limit_exceeded, one admission rejection).
//   - A request that rewords a stable question identity is a durable request
//     rejection, replayed deterministically, and publishes no round
//     (question_identity_content_changed, one request rejection, two rounds).
//   - A resolution citing the first round's answer for the second round's
//     question is a durable resolution rejection, replayed deterministically
//     (response_not_valid_for_question, one resolution rejection), and the
//     rejected operation is the origin of no interpretation.
//   - The assessment of the second answer keeps its correction of the first
//     answer, and the first round's question is reinterpreted with the
//     correcting answer, leaving nothing unresolved.
func requireClarificationRejectionRound(t *testing.T, state collaboration.State, participant testcoordinator.Participant) {
	t.Helper()
	var admissions []collaboration.RequestAdmissionRejection
	for _, rejection := range state.RequestAdmissionRejections {
		if rejection.ParticipantID == participant.ID {
			admissions = append(admissions, rejection)
		}
	}
	if len(admissions) != 1 || admissions[0].Validation.Code != "question_limit_exceeded" || admissions[0].Validation.QuestionIndex != 0 {
		t.Fatalf("%s admission rejections = %+v, want one question_limit_exceeded from the Store's admission", participant.Role, admissions)
	}
	var requests []collaboration.RequestRejection
	for _, rejection := range state.RequestRejections {
		if rejection.ParticipantID == participant.ID {
			requests = append(requests, rejection)
		}
	}
	if len(requests) != 1 || requests[0].Validation.Code != "question_identity_content_changed" || requests[0].Validation.QuestionIndex != 1 {
		t.Fatalf("%s request rejections = %+v, want one durable question_identity_content_changed", participant.Role, requests)
	}
	var resolutions []collaboration.ResolutionRejection
	for _, rejection := range state.ResolutionRejections {
		if rejection.ParticipantID == participant.ID {
			resolutions = append(resolutions, rejection)
		}
	}
	if len(resolutions) != 1 || resolutions[0].Validation.Code != "response_not_valid_for_question" {
		t.Fatalf("%s resolution rejections = %+v, want one durable response_not_valid_for_question", participant.Role, resolutions)
	}
	var rounds []collaboration.Round
	for _, round := range state.Rounds {
		if round.ParticipantID == participant.ID {
			rounds = append(rounds, round)
		}
		for _, resolution := range round.Resolutions {
			if resolution.OriginOperationID == resolutions[0].OperationID {
				t.Fatalf("rejected resolution %s became the origin of interpretation %+v", resolutions[0].OperationID, resolution)
			}
		}
	}
	if len(rounds) != 2 || !rounds[0].Published || !rounds[1].Published {
		t.Fatalf("%s rounds = %+v, want exactly the two published rounds: a rejected request publishes none", participant.Role, rounds)
	}
	answer := func(round collaboration.Round) string {
		t.Helper()
		var ids []string
		for _, input := range state.Inputs {
			if input.ParticipantID == participant.ID && input.Kind == "answer" && input.RoundID == round.ID {
				ids = append(ids, input.ID)
			}
		}
		if len(ids) != 1 {
			t.Fatalf("%s answers to round %s = %v, want one", participant.Role, round.ID, ids)
		}
		return ids[0]
	}
	first, second := answer(rounds[0]), answer(rounds[1])
	corrections := 0
	for _, assessment := range state.Assessments {
		if assessment.InputID == second {
			if assessment.Disposition != "changed" || len(assessment.Corrects) != 1 || assessment.Corrects[0] != first {
				t.Fatalf("%s assessment of the second answer = %+v, want a change correcting %s", participant.Role, assessment, first)
			}
			corrections++
		}
	}
	if corrections != 1 {
		t.Fatalf("%s assessments of the second answer = %d, want one with its correction provenance", participant.Role, corrections)
	}
	var governing *collaboration.Resolution
	for i := range rounds[0].Resolutions {
		if resolution := &rounds[0].Resolutions[i]; resolution.QuestionID == rounds[0].Questions[0].ID {
			governing = resolution
		}
	}
	if governing == nil || len(governing.ResponseIDs) != 1 || governing.ResponseIDs[0] != second {
		t.Fatalf("%s first-round interpretation = %+v, want the explicit reinterpretation with the correcting answer %s", participant.Role, governing, second)
	}
	// Nothing is left unassessed: every input of the Participant is fully
	// delivered, and its latest stored assessment is not uncertain.
	for _, input := range state.Inputs {
		if input.ParticipantID != participant.ID {
			continue
		}
		var latest *collaboration.Assessment
		for i := range state.Assessments {
			if state.Assessments[i].InputID == input.ID {
				latest = &state.Assessments[i]
			}
		}
		if input.DeliveredTo == "" || input.DeliveryPending || latest == nil || latest.Disposition == "uncertain" {
			t.Fatalf("%s left input %s unassessed after the rejection round: input %+v, latest assessment %+v", participant.Role, input.ID, input, latest)
		}
	}
	// Nothing is left unresolved: every question of both rounds has a latest
	// stored resolution, and no input outside its citations supersedes a
	// cited answer, by amending its evidence or by an assessment that records
	// it correcting a cited answer, unless the resolution considered it.
	amended := func(id string) string {
		for _, input := range state.Inputs {
			if input.ID == id {
				return input.Amends
			}
		}
		return ""
	}
	// amends reports whether id is an amendment, directly or through other
	// amendments, of prior.
	amends := func(id, prior string) bool {
		for parent := amended(id); parent != ""; parent = amended(parent) {
			if parent == prior {
				return true
			}
		}
		return false
	}
	// lineage is the evidence id stands on: what it amends and what its
	// changed assessments correct, transitively.
	lineage := func(id string) map[string]bool {
		seen := map[string]bool{}
		var visit func(string)
		visit = func(id string) {
			if id == "" || seen[id] {
				return
			}
			seen[id] = true
			visit(amended(id))
			for _, assessment := range state.Assessments {
				if assessment.InputID == id && assessment.Disposition == "changed" {
					for _, prior := range assessment.Corrects {
						visit(prior)
					}
				}
			}
		}
		visit(id)
		return seen
	}
	supersedes := func(id, cited string) bool {
		if amended(id) != "" {
			own := lineage(id)
			for ancestor := range lineage(cited) {
				if own[ancestor] {
					return true
				}
			}
		}
		return slices.ContainsFunc(state.Assessments, func(assessment collaboration.Assessment) bool {
			return assessment.InputID == id && assessment.Disposition == "changed" && slices.Contains(assessment.Corrects, cited)
		})
	}
	for _, round := range rounds {
		for _, question := range round.Questions {
			var latest *collaboration.Resolution
			for i := range round.Resolutions {
				if round.Resolutions[i].QuestionID == question.ID {
					latest = &round.Resolutions[i]
				}
			}
			if latest == nil {
				t.Fatalf("%s left question %s of round %s unresolved after the rejection round", participant.Role, question.ID, round.ID)
			}
			if latest.Obsolete {
				continue
			}
			for _, input := range state.Inputs {
				if slices.Contains(latest.ResponseIDs, input.ID) || slices.Contains(latest.ConsideredResponseIDs, input.ID) ||
					slices.ContainsFunc(latest.ResponseIDs, func(cited string) bool { return amends(cited, input.ID) }) {
					continue
				}
				if slices.ContainsFunc(latest.ResponseIDs, func(cited string) bool { return supersedes(input.ID, cited) }) {
					t.Fatalf("%s interpretation %+v of question %s ignores %s, which supersedes a cited answer, after the rejection round", participant.Role, latest, question.ID, input.ID)
				}
			}
		}
	}
}

// piGateTurn is one submitted Turn, its Participant, and the result route
// of its coordinator. workItem is the Work Item of a configurable
// coordinator's Turn, whose owner (coordinator.OwnerKind, workItem) owns the
// Turn's Participant and its Change Proposal (decision D-OWN).
type piGateTurn struct {
	participant testcoordinator.Participant
	turnID      string
	route       turnexecution.ResultRoute
	workItem    string
}

// participant is the Participant of an Agent Profile: the Developer that the
// configurable coordinator bound, once it bound one, and otherwise the test
// coordinator's.
func (f *piWorkflowFixture) participant(t *testing.T, agentProfile string) testcoordinator.Participant {
	t.Helper()
	if f.developer != nil && agentProfile == f.developer.participant.Profile {
		return f.developer.participant
	}
	if f.reviewer != nil && agentProfile == f.reviewer.participant.Profile {
		return f.reviewer.participant
	}
	participant, err := f.coordinator.Participant(f.ctx, agentProfile)
	if err != nil {
		t.Fatal(err)
	}
	return participant
}

func (f *piWorkflowFixture) submit(t *testing.T, agentProfile, purpose string) piGateTurn {
	t.Helper()
	return f.submitTurn(t, agentProfile, purpose, nil)
}

// submitTurn requests a Turn of an Agent Profile. In a coordinated mode the
// Developer's Turn is the configurable coordinator's, which the Issue's
// binding requests; a budget is the Developer Profile's max_steps, since the
// coordinator resolves each Turn's budget from its Agent Profile. Every
// other Turn is the test coordinator's, and a Reviewer reviews the Change
// Proposal of the configurable coordinator's Developer once it opened one.
func (f *piWorkflowFixture) submitTurn(t *testing.T, agentProfile, purpose string, budget *stepbudget.Limit) piGateTurn {
	t.Helper()
	if f.coordinated && agentProfile == "developer" {
		if budget != nil {
			f.github.maxSteps = budget.String()
		}
		return f.bind(t)
	}
	if f.coordinated && agentProfile == "reviewer" && (f.github.workflow == piGateReviewWorkflow || f.github.workflow == piGateCIWorkflow) {
		return f.chained(t)
	}
	participant := f.participant(t, agentProfile)
	turn := testcoordinator.Turn{
		Participant: participant, Purpose: purpose, StepBudget: budget, DiscardWorkspace: participant.Role == role.Reviewer,
	}
	if f.developer != nil && participant.Role == role.Reviewer {
		turn.ChangeProposalOwner = store.Owner{Kind: coordinator.OwnerKind, ID: f.developer.workItem}
	}
	acceptance, err := f.coordinator.Submit(f.ctx, turn)
	if err != nil {
		t.Fatalf("Submit(%s %s) error = %v", agentProfile, purpose, err)
	}
	return piGateTurn{participant: participant, turnID: acceptance.AgentTurnID, route: testcoordinator.Route}
}

// runTurn executes the next Turn on the production execution worker.
func (f *piWorkflowFixture) runTurn(t *testing.T) {
	t.Helper()
	if processed, err := f.worker.ProcessNext(f.ctx); err != nil || !processed {
		t.Fatalf("real Pi execution: %t %v", processed, err)
	}
}

// requireCompleted delivers the Turn's published result to the coordinator
// and requires a completed prompt.
func (f *piWorkflowFixture) requireCompleted(t *testing.T, turn piGateTurn) turnexecution.PublishedResult {
	t.Helper()
	result := f.deliver(t, turn)
	if response := result.Technical.PromptResponse; response == nil || !response.Admitted || response.Status != "completed" || result.Technical.Recovery != nil {
		t.Fatalf("Turn %s result = %#v, want a completed live prompt", turn.turnID, result.Technical)
	}
	return result
}

// deliver has the Turn's coordinator consume its published result.
func (f *piWorkflowFixture) deliver(t *testing.T, turn piGateTurn) turnexecution.PublishedResult {
	t.Helper()
	if turn.route == coordinator.ResultRoute {
		return f.consume(t, turn)
	}
	result, delivered, err := f.coordinator.Deliver(f.ctx)
	if err != nil || !delivered || result.AgentTurnID != turn.turnID || result.Route != testcoordinator.Route {
		t.Fatalf("Deliver() = (%#v, %t, %v), want the result of Turn %s", result, delivered, err, turn.turnID)
	}
	return result
}

// requireStageCompleted requires the V1 completion of a Developer Turn of
// the configurable coordinator (V1 PostgreSQL part, plan 6.6): its published
// outcome ends the Attempt (Q5, Q28).
func (f *piWorkflowFixture) requireStageCompleted(t *testing.T, turn piGateTurn) {
	t.Helper()
	f.requireStageOutcome(t, turn, "published", true)
}

// requireStageOutcome requires that a Turn of the configurable coordinator
// ended its Stage with outcome: the Turn was admitted on the coordinator's
// result route, real Pi declared the outcome through complete_stage, which
// succeeded exactly once with it, and the coordinator recorded the
// declaration on the Turn's activation in its PostgreSQL repositories once it
// consumed the Turn's result. completes is whether the outcome ended the
// Attempt, so it is COMPLETED, or left it ACTIVE for the next Stage. It
// returns the Change Proposal head that the declaration verified.
func (f *piWorkflowFixture) requireStageOutcome(t *testing.T, turn piGateTurn, outcome string, completes bool) string {
	t.Helper()
	var route string
	var intent json.RawMessage
	if err := f.pool(t).QueryRow(f.ctx, `SELECT route, intent FROM agent_turn_requests WHERE agent_turn_id=$1`, turn.turnID).Scan(&route, &intent); err != nil {
		t.Fatalf("read the Turn request of %s: %v", turn.turnID, err)
	}
	if route != string(coordinator.ResultRoute) {
		t.Fatalf("Turn %s was admitted on route %s, want the configurable coordinator's %s", turn.turnID, route, coordinator.ResultRoute)
	}
	var declarations int
	var declared string
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*), COALESCE(max(result->>'outcome'), '') FROM tool_invocations
WHERE agent_turn_id=$1 AND tool_name='complete_stage' AND kind='MUTATION' AND state='SUCCEEDED'`, turn.turnID).Scan(&declarations, &declared); err != nil || declarations != 1 || declared != outcome {
		t.Fatalf("complete_stage of Turn %s: succeeded %d times with outcome %q, err %v; want exactly one %s declaration", turn.turnID, declarations, declared, err, outcome)
	}
	requested, err := coordinator.DecodeTurn(intent)
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
	if err != nil {
		t.Fatalf("read Work Item %s: %v", requested.WorkItem, err)
	}
	want := repository.AttemptActive
	if completes {
		want = repository.AttemptCompleted
	}
	for _, attempt := range item.Attempts {
		if attempt.Number != requested.Attempt {
			continue
		}
		if attempt.State != want {
			t.Fatalf("Attempt %d of Work Item %s = %s after the %s outcome, want %s", attempt.Number, item.ID, attempt.State, outcome, want)
		}
		for _, activation := range attempt.Activations {
			if activation.ID == requested.Activation && activation.Outcome == outcome && activation.OutcomeOperation != "" {
				return activation.OutcomeHead
			}
		}
		t.Fatalf("Attempt %d of Work Item %s records no %s declaration on activation %s: %+v", attempt.Number, item.ID, outcome, requested.Activation, attempt.Activations)
	}
	t.Fatalf("Work Item %s has no Attempt %d", item.ID, requested.Attempt)
	return ""
}

// requireStageHandoff requires that a Turn of the configurable coordinator
// ended its activation without an agent-declared outcome and that the
// coordinator, once it consumed the Turn's result, moved the Work Item to
// Human Handoff for cause (phase-two V3, carry-overs 1 and 2): no
// complete_stage declaration succeeded, the Turn's Attempt is HUMAN_HANDOFF
// with a Handoff of cause naming the Turn's activation, which recorded no
// outcome, and the Developer App projected the default Human Handoff label
// on the gate Issue, without the COMPLETED label.
func (f *piWorkflowFixture) requireStageHandoff(t *testing.T, turn piGateTurn, cause repository.HandoffCause) {
	t.Helper()
	var route string
	var intent json.RawMessage
	if err := f.pool(t).QueryRow(f.ctx, `SELECT route, intent FROM agent_turn_requests WHERE agent_turn_id=$1`, turn.turnID).Scan(&route, &intent); err != nil {
		t.Fatalf("read the Turn request of %s: %v", turn.turnID, err)
	}
	if route != string(coordinator.ResultRoute) {
		t.Fatalf("Turn %s was admitted on route %s, want the configurable coordinator's %s", turn.turnID, route, coordinator.ResultRoute)
	}
	var declarations int
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations
WHERE agent_turn_id=$1 AND tool_name='complete_stage' AND kind='MUTATION' AND state='SUCCEEDED'`, turn.turnID).Scan(&declarations); err != nil || declarations != 0 {
		t.Fatalf("complete_stage of Turn %s succeeded %d times, err %v; want no declaration", turn.turnID, declarations, err)
	}
	requested, err := coordinator.DecodeTurn(intent)
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
	if err != nil {
		t.Fatalf("read Work Item %s: %v", requested.WorkItem, err)
	}
	found := false
	for _, attempt := range item.Attempts {
		if attempt.Number != requested.Attempt {
			continue
		}
		found = true
		if attempt.State != repository.AttemptHumanHandoff || attempt.Handoff == nil || attempt.Handoff.Cause != cause || attempt.Handoff.Activation != requested.Activation {
			t.Fatalf("Attempt %d of Work Item %s = %s with Handoff %+v, want HUMAN_HANDOFF for %s naming activation %s", attempt.Number, item.ID, attempt.State, attempt.Handoff, cause, requested.Activation)
		}
		for _, activation := range attempt.Activations {
			if activation.ID == requested.Activation && (activation.State != repository.ActivationEnded || activation.Outcome != "") {
				t.Fatalf("activation %+v, want it ENDED without an outcome", activation)
			}
		}
	}
	if !found {
		t.Fatalf("Work Item %s has no Attempt %d", item.ID, requested.Attempt)
	}
	f.github.mutex.Lock()
	labels := slices.Clone(f.github.labels)
	f.github.mutex.Unlock()
	if !slices.Contains(labels, githubsettings.DefaultHumanHandoffLabel) || slices.Contains(labels, githubsettings.DefaultCompletedLabel) {
		t.Fatalf("gate Issue labels = %q, want %s and no %s", labels, githubsettings.DefaultHumanHandoffLabel, githubsettings.DefaultCompletedLabel)
	}
}

func (f *piWorkflowFixture) session(t *testing.T, participant testcoordinator.Participant) store.AgentSession {
	t.Helper()
	session, err := f.database.GetAgentSession(f.ctx, participant.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func (f *piWorkflowFixture) history(t *testing.T, participant testcoordinator.Participant) []byte {
	t.Helper()
	bytes, err := os.ReadFile(filepath.Join(f.settings.RuntimeStateRoot, "assignment-"+participant.ID, "runtime-state", "sessions", participant.SessionID, "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return bytes
}

// requireSecretFreeHistory requires that no provider, repository, or MCP
// credential entered the retained Session.
func (f *piWorkflowFixture) requireSecretFreeHistory(t *testing.T, participant testcoordinator.Participant) {
	t.Helper()
	history := string(f.history(t, participant))
	for _, secret := range []string{piGateProviderKey, "developer-token", "reviewer-token"} {
		if strings.Contains(history, secret) {
			t.Fatal("credential retained in Session")
		}
	}
	for _, token := range append(f.coordinator.Tokens(), f.bearers.list()...) {
		if strings.Contains(history, token) {
			t.Fatal("MCP authority entered retained Session")
		}
	}
}

// requireRuntimeRemoved requires that the Turn's Runtime Process is gone.
func (f *piWorkflowFixture) requireRuntimeRemoved(t *testing.T, turn piGateTurn) {
	t.Helper()
	for _, execution := range f.fault.executions {
		if execution.key.AgentTurnID != turn.turnID {
			continue
		}
		if observation, err := f.backend.Cleaner.ObserveKeyExit(f.ctx, execution.key); err != nil || observation.Running {
			t.Fatalf("Runtime Process retained after the Turn ended: %+v %v", observation, err)
		}
		return
	}
	t.Fatalf("Turn %s launched no Runtime Process", turn.turnID)
}

func (f *piWorkflowFixture) pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(f.ctx, f.databaseURL+"&password=qualification-only-password")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func newPiWorkflowFixture(t *testing.T, mode string) *piWorkflowFixture {
	t.Helper()
	// Each fixture binds its own Issue: the configurable coordinator derives
	// its Participant and Session identities from the Work Item, and the
	// fixtures of one run share the storage roots.
	offset := piGateFixtures.Add(1)
	return newPiWorkflowFixtureForIssue(t, mode, piGateIssueID+offset, piGateIssueNumber+offset)
}

// piGateFixtures counts the fixtures of this run.
var piGateFixtures atomic.Int64

func newPiWorkflowFixtureForIssue(t *testing.T, mode string, issueID, issueNumber int64) *piWorkflowFixture {
	t.Helper()
	if os.Getenv("OMNIGREX_PI_WORKFLOW_INTEGRATION") != "1" {
		t.Skip("explicit disposable Workflow qualification gate required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	t.Cleanup(cancel)
	root := os.Getenv("OMNIGREX_PI_WORKFLOW_ROOT")
	if root == "" {
		t.Fatal("qualification requires mounted isolated storage roots")
	}
	databaseURL := isolatedPiWorkflowDatabase(t, ctx)
	secret := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(secret, []byte("qualification-only-password"), 0600); err != nil {
		t.Fatal(err)
	}
	database, err := store.Open(ctx, databaseURL, secret, piGateStoreConfig())
	if err != nil {
		t.Fatal(err)
	}
	fault := &piWorkflowFault{mode: mode, continueReads: make(chan struct{}), reads: make(chan piReadObservation, 4)}
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "http://" + net.JoinHostPort(qualificationAddress(t), fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)) + "/mcp"
	fault.controlURL = strings.TrimSuffix(endpoint, "/mcp") + "/qualification"
	settings := config.Config{ExecutionBackend: os.Getenv("OMNIGREX_PI_BACKEND"), DockerAgentNetwork: os.Getenv("OMNIGREX_PI_WORKFLOW_NETWORK"), WorkspaceVolume: os.Getenv("OMNIGREX_PI_WORKFLOW_WORKSPACES"), RuntimeStateVolume: os.Getenv("OMNIGREX_PI_WORKFLOW_STATES"), MiseVolume: os.Getenv("OMNIGREX_PI_WORKFLOW_TOOLS"), WorkspaceRoot: filepath.Join(root, "workspaces"), RuntimeStateRoot: filepath.Join(root, "state"), MiseRoot: filepath.Join(root, "tools"), MicrosandboxExecutable: "/usr/local/bin/msb", MicrosandboxFirmware: "/usr/local/lib/libkrunfw.so.5.6.1", MicrosandboxHome: "/tmp/msb-workflow", MicrosandboxNamespace: uuid.NewString(), MicrosandboxCPUs: 1, MicrosandboxRootDiskMiB: 4096, MCPEndpointURL: endpoint, AgentTurnExecutionTurnTimeout: 3 * time.Minute, ShutdownTimeout: 10 * time.Second}
	image, platform := workflowQualificationImage(t)
	runtime, err := profile.NewPiV2(image, platform)
	if err != nil {
		t.Fatal(err)
	}
	f := &piWorkflowFixture{ctx: ctx, database: database, databaseURL: databaseURL, password: secret, settings: settings, runtime: runtime, fault: fault, root: root, coordinated: slices.Contains(coordinatedModes, mode)}
	f.backend, err = composition.NewBackend(ctx, settings, runtime, database, database)
	if err != nil {
		t.Fatal(err)
	}
	if localImage := os.Getenv("OMNIGREX_PI_WORKFLOW_LOCAL_IMAGE"); localImage != "" {
		states, err := docker.NewRetainedState(settings.RuntimeStateRoot, settings.RuntimeStateVolume, workflowFixtureStateSource{source: database, image: image, local: localImage})
		if err != nil {
			t.Fatal(err)
		}
		f.backend.Factory = docker.ExecutionFactory{Network: settings.DockerAgentNetwork, WorkspaceVolume: settings.WorkspaceVolume, RuntimeStateVolume: settings.RuntimeStateVolume, MiseVolume: settings.MiseVolume, States: states}
	}
	if err := database.BindExecutionBackend(ctx, f.backend.States.Binding()); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(t.TempDir(), "remote.git")
	seed := filepath.Join(t.TempDir(), "seed")
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture Git: %v %s", err, output)
		}
		return strings.TrimSpace(string(output))
	}
	run("", "init", "--bare", bare)
	run("", "init", "-b", "main", seed)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("Controlled Work Item\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if mode == "slow-bootstrap" || mode == "startup-timeout" {
		// Deliberately slow repository-defined installation, without downloading
		// tools or calling an external provider. The real Bootstrap runs this hook.
		content := "[hooks]\npostinstall = \"sleep 32; touch /home/omnigrex/.local/share/omnigrex-tool-data/assignment/slow-bootstrap-complete\"\n"
		if err := os.WriteFile(filepath.Join(seed, "mise.toml"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run(seed, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "add", ".")
	run(seed, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "Seed repository")
	f.head = run(seed, "rev-parse", "HEAD")
	run(seed, "push", bare, "HEAD:refs/heads/main")
	f.git = filepath.Join(t.TempDir(), "git")
	if err := os.WriteFile(f.git, []byte("#!/bin/sh\nexec /usr/bin/git -c 'url.file://"+bare+".insteadOf=https://github.com/owner/repo.git' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	f.github = &workflowQualificationGitHub{GitHub: &mcptest.GitHub{}, workflowQualificationProfiles: workflowQualificationProfiles{head: f.head}, bare: bare, base: f.head, branch: fmt.Sprintf("omnigrex/issue-%d", issueNumber), issueID: issueID, issueNumber: issueNumber, loseReviewResponse: mode == "lost-terminal-mutation-response"}
	f.repository = testcoordinator.Repository{
		ID: piGateRepository, Owner: "owner", Name: "repo", URL: "https://github.com/owner/repo.git",
		DefaultBranch: "main", DefaultRevision: f.head, IssueID: issueID, IssueNumber: issueNumber,
	}
	f.attach(t, store.Owner{})
	server := &http.Server{Handler: http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if fault.mode == "concurrent-turns" && request.URL.Path == "/qualification" {
			fault.serveReadBarrier(response, request)
			return
		}
		f.bearers.record(request)
		f.coordinator.Gateway().ServeHTTP(response, request)
	}), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		f.cleanup(t)
		_ = f.backend.Close()
		f.database.Close()
	})
	return f
}

// attach composes the workspaces, the test coordinator of owner (a new
// owner when zero), the configurable coordinator, the launcher, and the
// execution worker over the fixture's current Store and backend, as a fresh
// process does.
func (f *piWorkflowFixture) attach(t *testing.T, owner store.Owner) {
	t.Helper()
	allowedPaths := []string{"TMPDIR", "GOTMPDIR", "GOCACHE", "GOPATH"}
	var err error
	f.workspaces, err = workspace.New(workspace.Options{WorkspaceRoot: f.settings.WorkspaceRoot, PublicationRoot: filepath.Join(f.root, "publication"), MiseRoot: f.settings.MiseRoot, CaptureRoot: filepath.Join(f.root, "state", "captures"), CaptureSource: piFaultCaptureSource{WorkspaceSource: f.backend.Workspaces, fault: f.fault}, CaptureLedger: f.database, GitExecutable: f.git})
	if err != nil {
		t.Fatal(err)
	}
	f.coordinator, err = testcoordinator.New(testcoordinator.Config{
		Store: f.database, Owner: owner, Repository: f.repository, Runtime: f.runtime,
		Profiles:    agentprofile.NewLoader(workflowQualificationProfiles{head: f.head}, role.BuiltinPolicyCatalog(), allowedPaths...),
		Credentials: map[role.ID]string{role.Developer: "developer-token", role.Reviewer: "reviewer-token"},
		GitHub:      f.github, Workspaces: f.workspaces, Installer: f.backend.Snapshots,
		EndpointURL: f.settings.MCPEndpointURL, LifecycleContext: f.ctx, Now: f.fault.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.composeConfigurable(t, allowedPaths)
	startupTimeout := 2 * time.Minute
	if f.fault.mode == "startup-timeout" {
		startupTimeout = 200 * time.Millisecond
	}
	registry, err := profile.NewRegistry(f.runtime)
	if err != nil {
		t.Fatal(err)
	}
	f.launcher, err = turnexecution.NewLauncher(turnexecution.LauncherConfig{
		Registry: profile.Resolver{Catalog: registry.Catalog, Source: f.database}, Workspace: f.workspaces, Gateway: f.coordinator.Gateway(),
		Execution: &workflowFixtureFactory{Factory: f.backend.Factory, localImage: os.Getenv("OMNIGREX_PI_WORKFLOW_LOCAL_IMAGE"), fault: f.fault},
		States:    f.backend.States, MemoryBytes: 512 << 20, PathEnvironmentAllowlist: allowedPaths,
		AgentAdapters: map[string]turnexecution.TurnAdapter{"pi-rpc/v2": pi.TurnAdapter{StartupTimeout: startupTimeout}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.worker, err = turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{Turns: f.database.TurnSource(piGateApplications{test: f.coordinator, configurable: store.CoordinatorExecutions{Coordinator: f.configurable}}), Launcher: f.launcher, Workspace: f.workspaces}, turnexecution.ExecutionWorkerConfig{ClaimOwner: "qualified-workflow", LeaseDuration: 30 * time.Second, HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, TurnTimeout: 3 * time.Minute, CleanupTimeout: 30 * time.Second, ConcurrencyLimit: 1, ProviderCredentialJSON: json.RawMessage(`{"controlled":{"type":"api_key","key":"` + piGateProviderKey + `"}}`)})
	if err != nil {
		t.Fatal(err)
	}
}

func piGateStoreConfig() store.Config {
	return store.Config{ResultRoutes: []store.AgentTurnResultRoute{
		store.AgentTurnResultRoute(testcoordinator.Route), store.AgentTurnResultRoute(coordinator.ResultRoute),
	}}
}

func qualificationAddress(t *testing.T) string {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		ip, _, _ := net.ParseCIDR(address.String())
		if ip.To4() != nil && !ip.IsLoopback() {
			return ip.String()
		}
	}
	t.Fatal("no routable qualification address")
	return ""
}

type workflowFixtureFactory struct {
	execution.Factory
	localImage string
	fault      *piWorkflowFault
}

func (f workflowFixtureFactory) New(request execution.Request, ledger execution.Ledger) (execution.Engine, error) {
	// Only the disposable image's model catalog changes; production Bootstrap
	// and all launch/state/MCP/capture/result boundaries stay in use.
	request.Command = append([]string(nil), request.Command...)
	request.Command[len(request.Command)-1] = "/opt/omnigrex/pi/qualification/turn.mjs"
	// A Turn without a fault mode runs with exactly the environment, and the
	// OMNIGREX_RUNTIME_ENV_KEYS, that production binds. Only a fault mode
	// rebinds it, adding the mode, its control endpoint, and the Turn's
	// identity, which the configurable coordinator's Stage prompt does not
	// name, so the fixture model checks the Turn-scoped paths exactly.
	if f.fault != nil && f.fault.mode != "" {
		values := make([]string, 0, len(request.Environment)+3)
		for _, value := range request.Environment {
			if !strings.HasPrefix(value, "OMNIGREX_RUNTIME_ENV_KEYS=") {
				values = append(values, value)
			}
		}
		values = append(values, "OMNIGREX_PI_WORKFLOW_FAULT="+f.fault.mode, "OMNIGREX_PI_WORKFLOW_CONTROL_URL="+f.fault.controlURL,
			"OMNIGREX_PI_WORKFLOW_TURN="+request.Key.AgentTurnID)
		request.Environment = environment.BindEnvironment(values)
	}
	if f.localImage != "" {
		request.Image = f.localImage
		request.State.Image = f.localImage
	}
	engine, err := f.Factory.New(request, ledger)
	if err != nil {
		return nil, err
	}
	return workflowFixtureEngine{Engine: engine, request: request, fault: f.fault}, nil
}

type workflowFixtureStateSource struct {
	source       execution.StateMetadataSource
	image, local string
}

func (s workflowFixtureStateSource) StateMetadata(ctx context.Context, ref execution.StateRef) (json.RawMessage, bool, error) {
	if ref.Image != s.local {
		return nil, false, execution.ErrBindingMismatch
	}
	ref.Image = s.image
	return s.source.StateMetadata(ctx, ref)
}

type workflowFixtureEngine struct {
	execution.Engine
	request execution.Request
	fault   *piWorkflowFault
}

func (e workflowFixtureEngine) Create(ctx context.Context, _ execution.Request, stderr io.Writer) (execution.Process, error) {
	process, err := e.Engine.Create(ctx, e.request, stderr)
	if process != nil && e.fault != nil {
		e.fault.executions = append(e.fault.executions, piFixtureExecution{process: process, key: e.request.Key})
		if e.fault.mode == "restart-during-creation" {
			// Creation has completed externally, but its response is lost.
			_ = process.Transport().Close()
			return nil, execution.ErrUnknownEffect
		}
		if e.fault.mode == "cleanup-failure" || e.fault.mode == "startup-timeout" ||
			e.fault.mode == "post-publication-cleanup" && len(e.fault.executions) == 1 {
			process = piFaultProcess{Process: process}
		}
	}
	return process, err
}

// workflowQualificationProfiles is the gate repository's content at the
// seed commit. maxSteps is the Developer Profile's max_steps, empty to omit
// it.
//
// workflow is the one Workflow Definition the repository holds: empty for
// the walking skeleton piGateWorkflow, piGateReviewWorkflow for the V2
// development and review chain, piGateCIWorkflow for the V4 change loop
// behind the CI gate that the main loop runs on the configurable
// coordinator, piGateClarificationWorkflow for the V6 chain whose Stages
// may wait for a human answer, or piGateRefreshWorkflow for the V7 chain of
// the refresh gate.
type workflowQualificationProfiles struct{ head, maxSteps, workflow string }

func (p workflowQualificationProfiles) workflowFile() (path, content string) {
	if p.workflow == piGateReviewWorkflow {
		return piGateReviewWorkflowPath, piGateReviewDefinition
	}
	if p.workflow == piGateCIWorkflow {
		return piGateCIWorkflowPath, piGateCIDefinition
	}
	if p.workflow == piGateClarificationWorkflow {
		return piGateClarificationWorkflowPath, piGateClarificationDefinition
	}
	if p.workflow == piGateRefreshWorkflow {
		return piGateRefreshWorkflowPath, piGateRefreshDefinition
	}
	return piGateWorkflowPath, piGateDefinition
}

func (p workflowQualificationProfiles) ResolveDefaultBranchCommit(context.Context, string, string, string) (string, error) {
	return p.head, nil
}
func (p workflowQualificationProfiles) ListRepositoryDirectoryFiles(_ context.Context, _, _, _, directory, _ string) ([]string, error) {
	if directory == ".omnigrex/team" {
		return []string{".omnigrex/team/developer.md", ".omnigrex/team/reviewer.md"}, nil
	}
	if directory == ".omnigrex" {
		return []string{turnconfig.Path}, nil
	}
	if directory == ".omnigrex/workflows" {
		path, _ := p.workflowFile()
		return []string{path}, nil
	}
	return nil, nil
}
func (p workflowQualificationProfiles) FetchRepositoryFile(_ context.Context, _, _, _, path, _ string) ([]byte, error) {
	if path == turnconfig.Path {
		return []byte(workflowQualificationTurnConfiguration), nil
	}
	if workflow, content := p.workflowFile(); path == workflow {
		return []byte(content), nil
	}
	agentRole := "DEVELOPER"
	if strings.Contains(path, "reviewer") {
		agentRole = "REVIEWER"
	}
	limit := ""
	if agentRole == "DEVELOPER" && p.maxSteps != "" {
		limit = "max_steps: " + p.maxSteps + "\n"
	}
	return []byte(fmt.Sprintf("---\nname: %s\nrole: %s\nruntime: pi-rpc/v2\nmodel: controlled/workflow\n%spermissions:\n  read: allow\n  bash: allow\n---\nPerform the controlled Work Item.\n", strings.ToLower(agentRole), agentRole, limit)), nil
}

// Match this repository's approved Turn scratch and assignment cache requests.
const workflowQualificationTurnConfiguration = `version: 1
environment-paths:
  directories:
    build-tmp:
      lifecycle: turn
    go-build-cache:
      lifecycle: assignment
    go-modules:
      lifecycle: assignment
  environment:
    - name: TMPDIR
      directory: build-tmp
    - name: GOTMPDIR
      directory: build-tmp
    - name: GOCACHE
      directory: go-build-cache
    - name: GOPATH
      directory: go-modules
`

// workflowQualificationGitHub is the controlled GitHub of the gate: a bare
// Git remote for publication, the repository content at the seed commit,
// the Issue's labels, and an exact Pull Request, review, and CI model.
// Every authority check names the credential the Role must use.
type workflowQualificationGitHub struct {
	*mcptest.GitHub
	workflowQualificationProfiles
	labels              []string
	mutex               sync.Mutex
	bare, base, head    string
	branch, title, body string
	issueID             int64
	issueNumber         int64
	comments            map[int][]githubapi.IssueComment // by Issue or pull request number
	commentCount        int
	review              githubapi.Review
	openCalls           int
	reviewCalls         int
	ciReads             int
	// ciState is the state of the build status that ObserveCI reports on
	// every head: success when empty, or pending or failure (V4).
	ciState            string
	loseReviewResponse bool
	// advanceDefault arms one advance of the default branch, at the next
	// acquisition through the refresh_default_branch tool: after the
	// Turn's Prerequisites resolved the default branch and its workspace
	// was prepared from it, however often it was resolved before.
	advanceDefault bool
	advanced       bool
}

func (g *workflowQualificationGitHub) GetRepository(_ context.Context, _ string, owner, repo string) (githubapi.InstallationRepository, error) {
	return githubapi.InstallationRepository{ID: piGateRepository, Owner: owner, Name: repo}, nil
}

// ResolveDefaultBranch is the refresh_default_branch tool's acquisition of
// the default branch, which advances it once when armed.
func (g *workflowQualificationGitHub) ResolveDefaultBranch(ctx context.Context, credential, owner, repo string) (githubapi.DefaultBranch, error) {
	return g.resolveDefaultBranch(ctx, credential, true)
}

// prerequisiteResolutions is the fake as the configurable coordinator's
// GitHub port: its resolution of the default branch for a Turn's
// Prerequisites, before the workspace is prepared, never advances it.
type prerequisiteResolutions struct{ *workflowQualificationGitHub }

func (g prerequisiteResolutions) ResolveDefaultBranch(ctx context.Context, credential, _, _ string) (githubapi.DefaultBranch, error) {
	return g.resolveDefaultBranch(ctx, credential, false)
}

func (g *workflowQualificationGitHub) resolveDefaultBranch(ctx context.Context, credential string, acquisition bool) (githubapi.DefaultBranch, error) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	if credential != "developer-token" {
		return githubapi.DefaultBranch{}, errors.New("wrong acquisition authority")
	}
	if acquisition && g.advanceDefault && !g.advanced {
		run := func(args ...string) (string, error) {
			cmd := exec.CommandContext(ctx, "/usr/bin/git", append([]string{"--git-dir", g.bare}, args...)...)
			b, err := cmd.CombinedOutput()
			return strings.TrimSpace(string(b)), err
		}
		tree, err := run("rev-parse", g.base+"^{tree}")
		if err != nil {
			return githubapi.DefaultBranch{}, err
		}
		b, err := run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit-tree", tree, "-p", g.base, "-m", "Advance default after workspace preparation")
		if err != nil {
			return githubapi.DefaultBranch{}, err
		}
		if _, err := run("update-ref", "refs/heads/main", b); err != nil {
			return githubapi.DefaultBranch{}, err
		}
		g.base = b
		g.advanced = true
	}
	return githubapi.DefaultBranch{Name: "main", CommitSHA: g.base}, nil
}

func (g *workflowQualificationGitHub) pull() githubapi.PullRequest {
	bytes, _ := exec.Command("/usr/bin/git", "--git-dir", g.bare, "rev-parse", "refs/heads/"+g.branch).Output()
	g.head = strings.TrimSpace(string(bytes))
	pr := githubapi.PullRequest{
		ID: 654, NodeID: "PR_654", Number: 23, State: "open", HTMLURL: "https://github.com/owner/repo/pull/23", Title: g.title, Body: g.body,
		Head: githubapi.PullRequestBranch{Ref: g.branch, SHA: g.head, Label: "owner:" + g.branch},
		Base: githubapi.PullRequestBranch{Ref: "main", SHA: g.base, Label: "owner:main"},
	}
	pr.Base.Repository = &struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	}{ID: piGateRepository, FullName: "owner/repo"}
	return pr
}

func (g *workflowQualificationGitHub) GetPullRequest(context.Context, string, string, string, int) (githubapi.PullRequest, error) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	return g.pull(), nil
}

func (g *workflowQualificationGitHub) GetIssue(_ context.Context, credential, _, _ string, number int) (githubapi.Issue, error) {
	if credential != "developer-token" {
		return githubapi.Issue{}, errors.New("wrong read authority")
	}
	return githubapi.Issue{ID: g.issueID + int64(number) - g.issueNumber, Number: number, Title: "Scoped controlled Work Item", State: "open"}, nil
}

func (g *workflowQualificationGitHub) ListPullRequests(context.Context, string, string, string, githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	if g.openCalls == 0 {
		return nil, nil
	}
	return []githubapi.PullRequest{g.pull()}, nil
}

func (g *workflowQualificationGitHub) OpenPullRequest(_ context.Context, credential, _, _ string, request githubapi.OpenPullRequestRequest) (githubapi.PullRequest, error) {
	if credential != "developer-token" {
		return githubapi.PullRequest{}, errors.New("wrong publication authority")
	}
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.openCalls++
	g.title = request.Title
	g.body = githubapi.JoinBodyParts(request.Body, fmt.Sprintf("Closes #%d", request.IssueNumber), request.Marker)
	return g.pull(), nil
}

func (g *workflowQualificationGitHub) SubmitReview(_ context.Context, credential, _, _ string, _ int, request githubapi.ReviewRequest) (githubapi.Review, error) {
	if credential != "reviewer-token" {
		return githubapi.Review{}, errors.New("wrong review authority")
	}
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.reviewCalls++
	g.review = githubapi.Review{ID: 801, NodeID: "PRR_controlled", State: "APPROVED", CommitID: request.CommitID, Body: request.Body, User: githubapi.User{ID: 9702, Login: "omnigrex-reviewer[bot]"}, HTMLURL: "https://github.com/owner/repo/pull/23#review-801"}
	if g.loseReviewResponse {
		return githubapi.Review{}, &url.Error{Op: "Post", URL: "https://api.github.invalid/reviews", Err: io.ErrUnexpectedEOF}
	}
	return g.review, nil
}

func (g *workflowQualificationGitHub) ListPullRequestReviews(context.Context, string, string, string, int) ([]githubapi.Review, error) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	if g.review.ID == 0 {
		return nil, nil
	}
	return []githubapi.Review{g.review}, nil
}

func (*workflowQualificationGitHub) ListPullRequestFiles(context.Context, string, string, string, int) ([]githubapi.PullRequestFile, error) {
	return nil, nil
}

func (g *workflowQualificationGitHub) DiscoverRequiredCI(_ context.Context, token, _, _, branch string) githubapi.CIInventory {
	if token != "developer-token" {
		return githubapi.CIInventory{Availability: githubapi.CIUnavailable}
	}
	return githubapi.CIInventory{Availability: githubapi.CIAvailable, Branch: branch, Requirements: []githubapi.CIRequirement{{Context: "build", Source: "classic"}}}
}

func (g *workflowQualificationGitHub) ObserveCI(_ context.Context, token, _, _, head string, repo int64) githubapi.CIObservation {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	if token != "developer-token" {
		return githubapi.CIObservation{Availability: githubapi.CIUnavailable}
	}
	g.ciReads++
	state := g.ciState
	if state == "" {
		state = "success"
	}
	return githubapi.CIObservation{Availability: githubapi.CIAvailable, RepositoryID: repo, HeadSHA: head, Statuses: []githubapi.CommitStatus{{ID: 1, Context: "build", State: state, TargetURL: "https://ci.example.test/build/1"}}}
}

// setCI sets the state of the build status that ObserveCI reports.
func (g *workflowQualificationGitHub) setCI(state string) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	g.ciState = state
}

func (g *workflowQualificationGitHub) VerifyCITarget(_ context.Context, _, _, _ string, repo, pr int64, number int, head, _, _ string) githubapi.CITargetMapping {
	return githubapi.CITargetMapping{RepositoryID: repo, PullRequestID: pr, PullRequestNumber: number, ReviewedHead: head, State: "head_only"}
}

func (*workflowQualificationGitHub) GetCheckRunMetadata(context.Context, string, string, string, int64) (githubapi.CheckRun, error) {
	return githubapi.CheckRun{}, errors.New("unexpected check metadata read")
}

func (g *workflowQualificationGitHub) CreateIssueComment(_ context.Context, _ string, _, _ string, number int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	return g.comment("issues", number, request), nil
}

// A pull request conversation comment is an issue comment on the pull
// request's number, as on GitHub, so ListIssueComments of that number lists it.
func (g *workflowQualificationGitHub) CreatePullRequestComment(_ context.Context, _ string, _, _ string, number int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	return g.comment("pull", number, request), nil
}

func (g *workflowQualificationGitHub) comment(kind string, number int, request githubapi.CommentRequest) githubapi.IssueComment {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	if g.comments == nil {
		g.comments = make(map[int][]githubapi.IssueComment)
	}
	id := int64(1000 + g.commentCount)
	g.commentCount++
	comment := githubapi.IssueComment{ID: id, NodeID: fmt.Sprint("IC_", id), HTMLURL: fmt.Sprintf("https://github.com/owner/repo/%s/%d#issuecomment-%d", kind, number, id), Body: githubapi.JoinBodyParts(request.Body, request.Marker)}
	g.comments[number] = append(g.comments[number], comment)
	return comment
}

func (g *workflowQualificationGitHub) ListIssueComments(_ context.Context, _, _, _ string, number int) ([]githubapi.IssueComment, error) {
	g.mutex.Lock()
	defer g.mutex.Unlock()
	return append([]githubapi.IssueComment(nil), g.comments[number]...), nil
}

func (*workflowQualificationGitHub) ListReviewThreads(_ context.Context, credential, _, _ string, _ int) ([]githubapi.ReviewThread, error) {
	if credential != "developer-token" {
		return nil, errors.New("wrong read authority")
	}
	return []githubapi.ReviewThread{}, nil
}
