package configurabletarget_test

// Phase-two slice V11, the decision 0074 safety report (plan section 3.10,
// decided 2026-12-11). The scenarios run on every faultable target (memory,
// and postgres in the integration tier, v11_safety_integration_test.go): a
// readable target whose Work Item writes a test can fail, which is how the
// coordinator's consumption of a Turn result is made to fail, as a database
// that keeps failing that write does. Stop Jobs are made to fail through
// the scripted runtime (scenario.Run.FailRuntimeStops).
//
// Expected behaviour of the targets:
//
//   - When the delivery of a Turn's result, or a stale-runtime stop Job,
//     exhausts its attempts, Omnigrex publishes one safety report on the
//     Issue for that Job and keeps retrying it with backoff up to about 15
//     minutes. The report neither stops nor changes the Attempt: its
//     activation stays ACTIVE and the Issue's projection unchanged. Further
//     exhaustions of the same Job report nothing more. Once the cause is
//     gone, the next retry, within about 15 minutes, succeeds and the
//     Workflow goes on.
//   - Nothing is reported while Issue closure owns the Turn.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// saveFault decides whether a write of the coordinator's Work Items fails:
// given the stored aggregate and the one the write would store, a non-nil
// error fails the write with it, before anything is stored.
type saveFault func(stored, next repository.WorkItem) error

// faultableTarget returns the factory of a readable target, the reader of
// its Run's Work Item, and failSaves, which makes the Work Item writes that
// a fault fails fail until it is called with nil.
type faultableTarget func(t *testing.T, observed *configurabletarget.Intake) (factory scenario.TargetFactory, read workItemReader, failSaves func(saveFault))

var faultableTargets = map[string]faultableTarget{
	"memory": func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, workItemReader, func(saveFault)) {
		repositories := repositorymemory.New()
		recorded := &recordedWorkItems{WorkItems: repositories.WorkItems, t: t}
		faulty := &faultingWorkItems{WorkItems: recorded}
		repositories.WorkItems = faulty
		return configurabletarget.MemoryObserved(repositories, observed), recorded.read, faulty.failWith
	},
}

// faultingWorkItems fails the writes its fault fails.
type faultingWorkItems struct {
	repository.WorkItems

	mutex sync.Mutex
	fault saveFault
}

func (items *faultingWorkItems) failWith(fault saveFault) {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	items.fault = fault
}

func (items *faultingWorkItems) failed(ctx context.Context, next repository.WorkItem) error {
	items.mutex.Lock()
	fault := items.fault
	items.mutex.Unlock()
	if fault == nil {
		return nil
	}
	stored, err := items.WorkItems.Get(ctx, next.ID)
	if err != nil {
		return err
	}
	return fault(stored, next)
}

func (items *faultingWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if err := items.failed(ctx, item); err != nil {
		return repository.WorkItem{}, err
	}
	return items.WorkItems.Save(ctx, item)
}

func (items *faultingWorkItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if err := items.failed(ctx, item); err != nil {
		return repository.WorkItem{}, err
	}
	return items.WorkItems.SaveFenced(ctx, item, fence)
}

// Every tier fails Work Item writes on each of its targets.
func TestEveryTierHasFaultableTargets(t *testing.T) {
	t.Parallel()
	for name := range targets {
		if _, found := faultableTargets[name]; !found {
			t.Errorf("target %s has no faultable binding", name)
		}
	}
	if len(faultableTargets) != len(targets) {
		t.Errorf("faultable targets = %d, want one per target (%d)", len(faultableTargets), len(targets))
	}
}

// onFaultableTargets runs test on every faultable target as a subtest named
// after it.
func onFaultableTargets(t *testing.T, test func(t *testing.T, target faultableTarget)) {
	t.Helper()
	for _, name := range []string{"memory", "postgres"} {
		target, found := faultableTargets[name]
		if !found {
			continue
		}
		t.Run(name, func(t *testing.T) { test(t, target) })
	}
}

