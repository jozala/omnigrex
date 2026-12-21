package docker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/moby/moby/api/types/container"
	mobyclient "github.com/moby/moby/client"
)

const testImage = "omnigrex/pi@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestValidImageDigestUsesDistributionGrammar(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, image := range []string{
		"sha256:" + digest,
		"omnigrex/pi@sha256:" + digest,
		"alpine:3.24@sha256:" + digest,
		"registry.example:5000/namespace/image__name@sha256:" + digest,
	} {
		if !validImageDigest(image) {
			t.Errorf("validImageDigest(%q) = false", image)
		}
	}
	for _, image := range []string{
		"alpine:3.24",
		digest,
		"sha256:aaaa",
		"not an image@sha256:" + digest,
		"registry.example/image@sha256:" + strings.ToUpper(digest),
		"registry.example/image@sha512:" + strings.Repeat("a", 128),
	} {
		if validImageDigest(image) {
			t.Errorf("validImageDigest(%q) = true", image)
		}
	}
}

const testWorkspacePath = "/workspace"

func TestBuildCreateOptionsAppliesRuntimeIsolation(t *testing.T) {
	options, err := buildCreateOptions(Spec{
		Name:       "omnigrex-agent-assignment-1",
		Image:      testImage,
		Platform:   Platform{OS: "linux", Architecture: "arm64"},
		User:       "10001:10001",
		WorkingDir: "/workspace",
		Command:    []string{"/usr/local/bin/node", "/opt/omnigrex/pi/runner.mjs"},
		Environment: []string{
			"HOME=/tmp",
		},
		Labels: map[string]string{
			"io.omnigrex.assignment": "assignment-1",
		},
		ExtraHosts: []string{"host.docker.internal:host-gateway"},
		Volumes: []VolumeMount{
			{Name: "omnigrex-workspaces", Subpath: "assignment-1/workspace", Target: "/workspace"},
			{Name: "omnigrex-runtime-state", Subpath: "assignment-1/runtime-state", Target: "/state"},
		},
		Tmpfs: []TmpfsMount{
			{Target: "/tmp", SizeBytes: 64 << 20},
		},
		MemoryBytes: 1024 << 20,
		PIDsLimit:   128,
	})
	if err != nil {
		t.Fatalf("buildCreateOptions() error = %v", err)
	}

	if options.Config.User != "10001:10001" {
		t.Errorf("user = %q, want non-root identity", options.Config.User)
	}
	if options.Platform == nil || options.Platform.OS != "linux" || options.Platform.Architecture != "arm64" {
		t.Errorf("platform = %#v, want linux/arm64", options.Platform)
	}
	if !options.Config.AttachStdin || !options.Config.AttachStdout || !options.Config.AttachStderr || options.Config.Tty {
		t.Errorf("stdio configuration = %+v", options.Config)
	}
	if !options.HostConfig.ReadonlyRootfs {
		t.Error("root filesystem is writable")
	}
	if len(options.HostConfig.CapDrop) != 1 || options.HostConfig.CapDrop[0] != "ALL" {
		t.Errorf("CapDrop = %v, want [ALL]", options.HostConfig.CapDrop)
	}
	if len(options.HostConfig.SecurityOpt) != 1 || options.HostConfig.SecurityOpt[0] != "no-new-privileges" {
		t.Errorf("SecurityOpt = %v, want [no-new-privileges]", options.HostConfig.SecurityOpt)
	}
	if string(options.HostConfig.NetworkMode) != "none" {
		t.Errorf("network mode = %q, want none", options.HostConfig.NetworkMode)
	}
	if len(options.HostConfig.ExtraHosts) != 1 || options.HostConfig.ExtraHosts[0] != "host.docker.internal:host-gateway" {
		t.Errorf("ExtraHosts = %v", options.HostConfig.ExtraHosts)
	}
	if options.Config.Labels[RuntimeProcessMarkerLabel] != RuntimeProcessMarkerValue || options.Config.Labels["io.omnigrex.assignment"] != "assignment-1" {
		t.Errorf("managed Runtime Process labels = %#v", options.Config.Labels)
	}
	if options.HostConfig.Memory != 1073741824 {
		t.Errorf("HostConfig.Memory = %d, want 1073741824", options.HostConfig.Memory)
	}
	if options.HostConfig.PidsLimit == nil || *options.HostConfig.PidsLimit != 128 {
		t.Errorf("PidsLimit = %v, want 128", options.HostConfig.PidsLimit)
	}
	if len(options.HostConfig.Mounts) != 2 {
		t.Fatalf("volume mounts = %d, want 2", len(options.HostConfig.Mounts))
	}
	if options.HostConfig.Mounts[0].VolumeOptions == nil || options.HostConfig.Mounts[0].VolumeOptions.Subpath != "assignment-1/workspace" {
		t.Errorf("workspace volume options = %+v", options.HostConfig.Mounts[0].VolumeOptions)
	}
	tmpfsOptions := options.HostConfig.Tmpfs["/tmp"]
	for _, required := range []string{"rw", "nosuid", "nodev", "noexec", "uid=10001", "gid=10001", "mode=0700", "size=67108864"} {
		if !strings.Contains(tmpfsOptions, required) {
			t.Errorf("tmpfs options = %q, missing %q", tmpfsOptions, required)
		}
	}
}

