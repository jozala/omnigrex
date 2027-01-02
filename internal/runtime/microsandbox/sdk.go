//go:build microsandbox && cgo

package microsandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/environment"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/profile"
	sdk "github.com/superradcompany/microsandbox/sdk/go"
	"go.opentelemetry.io/otel/trace"
)

type sdkPlatform struct{ options Options }

var sdkConfiguration struct {
	sync.Mutex
	home, executable, firmware string
}

func newPlatform(options Options) (platform, error) {
	sdkConfiguration.Lock()
	defer sdkConfiguration.Unlock()
	if sdkConfiguration.home != "" && (sdkConfiguration.home != options.Home || sdkConfiguration.executable != options.Executable || sdkConfiguration.firmware != options.Firmware) {
		return nil, execution.ErrBindingMismatch
	}
	if sdkConfiguration.home == "" {
		for name, value := range map[string]string{"MSB_HOME": options.Home, "MSB_PATH": options.Executable, "MSB_LIBKRUNFW_PATH": options.Firmware} {
			if err := os.Setenv(name, value); err != nil {
				return nil, err
			}
		}
		call := sdkCall("ResolveRuntime", metadata{})
		if _, err := sdk.ResolveRuntime(sdk.RuntimeConfig{Home: options.Home, MSBPath: options.Executable, LibkrunfwPath: options.Firmware}); err != nil {
			_ = sdkError(context.Background(), call, err)
			return nil, errors.New("Microsandbox SDK cannot resolve the installed runtime/firmware pair")
		}
		call = sdkCall("ConfiguredContext", metadata{})
		selected, err := sdk.ConfiguredContext()
		_ = sdkError(context.Background(), call, err)
		if err != nil || selected.Kind() != sdk.ContextLocal {
			return nil, errors.New("Microsandbox SDK must select its local context")
		}
		sdkConfiguration.home, sdkConfiguration.executable, sdkConfiguration.firmware = options.Home, options.Executable, options.Firmware
	}
	return sdkPlatform{options}, nil
}

func sdkError(ctx context.Context, call sdkCallDiagnostic, err error) error {
	if err == nil {
		return nil
	}
	// SDK source errors can contain guest output or configuration. Do not retain
	// or wrap them in public errors; preserve cancellation separately.
	var failure *sdk.Error
	kind := "Unknown"
	if errors.As(err, &failure) {
		kind = failure.Kind.String()
	}
	logSDKCallFailure(ctx, call, kind, err)
	return errors.Join(ctx.Err(), fmt.Errorf("Microsandbox SDK operation failed (%s)", kind))
}

func sdkLookupError(ctx context.Context, call sdkCallDiagnostic, err error) error {
	if sdk.IsKind(err, sdk.ErrSandboxNotFound) {
		return execution.ErrNotFound
	}
	return sdkError(ctx, call, err)
}

// observe reads labels before status, so the status is the latest observation.
// Both are separate lookups: the sandbox can disappear before or between them.
func observe(ctx context.Context, handle *sdk.Sandbox) (metadata, error) {
	known := metadata{ID: handle.ID(), Name: handle.Name()}
	call := sdkCall("Config", known)
	config, err := handle.Config(ctx)
	if sdk.IsKind(err, sdk.ErrSandboxNotFound) {
		return metadata{}, execution.ErrNotFound
	}
	if err != nil {
		return metadata{}, errors.Join(execution.ErrConflict, sdkError(ctx, call, err))
	}
	call = sdkCall("Status", known)
	current, err := handle.Status(ctx)
	if err != nil {
		return metadata{}, sdkLookupError(ctx, call, err)
	}
	status := strings.ToLower(string(current))
	if status != "" {
		status = strings.ToUpper(status[:1]) + status[1:]
	}
	return metadata{ID: known.ID, Name: known.Name, Status: status, Labels: config.Spec.Labels}, nil
}

type sdkSandbox interface{ Close() error }

