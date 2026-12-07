package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

const clockRoute turnexecution.ResultRoute = "CLOCK_TEST"

// refusingApplications refuses every claimed Turn, which leaves the claim to
// expire into recovery as a lost worker does.
type refusingApplications struct{}

func (refusingApplications) Bind(memory.Execution) (turnexecution.TurnApplication, error) {
	return nil, errors.New("refused")
}

type manualClock struct{ now time.Time }

func (clock *manualClock) Now() time.Time { return clock.now }

func newClockPlatform(t *testing.T, clock *manualClock) *memory.Platform {
	t.Helper()
	platform, err := memory.New(memory.Config{Routes: []turnexecution.ResultRoute{clockRoute}, Applications: refusingApplications{}, Now: clock.Now})
	if err != nil {
		t.Fatalf("memory.New() error = %v", err)
	}
	if err := platform.ProvisionSession(memory.Session{
		ParticipantID: "50000000-0000-4000-8000-000000000001", SessionID: "60000000-0000-4000-8000-000000000001",
		Runtime: runtimeprofile.Binding{Name: "test", Version: "v1", ContentSHA256: "content", Image: "image"},
	}); err != nil {
		t.Fatalf("ProvisionSession() error = %v", err)
	}
	return platform
}

func submitClockRequest(t *testing.T, platform *memory.Platform, id string) {
	t.Helper()
	if _, err := platform.Submit(context.Background(), turnexecution.TurnRequest{
		ID: id, SessionID: "60000000-0000-4000-8000-000000000001", Intent: []byte(`{}`), Capabilities: []string{"tool"}, Route: clockRoute,
	}); err != nil {
		t.Fatalf("Submit(%s) error = %v", id, err)
	}
}

// The injected clock, never the wall clock, decides when an execution lease
// expires into recovery.
func TestInjectedClockGovernsExecutionLeaseExpiry(t *testing.T) {
	clock := &manualClock{now: time.Date(2026, time.January, 5, 9, 0, 0, 0, time.UTC)}
	platform := newClockPlatform(t, clock)
	submitClockRequest(t, platform, "lease")
	if _, claimed, err := platform.Claim(context.Background(), "worker", time.Minute, 1); claimed || err == nil {
		t.Fatalf("Claim() = (%t, %v), want the refused binding error", claimed, err)
	}

	clock.now = clock.now.Add(time.Minute - time.Nanosecond)
	if recovered, err := platform.RecoverNextExpired(context.Background()); recovered || err != nil {
		t.Fatalf("RecoverNextExpired() before the lease expired = (%t, %v), want nothing", recovered, err)
	}
	clock.now = clock.now.Add(time.Nanosecond)
	if recovered, err := platform.RecoverNextExpired(context.Background()); !recovered || err != nil {
		t.Fatalf("RecoverNextExpired() once the lease expired = (%t, %v), want the execution recovered", recovered, err)
	}
}

// A released result delivery becomes claimable again only when the injected
// clock reaches its retry delay.
func TestInjectedClockGovernsResultRedelivery(t *testing.T) {
	clock := &manualClock{now: time.Date(2026, time.January, 5, 9, 0, 0, 0, time.UTC)}
	platform := newClockPlatform(t, clock)
	submitClockRequest(t, platform, "cancelled")
	if _, err := platform.Cancel(context.Background(), "cancelled"); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	delivery, claimed, err := platform.ClaimResult(context.Background(), clockRoute, "consumer", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimResult() = (%t, %v), want the cancelled result", claimed, err)
	}
	if err := delivery.Release(context.Background(), errors.New("retry"), 10*time.Minute); err != nil {
		t.Fatalf("Release() error = %v", err)
	}

	clock.now = clock.now.Add(10*time.Minute - time.Nanosecond)
	if _, claimed, err := platform.ClaimResult(context.Background(), clockRoute, "consumer", time.Minute); claimed || err != nil {
		t.Fatalf("ClaimResult() before the retry delay = (%t, %v), want nothing", claimed, err)
	}
	clock.now = clock.now.Add(time.Nanosecond)
	if _, claimed, err := platform.ClaimResult(context.Background(), clockRoute, "consumer", time.Minute); !claimed || err != nil {
		t.Fatalf("ClaimResult() at the retry delay = (%t, %v), want the result again", claimed, err)
	}
}
