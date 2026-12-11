package coordinator_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// fakeExhaustions are exhaustion notices of the harness's route, which
// return a notice until it is acknowledged, except while it waits for a
// retry.
type fakeExhaustions struct {
	mutex        sync.Mutex
	pending      []turnexecution.ExhaustedJob
	notBefore    map[string]time.Time
	acknowledged []string
}

func (exhaustions *fakeExhaustions) notify(job turnexecution.ExhaustedJob) {
	exhaustions.mutex.Lock()
	defer exhaustions.mutex.Unlock()
	exhaustions.pending = append(exhaustions.pending, job)
}

func (exhaustions *fakeExhaustions) NextExhaustion(_ context.Context, got turnexecution.ResultRoute, now time.Time) (turnexecution.ExhaustedJob, bool, error) {
	exhaustions.mutex.Lock()
	defer exhaustions.mutex.Unlock()
	if got != route {
		return turnexecution.ExhaustedJob{}, false, nil
	}
	for _, job := range exhaustions.pending {
		if !exhaustions.notBefore[job.ID].After(now) {
			return job, true, nil
		}
	}
	return turnexecution.ExhaustedJob{}, false, nil
}

func (exhaustions *fakeExhaustions) RetryExhaustion(_ context.Context, _ turnexecution.ResultRoute, jobID string, tries int, notBefore time.Time) error {
	exhaustions.mutex.Lock()
	defer exhaustions.mutex.Unlock()
	for index, job := range exhaustions.pending {
		if job.ID == jobID && job.Tries == tries-1 {
			exhaustions.pending[index].Tries = tries
			if exhaustions.notBefore == nil {
				exhaustions.notBefore = map[string]time.Time{}
			}
			exhaustions.notBefore[jobID] = notBefore
		}
	}
	return nil
}

func (exhaustions *fakeExhaustions) AcknowledgeExhaustion(_ context.Context, _ turnexecution.ResultRoute, jobID string) error {
	exhaustions.mutex.Lock()
	defer exhaustions.mutex.Unlock()
	exhaustions.pending = slices.DeleteFunc(exhaustions.pending, func(job turnexecution.ExhaustedJob) bool { return job.ID == jobID })
	exhaustions.acknowledged = append(exhaustions.acknowledged, jobID)
	return nil
}

// withExhaustions recomposes the harness's coordinator with exhaustions.
func (h *harness) withExhaustions() *fakeExhaustions {
	h.t.Helper()
	exhaustions := &fakeExhaustions{}
	config := h.config
	config.Core.Exhaustions = exhaustions
	if err := h.recompose(config); err != nil {
		h.t.Fatalf("compose the coordinator with exhaustion notices: %v", err)
	}
	return exhaustions
}

// reportAll runs ReportExhaustions until no notice is left.
func (h *harness) reportAll() {
	h.t.Helper()
	for range 10 {
		reported, err := h.coordinator.ReportExhaustions(context.Background())
		if err != nil {
			h.t.Fatalf("ReportExhaustions() error = %v", err)
		}
		if !reported {
			return
		}
	}
	h.t.Fatal("ReportExhaustions never ran out of notices")
}

// An exhausted mutation reconciliation Job of a running Turn (decision
// 0074, slice V11) is reported once on the Issue, keyed by the Job: a
// notice of the same Job again, as after a failed acknowledgment, reports
// nothing more, and the Attempt and its activation stay as they were.
func TestAnExhaustedMutationReconciliationIsReportedOnce(t *testing.T) {
	h := newHarness(t)
	exhaustions := h.withExhaustions()
	issue := h.openIssue()
	request := h.bind(issue)
	before := len(h.developerComments(issue))
	job := turnexecution.ExhaustedJob{
		ID: "6a1e0000-0000-4000-8000-000000000001", Kind: turnexecution.ExhaustedMutationReconciliation,
		RequestID: request.ID, Diagnostic: "the GitHub API is unavailable",
	}
	exhaustions.notify(job)
	h.reportAll()
	exhaustions.notify(job)
	h.reportAll()

	comments := h.developerComments(issue)[before:]
	if len(comments) != 1 {
		t.Fatalf("safety reports = %q, want one", comments)
	}
	for _, want := range []string{"reconcile the GitHub changes of an interrupted Agent Turn", "keeps retrying", "operation=safety-report-" + job.ID} {
		if !strings.Contains(comments[0], want) {
			t.Errorf("safety report %q does not contain %q", comments[0], want)
		}
	}
	if !slices.Equal(exhaustions.acknowledged, []string{job.ID, job.ID}) {
		t.Errorf("acknowledged notices = %q, want the Job's notice each time", exhaustions.acknowledged)
	}
	// A Turn request's identity starts with its Work Item's.
	workItem, _, _ := strings.Cut(request.ID, ".")
	item, err := h.workItems.Get(context.Background(), workItem)
	if err != nil {
		t.Fatal(err)
	}
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptActive ||
		len(item.Attempts[0].Activations) != 1 || item.Attempts[0].Activations[0].State != repository.ActivationActive {
		t.Errorf("Attempts = %+v, want the one Attempt and its activation ACTIVE, unchanged by the report", item.Attempts)
	}
}

// Nothing is reported for an exhausted Job of a Turn that the closure of
// its Issue owns: the closure cancelled its Attempt. The notice is still
// acknowledged.
func TestAnExhaustedJobUnderClosureIsNotReported(t *testing.T) {
	h := newHarness(t)
	exhaustions := h.withExhaustions()
	issue := h.openIssue()
	request := h.bind(issue)
	if err := h.github.CloseIssue(h.maintainer, issue); err != nil {
		t.Fatal(err)
	}
	closed := h.lastDelivery("issues", "closed")
	if err := h.complete(h.claim(closed), h.normalized(closed), 1); err != nil {
		t.Fatalf("Complete() of the closure error = %v", err)
	}
	before := len(h.developerComments(issue))
	job := turnexecution.ExhaustedJob{
		ID: "6a1e0000-0000-4000-8000-000000000002", Kind: turnexecution.ExhaustedMutationReconciliation, RequestID: request.ID,
	}
	exhaustions.notify(job)
	h.reportAll()

	if comments := h.developerComments(issue)[before:]; len(comments) != 0 {
		t.Errorf("comments = %q, want no safety report while the closure owns the Turn", comments)
	}
	if !slices.Equal(exhaustions.acknowledged, []string{job.ID}) {
		t.Errorf("acknowledged notices = %q, want the Job's notice", exhaustions.acknowledged)
	}
}
