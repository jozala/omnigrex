//go:build integration && microsandbox && cgo && linux

package microsandbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/imagetest"
	sdk "github.com/superradcompany/microsandbox/sdk/go"
)

// The SDK starts a stopped sandbox to run a command in it. Omnigrex must not,
// and a start that wins the race after its check must not outlive the command.
func TestNativeStoppedSandboxStaysStopped(t *testing.T) {
	backend, request, ctx := nativeFixture(t)
	if err := imagetest.Pull(ctx, backend.options.Executable, backend.options.Home, request.Image, t.Logf); err != nil {
		t.Fatal(err)
	}
	request.Command = []string{"/bin/sleep", "300"}
	launchFixture(t, ctx, backend, request)
	running, err := backend.inspect(ctx, nameFor(request.Key))
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.EnsureKeyStopped(ctx, request.Key); err != nil {
		t.Fatal(err)
	}
	if err := backend.platform.Execute(ctx, running, []string{"/bin/true"}, request.User, nil); !errors.Is(err, errNotRunning) {
		t.Fatalf("command in a stopped sandbox: %v", err)
	}
	if stream, err := backend.platform.Stream(ctx, running, []string{"/bin/true"}, request.User); !errors.Is(err, errNotRunning) || stream != nil {
		t.Fatalf("stream in a stopped sandbox: %v, %v", stream, err)
	}
	if stopped, err := backend.inspect(ctx, running.Name); err != nil || !terminalEnvironmentStatus(stopped.Status) {
		t.Fatalf("a refused command changed the sandbox: %+v, %v", stopped, err)
	}

	// Lose the race on purpose: skip the check of live, and run the launch command.
	driver := backend.platform.(sdkPlatform)
	raced, err := driver.exact(ctx, running)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := raced.ExecStream(ctx, "/bin/sh", []string{"/run/omnigrex/launch"}, sdk.WithExecUser(request.User))
	if err != nil {
		t.Fatalf("the SDK no longer starts a stopped sandbox, so live can be simplified: %v", err)
	}
	if err := awaitSDKExecution(ctx, running, handle); err == nil {
		t.Fatal("the launch file survived the stop")
	}
	if err := boundedNativeRelease(ctx, nativeReleaseWait, sdkRelease("Exec.Close", running, func(context.Context) error { return handle.Close() }), closeSandbox(running, raced)); err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		observed, err := backend.inspect(deadline, running.Name)
		if err != nil {
			t.Fatalf("accidentally started sandbox did not stop: %v", err)
		}
		if terminalEnvironmentStatus(observed.Status) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Log("STOPPED SANDBOX PASS: refused=execute,stream raced_start=stopped_on_close")
}