// closeSandbox names the release of a handle. Closing never stops a run that the
// handle did not start, but it does stop one that a command started by accident.
func closeSandbox(resource metadata, sandbox sdkSandbox) nativeRelease {
	return sdkRelease("Sandbox.Close", resource, func(context.Context) error { return sandbox.Close() })
}

// releaseLookup closes a handle that only served a lookup or a lifecycle call.
// A failure is logged and does not change the result of that call.
func releaseLookup(ctx context.Context, resource metadata, sandbox sdkSandbox) {
	_ = boundedNativeRelease(ctx, nativeReleaseWait, closeSandbox(resource, sandbox))
}

func (driver sdkPlatform) Lookup(ctx context.Context, name string) (metadata, error) {
	call := sdkCall("GetSandbox", metadata{Name: name})
	handle, err := sdk.GetSandbox(ctx, name)
	if err != nil {
		return metadata{}, sdkLookupError(ctx, call, err)
	}
	defer releaseLookup(ctx, call.Resource, handle)
	return observe(ctx, handle)
}

// exact returns a handle that the caller must close.
func (driver sdkPlatform) exact(ctx context.Context, meta metadata) (*sdk.Sandbox, error) {
	call := sdkCall("GetSandbox", meta)
	handle, err := sdk.GetSandbox(ctx, meta.Name)
	if err != nil {
		return nil, sdkError(ctx, call, err)
	}
	if handle.ID() != meta.ID {
		releaseLookup(ctx, meta, handle)
		return nil, execution.ErrConflict
	}
	return handle, nil
}

// live returns a handle for running commands, which the caller must close.
// The SDK starts a stopped sandbox when a command runs in it, so this refuses
// anything but a running one. A sandbox can still stop before the command: the
// SDK then starts it, but this handle owns that run and closing it stops the VM.
// Therefore never call Detach on this handle.
func (driver sdkPlatform) live(ctx context.Context, meta metadata) (*sdk.Sandbox, error) {
	handle, err := driver.exact(ctx, meta)
	if err != nil {
		return nil, err
	}
	call := sdkCall("Status", meta)
	status, err := handle.Status(ctx)
	if err == nil && status == sdk.SandboxStatusRunning {
		return handle, nil
	}
	releaseLookup(ctx, meta, handle)
	if err != nil {
		return nil, sdkError(ctx, call, err)
	}
	return nil, errNotRunning
}

var errNotRunning = errors.New("Microsandbox environment is not running")

