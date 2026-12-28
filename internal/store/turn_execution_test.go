package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestAgentTurnExecutionExposesOnlyCredentialFreeAuthority(t *testing.T) {
	t.Parallel()
	lease, key := sessionAuthorityLease()
	lease.LeaseExpiresAt = time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	lease.Owner = Owner{Kind: "fixture", ID: "owner-1"}
	turn, err := (&Store{}).agentTurnExecution(lease)
	if err != nil {
		t.Fatal(err)
	}
	if got := turn.Authority(); got != (execution.TurnAuthority{Key: key, ControlRevision: 5}) {
		t.Fatalf("Authority() = %#v", got)
	}
	if got := turn.Correlation(); got.WorkflowID != "owner-1" || got.RetryOfTurnID != "" {
		t.Fatalf("Correlation() = %#v", got)
	}
	for _, rendered := range []string{fmt.Sprint(turn), fmt.Sprintf("%#v", turn), fmt.Sprintf("%+v", turn)} {
		if strings.Contains(rendered, "owner-token-secret") || strings.Contains(rendered, "job-lease-secret") {
			t.Fatalf("formatted Turn binding leaks a lease token: %q", rendered)
		}
	}
	for _, invalid := range []func(*AgentTurnLease){
		func(lease *AgentTurnLease) { lease.OwnerID = "" },
		func(lease *AgentTurnLease) { lease.OwnerToken = "" },
		func(lease *AgentTurnLease) { lease.LeaseExpiresAt = time.Time{} },
	} {
		mutated := lease
		invalid(&mutated)
		if _, err := (&Store{}).agentTurnExecution(mutated); !errors.Is(err, turnexecution.ErrInvalidLaunchRequest) {
			t.Fatalf("agentTurnExecution() with an incomplete lease error = %v, want ErrInvalidLaunchRequest", err)
		}
	}
}

func TestTurnExecutionErrorClassifiesLostAuthorityAndUnsettledMutations(t *testing.T) {
	t.Parallel()
	lost := TurnExecutionError(fmt.Errorf("refresh: %w", ErrAgentTurnFenceLost))
	if !errors.Is(lost, execution.ErrAuthorityLost) || !errors.Is(lost, ErrAgentTurnFenceLost) || lost.Error() != "refresh: agent turn fence lost" {
		t.Fatalf("TurnExecutionError(fence lost) = %v", lost)
	}
	unsettled := TurnExecutionError(ErrAgentTurnMutationsUnsettled)
	if !errors.Is(unsettled, turnexecution.ErrMutationsUnsettled) || !errors.Is(unsettled, ErrAgentTurnMutationsUnsettled) ||
		errors.Is(unsettled, execution.ErrAuthorityLost) || unsettled.Error() != ErrAgentTurnMutationsUnsettled.Error() {
		t.Fatalf("TurnExecutionError(unsettled) = %v", unsettled)
	}
	other := errors.New("database unavailable")
	if TurnExecutionError(other) != other || TurnExecutionError(nil) != nil {
		t.Fatal("TurnExecutionError changed an unclassified error")
	}
}

func TestStopJobErrorClassifiesLostJobLeaseAndRecoveryFence(t *testing.T) {
	t.Parallel()
	for _, lost := range []error{ErrJobLeaseLost, ErrAgentTurnRecoveryFenceLost} {
		classified := StopJobError(fmt.Errorf("heartbeat: %w", lost))
		if !errors.Is(classified, execution.ErrAuthorityLost) || !errors.Is(classified, lost) || classified.Error() != "heartbeat: "+lost.Error() {
			t.Fatalf("StopJobError(%v) = %v", lost, classified)
		}
	}
	other := errors.New("Docker unavailable")
	if StopJobError(other) != other || StopJobError(nil) != nil {
		t.Fatal("StopJobError changed an unclassified error")
	}
}

func staleRuntimeStopLease() JobLease {
	return JobLease{Job: Job{
		JobSpec: JobSpec{
			Queue: AgentTurnRecoveryQueue, Kind: StopStaleRuntimeJobKind,
			AgentParticipantID: "10000000-0000-4000-8000-000000000001",
			AgentSessionID:     "20000000-0000-4000-8000-000000000001",
			AgentTurnID:        "30000000-0000-4000-8000-000000000001",
			ExecutionEpoch:     7,
		},
		ID: "40000000-0000-4000-8000-000000000001", Status: JobLeased,
		AttemptCount: 1, LeaseOwner: "runtime-stop-worker", LeaseToken: "50000000-0000-4000-8000-000000000001",
	}, Attempt: 1}
}

