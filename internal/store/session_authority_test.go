package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
)

func sessionAuthorityLease() (AgentTurnLease, execution.Key) {
	lease := AgentTurnLease{
		AgentTurn: AgentTurn{AgentSessionID: "session", ControlRevision: 5, ID: "turn", AgentParticipantID: "participant", ExecutionEpoch: 3},
		JobLease:  JobLease{Job: Job{LeaseToken: "job-lease-secret", JobSpec: JobSpec{AgentParticipantID: "participant", AgentSessionID: "session", AgentTurnID: "turn", ExecutionEpoch: 3}}},
		OwnerID:   "owner", OwnerToken: "owner-token-secret",
		RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
	}
	return lease, execution.Key{AssignmentID: "participant", AgentSessionID: "session", AgentTurnID: "turn", ExecutionEpoch: 3, RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2"}
}

func TestAgentTurnSessionExposesOnlyCredentialFreeAuthority(t *testing.T) {
	t.Parallel()
	lease, key := sessionAuthorityLease()
	turn, err := (&Store{}).AgentTurnSession(lease, key)
	if err != nil {
		t.Fatal(err)
	}
	if got := turn.Authority(); got != (execution.TurnAuthority{Key: key, ControlRevision: 5}) {
		t.Fatalf("Authority() = %#v", got)
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if formatted := fmt.Sprintf(format, turn); strings.Contains(formatted, "secret") {
			t.Fatalf("formatting %s exposes lease material: %s", format, formatted)
		}
	}
}

func TestAgentTurnSessionRejectsLeaseOutsideExecutionIdentity(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*AgentTurnLease, *execution.Key){
		"other Turn":             func(_ *AgentTurnLease, key *execution.Key) { key.AgentTurnID = "other" },
		"other Session":          func(_ *AgentTurnLease, key *execution.Key) { key.AgentSessionID = "other" },
		"other Participant":      func(_ *AgentTurnLease, key *execution.Key) { key.AssignmentID = "other" },
		"other epoch":            func(_ *AgentTurnLease, key *execution.Key) { key.ExecutionEpoch++ },
		"other Runtime Profile":  func(_ *AgentTurnLease, key *execution.Key) { key.RuntimeProfileVersion = "v3" },
		"job for another Turn":   func(lease *AgentTurnLease, _ *execution.Key) { lease.JobLease.AgentTurnID = "other" },
		"job for another epoch":  func(lease *AgentTurnLease, _ *execution.Key) { lease.JobLease.ExecutionEpoch++ },
		"job for other Session":  func(lease *AgentTurnLease, _ *execution.Key) { lease.JobLease.AgentSessionID = "other" },
		"job for other assignee": func(lease *AgentTurnLease, _ *execution.Key) { lease.JobLease.AgentParticipantID = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			lease, key := sessionAuthorityLease()
			mutate(&lease, &key)
			if turn, err := (&Store{}).AgentTurnSession(lease, key); !errors.Is(err, session.ErrTurnIdentityMismatch) || turn != nil {
				t.Fatalf("AgentTurnSession() = (%v, %v), want identity mismatch", turn, err)
			}
		})
	}
}

func TestAgentTurnSessionClassifiesFenceLossWithoutChangingIt(t *testing.T) {
	t.Parallel()
	// Malformed lease material loses the fence before any database access.
	lease, key := sessionAuthorityLease()
	turn, err := (&Store{}).AgentTurnSession(lease, key)
	if err != nil {
		t.Fatal(err)
	}
	for name, operation := range map[string]func() error{
		"validate":       func() error { return turn.Validate(t.Context()) },
		"reserve":        func() error { _, err := turn.ReserveRuntime(t.Context()); return err },
		"prompt fence":   func() error { return turn.ValidatePromptFence(t.Context(), "session") },
		"bound sentinel": func() error { return AuthorityError(ErrAgentTurnFenceLost) },
	} {
		err := operation()
		if !errors.Is(err, ErrAgentTurnFenceLost) || !errors.Is(err, execution.ErrAuthorityLost) || err.Error() != ErrAgentTurnFenceLost.Error() {
			t.Errorf("%s error = %v, want concrete fence loss classified as authority loss", name, err)
		}
	}
	other := errors.New("dependency unavailable")
	if err := AuthorityError(other); err != other {
		t.Fatalf("AuthorityError() reclassified %v as %v", other, err)
	}
}

func TestHumanPromptLeaseClassifiesExactAdmissionLoss(t *testing.T) {
	t.Parallel()
	lease := &boundHumanPromptLease{store: &Store{}, lease: HumanPromptLease{AgentSessionID: "not-a-uuid", Token: "token-secret"}}
	for name, operation := range map[string]func() error{
		"heartbeat": func() error { return lease.Heartbeat(t.Context(), 1) },
		"release":   func() error { return lease.Release(t.Context()) },
	} {
		err := operation()
		if !errors.Is(err, ErrHumanPromptLeaseLost) || !errors.Is(err, session.ErrHumanPromptLeaseLost) || err.Error() != ErrHumanPromptLeaseLost.Error() {
			t.Errorf("%s error = %v, want concrete lease loss classified neutrally", name, err)
		}
	}
	for _, format := range []string{"%v", "%+v", "%#v"} {
		if formatted := fmt.Sprintf(format, lease); strings.Contains(formatted, "secret") {
			t.Fatalf("formatting %s exposes the admission token: %s", format, formatted)
		}
	}
}

func TestSessionRecordProjectsCoordinationState(t *testing.T) {
	t.Parallel()
	for status, want := range map[AgentSessionStatus]session.Status{AgentSessionCreating: session.StatusCreating, AgentSessionActive: session.StatusActive, AgentSessionRetained: session.StatusRetained} {
		if got := (AgentSession{Status: status}).SessionRecord().Status; got != want {
			t.Errorf("Status %s projected as %s", status, got)
		}
	}
	for owner, want := range map[SessionControlOwner]session.ControlOwner{SessionControlAutomation: session.ControlAutomation, SessionControlHuman: session.ControlHuman} {
		if got := (AgentSession{ControlOwner: owner}).SessionRecord().ControlOwner; got != want {
			t.Errorf("ControlOwner %s projected as %s", owner, got)
		}
	}
	durable := AgentSession{ID: "session", AgentParticipantID: "participant", RuntimeSessionID: "runtime", RuntimeCapabilities: []byte(`{"history_replay":true}`),
		RuntimeProfileContentSHA256: "profile", RuntimeImageDigest: "image", ControlRevision: 4, NextExecutionEpoch: 6, HumanPromptToken: "token-secret"}
	record := durable.SessionRecord()
	if record.ID != "session" || record.ParticipantID != "participant" || record.RuntimeSessionID != "runtime" || string(record.RuntimeCapabilities) != `{"history_replay":true}` ||
		record.RuntimeProfileContentSHA256 != "profile" || record.RuntimeImageDigest != "image" || record.ControlRevision != 4 || record.NextExecutionEpoch != 6 {
		t.Fatalf("SessionRecord() = %#v", record)
	}
}
