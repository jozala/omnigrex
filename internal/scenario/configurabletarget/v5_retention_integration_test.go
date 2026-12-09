//go:build integration

package configurabletarget_test

import (
	"context"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
	"github.com/jozala/omnigrex/internal/store"
)

// Carry-over 7 (V1p r2): Participant retention is per Work Item owner, and a
// reactivation cancels the owner's live retention before it provisions an
// Agent Session, so the collector never removes a Session the resumed
// Attempt uses. The Work Item is in Human Handoff with its retention
// scheduled, as V7 schedules it at a Work Item's end; omnigrex:run resumes
// it, the retention is CANCELLED, and the resumed Attempt completes.
func TestAResumeCancelsTheOwnersParticipantRetention(t *testing.T) {
	var probe *postgrestarget.Probe
	target := func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, workItemReader) {
		var factory scenario.TargetFactory
		factory, probe = postgrestarget.NewProbed(t, observed)
		return factory, func(ctx context.Context) (repository.WorkItem, error) {
			var id string
			if err := probe.Pool().QueryRow(ctx, `SELECT id FROM coordinator_work_items`).Scan(&id); err != nil {
				return repository.WorkItem{}, err
			}
			return probe.Database().CoordinatorRepositories().WorkItems.Get(ctx, id)
		}
	}
	run, maintainer, issue, read := readableRun(t, target, workflowFile(v5ResumeWorkflow))
	handOffDevelopment(t, run, maintainer, issue, read)
	owner := store.Owner{Kind: coordinator.OwnerKind, ID: mustRead(t, read).ID}
	if err := probe.Database().ScheduleParticipantRetention(t.Context(), owner, "v5-handoff", time.Now().Add(7*24*time.Hour)); err != nil {
		t.Fatalf("schedule the owner's Participant retention: %v", err)
	}

	scriptPublication(run, "Wrote the greeting in English.")
	run.AddLabel(maintainer, issue, legacyStartLabel)
	run.Step()
	settle(run)

	var status string
	if err := probe.Pool().QueryRow(t.Context(), `SELECT status FROM participant_retention_generations WHERE owner_kind = $1 AND owner_id = $2`, owner.Kind, owner.ID).Scan(&status); err != nil {
		t.Fatalf("read the owner's retention: %v", err)
	}
	if status != "CANCELLED" {
		t.Errorf("the owner's retention is %s after the resume, want CANCELLED before the resumed Attempt provisioned its Session", status)
	}
	if item := mustRead(t, read); len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Errorf("Attempts = %+v, want the resumed Attempt 2 COMPLETED", item.Attempts)
	}
}