func TestBuildSubpathCreateOptionsUsesAssignmentIdentityAndVolumeRoots(t *testing.T) {
	options, err := buildSubpathCreateOptions(Spec{
		Image:      testImage,
		Platform:   Platform{OS: "linux", Architecture: "arm64"},
		User:       "10001:10001",
		WorkingDir: testWorkspacePath,
		Volumes: []VolumeMount{
			{Name: "omnigrex-workspaces", Subpath: "assignment-1/workspace", Target: testWorkspacePath},
			{Name: "omnigrex-runtime-state", Subpath: "assignment-1/runtime-state", Target: "/state"},
		},
	})
	if err != nil {
		t.Fatalf("buildSubpathCreateOptions() error = %v", err)
	}
	if options.Config.User != "10001:10001" || options.HostConfig.NetworkMode != "none" {
		t.Errorf("subpath initializer identity/network = user %q network %q", options.Config.User, options.HostConfig.NetworkMode)
	}
	if options.Platform == nil || options.Platform.OS != "linux" || options.Platform.Architecture != "arm64" {
		t.Errorf("subpath initializer platform = %#v, want linux/arm64", options.Platform)
	}
	if !options.HostConfig.ReadonlyRootfs || len(options.HostConfig.CapDrop) != 1 || options.HostConfig.CapDrop[0] != "ALL" {
		t.Errorf("subpath initializer hardening = %+v", options.HostConfig)
	}
	if len(options.HostConfig.Mounts) != 2 {
		t.Fatalf("subpath initializer mounts = %d, want 2", len(options.HostConfig.Mounts))
	}
	for _, volume := range options.HostConfig.Mounts {
		if volume.VolumeOptions != nil && volume.VolumeOptions.Subpath != "" {
			t.Errorf("subpath initializer unexpectedly mounts a subpath: %+v", volume)
		}
	}
	command := strings.Join(options.Config.Cmd, " ")
	for _, expected := range []string{"10001 10001", "/volumes/0/assignment-1/workspace", "/volumes/1/assignment-1/runtime-state"} {
		if !strings.Contains(command, expected) {
			t.Errorf("subpath initializer command = %q, missing %q", command, expected)
		}
	}
}