func (driver sdkPlatform) Create(ctx context.Context, definition creation) (metadata, error) {
	request := definition.Request
	os, architecture, err := driver.Image(ctx, request.Image)
	if err != nil {
		return metadata{}, errors.Join(errNoCreationEffects, err)
	}
	expectedPlatform := request.Platform
	// Existing bounded diagnostics use the backend's qualified platform and
	// do not populate a Turn Request platform.
	if definition.Diagnostic && expectedPlatform == (execution.Platform{}) {
		expectedPlatform = execution.Platform{OS: "linux", Architecture: "amd64"}
	}
	if os != expectedPlatform.OS || architecture != expectedPlatform.Architecture {
		return metadata{}, errors.Join(errNoCreationEffects, execution.ErrBindingMismatch)
	}
	volumes := map[string]sdk.MountConfig{"/run/omnigrex": sdk.Mount.Tmpfs(sdk.TmpfsOptions{SizeMiB: 16})}
	for target, source := range definition.Mounts {
		volumes[target] = sdk.Mount.Bind(source, sdk.MountOptions{StatVirtualization: sdk.StatVirtualizationOff})
	}
	for _, directory := range request.TemporaryDirectories {
		volumes[directory.Target] = sdk.Mount.Tmpfs(sdk.TmpfsOptions{SizeMiB: uint32(directory.SizeBytes >> 20), Noexec: !directory.Executable, Nosuid: true, Nodev: true})
	}
	network := sdk.NetworkPolicy.FromProfiles(sdk.NetworkProfilePublic)
	if definition.Diagnostic {
		network = sdk.NetworkPolicy.None()
		if definition.DiagnosticNetwork {
			network = sdk.NetworkPolicy.FromProfiles(sdk.NetworkProfilePrivate, sdk.NetworkProfileHost)
		}
	}
	if !definition.Diagnostic && driver.options.MCPEndpoint != "" {
		rule, err := mcpRule(driver.options.MCPEndpoint)
		if err != nil {
			return metadata{}, errors.Join(errNoCreationEffects, err)
		}
		network.Rules = append([]sdk.PolicyRule{{Action: sdk.PolicyActionAllow, Direction: sdk.PolicyDirectionEgress, Destination: rule.host, Protocol: sdk.PolicyProtocolTCP, Port: rule.port}}, network.Rules...)
		disabled := false
		network.DNS = &sdk.DNSConfig{RebindProtection: &disabled}
	}
	maximumDuration := driver.options.MaximumDuration
	if definition.Diagnostic {
		maximumDuration = 5 * time.Minute
	}
	rootDisk := sdk.RootDisk.Managed(uint32(driver.options.RootDiskMiB))
	pullPolicy := sdk.PullPolicyNever
	if slices.Contains(request.Requirements, execution.NestedContainers) {
		rootDisk = sdk.RootDisk.Flat(sdk.RootDiskFlatOptions{SizeMiB: uint32(driver.options.RootDiskMiB)})
		pullPolicy = sdk.PullPolicyIfMissing
	}
	meta := metadata{Name: definition.Name, Labels: definition.Labels}
	call := sdkCall("CreateSandbox", meta)
	sandbox, err := sdk.CreateSandbox(ctx, definition.Name, sdk.WithImage(request.Image), sdk.WithMemory(uint32(request.MemoryBytes>>20)), sdk.WithCPUs(uint8(driver.options.CPUs)), sdk.WithRootDisk(rootDisk), sdk.WithUser(request.User), sdk.WithWorkdir(request.WorkingDir), sdk.WithEntrypoint("/bin/sh"), sdk.WithCmd(), sdk.WithMounts(volumes), sdk.WithLabels(definition.Labels), sdk.WithNetwork(network), sdk.WithPullPolicy(pullPolicy), sdk.WithMaxDuration(maximumDuration), sdk.WithDetached(), sdk.WithQuietLogs())
	if err != nil {
		return metadata{}, sdkError(ctx, call, err)
	}
	// The sandbox is created detached, so closing its handle leaves the VM running.
	// Durable inventory, not a Go handle lifetime, owns its recovery and termination.
	if err := boundedNativeRelease(ctx, nativeReleaseWait, closeSandbox(meta, sandbox)); err != nil {
		return metadata{}, err
	}
	return driver.Lookup(ctx, definition.Name)
}