// faultableRun is readableRun on a faultable target.
func faultableRun(t *testing.T, target faultableTarget, files map[string]string) (*scenario.Run, fakegithub.User, int, workItemReader, func(saveFault)) {
	t.Helper()
	var failSaves func(saveFault)
	run, maintainer, issue, read := readableRun(t, func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, workItemReader) {
		factory, read, fail := target(t, observed)
		failSaves = fail
		return factory, read
	}, files)
	return run, maintainer, issue, read, failSaves
}

// errSettlement is the failure of the write that settles a Turn's result.
var errSettlement = errors.New("the database rejected the write")

// failingSettlement fails every write that ends an ACTIVE activation of
// stage in an Attempt that the write does not cancel: the write that
// consumes the stage's Turn result, but not the closure's. It counts the
// failed writes in failures.
func failingSettlement(stage string, mutex *sync.Mutex, failures *int) saveFault {
	return func(stored, next repository.WorkItem) error {
		for _, attempt := range next.Attempts {
			if attempt.State == attemptCancelled {
				continue
			}
			for _, activation := range attempt.Activations {
				if activation.Stage != stage || activation.State != repository.ActivationEnded {
					continue
				}
				if before := storedActivation(stored, activation.ID); before != nil && before.State == repository.ActivationActive {
					mutex.Lock()
					*failures++
					mutex.Unlock()
					return errSettlement
				}
			}
		}
		return nil
	}
}

// storedActivation returns the activation id of item, or nil.
func storedActivation(item repository.WorkItem, id string) *repository.Activation {
	for _, attempt := range item.Attempts {
		for index := range attempt.Activations {
			if attempt.Activations[index].ID == id {
				return &attempt.Activations[index]
			}
		}
	}
	return nil
}

// stepBound bounds one boundedStep in wall-clock time. The targets settle a
// step in milliseconds; a worker that waits in-process for a Job that keeps
// failing, such as mutation reconciliation polling for a stop that never
// succeeds, would otherwise hang the suite until the test binary times out.
const stepBound = 30 * time.Second

// boundedStep steps the target like scenario.Run.Step, but fails the test when
// the target does not settle within stepBound: a retrying Job must never
// block the coordinator's other work. Like Step, it fails on a worker's
// error: a failed try of a retried Job, such as a safety report whose
// publication failed, is recorded for its retry, as a failed effect is, and
// is no error of the worker.
func boundedStep(t *testing.T, run *scenario.Run) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), stepBound)
	defer cancel()
	if err := run.StepOthers(ctx); err != nil {
		t.Fatalf("the target did not settle: %v; want it settled within %s, a retrying Job never blocking other work, and a failed try recorded for its retry, not returned as a worker error", err, stepBound)
	}
}

// advance moves the clock forward by total in steps of step, settling the
// target after each with boundedStep.
func advance(t *testing.T, run *scenario.Run, total, step time.Duration) {
	t.Helper()
	for elapsed := time.Duration(0); elapsed < total; elapsed += step {
		run.AdvanceClock(step)
		boundedStep(t, run)
	}
}

// safetyReports counts the comments of Omnigrex's Apps on the Issue; the
// scenarios' Workflows comment nothing else.
func safetyReports(t *testing.T, run *scenario.Run) int {
	t.Helper()
	reports := 0
	for _, comment := range projectedIssue(t, run.Effects()).Comments {
		if comment.Author == developerBot || comment.Author == reviewerBot {
			reports++
		}
	}
	return reports
}

// wantUnchangedAttempt checks that the Work Item's one Attempt is ACTIVE
// with its one development activation ACTIVE and no Handoff, and that the
// Issue's labels are labels.
func wantUnchangedAttempt(t *testing.T, run *scenario.Run, read workItemReader, labels []string, when string) {
	t.Helper()
	item := mustRead(t, read)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive || item.Attempts[0].Handoff != nil {
		t.Fatalf("%s: Attempts = %+v, want the one Attempt ACTIVE, unchanged by the safety report", when, item.Attempts)
	}
	if activations := item.Attempts[0].Activations; len(activations) != 1 || activations[0].State != repository.ActivationActive {
		t.Errorf("%s: activations = %+v, want development ACTIVE", when, activations)
	}
	if got := issueLabelsOf(run); !slices.Equal(got, labels) {
		t.Errorf("%s: Issue labels = %q, want the Attempt's projection %q unchanged", when, got, labels)
	}
}