func TestBuildCreateOptionsRejectsUnsafeSpec(t *testing.T) {
	tests := []struct {
		name string
		spec Spec
	}{
		{name: "missing image", spec: Spec{User: "10001:10001", WorkingDir: "/workspace"}},
		{name: "root user", spec: Spec{Image: testImage, Platform: Platform{OS: "linux", Architecture: "arm64"}, User: "0:0", WorkingDir: "/workspace"}},
		{name: "root user alias", spec: Spec{Image: testImage, Platform: Platform{OS: "linux", Architecture: "arm64"}, User: "00:00", WorkingDir: "/workspace"}},
		{name: "relative mount", spec: Spec{
			Image: testImage, Platform: Platform{OS: "linux", Architecture: "arm64"}, User: "10001:10001", WorkingDir: "/workspace",
			Volumes: []VolumeMount{{Name: "volume", Target: "workspace"}},
		}},
		{name: "missing platform", spec: Spec{Image: testImage, User: "10001:10001", WorkingDir: "/workspace"}},
		{name: "unsupported platform", spec: Spec{Image: testImage, Platform: Platform{OS: "linux", Architecture: "s390x"}, User: "10001:10001", WorkingDir: "/workspace"}},
		{name: "reserved runtime marker", spec: Spec{
			Image: testImage, Platform: Platform{OS: "linux", Architecture: "arm64"}, User: "10001:10001", WorkingDir: "/workspace",
			Labels: map[string]string{RuntimeProcessMarkerLabel: RuntimeProcessMarkerValue},
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := buildCreateOptions(test.spec)
			if !errors.Is(err, ErrInvalidSpec) {
				t.Fatalf("buildCreateOptions() error = %v, want ErrInvalidSpec", err)
			}
		})
	}
}

func TestCompareAPIVersion(t *testing.T) {
	if compareAPIVersion("1.44", minimumDockerAPIVersion) >= 0 {
		t.Error("Docker API 1.44 should be rejected")
	}
	if compareAPIVersion("1.45", minimumDockerAPIVersion) < 0 {
		t.Error("Docker API 1.45 should be accepted")
	}
	if compareAPIVersion("1.51", minimumDockerAPIVersion) < 0 {
		t.Error("Docker API 1.51 should be accepted")
	}
}

func TestValidateAPIVersions(t *testing.T) {
	if err := validateAPIVersions("1.51", "1.51"); err != nil {
		t.Fatalf("validateAPIVersions() error = %v", err)
	}
	for _, versions := range [][2]string{{"", "1.51"}, {"1.44", "1.44"}, {"invalid", "1.51"}} {
		if err := validateAPIVersions(versions[0], versions[1]); err == nil {
			t.Errorf("validateAPIVersions(%q, %q) error = nil", versions[0], versions[1])
		}
	}
}