func (driver sdkPlatform) List(ctx context.Context, cursor string) ([]metadata, string, error) {
	options := []sdk.SandboxListOption{sdk.WithListLabels(map[string]string{namespaceLabel: driver.options.Namespace}), sdk.WithListLimit(100)}
	if cursor != "" {
		options = append(options, sdk.WithListCursor(cursor))
	}
	call := sdkCall("ListSandboxes", metadata{})
	page, err := sdk.ListSandboxesWith(ctx, options...)
	if err != nil {
		return nil, "", sdkError(ctx, call, err)
	}
	defer func() {
		for _, handle := range page.Sandboxes {
			releaseLookup(ctx, metadata{ID: handle.ID(), Name: handle.Name()}, handle)
		}
	}()
	var entries []metadata
	for _, handle := range page.Sandboxes {
		meta, err := observe(ctx, handle)
		// A sandbox that was removed since the page was read is not listed.
		if errors.Is(err, execution.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		entries = append(entries, meta)
	}
	next := ""
	if page.NextCursor != nil {
		next = *page.NextCursor
	}
	return entries, next, nil
}

func (driver sdkPlatform) Image(ctx context.Context, reference string) (string, string, error) {
	if !profile.IsExactRegistryImage(reference) {
		return "", "", execution.ErrInvalidSpec
	}
	call := sdkCall("Image.Get", metadata{})
	image, err := sdk.Image.Get(ctx, reference)
	if err != nil {
		return "", "", sdkError(ctx, call, err)
	}
	if image.Reference() != reference {
		return "", "", execution.ErrBindingMismatch
	}
	if err := verifyCachedImage(ctx, driver.options.Home, reference, image.ManifestDigest(), image.OS(), image.Architecture()); err != nil {
		return "", "", err
	}
	return image.OS(), image.Architecture(), nil
}

func (driver sdkPlatform) Execute(ctx context.Context, meta metadata, command []string, user string, input io.Reader) (result error) {
	return driver.execute(ctx, meta, command, user, input, nil)
}

// ExecuteQualification is used only by diagnosticContract (startup/default
// checks and retained prelaunch checks). Keep output opt-in here rather than
// changing generic setup execution or the guest/runtime compatibility contract.
func (driver sdkPlatform) ExecuteQualification(ctx context.Context, meta metadata, command []string, output *environment.QualificationOutput) error {
	return driver.execute(ctx, meta, command, "0:0", nil, output)
}

func (driver sdkPlatform) execute(ctx context.Context, meta metadata, command []string, user string, input io.Reader, output *environment.QualificationOutput) (result error) {
	sandbox, err := driver.live(ctx, meta)
	if err != nil {
		return err
	}
	call := sdkCall("ExecStream", meta)
	options := []sdk.ExecOption{sdk.WithExecUser(user)}
	// A command without input can exit before ExecStream returns. Opening and
	// then closing an unused pipe races that exit, making successful setup look
	// ambiguous. Leave stdin disconnected and validate the actual exit event.
	if input != nil {
		options = append(options, sdk.WithExecStdinPipe())
	}
	handle, err := sandbox.ExecStream(ctx, command[0], command[1:], options...)
	if err != nil {
		return errors.Join(sdkError(ctx, call, err), boundedNativeRelease(ctx, nativeReleaseWait, closeSandbox(meta, sandbox)))
	}
	defer func() {
		result = errors.Join(result, boundedNativeRelease(ctx, nativeReleaseWait, sdkRelease("Exec.Close", meta, func(context.Context) error { return handle.Close() }), closeSandbox(meta, sandbox)))
	}()
	if input != nil {
		stdin := handle.TakeStdin()
		if stdin == nil {
			return execution.ErrUnknownEffect
		}
		content, err := io.ReadAll(io.LimitReader(input, 1<<20))
		if err != nil || len(content) >= 1<<20 {
			return execution.ErrInvalidSpec
		}
		call := sdkCall("Stdin.Write", meta)
		if _, err := stdin.WriteCtx(ctx, content); err != nil {
			return sdkError(ctx, call, err)
		}
		if err := boundedNativeRelease(ctx, nativeReleaseWait, sdkRelease("Stdin.Close", meta, func(context.Context) error { return stdin.Close() })); err != nil {
			return err
		}
	}
	if output == nil {
		return awaitSDKExecution(ctx, meta, handle)
	}
	return awaitSDKQualification(ctx, meta, handle, output)
}

type sdkEventReceiver interface {
	Recv(context.Context) (*sdk.ExecEvent, error)
}

func awaitSDKExecution(ctx context.Context, meta metadata, handle sdkEventReceiver) error {
	return awaitSDKQualification(ctx, meta, handle, nil)
}

func awaitSDKQualification(ctx context.Context, meta metadata, handle sdkEventReceiver, output *environment.QualificationOutput) error {
	for {
		event, err := receiveSDKEvent(ctx, meta, handle)
		if err != nil {
			return err
		}
		if output != nil && event.Kind == sdk.ExecEventStderr {
			_, _ = output.Write(event.Data)
		}
		if event.Kind == sdk.ExecEventFailed || event.Kind == sdk.ExecEventStdinError {
			return execution.ErrUnknownEffect
		}
		if event.Kind == sdk.ExecEventExited {
			if event.ExitCode != 0 {
				if output != nil {
					output.ObserveNonzeroExit()
					return fmt.Errorf("Microsandbox guest setup failed (observed exit %d)", event.ExitCode)
				}
				return errors.New("Microsandbox guest setup failed")
			}
			return nil
		}
		if event.Kind == sdk.ExecEventDone {
			return execution.ErrUnknownEffect
		}
	}
}

// The SDK reports failed execs/stdin writes as events with a nil Go error.
// Both consumers use this boundary before losing the structured failure payload.
func receiveSDKEvent(ctx context.Context, meta metadata, handle sdkEventReceiver) (*sdk.ExecEvent, error) {
	call := sdkCall("Exec.Recv", meta)
	record, err := handle.Recv(ctx)
	if err != nil {
		// Only transport.Close owns this cause. The SDK maps both
		// deadlines and cancellation to ErrCancelled, so require its exact
		// context.Canceled cause too. Do not match wrapped/joined errors:
		// another failure racing close must retain its diagnostic.
		if failure, ok := err.(*sdk.Error); ok &&
			context.Cause(ctx) == errTransportClosed &&
			failure.Kind == sdk.ErrCancelled && failure.Cause == context.Canceled {
			// Preserve sdkError's sanitized return without a failure event.
			return nil, errors.Join(ctx.Err(), fmt.Errorf("Microsandbox SDK operation failed (%s)", failure.Kind.String()))
		}
		return nil, sdkError(ctx, call, err)
	}
	if record.Kind == sdk.ExecEventFailed || record.Kind == sdk.ExecEventStdinError {
		kind, message := "ExecFailed", "SDK exec failure event without details"
		details := []slog.Attr{slog.String("sdk_failure_event", "exec_failed")}
		if record.Kind == sdk.ExecEventStdinError {
			details[0] = slog.String("sdk_failure_event", "stdin_error")
		}
		if failure := record.Failure; failure != nil {
			kind, message = failure.Kind, failure.Message
			details = append(details, slog.String("sdk_failure_path", failure.Path), slog.String("sdk_failure_errno_name", failure.ErrnoName))
			if failure.Errno != nil {
				details = append(details, slog.Int("sdk_failure_errno", *failure.Errno))
			}
		}
		logSDKCallFailure(ctx, call, kind, errors.New(message), details...)
		safe := *record
		safe.Failure, safe.Data = nil, nil
		return &safe, nil
	}
	return record, nil
}

func (driver sdkPlatform) Stream(ctx context.Context, meta metadata, command []string, user string) (stream, error) {
	sandbox, err := driver.live(ctx, meta)
	if err != nil {
		return nil, err
	}
	call := sdkCall("ExecStream", meta)
	handle, err := sandbox.ExecStream(ctx, command[0], command[1:], sdk.WithExecUser(user), sdk.WithExecStdinPipe())
	if err != nil {
		return nil, errors.Join(sdkError(ctx, call, err), boundedNativeRelease(ctx, nativeReleaseWait, closeSandbox(meta, sandbox)))
	}
	return &sdkStream{handle: handle, stdin: handle.TakeStdin(), sandbox: sandbox, resource: meta, ctx: context.WithoutCancel(ctx)}, nil
}

func (driver sdkPlatform) Pause(ctx context.Context, meta metadata) error {
	handle, err := driver.exact(ctx, meta)
	if err != nil {
		return err
	}
	defer releaseLookup(ctx, meta, handle)
	call := sdkCall("PauseWithGuestFlush", meta)
	return sdkError(ctx, call, handle.PauseWithGuestFlush(ctx, sdk.GuestFlushRequired))
}
func (driver sdkPlatform) Resume(ctx context.Context, meta metadata) error {
	handle, err := driver.exact(ctx, meta)
	if err != nil {
		return err
	}
	defer releaseLookup(ctx, meta, handle)
	call := sdkCall("Resume", meta)
	return sdkError(ctx, call, handle.Resume(ctx))
}
func (driver sdkPlatform) Stop(ctx context.Context, meta metadata) error {
	handle, err := driver.exact(ctx, meta)
	if err != nil {
		return err
	}
	defer releaseLookup(ctx, meta, handle)
	call := sdkCall("Status", meta)
	status, err := handle.Status(ctx)
	if err != nil {
		return sdkError(ctx, call, err)
	}
	if terminalEnvironmentStatus(string(status)) {
		return nil
	}
	call = sdkCall("Kill", meta)
	return sdkError(ctx, call, handle.Kill(ctx, sdk.WithKillTimeout(5*time.Second)))
}
func (driver sdkPlatform) Remove(ctx context.Context, meta metadata) error {
	handle, err := driver.exact(ctx, meta)
	if err != nil {
		return err
	}
	defer releaseLookup(ctx, meta, handle)
	// Destroy also stops a running sandbox. Removal must not replace the
	// confirmed stop, which decides what evidence the workspace has.
	call := sdkCall("Status", meta)
	status, err := handle.Status(ctx)
	if err != nil {
		return sdkError(ctx, call, err)
	}
	if status != sdk.SandboxStatusCreated && !terminalEnvironmentStatus(string(status)) {
		return execution.ErrConflict
	}
	call = sdkCall("Destroy", meta)
	return sdkError(ctx, call, handle.Destroy(ctx))
}

type sdkStream struct {
	resource metadata
	ctx      context.Context
	handle   interface {
		Recv(context.Context) (*sdk.ExecEvent, error)
		Close() error
	}
	stdin     *sdk.ExecSink
	sandbox   sdkSandbox
	closeOnce sync.Once
	closeErr  error
}

func (stream *sdkStream) Next(ctx context.Context) (event, error) {
	ctx = stream.diagnosticContext(ctx)
	record, err := receiveSDKEvent(ctx, stream.resource, stream.handle)
	if err != nil {
		return event{}, err
	}
	result := event{Data: record.Data, ExitCode: record.ExitCode}
	switch record.Kind {
	case sdk.ExecEventStarted:
		result.Kind = "started"
	case sdk.ExecEventStdout:
		result.Kind = "stdout"
	case sdk.ExecEventStderr:
		result.Kind = "stderr"
	case sdk.ExecEventExited:
		result.Kind = "exited"
	case sdk.ExecEventDone:
		result.Kind = "done"
	case sdk.ExecEventFailed, sdk.ExecEventStdinError:
		result.Kind = "failed"
	}
	return result, nil
}
func (stream *sdkStream) Write(ctx context.Context, data []byte) (int, error) {
	ctx = stream.diagnosticContext(ctx)
	if stream.stdin == nil {
		return 0, io.ErrClosedPipe
	}
	call := sdkCall("Stdin.Write", stream.resource)
	n, err := stream.stdin.WriteCtx(ctx, data)
	return n, sdkError(ctx, call, err)
}
func (stream *sdkStream) Close() error {
	stream.closeOnce.Do(func() {
		ctx := stream.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		stream.closeErr = boundedNativeRelease(ctx, nativeReleaseWait, sdkRelease("Exec.Close", stream.resource, func(context.Context) error { return stream.handle.Close() }), closeSandbox(stream.resource, stream.sandbox))
	})
	return stream.closeErr
}

func (stream *sdkStream) diagnosticContext(ctx context.Context) context.Context {
	if !trace.SpanContextFromContext(ctx).IsValid() && stream.ctx != nil {
		return trace.ContextWithSpanContext(ctx, trace.SpanContextFromContext(stream.ctx))
	}
	return ctx
}

// Waiting out a budget and a later SDK error are distinct observations. Neither
// repeats native work nor hides the other, and raw errors never enter results.
func sdkRelease(operation string, resource metadata, release func(context.Context) error) nativeRelease {
	call := sdkCall(operation, resource)
	return nativeRelease{
		run: func(ctx context.Context) error {
			err := release(ctx)
			_ = sdkError(ctx, call, err)
			return err
		},
		onTimeout: func(ctx context.Context) {
			logSDKCallFailure(ctx, call, "Unknown", ctx.Err(), slog.String("sdk_failure_phase", "release_wait"))
		},
	}
}