// The retry cadence after exhaustion, with backoff up to about 15 minutes
// (plan section 3.10): in an hour of five-minute steps long after the
// exhaustion, a retry every 10 to 20 minutes.
const (
	minimumRetriesPerHour = 3
	maximumRetriesPerHour = 6
)

// delivery-exhaustion-safety-report (decision 0074, plan section 3.10): the
// consumption of development's Turn result keeps failing, so its
// result-ready delivery exhausts its attempts. Omnigrex publishes one
// safety report on the Issue and the Attempt stays as it was: ACTIVE, its
// activation ACTIVE, the Issue's labels those of the running Attempt. The
// delivery keeps retrying for hours, with backoff up to about 15 minutes,
// and never reports again. Once the write succeeds again, the result is
// consumed within about 15 minutes, and the Attempt completes.
func TestDeliveryExhaustionSafetyReport(t *testing.T) {
	t.Parallel()
	onFaultableTargets(t, func(t *testing.T, target faultableTarget) {
		run, maintainer, issue, read, failSaves := faultableRun(t, target, workflowFile(walkingSkeleton))
		var mutex sync.Mutex
		failures := 0
		count := func() int {
			mutex.Lock()
			defer mutex.Unlock()
			return failures
		}
		var during []string
		failSaves(failingSettlement("development", &mutex, &failures))
		scriptProposal(run, labelsDuring(run, &during))
		run.AddLabel(maintainer, issue, bindingLabelX)
		boundedStep(t, run)
		if count() == 0 {
			t.Fatal("the consumption of development's result was never tried")
		}

		advance(t, run, time.Hour, 5*time.Minute)
		if reports := safetyReports(t, run); reports != 1 {
			t.Errorf("Omnigrex comments after the delivery exhausted = %d, want one safety report", reports)
		}
		wantUnchangedAttempt(t, run, read, during, "after the exhaustion")

		exhausted := count()
		advance(t, run, 6*time.Hour, 5*time.Minute)
		if count() == exhausted {
			t.Errorf("consumption tries stayed at %d for six hours after the exhaustion, want the delivery retried", exhausted)
		}
		window := count()
		advance(t, run, time.Hour, 5*time.Minute)
		if retries := count() - window; retries < minimumRetriesPerHour || retries > maximumRetriesPerHour {
			t.Errorf("delivery retries in an hour long after the exhaustion = %d, want %d to %d: backoff up to about 15 minutes", retries, minimumRetriesPerHour, maximumRetriesPerHour)
		}
		if reports := safetyReports(t, run); reports != 1 {
			t.Errorf("Omnigrex comments after hours of retries = %d, want the one safety report", reports)
		}
		wantUnchangedAttempt(t, run, read, during, "after hours of retries")

		failSaves(nil)
		advance(t, run, 20*time.Minute, 5*time.Minute)
		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %+v, want the result consumed and the Attempt COMPLETED within about 15 minutes", item.Attempts)
		}
		if reports := safetyReports(t, run); reports != 1 {
			t.Errorf("Omnigrex comments after the consumption = %d, want the one safety report", reports)
		}
	})
}

