// Package turnexecution is the durable technical Agent Turn execution
// platform: it claims a live Turn execution, launches and attaches its Runtime
// Process, constructs Session coordination around the agent connection,
// submits the rendered prompt, drains and cleans up every resource it created,
// publishes the technical result, and stops stale runtimes for recovery. At
// startup and periodically it fences expired executions and removes Runtime
// Processes that the durable authority cannot authorize.
//
// The platform never interprets a Workflow, Stage, Purpose, Role Policy,
// application Profile, or GitHub identity. Durable authority and resources
// reach it through PostgreSQL-bound ports supplied by composition, and
// application inputs through the trusted launch and prompt hooks of one
// claimed Turn.
package turnexecution

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"go.opentelemetry.io/otel/attribute"
)

// ErrMutationsUnsettled reports that the Turn still has admitted mutations
// whose durable outcome is unresolved. Bindings classify their concrete error
// with it.
var ErrMutationsUnsettled = errors.New("Agent Turn mutations are unsettled")

// ErrPrerequisiteConflict reports that a launch prerequisite found existing
// external state that conflicts with the Turn. The platform publishes it as a
// technical fact without launching a Runtime Process.
var ErrPrerequisiteConflict = errors.New("launch prerequisite conflicts with existing external state")

// RuntimeOOMDiagnostic is the technical diagnostic of a backend-confirmed
// out-of-memory kill.
const RuntimeOOMDiagnostic = "The execution backend confirmed the Runtime Process was OOM-killed (runtime_oom_killed). Inspect the affected turn and its bound Runtime Profile before starting another Workflow Attempt; see the operator guide."

// LaunchAuthority is the PostgreSQL-bound authority and resource surface that
// one launch of a claimed Turn execution uses. The binding keeps the execution
// lease and its tokens private. Every mutating operation re-checks the
// complete authority inside its own transaction; loss of that authority is
// classified as execution.ErrAuthorityLost.
type LaunchAuthority interface {
	execution.AuthorityFence
	// Correlation is the owner's opaque correlation of the execution.
	Correlation() session.Correlation
	// Refresh extends the execution lease and returns its new expiration.
	// When the coordinator requested cancellation it still extends the lease
	// and returns the new expiration with ErrCancellationRequested.
	Refresh(context.Context, time.Duration) (time.Time, error)
	// WithFence holds the live execution authority while operation runs. The
	// operation must not call another bound operation.
	WithFence(context.Context, func(context.Context) error) error
	// WithCleanupFence holds the execution authority, including a settling
	// execution's, while cleanup detaches resources.
	WithCleanupFence(context.Context, func(context.Context) error) error
	// State resolves the Session's retained runtime state.
	State(context.Context) (execution.StateRef, error)
	// MarkStateInitialized records that the exact retained state exists.
	MarkStateInitialized(context.Context, execution.StateRef) error
	// Ledger is the execution ledger admitting Runtime Process creation.
	Ledger() execution.Ledger
	// Session binds Session coordination to this authority and key.
	Session(execution.Key) (session.TurnSession, error)
	// RecordRuntimeOOM persists backend-confirmed OOM evidence of the exact resource.
	RecordRuntimeOOM(context.Context, string, int) error
	// RecordUnpromptedCleanup proves that a first Session never handed off
	// prompt capability before its stopped main resource is removed.
	RecordUnpromptedCleanup(context.Context) error
}

// Turn is the PostgreSQL-bound surface of one claimed, live Turn execution:
// its launch authority, mutation admission and barriers, recovery hand-off,
// and technical result publication.
type Turn interface {
	LaunchAuthority
	// Attributes are the owner's opaque telemetry attributes of the claim.
	Attributes() []attribute.KeyValue
	OpenMutationAdmission(context.Context) error
	CloseMutationAdmission(context.Context) error
	// CloseMutationAdmissionWithPromptEvidence closes admission and records
	// how the prompt ended.
	CloseMutationAdmissionWithPromptEvidence(context.Context, string, PromptErrorClassification) error
	ListUnsettledMutations(context.Context) ([]UnsettledMutation, error)
	FailMutation(context.Context, string, error) error
	MarkMutationUnknown(context.Context, string, error) error
	// BeginRecovery hands a drained execution to durable recovery workers.
	BeginRecovery(context.Context) error
	// PublishResult atomically publishes the immutable technical result and
	// its result-ready delivery, transferring ownership to the consumer.
	// Publishing the same result again succeeds and changes nothing.
	PublishResult(context.Context, TechnicalResult) error
}

// UnsettledMutation is the durable state of one admitted mutation that has
// not reached a terminal outcome.
type UnsettledMutation struct {
	ID    string
	State mcp.MutationState
}

// TechnicalResult is the technical ending of one live execution. It records
// facts, never a Workflow outcome.
type TechnicalResult struct {
	PromptResponse           *agent.Outcome
	PromptError              PromptErrorClassification
	PromptDiagnostic         string
	PromptProviderDiagnostic *agent.ProviderDiagnostic
	Capture                  execution.CaptureRef
	// PrerequisiteConflict records that a launch prerequisite found
	// conflicting external state; no Runtime Process was launched.
	PrerequisiteConflict bool
	// Recovery is the ending of an execution that fenced recovery stopped
	// and reconciled. Only the acknowledgment of the last recovery barrier
	// publishes it; a live execution never does.
	Recovery *RecoveryEnding
}