func TestStaleRuntimeStopKeyIsTheExactStoppedExecution(t *testing.T) {
	t.Parallel()
	lease := staleRuntimeStopLease()
	key, err := staleRuntimeStopJob(lease).Key()
	if err != nil {
		t.Fatal(err)
	}
	if key != (execution.Key{AssignmentID: lease.AgentParticipantID, AgentSessionID: lease.AgentSessionID, AgentTurnID: lease.AgentTurnID, ExecutionEpoch: 7}) {
		t.Fatalf("Key() = %#v", key)
	}
	for _, rendered := range []string{fmt.Sprint(staleRuntimeStopJob(lease)), fmt.Sprintf("%#v", staleRuntimeStopJob(lease))} {
		if strings.Contains(rendered, lease.LeaseToken) {
			t.Fatalf("formatted stop job leaks its lease token: %q", rendered)
		}
	}
}

func TestStaleRuntimeStopRejectsInvalidJobIdentityWithoutExposingIt(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*JobLease){
		"queue":       func(lease *JobLease) { lease.Queue = "agent-turn-execution" },
		"kind":        func(lease *JobLease) { lease.Kind = "PREPARE_AGENT_TURN" },
		"participant": func(lease *JobLease) { lease.AgentParticipantID = "invalid-participant" },
		"session":     func(lease *JobLease) { lease.AgentSessionID = "invalid-session" },
		"turn":        func(lease *JobLease) { lease.AgentTurnID = "invalid-turn" },
		"epoch":       func(lease *JobLease) { lease.ExecutionEpoch = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			lease := staleRuntimeStopLease()
			mutate(&lease)
			_, err := staleRuntimeStopJob(lease).Key()
			if err == nil {
				t.Fatal("Key() error = nil, want invalid identity")
			}
			if strings.Contains(err.Error(), "invalid-") {
				t.Fatalf("Key() error exposes invalid identity: %v", err)
			}
		})
	}
}

func staleRuntimeStopJob(lease JobLease) turnexecution.StopJob {
	return &staleRuntimeStop{store: &Store{}, lease: lease}
}

func TestRecoveryErrorClassifiesUnexpiredExecutionAndLostAuthority(t *testing.T) {
	t.Parallel()
	unexpired := RecoveryError(fmt.Errorf("recover: %w", ErrAgentTurnNotExpired))
	if !errors.Is(unexpired, turnexecution.ErrExecutionNotExpired) || !errors.Is(unexpired, ErrAgentTurnNotExpired) ||
		errors.Is(unexpired, execution.ErrAuthorityLost) || unexpired.Error() != "recover: "+ErrAgentTurnNotExpired.Error() {
		t.Fatalf("RecoveryError(not expired) = %v", unexpired)
	}
	lost := RecoveryError(ErrAgentTurnFenceLost)
	if !errors.Is(lost, execution.ErrAuthorityLost) || errors.Is(lost, turnexecution.ErrExecutionNotExpired) {
		t.Fatalf("RecoveryError(fence lost) = %v", lost)
	}
	other := errors.New("database unavailable")
	if RecoveryError(other) != other || RecoveryError(nil) != nil {
		t.Fatal("RecoveryError changed an unclassified error")
	}
}

func TestRuntimeDispositionProjectsEveryLedgerDisposition(t *testing.T) {
	t.Parallel()
	for ledger, neutral := range map[AgentTurnRuntimeDisposition]turnexecution.RuntimeDisposition{
		AgentTurnRuntimeActive: turnexecution.RuntimeActive, AgentTurnRuntimeLive: turnexecution.RuntimeLive,
		AgentTurnRuntimeExpired: turnexecution.RuntimeExpired, AgentTurnRuntimeRecovery: turnexecution.RuntimeRecovery,
		AgentTurnRuntimeTerminal: turnexecution.RuntimeTerminal, "UNKNOWN": "UNKNOWN",
	} {
		if got := runtimeDisposition(ledger); got != neutral {
			t.Fatalf("runtimeDisposition(%s) = %s, want %s", ledger, got, neutral)
		}
	}
}