func TestValidateResourcesRejectsUnconfiguredIsolation(t *testing.T) {
	options := EngineOptions{
		AgentNetwork: "omnigrex-agent",
		RuntimePolicy: RuntimePolicy{
			Platform:   Platform{OS: "linux", Architecture: "arm64"},
			User:       "10001:10001",
			WorkingDir: testWorkspacePath,
			VolumeBindings: map[string]string{
				testWorkspacePath: "workspaces",
				"/state":          "runtime-state",
			},
			RequiredVolumeTargets:         []string{testWorkspacePath, "/state"},
			RequiredWritableVolumeTargets: []string{testWorkspacePath, "/state"},
			RequireVolumeSubpaths:         true,
			RequiredEnvironment:           map[string]string{"PI_CODING_AGENT_DIR": "/run/pi-agent"},
			MaxMemoryBytes:                512 << 20,
			MaxPIDsLimit:                  128,
		},
	}
	base := Spec{
		Platform:    Platform{OS: "linux", Architecture: "arm64"},
		User:        "10001:10001",
		WorkingDir:  testWorkspacePath,
		Network:     "omnigrex-agent",
		Environment: []string{"PI_CODING_AGENT_DIR=/run/pi-agent"},
		Volumes: []VolumeMount{
			{Name: "workspaces", Subpath: "assignment/workspace", Target: testWorkspacePath},
			{Name: "runtime-state", Subpath: "assignment/runtime-state", Target: "/state"},
		},
	}
	if err := validateResources(options, base); err != nil {
		t.Fatalf("validateResources() error = %v", err)
	}

	tests := []Spec{
		{Platform: Platform{OS: "linux", Architecture: "amd64"}, User: base.User, WorkingDir: base.WorkingDir, Environment: base.Environment, Network: base.Network, Volumes: base.Volumes},
		{User: base.User, WorkingDir: base.WorkingDir, Environment: base.Environment, Network: "bridge", Volumes: base.Volumes},
		{User: base.User, WorkingDir: base.WorkingDir, Environment: base.Environment, Network: base.Network, Volumes: []VolumeMount{
			{Name: "workspaces", Subpath: "assignment/workspace", Target: testWorkspacePath},
			{Name: "workspaces", Subpath: "assignment/runtime-state", Target: "/state"},
		}},
		{User: base.User, WorkingDir: base.WorkingDir, Environment: base.Environment, Network: base.Network, Volumes: []VolumeMount{
			{Name: "workspaces", Subpath: "assignment/workspace", Target: testWorkspacePath},
			{Name: "unknown", Subpath: "assignment/runtime-state", Target: "/state"},
		}},
		{User: base.User, WorkingDir: base.WorkingDir, Environment: base.Environment, Network: base.Network, Volumes: base.Volumes, MemoryBytes: 513 << 20},
		{User: base.User, WorkingDir: base.WorkingDir, Environment: base.Environment, Network: base.Network, Volumes: base.Volumes, PIDsLimit: 129},
	}
	for _, spec := range tests {
		if err := validateResources(options, spec); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("validateResources() error = %v, want ErrInvalidSpec", err)
		}
	}
}