// TurnSource claims the next runnable Turn execution under a durable lease and
// binds its PostgreSQL authority and application hooks.
type TurnSource interface {
	Claim(ctx context.Context, owner string, leaseDuration time.Duration, concurrencyLimit int) (Claim, bool, error)
}

// Claim is one claimed Turn execution.
type Claim struct {
	Turn        Turn
	Application TurnApplication
}

// TurnApplication is the trusted application side of one claimed Turn. The
// platform calls each hook at its defined lifecycle point under the original
// Turn deadline and checks authority before and after it.
type TurnApplication interface {
	LaunchApplication
	PromptPreparer
	// Describe reads the application's fenced view of the Turn before launch.
	Describe(context.Context) (Description, error)
	// Prerequisites resolves and verifies the repository prerequisites of the
	// launch. Every credential it obtains is passed to redact, even when it
	// then fails. A conflict with existing external state is reported with
	// ErrPrerequisiteConflict.
	Prerequisites(ctx context.Context, redact func(string)) (Repository, error)
}

// Description is the application's view of a claimed Turn that the platform
// needs before launch.
type Description struct {
	// Attributes are opaque telemetry attributes of the execution.
	Attributes []attribute.KeyValue
	// Role is an opaque label of the agent's Role for budget metrics.
	Role string
	// ProviderAuthEntitled is the explicit provider-auth entitlement of the
	// Turn's validated model selection.
	ProviderAuthEntitled bool
	// RecordUsage keeps what a finished model call of the Turn used, whatever
	// becomes of the Turn, and a call that it was given before counts once. The
	// platform calls it while the Turn goes on, and only logs its failure. nil
	// keeps no usage.
	RecordUsage func(context.Context, agentevent.ModelUsage) error
}

// Repository is the checked repository prerequisite of one launch.
type Repository struct {
	URL             string
	Credential      string
	DefaultBranch   string
	DefaultRevision string
	InitialBranch   string
}

func (Repository) String() string { return "Agent Turn repository prerequisite" }
func (Repository) GoString() string {
	return "turnexecution.Repository{<credentials redacted>}"
}

// LaunchApplication reads the durable intent of one launch and the current
// durable Session of the launched Turn.
type LaunchApplication interface {
	// Launch reads the launch intent under the launched Turn's fence and binds
	// the application hooks of this launch to it.
	Launch(context.Context) (LaunchIntent, error)
	// CurrentSession reads a fresh fenced application context of the Turn and
	// returns its durable Agent Session. A following prompt refresh binds to
	// that context.
	CurrentSession(context.Context) (session.Record, error)
}

// LaunchIntent is the durable intent of one launch: the execution identity,
// immutable Runtime Profile bindings, the Session, the prepared Turn
// configuration, and the hooks bound to this launch.
type LaunchIntent struct {
	Key execution.Key
	// Runtime is the Participant's immutable Runtime Profile binding and
	// SessionRuntime the binding recorded on the Session.
	Runtime           runtimeprofile.Binding
	SessionRuntime    runtimeprofile.Binding
	Session           session.Record
	TurnConfiguration json.RawMessage
	// DiscardWorkspace removes the workspace after the runtime is removed.
	DiscardWorkspace bool
	Hooks            LaunchHooks
}

// LaunchHooks are the trusted application hooks of one launch, called in the
// order they are declared.
type LaunchHooks interface {
	// Checkout selects the revision the workspace is prepared at.
	Checkout(Repository) (string, error)
	// RegisterCapabilities compiles the explicit capability grant and
	// registers it until expiresAt. A partial registration is returned with
	// its error so that it can be revoked.
	RegisterCapabilities(expiresAt time.Time) (CapabilityRegistration, error)
	// RepositoryCredential reacquires current repository authority
	// immediately before dispatch.
	RepositoryCredential(context.Context) (string, error)
	LaunchMaterializer
}

// CapabilityRegistration is a registered capability grant.
type CapabilityRegistration struct {
	Registration mcp.Registration
	Grant        []string
}

// LaunchMaterializer is the application launch hook. The platform calls it for
// every launch, including retained Session continuation, at the late
// session-configuration boundary: after the Runtime Process started and before
// the agent connection is configured. It revalidates captured intent against
// current policy and composes current guidance; rejected captured intent fails
// closed with ErrRuntimeBinding.
type LaunchMaterializer interface {
	Materialize(context.Context, LaunchMaterialization) (turnlaunch.Inputs, error)
}

// LaunchMaterialization is the platform's part of one launch's inputs: the
// registered capability grant and the step budget prepared with the Turn.
type LaunchMaterialization struct {
	Grant      []string
	StepBudget *stepbudget.Limit
}

// PromptPreparer is the application prompt hook. After runtime readiness the
// platform reads the current Session, refreshes the prompt hook to bind a
// renderer to the context read with it, then opens mutation admission, and
// only then renders and submits the prompt.
type PromptPreparer interface {
	Refresh(context.Context, PromptRefresh) (PromptRenderer, error)
}

// PromptRefresh is the platform's part of a prompt refresh: the default
// revision resolved for the launch.
type PromptRefresh struct {
	DefaultRevision string
}

// PromptRenderer renders the prompt of one refreshed context. It neither
// fetches another context nor submits the prompt.
type PromptRenderer interface {
	Render() (string, error)
}

// SubscriptionAccess is an optional deployment-owned admission and failure
// boundary. It never exposes provider tokens.
type SubscriptionAccess interface {
	Check() error
	Report(string, string) error
}
