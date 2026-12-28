//go:build integration

package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/store"
)

// TestRepositoryRuntimeContractIsCommittedAtomicallyAndImmutable covers the
// immutable Runtime Profile contract a coordinator records for the Runtime
// Profile its Participants bind to (scripts/qualify-development-guest.sh
// selects this test by name). An invalid contract is rejected and records
// nothing; a valid one is recorded once, a replay is a no-op, and the stored
// resolution keeps its exact contract, including a non-default PID budget.
// The runtime_profile_contracts_immutable trigger refuses to change or
// remove it. A second fresh Participant can bind another repository image
// without migrating state or rebinding the first Participant.
func TestRepositoryRuntimeContractIsCommittedAtomicallyAndImmutable(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	bound, err := compatibilityProfile(t, "b", "amd64").WithEnvironment(compatibilityImage("c"), profile.Platform{OS: "linux", Arch: "amd64"}, []string{"tool-installation"})
	if err != nil {
		t.Fatal(err)
	}
	legacyContract := bound.Contract()
	legacyContract.PIDsLimit = 128
	bound, err = profile.New(legacyContract)
	if err != nil {
		t.Fatal(err)
	}
	baseline := runtimeProfileContractCount(t, pool, ctx)

	if err := database.RecordRuntimeProfileContract(ctx, profile.Profile{}); err == nil {
		t.Fatal("invalid contract was recorded")
	}
	if count := runtimeProfileContractCount(t, pool, ctx); count != baseline {
		t.Fatalf("rejected contract left %d contracts, want %d", count, baseline)
	}
	if _, err := database.RuntimeProfileContract(ctx, bound.Binding()); !errors.Is(err, profile.ErrNotFound) {
		t.Fatalf("unrecorded contract lookup error = %v, want profile.ErrNotFound", err)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		if err := database.RecordRuntimeProfileContract(ctx, bound); err != nil {
			t.Fatalf("RecordRuntimeProfileContract() attempt %d error = %v", attempt, err)
		}
	}
	if count := runtimeProfileContractCount(t, pool, ctx); count != baseline+1 {
		t.Fatalf("recorded contract and its replay left %d contracts, want %d", count, baseline+1)
	}
	content, err := database.RuntimeProfileContract(ctx, bound.Binding())
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := profile.DecodeContract(content, bound.Binding()); err != nil || resolved.Binding() != bound.Binding() || resolved.Contract().PIDsLimit != 128 {
		t.Fatalf("stored immutable resolution: %+v %v", resolved.Contract(), err)
	}
	owner := store.Owner{Kind: fixtureOwnerKind, ID: "runtime-contract-owner"}
	first := store.AgentSessionProvision{Owner: owner, ParticipantID: compatibilityUUID(61, 701), SessionID: compatibilityUUID(62, 701), Runtime: bound.Binding()}
	if err := database.ProvisionAgentSession(ctx, first); err != nil {
		t.Fatalf("ProvisionAgentSession(repository image) error = %v", err)
	}
	participant, err := database.GetAgentParticipant(ctx, first.ParticipantID)
	if err != nil || participant.RuntimeImageDigest != bound.Contract().Image {
		t.Fatalf("Participant lost repository image: %+v %v", participant, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE runtime_profile_contracts SET contract = '{}' WHERE content_sha256 = $1`, bound.ContentSHA256()); err == nil {
		t.Fatal("persisted contract was mutable")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM runtime_profile_contracts WHERE content_sha256 = $1`, bound.ContentSHA256()); err == nil {
		t.Fatal("persisted contract was removable")
	}

	// A second fresh Participant of the same owner selects another image
	// without cross-image state migration or a historical Session upgrade.
	newImage, err := compatibilityProfile(t, "b", "amd64").WithEnvironment(compatibilityImage("d"), bound.Contract().Platform, []string{"tool-installation"})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CheckPendingRuntimeProfileCompatibility(ctx, newImage); err != nil {
		t.Fatalf("fresh Participant admission required migration: %v", err)
	}
	if err := database.RecordRuntimeProfileContract(ctx, newImage); err != nil {
		t.Fatalf("RecordRuntimeProfileContract(new image) error = %v", err)
	}
	second := store.AgentSessionProvision{Owner: owner, ParticipantID: compatibilityUUID(61, 702), SessionID: compatibilityUUID(62, 702), Runtime: newImage.Binding()}
	if err := database.ProvisionAgentSession(ctx, second); err != nil {
		t.Fatalf("independent repository image admission: %v", err)
	}
	if participant, err := database.GetAgentParticipant(ctx, second.ParticipantID); err != nil || participant.RuntimeImageDigest != newImage.Contract().Image {
		t.Fatalf("new image Participant = %+v %v", participant, err)
	}
	for _, original := range []profile.Profile{bound, newImage} {
		stored, err := database.RuntimeProfileContract(ctx, original.Binding())
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := profile.DecodeContract(stored, original.Binding())
		if err != nil || resolved.Contract().PIDsLimit != original.Contract().PIDsLimit {
			t.Fatalf("persisted PID budget changed: %d, %v", resolved.Contract().PIDsLimit, err)
		}
	}
	if newImage.Contract().PIDsLimit != 512 {
		t.Fatalf("fresh Participant retained the old PID default: %d", newImage.Contract().PIDsLimit)
	}
	var originalImage string
	if err := pool.QueryRow(ctx, `SELECT runtime_image_digest FROM agent_participants WHERE id = $1`, first.ParticipantID).Scan(&originalImage); err != nil || originalImage != bound.Contract().Image {
		t.Fatalf("original Participant image changed: %s %v", originalImage, err)
	}
}

func runtimeProfileContractCount(t *testing.T, pool *pgxpool.Pool, ctx context.Context) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM runtime_profile_contracts`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