// stop-job-exhaustion-safety-report (decision 0074, plan section 3.10):
// the worker running development's Turn is lost, and every stop of a
// Runtime Process fails. Once the Turn's lease expires, recovery's
// stale-runtime stop Job exhausts its attempts: Omnigrex publishes one
// safety report on the Issue, and the Attempt stays ACTIVE with its
// activation. The stop keeps retrying for hours, with backoff up to about
// 15 minutes, and never reports again. Once stops succeed again, the
// recovery finishes within about 15 minutes and hands the Attempt off
// (TURN_FAILED), as a recovered Turn does.
//
// Nothing is reported while Issue closure owns the Turn: when the
// maintainer closes the Issue before the lease expires, the same exhausted
// stop Job reports nothing.
func TestStopJobExhaustionSafetyReport(t *testing.T) {
	t.Parallel()
	lost := func(t *testing.T, target readableTarget) (*scenario.Run, fakegithub.User, int, workItemReader, []string) {
		t.Helper()
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		var during []string
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
			labelsDuring(run, &during),
			scriptedagent.WorkerLost())
		run.AddLabel(maintainer, issue, bindingLabelX)
		boundedStep(t, run)
		run.FailRuntimeStops(true)
		return run, maintainer, issue, read, during
	}
	t.Run("reported", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, _, _, read, during := lost(t, target)
			// A day is longer than any execution lease of the targets.
			run.AdvanceClock(24 * time.Hour)
			boundedStep(t, run)
			advance(t, run, 2*time.Hour, 5*time.Minute)
			if run.RuntimeStopFailures() == 0 {
				t.Fatal("recovery never tried to stop the lost Turn's Runtime Process")
			}
			if reports := safetyReports(t, run); reports != 1 {
				t.Errorf("Omnigrex comments after the stop Job exhausted = %d, want one safety report", reports)
			}
			wantUnchangedAttempt(t, run, read, during, "after the exhaustion")

			exhausted := run.RuntimeStopFailures()
			advance(t, run, 6*time.Hour, 5*time.Minute)
			if run.RuntimeStopFailures() == exhausted {
				t.Errorf("stop tries stayed at %d for six hours after the exhaustion, want the stop retried", exhausted)
			}
			window := run.RuntimeStopFailures()
			advance(t, run, time.Hour, 5*time.Minute)
			if retries := run.RuntimeStopFailures() - window; retries < minimumRetriesPerHour || retries > maximumRetriesPerHour {
				t.Errorf("stop retries in an hour long after the exhaustion = %d, want %d to %d: backoff up to about 15 minutes", retries, minimumRetriesPerHour, maximumRetriesPerHour)
			}
			if reports := safetyReports(t, run); reports != 1 {
				t.Errorf("Omnigrex comments after hours of retries = %d, want the one safety report", reports)
			}
			wantUnchangedAttempt(t, run, read, during, "after hours of retries")

			run.FailRuntimeStops(false)
			advance(t, run, 20*time.Minute, 5*time.Minute)
			wantHandoff(t, mustRead(t, read), repository.HandoffTurnFailed)
			if reports, notices := safetyReports(t, run), len(developerComments(t, run, handoffNotice)); reports != 2 || notices != 1 {
				t.Errorf("Omnigrex comments after the recovery = %d, %d of them Human Handoff notices, want the one safety report and the one notice", reports, notices)
			}
		})
	})
	t.Run("not under closure", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read, _ := lost(t, target)
			run.CloseIssue(maintainer, issue)
			boundedStep(t, run)
			run.AdvanceClock(24 * time.Hour)
			boundedStep(t, run)
			advance(t, run, 3*time.Hour, 5*time.Minute)
			if failures := run.RuntimeStopFailures(); failures < 10 {
				t.Fatalf("stop tries = %d, want the stop Job retried past its exhaustion", failures)
			}
			if reports := safetyReports(t, run); reports != 0 {
				t.Errorf("Omnigrex comments = %d, want no safety report while Issue closure owns the Turn", reports)
			}
			if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != attemptCancelled {
				t.Errorf("Attempts = %+v, want the one Attempt CANCELLED by the closure", item.Attempts)
			}
		})
	})
}

// safetyReportsOn counts the comments of Omnigrex's Apps on Issue number.
func safetyReportsOn(run *scenario.Run, number int) int {
	reports := 0
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number != number {
			continue
		}
		for _, comment := range issue.Comments {
			if comment.Author == developerBot || comment.Author == reviewerBot {
				reports++
			}
		}
	}
	return reports
}