func TestValidateResourcesEnforcesExactProcessPolicy(t *testing.T) {
	wantVolumes := []VolumeMount{{Name: "workspaces", Subpath: "assignment-1/workspace", Target: testWorkspacePath}}
	wantTmpfs := []TmpfsMount{{Target: "/tmp", SizeBytes: 64 << 20, Executable: true}}
	wantEnvironment := map[string]string{"HOME": "/tmp", "PI_CODING_AGENT_DIR": "/run/pi-agent"}
	wantLabels := map[string]string{"io.omnigrex.assignment": "assignment-1"}
	options := EngineOptions{
		AgentNetwork: "omnigrex-agent",
		RuntimePolicy: RuntimePolicy{
			Image:       testImage,
			Platform:    Platform{OS: "linux", Architecture: "arm64"},
			User:        "10001:10001",
			WorkingDir:  testWorkspacePath,
			Command:     []string{"/usr/local/bin/node", "/opt/omnigrex/pi/runner.mjs"},
			Volumes:     wantVolumes,
			Tmpfs:       wantTmpfs,
			Environment: wantEnvironment,
			Labels:      wantLabels,
			Network:     "omnigrex-agent",
			MemoryBytes: 512 << 20,
			PIDsLimit:   128,
		},
	}
	base := Spec{
		Image:       testImage,
		Platform:    Platform{OS: "linux", Architecture: "arm64"},
		User:        "10001:10001",
		WorkingDir:  testWorkspacePath,
		Command:     []string{"/usr/local/bin/node", "/opt/omnigrex/pi/runner.mjs"},
		Environment: []string{"HOME=/tmp", "PI_CODING_AGENT_DIR=/run/pi-agent"},
		Labels:      maps.Clone(wantLabels),
		Volumes:     slices.Clone(wantVolumes),
		Tmpfs:       slices.Clone(wantTmpfs),
		Network:     "omnigrex-agent",
		MemoryBytes: 512 << 20,
		PIDsLimit:   128,
	}
	if err := validateResources(options, base); err != nil {
		t.Fatalf("validateResources() error = %v", err)
	}

	mutations := []struct {
		name   string
		mutate func(*Spec)
	}{
		{name: "image", mutate: func(spec *Spec) {
			spec.Image = "registry.example/other@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		}},
		{name: "command", mutate: func(spec *Spec) { spec.Command = []string{"sh"} }},
		{name: "missing command", mutate: func(spec *Spec) { spec.Command = nil }},
		{name: "volume subpath", mutate: func(spec *Spec) { spec.Volumes[0].Subpath = "assignment-2/workspace" }},
		{name: "read-only volume", mutate: func(spec *Spec) { spec.Volumes[0].ReadOnly = true }},
		{name: "missing volume", mutate: func(spec *Spec) { spec.Volumes = nil }},
		{name: "tmpfs size", mutate: func(spec *Spec) { spec.Tmpfs[0].SizeBytes++ }},
		{name: "tmpfs executable", mutate: func(spec *Spec) { spec.Tmpfs[0].Executable = false }},
		{name: "missing tmpfs", mutate: func(spec *Spec) { spec.Tmpfs = nil }},
		{name: "extra tmpfs", mutate: func(spec *Spec) { spec.Tmpfs = append(spec.Tmpfs, TmpfsMount{Target: "/other", SizeBytes: 1}) }},
		{name: "duplicate same environment", mutate: func(spec *Spec) { spec.Environment = append(spec.Environment, "HOME=/tmp") }},
		{name: "duplicate conflicting environment", mutate: func(spec *Spec) { spec.Environment = append(spec.Environment, "HOME=/root") }},
		{name: "missing environment", mutate: func(spec *Spec) { spec.Environment = spec.Environment[1:] }},
		{name: "changed environment", mutate: func(spec *Spec) { spec.Environment[0] = "HOME=/root" }},
		{name: "extra environment", mutate: func(spec *Spec) { spec.Environment = append(spec.Environment, "OTHER=value") }},
		{name: "labels", mutate: func(spec *Spec) { spec.Labels["other"] = "value" }},
		{name: "network", mutate: func(spec *Spec) { spec.Network = "none" }},
		{name: "memory", mutate: func(spec *Spec) { spec.MemoryBytes-- }},
		{name: "PIDs", mutate: func(spec *Spec) { spec.PIDsLimit-- }},
	}
	for _, test := range mutations {
		t.Run(test.name, func(t *testing.T) {
			spec := base
			spec.Command = slices.Clone(base.Command)
			spec.Environment = slices.Clone(base.Environment)
			spec.Labels = maps.Clone(base.Labels)
			spec.Volumes = slices.Clone(base.Volumes)
			spec.Tmpfs = slices.Clone(base.Tmpfs)
			test.mutate(&spec)
			if err := validateResources(options, spec); !errors.Is(err, ErrInvalidSpec) {
				t.Fatalf("validateResources() error = %v, want ErrInvalidSpec", err)
			}
		})
	}
}

func TestCreateDoesNotStartUntilExplicitOneShotStart(t *testing.T) {
	api := newRuntimeAPIFake()
	process, err := create(context.Background(), api, runtimeProcessSpec(), io.Discard)
	if err != nil {
		t.Fatalf("create() error = %v", err)
	}
	t.Cleanup(func() { _ = process.Remove(context.Background()) })
	if api.startCalls != 0 {
		t.Fatalf("ContainerStart() calls after create = %d, want 0", api.startCalls)
	}

	const callers = 16
	start := make(chan struct{})
	results := make(chan error, callers)
	var wait sync.WaitGroup
	for range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			results <- process.Start(context.Background())
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	succeeded := 0
	alreadyStarted := 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrProcessAlreadyStarted):
			alreadyStarted++
		default:
			t.Errorf("Process.Start() error = %v", err)
		}
	}
	if succeeded != 1 || alreadyStarted != callers-1 || api.startCalls != 1 {
		t.Fatalf("concurrent starts = %d succeeded, %d one-shot errors, %d Docker calls", succeeded, alreadyStarted, api.startCalls)
	}
}

