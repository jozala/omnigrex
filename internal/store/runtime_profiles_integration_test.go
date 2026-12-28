//go:build integration

package store_test

import (
	"context"

	"errors"

	"strings"
	"testing"
	"time"

	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/store"
)

func TestProtectedRuntimeBindingsRemainUntilCollectionFinalization(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	binding := protectedTestBinding("a", "1")
	fixture := seedAgentSessionWithRuntimeBindings(t, pool, 61, binding, binding)

	assertProtectedBindings(t, database, ctx, []runtimeprofile.Binding{binding})
	scheduleRetention(t, database, ctx, fixture.owner, "protected-retention", time.Now())
	collection := claimCollection(t, database, ctx, "protected-collector")
	authorized, err := collection.Authorize(ctx)
	if err != nil {
		t.Fatalf("Authorize() error = %v", err)
	}
	assertProtectedBindings(t, database, ctx, []runtimeprofile.Binding{binding})
	if err := collection.Finalize(ctx, authorized[:1]); !errors.Is(err, store.ErrParticipantCollectionIncomplete) {
		t.Fatalf("partial Finalize() error = %v", err)
	}
	assertProtectedBindings(t, database, ctx, []runtimeprofile.Binding{binding})

	if err := collection.Finalize(ctx, authorized); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	assertProtectedBindings(t, database, ctx, nil)
}

func TestProtectedRuntimeBindingsIncludeDistinctActiveAndRetainedDigests(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	activeBinding := protectedTestBinding("b", "2")
	retainedBinding := protectedTestBinding("c", "3")
	seedAgentSessionWithRuntimeBindings(t, pool, 62, activeBinding, activeBinding)
	retained := seedAgentSessionWithRuntimeBindings(t, pool, 63, retainedBinding, retainedBinding)
	scheduleRetention(t, database, ctx, retained.owner, "retained-digest", time.Now().Add(24*time.Hour))
	assertProtectedBindings(t, database, ctx, []runtimeprofile.Binding{activeBinding, retainedBinding})
}

func TestProtectedRuntimeBindingsRejectInconsistentAssignmentAndSession(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assignment := protectedTestBinding("d", "4")
	session := protectedTestBinding("e", "5")
	seedAgentSessionWithRuntimeBindings(t, pool, 64, assignment, session)

	if _, err := database.ListProtectedRuntimeBindings(ctx); !errors.Is(err, store.ErrProtectedRuntimeConfigurationConflict) {
		t.Fatalf("ListProtectedRuntimeBindings() error = %v, want configuration conflict", err)
	}
}

func TestProtectedRuntimeBindingsRejectMutableTagsAndLocalImageIDs(t *testing.T) {
	t.Parallel()
	for index, image := range []string{
		"registry.example/omnigrex/pi:latest",
		"sha256:" + strings.Repeat("f", 64),
	} {
		t.Run(image[:6], func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			binding := protectedTestBinding("f", "6")
			binding.Image = image
			seedAgentSessionWithRuntimeBindings(t, pool, 65+index, binding, binding)
			if _, err := database.ListProtectedRuntimeBindings(ctx); !errors.Is(err, store.ErrProtectedRuntimeConfigurationConflict) {
				t.Fatalf("ListProtectedRuntimeBindings() error = %v, want configuration conflict", err)
			}
		})
	}
}

func protectedTestBinding(hashDigit, imageDigit string) runtimeprofile.Binding {
	return runtimeprofile.Binding{
		Name: "pi-rpc", Version: "v2", ContentSHA256: strings.Repeat(hashDigit, 64),
		Image: "registry.example/omnigrex/pi@sha256:" + strings.Repeat(imageDigit, 64),
	}
}

func assertProtectedBindings(t *testing.T, database *store.Store, ctx context.Context, want []runtimeprofile.Binding) {
	t.Helper()
	got, err := database.ListProtectedRuntimeBindings(ctx)
	if err != nil {
		t.Fatalf("ListProtectedRuntimeBindings() error = %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("ListProtectedRuntimeBindings() = %#v, want %#v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("ListProtectedRuntimeBindings()[%d] = %#v, want %#v", index, got[index], want[index])
		}
	}
}