// twoExhaustedDeliveries binds the Run's Issue and, half an hour later, a
// second Issue to Workflow x; the consumption of every development result
// keeps failing, so both Turns' result deliveries exhaust, the first one's
// first. fault fails the publications of the first Issue's safety report.
// It returns the Run half an hour after the second binding, the fault's
// failed calls, and the second Issue.
func twoExhaustedDeliveries(t *testing.T, target faultableTarget, fault fakegithub.Fault) (*scenario.Run, func() int, int) {
	t.Helper()
	run, maintainer, issue, _, failSaves := faultableRun(t, target, workflowFile(walkingSkeleton))
	fault.Method, fault.Path, fault.Body = http.MethodPost, fmt.Sprintf("/repos/acme/widgets/issues/%d/comments", issue), safetyReportPrefix
	hits := run.GitHub().InjectFault(fault)
	var mutex sync.Mutex
	failures := 0
	failSaves(failingSettlement("development", &mutex, &failures))
	scriptProposal(run)
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	boundedStep(t, run)
	advance(t, run, 30*time.Minute, 5*time.Minute)
	if hits() == 0 {
		t.Fatal("the first Issue's safety report was never tried")
	}
	second := run.OpenIssue(maintainer, "Add a farewell", "Say goodbye as well.")
	run.AddLabel(maintainer, second, bindingLabelX)
	boundedStep(t, run)
	advance(t, run, 30*time.Minute, 5*time.Minute)
	return run, hits, second
}

// safetyReportPrefix starts the operation of a safety report's marker,
// which the publication's body carries.
const safetyReportPrefix = "safety-report-"

// safety-report-no-head-of-line-blocking (fix round 1, correctness finding
// 1): a safety report whose publication fails never holds up another. Each
// exhaustion notice has its own bounded publication retry budget with
// backoff; a notice waiting for its next try never blocks a later one, and
// a notice whose budget is spent, or whose publication fails permanently
// (the Issue is gone: 404), is acknowledged at once, never commented on
// afterwards. The retries back off, so the budget lasts beyond the first
// hour of failures. A notice whose publication fails only transiently is
// published once.
func TestASafetyReportThatCannotBePublishedBlocksNoOther(t *testing.T) {
	t.Parallel()
	t.Run("permanent failure", func(t *testing.T) {
		onFaultableTargets(t, func(t *testing.T, target faultableTarget) {
			run, hits, second := twoExhaustedDeliveries(t, target, fakegithub.Fault{Status: http.StatusNotFound, Times: -1})
			if reports := safetyReportsOn(run, second); reports != 1 {
				t.Errorf("safety reports on the second Issue = %d, want its one report, not held up by the first Issue's", reports)
			}
			advance(t, run, 6*time.Hour, 15*time.Minute)
			if tries := hits(); tries != 1 {
				t.Errorf("publications of the first Issue's safety report = %d, want one: a permanent failure acknowledges the notice at once", tries)
			}
			if reports := safetyReportsOn(run, workItem); reports != 0 {
				t.Errorf("safety reports on the first Issue = %d, want none", reports)
			}
			if reports := safetyReportsOn(run, second); reports != 1 {
				t.Errorf("safety reports on the second Issue after hours = %d, want the one report", reports)
			}
		})
	})
	t.Run("budget spent", func(t *testing.T) {
		onFaultableTargets(t, func(t *testing.T, target faultableTarget) {
			run, hits, second := twoExhaustedDeliveries(t, target, fakegithub.Fault{Status: http.StatusBadGateway, Times: -1})
			if reports := safetyReportsOn(run, second); reports != 1 {
				t.Errorf("safety reports on the second Issue = %d, want its one report while the first Issue's waits for its retry", reports)
			}
			early := hits()
			advance(t, run, 8*time.Hour, 15*time.Minute)
			spent := hits()
			if spent < 2 {
				t.Errorf("publications of the first Issue's safety report = %d, want it retried", spent)
			}
			// Backing off (integrity N4), the report is still being tried
			// past its first hour of failures, rather than burning its
			// whole budget at once or a minute apart.
			if spent <= early {
				t.Errorf("publications of the first Issue's safety report = %d in its first hour and %d after eight more, want later tries: the retries back off", early, spent)
			}
			advance(t, run, 4*time.Hour, 15*time.Minute)
			if tries := hits(); tries != spent {
				t.Errorf("publications of the first Issue's safety report went from %d to %d after eight hours, want its budget spent and the notice acknowledged", spent, tries)
			}
			if reports := safetyReportsOn(run, workItem); reports != 0 {
				t.Errorf("safety reports on the first Issue = %d, want none", reports)
			}
			if reports := safetyReportsOn(run, second); reports != 1 {
				t.Errorf("safety reports on the second Issue after hours = %d, want the one report", reports)
			}
		})
	})
	t.Run("transient failure", func(t *testing.T) {
		onFaultableTargets(t, func(t *testing.T, target faultableTarget) {
			run, hits, second := twoExhaustedDeliveries(t, target, fakegithub.Fault{Status: http.StatusBadGateway, Times: 2})
			advance(t, run, 4*time.Hour, 15*time.Minute)
			if tries := hits(); tries != 2 {
				t.Errorf("failed publications of the first Issue's safety report = %d, want the two injected", tries)
			}
			if reports := safetyReportsOn(run, workItem); reports != 1 {
				t.Errorf("safety reports on the first Issue = %d, want the one report published on its retry", reports)
			}
			if reports := safetyReportsOn(run, second); reports != 1 {
				t.Errorf("safety reports on the second Issue = %d, want its one report", reports)
			}
		})
	})
}