func TestProcessCleanupIsSafeBeforeStartAndAcrossDockerRemovalRaces(t *testing.T) {
	api := newRuntimeAPIFake()
	process, err := create(context.Background(), api, runtimeProcessSpec(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Stop(context.Background(), time.Second); err != nil {
		t.Fatalf("Stop() before Start error = %v", err)
	}
	if api.stopCalls != 0 {
		t.Fatalf("ContainerStop() calls before Start = %d, want 0", api.stopCalls)
	}
	api.removeErr = errdefs.ErrNotFound
	if err := process.Remove(context.Background()); err != nil {
		t.Fatalf("Remove() after external removal error = %v", err)
	}
	if err := process.Remove(context.Background()); err != nil || api.removeCalls != 1 {
		t.Fatalf("repeated Remove() = (%v, %d calls), want nil and one call", err, api.removeCalls)
	}

	startedAPI := newRuntimeAPIFake()
	started, err := create(context.Background(), startedAPI, runtimeProcessSpec(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := started.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	startedAPI.stopErr = errdefs.ErrNotModified
	startedAPI.removeErr = errdefs.ErrNotFound
	if err := started.Stop(context.Background(), time.Second); err != nil {
		t.Fatalf("Stop() after external stop error = %v", err)
	}
	if err := started.Remove(context.Background()); err != nil {
		t.Fatalf("Remove() after external removal error = %v", err)
	}
}

func TestProcessObservesOnlyDockerConfirmedOOMBeforeRemoval(t *testing.T) {
	for _, test := range []struct {
		name       string
		state      *container.State
		inspectErr error
		wantOOM    bool
		wantExit   bool
	}{
		{name: "oom", state: &container.State{Status: container.StateExited, OOMKilled: true, ExitCode: 137}, wantOOM: true, wantExit: true},
		{name: "exit 137 without oom", state: &container.State{Status: container.StateExited, ExitCode: 137}, wantExit: true},
		{name: "not started", state: &container.State{Status: container.StateCreated}},
		{name: "missing state"},
		{name: "unknown state", state: &container.State{}},
		{name: "container removed", inspectErr: errdefs.ErrNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			labels := map[string]string{RuntimeProcessMarkerLabel: RuntimeProcessMarkerValue}
			api := newRuntimeAPIFake()
			api.inspectErr = test.inspectErr
			api.inspect = mobyclient.ContainerInspectResult{Container: container.InspectResponse{
				ID: "runtime-container", Config: &container.Config{Labels: labels}, State: test.state,
			}}
			process := &Process{ID: "runtime-container", api: api, labels: labels}
			got, err := process.ObserveExit(context.Background())
			if err != nil || got.OOMKilled != test.wantOOM || got.Exited != test.wantExit {
				t.Fatalf("ObserveExit() = (%+v, %v)", got, err)
			}
		})
	}
	api := newRuntimeAPIFake()
	api.inspect = mobyclient.ContainerInspectResult{Container: container.InspectResponse{
		ID: "replacement", Config: &container.Config{Labels: map[string]string{RuntimeProcessMarkerLabel: RuntimeProcessMarkerValue}},
		State: &container.State{OOMKilled: true, ExitCode: 137},
	}}
	process := &Process{ID: "runtime-container", api: api, labels: map[string]string{RuntimeProcessMarkerLabel: RuntimeProcessMarkerValue}}
	if _, err := process.ObserveExit(context.Background()); err == nil {
		t.Fatal("replacement container was accepted as OOM evidence")
	}
}

func TestLostStartAcknowledgementRequiresEnvironmentStop(t *testing.T) {
	api := newRuntimeAPIFake()
	api.startErr = context.DeadlineExceeded
	process, err := create(context.Background(), api, runtimeProcessSpec(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Remove(context.Background())
	if err := process.Start(context.Background()); !errors.Is(err, execution.ErrUnknownEffect) {
		t.Fatalf("ambiguous start = %v", err)
	}
	if err := process.Stop(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if api.stopCalls != 1 {
		t.Fatal("failed start was treated as proof that execution never started")
	}
}

func TestProcessNeverStartedRequiresPositiveNativeEvidence(t *testing.T) {
	zero := "0001-01-01T00:00:00Z"
	for _, test := range []struct {
		name  string
		state container.State
		want  bool
	}{
		{name: "created with explicit zero start", state: container.State{Status: container.StateCreated, StartedAt: zero}, want: true},
		{name: "failed start with explicit zero start", state: container.State{Status: container.StateCreated, StartedAt: zero, Error: "exec unavailable"}, want: true},
		{name: "missing start timestamp", state: container.State{Status: container.StateCreated}},
		{name: "malformed start timestamp", state: container.State{Status: container.StateCreated, StartedAt: "unavailable"}},
		{name: "prior start timestamp", state: container.State{Status: container.StateCreated, StartedAt: "2026-10-08T10:00:00Z"}},
		{name: "running", state: container.State{Status: container.StateRunning, Running: true, StartedAt: zero}},
		{name: "unexpected process", state: container.State{Status: container.StateCreated, StartedAt: zero, Pid: 100}},
		{name: "paused", state: container.State{Status: container.StateCreated, StartedAt: zero, Paused: true}},
		{name: "restarting", state: container.State{Status: container.StateCreated, StartedAt: zero, Restarting: true}},
		{name: "dead", state: container.State{Status: container.StateCreated, StartedAt: zero, Dead: true}},
		{name: "contradictory OOM", state: container.State{Status: container.StateCreated, StartedAt: zero, OOMKilled: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			labels := map[string]string{RuntimeProcessMarkerLabel: RuntimeProcessMarkerValue}
			api := newRuntimeAPIFake()
			api.inspect = mobyclient.ContainerInspectResult{Container: container.InspectResponse{ID: "exact-main", Config: &container.Config{Labels: labels}, State: &test.state}}
			observation, err := observeExit(t.Context(), api, "exact-main", labels)
			if err != nil || observation.NeverStarted != test.want || observation.Exited || observation.OOMKilled {
				t.Fatalf("no-start evidence = (%#v,%v), want never-started %t without exit/OOM", observation, err, test.want)
			}
			if test.want && observation.Resource != "exact-main" {
				t.Fatal("no-start evidence lost immutable resource identity")
			}
		})
	}
}

func TestAsyncWriterDoesNotBlockRuntimeOutput(t *testing.T) {
	target := &blockingWriter{started: make(chan struct{}), release: make(chan struct{})}
	writer := newAsyncWriter(target)
	var releaseOnce sync.Once
	defer func() {
		releaseOnce.Do(func() { close(target.release) })
		writer.Close()
	}()

	_, _ = writer.Write([]byte("first"))
	select {
	case <-target.started:
	case <-time.After(time.Second):
		t.Fatal("asynchronous writer did not start target write")
	}
	written := make(chan struct{})
	go func() {
		for range 1000 {
			_, _ = writer.Write([]byte("more stderr"))
		}
		close(written)
	}()
	select {
	case <-written:
	case <-time.After(time.Second):
		t.Fatal("stderr backpressure blocked the runtime output path")
	}
	releaseOnce.Do(func() { close(target.release) })
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(target.String(), "dropped") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(target.String(), "dropped") {
		t.Fatal("stderr drop was not reported to the diagnostic sink")
	}
}

func TestAsyncWriterDeliversBufferedOutputAfterClose(t *testing.T) {
	target := &blockingWriter{started: make(chan struct{}), release: make(chan struct{})}
	writer := newAsyncWriter(target)
	_, _ = writer.Write([]byte("first;"))
	select {
	case <-target.started:
	case <-time.After(time.Second):
		t.Fatal("asynchronous writer did not start target write")
	}
	// The demultiplexer closes the writer as soon as the attach stream ends,
	// while earlier stderr chunks may still wait behind a slow diagnostic sink.
	_, _ = writer.Write([]byte("second;"))
	_, _ = writer.Write([]byte("third;"))
	writer.Close()
	close(target.release)
	deadline := time.Now().Add(time.Second)
	for target.String() != "first;second;third;" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := target.String(); got != "first;second;third;" {
		t.Fatalf("stderr accepted before close was lost: %q", got)
	}
}

type blockingWriter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	mutex   sync.Mutex
	output  strings.Builder
}

type runtimeAPIFake struct {
	mutex       sync.Mutex
	peer        net.Conn
	startCalls  int
	stopCalls   int
	removeCalls int
	startErr    error
	stopErr     error
	removeErr   error
	inspect     mobyclient.ContainerInspectResult
	inspectErr  error
}

func (api *runtimeAPIFake) ContainerInspect(_ context.Context, id string, _ mobyclient.ContainerInspectOptions) (mobyclient.ContainerInspectResult, error) {
	return api.inspect, api.inspectErr
}

func newRuntimeAPIFake() *runtimeAPIFake { return &runtimeAPIFake{} }

func (*runtimeAPIFake) ContainerCreate(context.Context, mobyclient.ContainerCreateOptions) (mobyclient.ContainerCreateResult, error) {
	return mobyclient.ContainerCreateResult{ID: "runtime-container"}, nil
}

func (api *runtimeAPIFake) ContainerAttach(context.Context, string, mobyclient.ContainerAttachOptions) (mobyclient.ContainerAttachResult, error) {
	connection, peer := net.Pipe()
	api.peer = peer
	return mobyclient.ContainerAttachResult{HijackedResponse: mobyclient.HijackedResponse{
		Conn: connection, Reader: bufio.NewReader(connection),
	}}, nil
}

func (api *runtimeAPIFake) ContainerStart(context.Context, string, mobyclient.ContainerStartOptions) (mobyclient.ContainerStartResult, error) {
	api.mutex.Lock()
	defer api.mutex.Unlock()
	api.startCalls++
	return mobyclient.ContainerStartResult{}, api.startErr
}

func (api *runtimeAPIFake) ContainerStop(context.Context, string, mobyclient.ContainerStopOptions) (mobyclient.ContainerStopResult, error) {
	api.mutex.Lock()
	defer api.mutex.Unlock()
	api.stopCalls++
	return mobyclient.ContainerStopResult{}, api.stopErr
}

func (*runtimeAPIFake) ContainerWait(context.Context, string, mobyclient.ContainerWaitOptions) mobyclient.ContainerWaitResult {
	return mobyclient.ContainerWaitResult{
		Result: make(chan container.WaitResponse), Error: make(chan error),
	}
}

func (api *runtimeAPIFake) ContainerRemove(context.Context, string, mobyclient.ContainerRemoveOptions) (mobyclient.ContainerRemoveResult, error) {
	api.mutex.Lock()
	defer api.mutex.Unlock()
	api.removeCalls++
	if api.peer != nil {
		_ = api.peer.Close()
	}
	return mobyclient.ContainerRemoveResult{}, api.removeErr
}

func runtimeProcessSpec() Spec {
	return Spec{
		Name: "runtime", Image: testImage, Platform: Platform{OS: "linux", Architecture: "arm64"},
		User: "10001:10001", WorkingDir: testWorkspacePath, Command: []string{"/usr/local/bin/node", "/opt/omnigrex/pi/runner.mjs"},
	}
}

func (writer *blockingWriter) Write(data []byte) (int, error) {
	writer.once.Do(func() {
		close(writer.started)
	})
	<-writer.release
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	_, _ = writer.output.Write(data)
	return len(data), nil
}

func (writer *blockingWriter) String() string {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()
	return writer.output.String()
}
