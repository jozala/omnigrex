package microsandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	piresources "github.com/jozala/omnigrex/agent/pi"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/profile"
)

func goldenLaunchRequest(t *testing.T, backend *Backend) execution.Request {
	t.Helper()
	request := testRequest()
	request.Key.RuntimeProfileName = "pi-rpc"
	request.GoldenResources = true
	request.GoldenResourceContract = piresources.CandidateContract("amd64")
	request.WorkingDir = "/workspace"
	for _, resource := range []string{"workspace", "state", "mise", "tool-data"} {
		request.Attachments = append(request.Attachments, execution.Attachment{Resource: resource, Target: "/" + resource})
		if err := os.MkdirAll(backend.location(request.Key, resource), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return request
}

func TestGoldenLaunchReusesSuccessfulQualification(t *testing.T) {
	backend, driver, ledger := testBackend(t)
	request := goldenLaunchRequest(t, backend)
	for turn := int64(1); turn <= 2; turn++ {
		request.Key.ExecutionEpoch = turn
		engine, err := backend.New(request, ledger)
		if err != nil {
			t.Fatal(err)
		}
		process, err := engine.Create(context.Background(), request, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if err := process.Remove(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if driver.creates != 3 {
		t.Fatalf("two Turn VMs should share one diagnostic VM; creates=%d, want 3", driver.creates)
	}
}

func launchContract(request execution.Request) profile.Contract {
	return profile.Contract{Name: request.Key.RuntimeProfileName, Image: request.Image,
		Platform:               profile.Platform{OS: request.Platform.OS, Arch: request.Platform.Architecture},
		GoldenResourceContract: request.GoldenResourceContract}
}

func TestLaunchQualificationInvalidatesChangedBindingsAndRestart(t *testing.T) {
	for _, change := range []string{"image", "inventory", "platform", "runtime", "restart"} {
		t.Run(change, func(t *testing.T) {
			backend, driver, ledger := testBackend(t)
			contract := launchContract(goldenLaunchRequest(t, backend))
			if err := backend.qualifyLaunch(context.Background(), contract); err != nil {
				t.Fatal(err)
			}
			var want error
			switch change {
			case "image":
				contract.Image = "registry.example/other@sha256:" + strings.Repeat("a", 64)
			case "inventory":
				var inventory piresources.ResourceContract
				if err := json.Unmarshal(contract.GoldenResourceContract, &inventory); err != nil {
					t.Fatal(err)
				}
				inventory.NodeVersion = "v24.13.0"
				contract.GoldenResourceContract, _ = json.Marshal(inventory)
			case "platform":
				contract.Platform.Arch = "arm64"
				want = execution.ErrInvalidSpec
			case "runtime":
				contract.Name = "unsupported"
			case "restart":
				// Same native inventory and paths, but a new orchestrator's Backend has
				// no remembered qualifications. The journal cannot restore a pass.
				backend = &Backend{options: backend.options, platform: driver, ledger: ledger, inputs: newInputBindings()}
			}
			err := backend.qualifyLaunch(context.Background(), contract)
			if change == "runtime" {
				if err == nil || !strings.Contains(err.Error(), "unsupported golden-image runtime") {
					t.Fatal(err)
				}
			} else if !errors.Is(err, want) {
				t.Fatalf("qualification=%v, want %v", err, want)
			}
			expected := 2
			if change == "platform" {
				expected = 1
			} // Rejected before native dispatch.
			if driver.creates != expected {
				t.Fatalf("creates=%d, want %d", driver.creates, expected)
			}
		})
	}
}

func TestFailedLaunchQualificationIsRetried(t *testing.T) {
	for _, failure := range []string{"create", "execute", "stop", "remove", "cancel", "deadline"} {
		t.Run(failure, func(t *testing.T) {
			backend, base, _ := testBackend(t)
			contract := launchContract(goldenLaunchRequest(t, backend))
			driver := &qualificationPlatformFake{fakePlatform: base}
			backend.platform = driver
			cause := errors.New("qualification failed")
			switch failure {
			case "create":
				driver.createErr = cause
			case "execute":
				driver.err = cause
			case "stop":
				driver.stopErr = cause
			case "remove":
				driver.removeErr = cause
			case "cancel":
				driver.err = context.Canceled
				cause = context.Canceled
			case "deadline":
				driver.err = context.DeadlineExceeded
				cause = context.DeadlineExceeded
			}
			if err := backend.qualifyLaunch(context.Background(), contract); !errors.Is(err, cause) {
				t.Fatal(err)
			}
			driver.createErr, driver.err, driver.stopErr, driver.removeErr = nil, nil, nil, nil
			if err := backend.qualifyLaunch(context.Background(), contract); err != nil {
				t.Fatal(err)
			}
			if err := backend.qualifyLaunch(context.Background(), contract); err != nil {
				t.Fatal(err)
			}
			if driver.creates != 2 {
				t.Fatalf("failure should be retried once, then remembered; creates=%d", driver.creates)
			}
		})
	}
}

func TestExplicitDiagnosticsDoNotReuseLaunchQualification(t *testing.T) {
	backend, driver, _ := testBackend(t)
	contract := launchContract(goldenLaunchRequest(t, backend))
	if err := backend.qualifyLaunch(context.Background(), contract); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		probe, err := backend.diagnosticContract(context.Background(), contract, contract.Image, 256<<20, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := probe.Remove(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if driver.creates != 3 || len(driver.resources) != 0 {
		t.Fatalf("explicit diagnostics should each run and be removed; creates=%d resources=%d", driver.creates, len(driver.resources))
	}
}

type unavailableLaunchImage struct{ *fakePlatform }

func (*unavailableLaunchImage) Image(context.Context, string) (string, string, error) {
	return "", "", execution.ErrStateUnavailable
}

func TestCachedLaunchStillChecksImageAvailability(t *testing.T) {
	backend, driver, ledger := testBackend(t)
	request := goldenLaunchRequest(t, backend)
	engine, err := backend.New(request, ledger)
	if err != nil {
		t.Fatal(err)
	}
	process, err := engine.Create(context.Background(), request, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	backend.platform = &unavailableLaunchImage{driver}
	request.Key.ExecutionEpoch++
	engine, err = backend.New(request, ledger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Create(context.Background(), request, io.Discard); !errors.Is(err, execution.ErrStateUnavailable) {
		t.Fatal(err)
	}
	if driver.creates != 2 {
		t.Fatal("cached qualification bypassed image availability")
	}
}

// Observing Done establishes that ensure has joined the in-flight entry and
// reached its cancellable wait, without sleeping or depending on scheduling.
type qualificationWaitContext struct {
	context.Context
	selected chan struct{}
}

func (ctx qualificationWaitContext) Done() <-chan struct{} {
	ctx.selected <- struct{}{}
	return ctx.Context.Done()
}

func TestConcurrentLaunchQualificationsShareWorkAndWaitIndependently(t *testing.T) {
	var cache launchQualifications
	contract := launchContract(testRequest())
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	qualify := func() error { calls.Add(1); close(started); <-release; return nil }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer close(release)
	result := make(chan error, 1)
	go func() { result <- cache.ensure(ctx, contract, qualify) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// A waiting Turn can cancel without aborting the shared probe.
	waiting, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	selected := make(chan struct{}, 1)
	abandoned := make(chan error, 1)
	go func() { abandoned <- cache.ensure(qualificationWaitContext{waiting, selected}, contract, qualify) }()
	select {
	case <-selected:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stopWaiting()
	select {
	case err := <-abandoned:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Another key must not be held behind a slow diagnostic for this image.
	other := contract
	other.Image = "other"
	independent := make(chan error, 1)
	go func() { independent <- cache.ensure(ctx, other, func() error { return nil }) }()
	select {
	case err := <-independent:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	const count = 16
	joined := make(chan struct{}, count)
	results := make(chan error, count)
	for range count {
		go func() { results <- cache.ensure(qualificationWaitContext{ctx, joined}, contract, qualify) }()
	}
	for range count {
		select {
		case <-joined:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	release <- struct{}{}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for range count {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("concurrent launches qualified %d times", calls.Load())
	}
}

func TestLiveLaunchWaitersRetryAfterLeaderCancellation(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		name := "cancelled"
		if timeout {
			name = "deadline"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var cache launchQualifications
				contract := launchContract(testRequest())
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				leader, cancelLeader := context.WithCancel(ctx)
				want := context.Canceled
				if timeout {
					cancelLeader()
					leader, cancelLeader = context.WithTimeout(ctx, time.Second)
					want = context.DeadlineExceeded
				}
				defer cancelLeader()
				started := make(chan struct{})
				leadingResult := make(chan error, 1)
				go func() {
					leadingResult <- cache.ensure(leader, contract, func() error {
						close(started)
						<-leader.Done()
						// Native qualification errors can wrap cancellation alongside cleanup
						// errors. Waiters must recognize these, not just bare context errors.
						return errors.Join(leader.Err(), errors.New("diagnostic failed"))
					})
				}()
				<-started
				const count = 8
				joined := make(chan struct{}, count)
				results := make(chan error, count)
				var attempts atomic.Int32
				qualify := func() error { attempts.Add(1); return nil }
				for range count {
					go func() { results <- cache.ensure(qualificationWaitContext{ctx, joined}, contract, qualify) }()
				}
				for range count {
					<-joined
				}
				if !timeout {
					cancelLeader()
				}
				// In the deadline case the controlled clock advances only after every
				// goroutine blocks, so expiry does not add a wall-clock delay.
				if err := <-leadingResult; !errors.Is(err, want) {
					t.Fatalf("leader=%v, want %v", err, want)
				}
				for range count {
					if err := <-results; err != nil {
						t.Errorf("live waiter inherited leader failure: %v", err)
					}
				}
				if err := ctx.Err(); err != nil {
					t.Fatal("waiters' own deadline expired:", err)
				}
				if attempts.Load() != 1 {
					t.Fatalf("waiters ran %d fresh qualifications, want 1", attempts.Load())
				}
				if err := cache.ensure(ctx, contract, qualify); err != nil {
					t.Fatal(err)
				}
				if attempts.Load() != 1 {
					t.Fatal("successful replacement qualification was not remembered")
				}
			})
		})
	}
}