// exhaustedDeliveryReport binds the Run's Issue to Workflow x; the
// consumption of development's result keeps failing, so its result
// delivery exhausts, and fault fails the publications of its safety report.
// It returns the Run two and a half hours after the binding and the
// fault's failed calls.
func exhaustedDeliveryReport(t *testing.T, target faultableTarget, fault fakegithub.Fault) (*scenario.Run, func() int) {
	t.Helper()
	run, maintainer, issue, _, failSaves := faultableRun(t, target, workflowFile(walkingSkeleton))
	fault.Method, fault.Path, fault.Body = http.MethodPost, fmt.Sprintf("/repos/acme/widgets/issues/%d/comments", issue), safetyReportPrefix
	hits := run.GitHub().InjectFault(fault)
	var mutex sync.Mutex
	failures := 0
	failSaves(failingSettlement("development", &mutex, &failures))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	boundedStep(t, run)
	advance(t, run, 30*time.Minute, 5*time.Minute)
	advance(t, run, 2*time.Hour, 15*time.Minute)
	return run, hits
}

// safety-report-transient-permission-failures (V11 nit pass, correctness
// nit 1): GitHub answers a secondary rate limit with a 403 that may carry
// no rate-limit header, only its message, and an installation token that
// expired in flight with a 401. Both are transient for a safety report: it
// is tried again and published once. A 403 that names no rate limit stays
// permanent: one try, no report.
func TestASafetyReportSurvivesTransientPermissionFailures(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fault   fakegithub.Fault
		tries   int
		reports int
	}{
		"expired token (401)": {
			fault: fakegithub.Fault{Status: http.StatusUnauthorized, Message: "Bad credentials", Times: 2},
			tries: 2, reports: 1,
		},
		"secondary rate limit without headers (403)": {
			fault: fakegithub.Fault{Status: http.StatusForbidden, Message: "You have exceeded a secondary rate limit. Please wait a few minutes before you try again.", Times: 2},
			tries: 2, reports: 1,
		},
		"missing permission (403)": {
			fault: fakegithub.Fault{Status: http.StatusForbidden, Message: "Resource not accessible by integration", Times: -1},
			tries: 1, reports: 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			onFaultableTargets(t, func(t *testing.T, target faultableTarget) {
				run, hits := exhaustedDeliveryReport(t, target, tc.fault)
				if tries := hits(); tries != tc.tries {
					t.Errorf("failed publications of the safety report = %d, want %d", tries, tc.tries)
				}
				if reports := safetyReportsOn(run, workItem); reports != tc.reports {
					t.Errorf("safety reports = %d, want %d", reports, tc.reports)
				}
			})
		})
	}
}
