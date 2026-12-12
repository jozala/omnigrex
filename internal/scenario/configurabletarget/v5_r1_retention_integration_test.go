//go:build integration

package configurabletarget_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/store"
)

// D7 (V5 review fix round 1): the cancellation of the Work Item's Participant
// retention takes effect only with the new Attempt that commits. Development
// opened a Change Proposal but never declared it, so the resume reads the
// branch's Pull Requests to adopt it; that read fails twice. The resume then
// started no Attempt, and the owner's retention is still SCHEDULED: the
// collector may still collect what no Attempt uses. The retried delivery
// resumes, and only then is the retention CANCELLED.
func TestAFailedResumeKeepsTheOwnersParticipantRetention(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, read, probe := probedReadableRun(t, v5ResumeWorkflow)
	handOffDevelopment(t, run, maintainer, issue, read)
	owner := store.Owner{Kind: coordinator.OwnerKind, ID: mustRead(t, read).ID}
	if err := probe.Database().ScheduleParticipantRetention(t.Context(), owner, "v5-r1-handoff", time.Now().Add(7*24*time.Hour)); err != nil {
		t.Fatalf("schedule the owner's Participant retention: %v", err)
	}
	status := func() string {
		t.Helper()
		var status string
		if err := probe.Pool().QueryRow(context.Background(), `SELECT status FROM participant_retention_generations WHERE owner_kind = $1 AND owner_id = $2`, owner.Kind, owner.ID).Scan(&status); err != nil {
			t.Fatalf("read the owner's retention: %v", err)
		}
		return status
	}

	run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/pulls", Status: http.StatusBadGateway, Times: 2})
	scriptPublication(run, "Wrote the greeting in English.")
	run.AddLabel(maintainer, issue, legacyStartLabel)
	stepTolerating(t, run)
	if item := mustRead(t, read); len(item.Attempts) != 1 {
		t.Fatalf("Attempts = %+v, want no Attempt 2 while the adoption read fails", item.Attempts)
	}
	if got := status(); got != "SCHEDULED" {
		t.Errorf("the owner's retention is %s after a resume that started no Attempt, want it still SCHEDULED", got)
	}

	for range 6 {
		run.AdvanceClock(2 * time.Second)
		stepTolerating(t, run)
	}
	settle(run)
	if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %+v, want the retried resume's Attempt 2 COMPLETED", item.Attempts)
	}
	if got := status(); got != "CANCELLED" {
		t.Errorf("the owner's retention is %s after the resumed Attempt, want CANCELLED", got)
	}
}
