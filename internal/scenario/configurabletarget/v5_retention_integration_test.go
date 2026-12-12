//go:build integration

package configurabletarget_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
	"github.com/jozala/omnigrex/internal/store"
)

// probedReadableRun starts a readable Run of definition on a probed
// PostgreSQL target.
func probedReadableRun(t *testing.T, definition string) (*scenario.Run, fakegithub.User, int, workItemReader, *postgrestarget.Probe) {
	t.Helper()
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
	run, maintainer, issue, read := readableRun(t, target, workflowFile(definition))
	return run, maintainer, issue, read, probe
}

// Carry-over 7 (V1p r2): Participant retention is per Work Item owner, and a
// reactivation cancels the owner's live retention before it provisions an
// Agent Session, so the collector never removes a Session the resumed
// Attempt uses. The Work Item is in Human Handoff with its retention
// scheduled, as V7 schedules it at a Work Item's end; omnigrex:run resumes
// it, the retention is CANCELLED, and the resumed Attempt completes.
func TestAResumeCancelsTheOwnersParticipantRetention(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, read, probe := probedReadableRun(t, v5ResumeWorkflow)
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

// Decision 8 of the V5 tests: the Work Item's Participants were collected
// while it was in Human Handoff (retention scheduled, as V7 does at a Work
// Item's end, and its collection job authorized and finalized), so the
// developer Participant's identity and Agent Session are state-deleted. The
// maintainer's omnigrex:run resumes development on a new developer
// Participant identity with a fresh Agent Session, and the resumed Turn,
// which remembers nothing of the interrupted work, receives the Change
// Proposal and the Human Handoff record of Attempt 1 as inputs.
func TestAResumeAfterCollectionUsesANewParticipantIdentity(t *testing.T) {
	t.Parallel()
	run, maintainer, issue, read, probe := probedReadableRun(t, v5ResumeWorkflow)
	handOffDevelopment(t, run, maintainer, issue, read)
	handedOff := mustRead(t, read)
	owner := store.Owner{Kind: coordinator.OwnerKind, ID: handedOff.ID}
	if err := probe.Database().ScheduleParticipantRetention(t.Context(), owner, "v5-collected", time.Now().Add(-time.Hour)); err != nil {
		t.Fatalf("schedule the owner's Participant retention: %v", err)
	}
	job, claimed, err := probe.Database().ParticipantCollections().ClaimCollection(t.Context(), "v5-test-collector", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("claim the owner's collection = (%t, %v), want it due", claimed, err)
	}
	targets, err := job.Authorize(t.Context())
	if err != nil {
		t.Fatalf("authorize the collection: %v", err)
	}
	if err := job.Finalize(t.Context(), targets); err != nil {
		t.Fatalf("finalize the collection: %v", err)
	}
	collected := handedOff.Participants[0]
	if session, err := probe.Database().GetAgentSession(t.Context(), collected.SessionID); err != nil || session.Status != "DELETED" {
		t.Fatalf("collected Agent Session = (%+v, %v), want it DELETED before the resume", session, err)
	}

	scriptPublication(run, "Wrote the greeting in English.")
	run.AddLabel(maintainer, issue, legacyStartLabel)
	run.Step()
	settle(run)

	item := mustRead(t, read)
	if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted {
		t.Fatalf("Attempts = %+v, want the resumed Attempt 2 COMPLETED", item.Attempts)
	}
	resumed := item.Attempts[1].Activations[0]
	if resumed.Stage != "development" || resumed.Participant == collected.ID {
		t.Errorf("resumed activation = %+v, want development on a new Participant identity, not the collected %s", resumed, collected.ID)
	}
	index := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool { return participant.ID == resumed.Participant })
	if index < 0 {
		t.Fatalf("Participants = %+v, want the resumed activation's Participant", item.Participants)
	}
	fresh := item.Participants[index]
	if fresh.Profile != baseline.Developer || fresh.SessionID == collected.SessionID || fresh.SessionID == "" {
		t.Errorf("resumed Participant = %+v, want a developer Participant with a fresh Agent Session, not %s", fresh, collected.SessionID)
	}
	if session, err := probe.Database().GetAgentSession(t.Context(), fresh.SessionID); err != nil || session.Status == "DELETED" {
		t.Errorf("fresh Agent Session = (%+v, %v), want it live", session, err)
	}
	want := []string{
		"profile=developer role=DEVELOPER stage=development inputs=[issue #1]",
		"profile=developer role=DEVELOPER stage=development inputs=[issue #1, pull_request #2 at commit-1, handoff of attempt 1]",
	}
	if lines := admissionLines(t, run); !slices.Equal(lines, want) {
		t.Errorf("admissions = %q, want %q: the resumed Turn on a fresh Session receives the Change Proposal and the Handoff record", lines, want)
	}
}
