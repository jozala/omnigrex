package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/doctor"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	dockerruntime "github.com/jozala/omnigrex/internal/runtime/docker"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestDoctorCommandReportsAllChecksAndFailsWhenAnyCheckFails(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := runDoctorCommand(context.Background(), []string{"--repository", "jozala/omnigrex"}, doctorTestEnvironment, &stdout, &stderr,
		func(_ context.Context, _ config.Config, repository doctor.Repository) ([]doctor.Result, error) {
			if repository.Owner != "jozala" || repository.Name != "omnigrex" {
				t.Fatalf("repository = %#v", repository)
			}
			return []doctor.Result{{Name: "postgres"}, {Name: "reviewer-app", Err: errors.New("not installed")}, {Name: "docker"}}, nil
		})
	if exitCode != 1 {
		t.Fatalf("exit code = %d, want 1", exitCode)
	}
	for _, want := range []string{"PASS configuration", "PASS postgres", "FAIL reviewer-app: not installed", "PASS docker"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout does not contain %q: %s", want, stdout.String())
		}
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %s", stderr.String())
	}
}

func TestDoctorCommandRejectsInvalidRepositoryWithoutRunningChecks(t *testing.T) {
	var stdout, stderr bytes.Buffer
	called := false
	exitCode := runDoctorCommand(context.Background(), []string{"--repository", "invalid"}, doctorTestEnvironment, &stdout, &stderr,
		func(context.Context, config.Config, doctor.Repository) ([]doctor.Result, error) {
			called = true
			return nil, nil
		})
	if exitCode != 2 || called || !strings.Contains(stderr.String(), "OWNER/REPOSITORY") {
		t.Fatalf("exit code = %d, called = %t, stderr = %s", exitCode, called, stderr.String())
	}
}

func TestDoctorCommandReportsInvalidConfigurationWithoutRunningChecks(t *testing.T) {
	var stdout, stderr bytes.Buffer
	called := false
	exitCode := runDoctorCommand(context.Background(), []string{"--repository", "jozala/omnigrex"}, func(name string) string {
		switch name {
		case "OMNIGREX_DATABASE_URL":
			return "not-a-database-url"
		case "OMNIGREX_GITHUB_DEVELOPER_APP_ID":
			return "not-an-id"
		default:
			return doctorTestEnvironment(name)
		}
	}, &stdout, &stderr,
		func(context.Context, config.Config, doctor.Repository) ([]doctor.Result, error) {
			called = true
			return nil, nil
		})
	if exitCode != 1 || called || !strings.Contains(stdout.String(), "FAIL configuration: OMNIGREX_DATABASE_URL must be a PostgreSQL URL") ||
		!strings.Contains(stdout.String(), "FAIL configuration: OMNIGREX_GITHUB_DEVELOPER_APP_ID must be a positive integer") ||
		strings.Contains(stdout.String(), "PASS configuration") {
		t.Fatalf("exit code = %d, called = %t, stdout = %s", exitCode, called, stdout.String())
	}
}

func TestDoctorCommandSucceedsWhenEveryCheckPasses(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := runDoctorCommand(context.Background(), []string{"--repository=jozala/omnigrex"}, doctorTestEnvironment, &stdout, &stderr,
		func(context.Context, config.Config, doctor.Repository) ([]doctor.Result, error) {
			return []doctor.Result{{Name: "postgres"}, {Name: "docker"}}, nil
		})
	if exitCode != 0 || stderr.Len() != 0 {
		t.Fatalf("exit code = %d, stderr = %s", exitCode, stderr.String())
	}
}

func doctorTestEnvironment(name string) string {
	values := map[string]string{
		"OMNIGREX_PI_IMAGE":                          "registry.example/omnigrex/pi@sha256:" + strings.Repeat("a", 64),
		"OMNIGREX_PI_PLATFORM":                       "linux/amd64",
		"OMNIGREX_GITHUB_DEVELOPER_APP_ID":           "1",
		"OMNIGREX_GITHUB_REVIEWER_APP_ID":            "2",
		"OMNIGREX_GITHUB_DEVELOPER_PRIVATE_KEY_FILE": "/run/secrets/developer.pem",
		"OMNIGREX_GITHUB_REVIEWER_PRIVATE_KEY_FILE":  "/run/secrets/reviewer.pem",
		"OMNIGREX_GITHUB_WEBHOOK_SECRET_FILE":        "/run/secrets/webhook",
		"OMNIGREX_PROVIDER_CREDENTIALS_FILE":         "/run/secrets/provider.json",
	}
	return values[name]
}

func TestOperationalLogAdaptersExposeSafeAgentTurnEvidence(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	sink := loggingAgentEventSink{logger: logger}
	if err := sink.Emit(context.Background(), agentevent.AgentEvent{
		AssignmentID: "assignment-1", AgentSessionID: "session-1", TurnID: "turn-1", ExecutionEpoch: 2, ControlRevision: 3,
		Kind: "tool_call_update", Metadata: agentevent.OperationalMetadata{
			ToolCallID: "call-1", ToolName: "omnigrex_request_review", Status: "failed", FailureClass: "mutation_not_admitted",
			Runtime: []byte(`{"content":"credential-sentinel"}`),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := sink.Emit(context.Background(), agentevent.AgentEvent{
		AssignmentID: "assignment-1", AgentSessionID: "session-1", TurnID: "turn-1",
		Kind: "tool_call_update", Metadata: agentevent.OperationalMetadata{
			ToolCallID: "successful-call", ToolName: "omnigrex_get_work_item", Status: "completed",
		},
	}); err != nil {
		t.Fatal(err)
	}
	logged := output.String()
	for _, want := range []string{"Agent MCP tool failed", "omnigrex_request_review", "mutation_not_admitted"} {
		if !strings.Contains(logged, want) {
			t.Errorf("operational logs do not contain %q: %s", want, logged)
		}
	}
	if strings.Contains(logged, "credential-sentinel") {
		t.Fatalf("operational logs contain runtime content: %s", logged)
	}
	if strings.Contains(logged, "arbitrary agent diagnostic") || strings.Contains(logged, "provider-value-sentinel") {
		t.Fatalf("INFO operational logs contain Agent-controlled diagnostic: %s", logged)
	}
	if strings.Contains(logged, "successful-call") {
		t.Fatalf("INFO operational logs contain successful agent lifecycle noise: %s", logged)
	}
}

func TestAgentEventLogFallbackDoesNotChangeMetadataOrSuccessfulUpdates(t *testing.T) {
	for _, test := range []struct{ status, tool, want string }{
		{"failed", "omnigrex_get_work_item", "unclassified"},
		{"completed", "omnigrex_get_work_item", ""},
		{"failed", "local_tool", ""},
	} {
		t.Run(test.status+test.tool, func(t *testing.T) {
			var output bytes.Buffer
			sink := loggingAgentEventSink{logger: slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))}
			event := agentevent.AgentEvent{Metadata: agentevent.OperationalMetadata{
				ToolCallID: "call-1", ToolName: test.tool, Status: test.status, Runtime: json.RawMessage(`{"rawOutput":"credential-sentinel"}`),
			}}
			if err := sink.Emit(context.Background(), event); err != nil {
				t.Fatal(err)
			}
			var logged map[string]any
			if err := json.Unmarshal(output.Bytes(), &logged); err != nil {
				t.Fatal(err)
			}
			if logged["failure_class"] != test.want || event.Metadata.FailureClass != "" || strings.Contains(output.String(), "credential-sentinel") {
				t.Fatalf("fallback changed metadata or leaked output: %s", &output)
			}
			if test.status == "completed" && logged["msg"] != "Agent tool update" {
				t.Fatalf("successful update labeled failure: %s", &output)
			}
		})
	}
}

func TestReadNonemptyJSONObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "provider.json")
	const credential = `{"provider":{"apiKey":"credential-sentinel"}}`
	if err := os.WriteFile(path, []byte(credential), 0o600); err != nil {
		t.Fatalf("write provider credential fixture: %v", err)
	}

	got, err := readNonemptyJSONObject(path)
	if err != nil {
		t.Fatalf("readNonemptyJSONObject() error = %v", err)
	}
	if string(got) != credential {
		t.Fatal("readNonemptyJSONObject() did not preserve the raw JSON")
	}
	zeroBytes(got)
}

func TestReadNonemptyJSONObjectRejectsInvalidContentWithoutDisclosure(t *testing.T) {
	for _, content := range []string{"", "null", "[]", "{}", `{"secret":"credential-sentinel"} trailing`} {
		t.Run(content, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "provider.json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatalf("write provider credential fixture: %v", err)
			}

			got, err := readNonemptyJSONObject(path)
			if err == nil || got != nil {
				t.Fatalf("readNonemptyJSONObject() = (%q, %v), want validation error", got, err)
			}
			if content != "" && strings.Contains(err.Error(), content) || strings.Contains(err.Error(), "credential-sentinel") {
				t.Fatalf("validation error disclosed file content: %v", err)
			}
		})
	}
}

func TestImportRuntimeProfileCompatibilityResultsRejectsMalformedAndMismatchedFiles(t *testing.T) {
	target := mainTestRuntimeProfile(t, "b")
	importer := &compatibilityImporterFake{}
	malformed := filepath.Join(t.TempDir(), "malformed.json")
	if err := os.WriteFile(malformed, []byte(`{"schema_version":"wrong","results":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := importRuntimeProfileCompatibilityResults(context.Background(), importer, malformed, "docker", target); err == nil {
		t.Fatal("malformed compatibility result startup import error = nil")
	}
	if importer.calls != 0 {
		t.Fatalf("malformed compatibility result import calls = %d, want 0", importer.calls)
	}

	result := mainTestCompatibilityResult(mainTestRuntimeProfile(t, "a").Binding(),
		mainTestRuntimeProfile(t, "c").Binding(), runtimeprofile.Platform{OS: "linux", Arch: "amd64"},
		time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC))
	encoded, err := json.Marshal(runtimeprofile.CompatibilityResultsFile{
		SchemaVersion: runtimeprofile.CompatibilityResultsSchemaVersion,
		Results:       []runtimeprofile.CompatibilityResult{result},
	})
	if err != nil {
		t.Fatal(err)
	}
	mismatched := filepath.Join(t.TempDir(), "mismatched.json")
	if err := os.WriteFile(mismatched, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := importRuntimeProfileCompatibilityResults(context.Background(), importer, mismatched, "docker", target); err == nil {
		t.Fatal("mismatched compatibility result startup import error = nil")
	}
	if importer.calls != 0 {
		t.Fatalf("mismatched compatibility result import calls = %d, want 0", importer.calls)
	}
}

func TestImportRuntimeProfileCompatibilityResultsImportsExactTargetAndIsOptional(t *testing.T) {
	target := mainTestRuntimeProfile(t, "b")
	importer := &compatibilityImporterFake{}
	if err := importRuntimeProfileCompatibilityResults(context.Background(), importer, "", "docker", target); err != nil {
		t.Fatalf("optional compatibility result import error = %v", err)
	}
	if importer.calls != 0 {
		t.Fatalf("optional compatibility result import calls = %d, want 0", importer.calls)
	}

	result := mainTestCompatibilityResult(mainTestRuntimeProfile(t, "a").Binding(), target.Binding(),
		runtimeprofile.Platform{OS: "linux", Arch: "amd64"}, time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC))
	encoded, err := json.Marshal(runtimeprofile.CompatibilityResultsFile{
		SchemaVersion: runtimeprofile.CompatibilityResultsSchemaVersion,
		Results:       []runtimeprofile.CompatibilityResult{result},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "compatibility.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := importRuntimeProfileCompatibilityResults(context.Background(), importer, path, "docker", target); err != nil {
		t.Fatalf("exact compatibility result import error = %v", err)
	}
	if importer.calls != 1 || len(importer.file.Results) != 1 || importer.file.Results[0] != result {
		t.Fatalf("compatibility import = calls %d, file %#v", importer.calls, importer.file)
	}
}

func mainTestCompatibilityResult(source, target runtimeprofile.Binding, platform runtimeprofile.Platform, qualifiedAt time.Time) runtimeprofile.CompatibilityResult {
	return runtimeprofile.CompatibilityResult{
		Source: source, Target: target, Platform: platform,
		StateContractVersion: runtimeprofile.StateContractVersion, WorkspacePath: runtimeprofile.StableWorkspacePath,
		QualificationSuite: runtimeprofile.CompatibilityQualificationSuite, QualificationVersion: runtimeprofile.CompatibilityQualificationVersion,
		QualifiedAt: qualifiedAt.UTC().Truncate(time.Second).Format(time.RFC3339), Outcome: "success",
		BackendFamily: "docker", BackendContractVersion: 1,
	}
}

func TestImportPiCompatibilityResultsRequiresConfiguredTargetAndBackend(t *testing.T) {
	platform := runtimeprofile.Platform{OS: "linux", Arch: "amd64"}
	source, err := runtimeprofile.NewPiV2("registry.example/omnigrex/pi@sha256:"+strings.Repeat("a", 64), platform)
	if err != nil {
		t.Fatal(err)
	}
	target, err := runtimeprofile.NewPiV2("registry.example/omnigrex/pi@sha256:"+strings.Repeat("b", 64), platform)
	if err != nil {
		t.Fatal(err)
	}
	result := runtimeprofile.CompatibilityResult{Source: source.Binding(), Target: target.Binding(), Platform: platform, StateContractVersion: runtimeprofile.PiStateContractVersion, WorkspacePath: "/workspace", QualificationSuite: runtimeprofile.PiCompatibilityQualificationSuite, QualificationVersion: "1", QualifiedAt: "2026-10-10T12:00:00Z", Outcome: "success", BackendFamily: "docker", BackendContractVersion: 1}
	encoded, err := json.Marshal(runtimeprofile.CompatibilityResultsFile{SchemaVersion: runtimeprofile.PiCompatibilityResultsSchemaVersion, Results: []runtimeprofile.CompatibilityResult{result}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "compatibility.json")
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	importer := &compatibilityImporterFake{}
	for _, tc := range []struct {
		backend string
		target  runtimeprofile.Profile
	}{{"microsandbox", target}, {"docker", source}} {
		if err := importRuntimeProfileCompatibilityResults(t.Context(), importer, path, tc.backend, tc.target); err == nil {
			t.Fatal("unqualified Pi configuration accepted")
		}
	}
	if importer.calls != 0 {
		t.Fatal("mismatched Pi evidence imported")
	}
	if err := importRuntimeProfileCompatibilityResults(t.Context(), importer, path, "docker", target); err != nil {
		t.Fatal(err)
	}
	if importer.calls != 1 {
		t.Fatal("Pi evidence was not imported")
	}
}

func TestPIDBudgetUpgradeRequiresClearingOrReplacingStaleCompatibilityFile(t *testing.T) {
	current := mainTestRuntimeProfile(t, "b")
	contract := current.Contract()
	contract.PIDsLimit = 128
	legacy, err := runtimeprofile.New(contract)
	if err != nil {
		t.Fatal(err)
	}
	result := runtimeprofile.CompatibilityResult{Source: mainTestRuntimeProfile(t, "a").Binding(), Target: legacy.Binding(),
		Platform: contract.Platform, StateContractVersion: runtimeprofile.PiStateContractVersion, WorkspacePath: "/workspace",
		QualificationSuite: runtimeprofile.PiCompatibilityQualificationSuite, QualificationVersion: "1", QualifiedAt: "2026-10-10T12:00:00Z",
		Outcome: "success", BackendFamily: "docker", BackendContractVersion: 1}
	encoded, _ := json.Marshal(runtimeprofile.CompatibilityResultsFile{SchemaVersion: runtimeprofile.PiCompatibilityResultsSchemaVersion, Results: []runtimeprofile.CompatibilityResult{result}})
	path := filepath.Join(t.TempDir(), "historical-compatibility.json")
	if err := os.WriteFile(path, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	importer := &compatibilityImporterFake{}
	if err := importRuntimeProfileCompatibilityResults(t.Context(), importer, path, "docker", legacy); err != nil {
		t.Fatalf("historical artifact was invalid before the upgrade: %v", err)
	}
	if err := importRuntimeProfileCompatibilityResults(t.Context(), importer, path, "docker", current); err == nil {
		t.Fatal("same-image PID upgrade reused evidence for another exact target")
	}
	if err := importRuntimeProfileCompatibilityResults(t.Context(), importer, "", "docker", current); err != nil {
		t.Fatalf("explicitly clearing optional import configuration blocked startup: %v", err)
	}
	if importer.calls != 1 {
		t.Fatal("stale or cleared artifact was imported for the new budget")
	}
	if preserved, err := os.ReadFile(path); err != nil || string(preserved) != string(encoded) {
		t.Fatal("historical evidence was rewritten during orchestrator upgrade")
	}
	// A separately supplied result must identify the newly qualified exact
	// source/target contracts, even when the image itself is unchanged.
	result.Source, result.Target = legacy.Binding(), current.Binding()
	replacement, _ := json.Marshal(runtimeprofile.CompatibilityResultsFile{SchemaVersion: runtimeprofile.PiCompatibilityResultsSchemaVersion, Results: []runtimeprofile.CompatibilityResult{result}})
	replacementPath := filepath.Join(t.TempDir(), "current-compatibility.json")
	if err := os.WriteFile(replacementPath, replacement, 0600); err != nil {
		t.Fatal(err)
	}
	if err := importRuntimeProfileCompatibilityResults(t.Context(), importer, replacementPath, "docker", current); err != nil || importer.calls != 2 {
		t.Fatalf("qualified replacement artifact import = %v, calls %d", err, importer.calls)
	}
}

func TestStartupDockerAdapterTranslatesInventoryAndCleanupIdentities(t *testing.T) {
	identity := dockerruntime.RuntimeProcessIdentity{
		AssignmentID: "10000000-0000-4000-8000-000000000001", AgentSessionID: "20000000-0000-4000-8000-000000000001",
		AgentTurnID: "30000000-0000-4000-8000-000000000001", ExecutionEpoch: 9,
		RuntimeProfile: dockerruntime.RuntimeProfileIdentity{Name: "pi-rpc", Version: "v2"},
	}
	overflow := identity
	overflow.ExecutionEpoch = math.MaxUint64
	inventory := &startupInventoryFake{snapshot: dockerruntime.RuntimeProcessInventorySnapshot{
		Processes: []dockerruntime.ManagedRuntimeProcess{{Identity: identity, ContainerID: "process"}},
		Duplicates: []dockerruntime.DuplicateManagedRuntimeProcess{{
			Identity: overflow, ContainerIDs: []string{"overflow-a", "overflow-b"},
		}},
		Malformed: []dockerruntime.MalformedManagedRuntimeProcess{{
			ContainerID: "malformed", Reason: dockerruntime.MalformedIncompleteIdentity,
		}},
	}}
	cleaner := &startupCleanerFake{}
	adapter := dockerruntime.NewRecovery(inventory, cleaner)

	snapshot, err := adapter.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	wantIdentity := store.AgentTurnRuntimeIdentity{
		AssignmentID: identity.AssignmentID, AgentSessionID: identity.AgentSessionID,
		AgentTurnID: identity.AgentTurnID, ExecutionEpoch: 9,
		RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
	}
	if len(snapshot.Processes) != 1 || snapshot.Processes[0].Identity != wantIdentity || len(snapshot.Duplicates) != 0 {
		t.Fatalf("translated Runtime Processes = %#v, duplicates %#v", snapshot.Processes, snapshot.Duplicates)
	}
	if got := []string{string(snapshot.Malformed[0].Resource), string(snapshot.Malformed[1].Resource), string(snapshot.Malformed[2].Resource)}; !slices.Equal(got, []string{"overflow-a", "overflow-b", "malformed"}) {
		t.Fatalf("translated malformed containers = %v", got)
	}

	if err := adapter.EnsureAbsent(context.Background(), wantIdentity); err != nil {
		t.Fatalf("EnsureAbsent() error = %v", err)
	}
	wantLabels := map[string]string{
		dockerruntime.RuntimeProcessAssignmentLabel: identity.AssignmentID,
		dockerruntime.RuntimeProcessSessionLabel:    identity.AgentSessionID,
		dockerruntime.RuntimeProcessTurnLabel:       identity.AgentTurnID,
		dockerruntime.RuntimeProcessEpochLabel:      "9",
		dockerruntime.RuntimeProfileIdentityLabel:   "pi-rpc/v2",
	}
	if !maps.Equal(cleaner.labels, wantLabels) {
		t.Fatalf("EnsureAbsent() labels = %#v, want %#v", cleaner.labels, wantLabels)
	}
	if err := adapter.EnsureMalformedAbsent(context.Background(), execution.MalformedProcess{Resource: "malformed"}); err != nil {
		t.Fatalf("EnsureMalformedAbsent() error = %v", err)
	}
	if cleaner.malformedContainerID != "malformed" {
		t.Fatalf("malformed cleanup container ID = %q", cleaner.malformedContainerID)
	}
}

func TestPrepareStartupValidatesBindingsBeforeReconciliation(t *testing.T) {
	events := []string{}
	bindings := startupBindingCheckerFake{check: func(context.Context) error {
		events = append(events, "bindings")
		return nil
	}}
	reconciler := startupReconcilerFake{reconcile: func(context.Context) (turnexecution.ReconciliationResult, error) {
		events = append(events, "reconcile")
		return turnexecution.ReconciliationResult{Passes: 2}, nil
	}}

	result, err := prepareStartup(context.Background(), time.Second, bindings, reconciler)
	if err != nil || result.Passes != 2 {
		t.Fatalf("prepareStartup() = (%#v, %v)", result, err)
	}
	if !slices.Equal(events, []string{"bindings", "reconcile"}) {
		t.Fatalf("startup order = %v", events)
	}

	configurationErr := errors.New("protected binding unavailable")
	bindings.check = func(context.Context) error { return configurationErr }
	reconciler.reconcile = func(context.Context) (turnexecution.ReconciliationResult, error) {
		t.Fatal("reconciliation ran after binding validation failed")
		return turnexecution.ReconciliationResult{}, nil
	}
	if _, err := prepareStartup(context.Background(), time.Second, bindings, reconciler); !errors.Is(err, configurationErr) {
		t.Fatalf("prepareStartup() error = %v, want protected binding failure", err)
	}
}

func TestCombinedReadinessIncludesProtectedImageAvailability(t *testing.T) {
	missingImage := errors.New("protected exact image absent")
	checks := []string{}
	readiness := combinedReadiness(time.Second,
		func(context.Context) error { checks = append(checks, "database"); return nil },
		func(context.Context) error { checks = append(checks, "docker"); return nil },
		func(context.Context) error { checks = append(checks, "protected-images"); return missingImage },
	)

	if err := readiness.Check(context.Background()); !errors.Is(err, missingImage) {
		t.Fatalf("Check() error = %v, want protected image failure", err)
	}
	if !slices.Equal(checks, []string{"database", "docker", "protected-images"}) {
		t.Fatalf("readiness checks = %v", checks)
	}
}

type startupInventoryFake struct {
	snapshot dockerruntime.RuntimeProcessInventorySnapshot
}

type compatibilityImporterFake struct {
	calls int
	file  runtimeprofile.CompatibilityResultsFile
}

func (importer *compatibilityImporterFake) ImportRuntimeProfileCompatibilityResults(_ context.Context, file runtimeprofile.CompatibilityResultsFile) error {
	importer.calls++
	importer.file = file
	return nil
}

func mainTestRuntimeProfile(t *testing.T, digestDigit string) runtimeprofile.Profile {
	t.Helper()
	value, err := runtimeprofile.NewPiV2(
		"registry.example/omnigrex/pi@sha256:"+strings.Repeat(digestDigit, 64),
		runtimeprofile.Platform{OS: "linux", Arch: "amd64"},
	)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func (inventory *startupInventoryFake) List(context.Context) (dockerruntime.RuntimeProcessInventorySnapshot, error) {
	return inventory.snapshot, nil
}

type startupCleanerFake struct {
	labels               map[string]string
	malformedContainerID string
}

func (*startupCleanerFake) EnsureOrphansAbsent(context.Context, execution.Key, []string) error {
	return nil
}

func (cleaner *startupCleanerFake) EnsureKeyAbsent(_ context.Context, key execution.Key) error {
	cleaner.labels = map[string]string{
		dockerruntime.RuntimeProcessAssignmentLabel: key.AssignmentID, dockerruntime.RuntimeProcessSessionLabel: key.AgentSessionID,
		dockerruntime.RuntimeProcessTurnLabel: key.AgentTurnID, dockerruntime.RuntimeProcessEpochLabel: "9",
		dockerruntime.RuntimeProfileIdentityLabel: key.RuntimeProfileName + "/" + key.RuntimeProfileVersion,
	}
	return nil
}

func (cleaner *startupCleanerFake) EnsureManagedContainerAbsent(_ context.Context, containerID string) error {
	cleaner.malformedContainerID = containerID
	return nil
}

type startupBindingCheckerFake struct {
	check func(context.Context) error
}

func (checker startupBindingCheckerFake) CheckBindings(ctx context.Context) error {
	return checker.check(ctx)
}

type startupReconcilerFake struct {
	reconcile func(context.Context) (turnexecution.ReconciliationResult, error)
}

func (reconciler startupReconcilerFake) Reconcile(ctx context.Context) (turnexecution.ReconciliationResult, error) {
	return reconciler.reconcile(ctx)
}

func TestProviderFailureOperationalLogIsStructuredAndCorrelated(t *testing.T) {
	var output bytes.Buffer
	sink := loggingAgentEventSink{logger: slog.New(slog.NewJSONHandler(&output, nil))}
	runtime, err := json.Marshal(map[string]any{"provider_failure": agent.ParseProviderDiagnostic([]byte(`{"stage":"provider_http","cause":"http","http_status":502,"code":"model_not_found","message":"SENTINEL"}`))})
	if err != nil {
		t.Fatal(err)
	}
	err = sink.Emit(t.Context(), agentevent.AgentEvent{WorkflowID: "workflow", RetryOfTurnID: "interrupted-turn", AssignmentID: "participant", AgentSessionID: "session", TurnID: "turn", ExecutionEpoch: 2, Kind: "provider_request_failed", Metadata: agentevent.OperationalMetadata{Status: "failed", FailureClass: "subscription_temporary", Runtime: runtime}})
	if err != nil {
		t.Fatal(err)
	}
	var log map[string]any
	if err := json.Unmarshal(output.Bytes(), &log); err != nil {
		t.Fatal(err)
	}
	if log["workflow_id"] != "workflow" || log["retry_of_turn_id"] != "interrupted-turn" || log["agent_turn_id"] != "turn" || log["failure_class"] != "subscription_temporary" {
		t.Fatalf("missing correlation: %v", log)
	}
	diagnostic := log["runtime"].(map[string]any)["provider_failure"].(map[string]any)
	if diagnostic["stage"] != "provider_http" || diagnostic["http_status"] != float64(502) || diagnostic["code"] != "model_not_found" {
		t.Fatalf("lost evidence: %v", log)
	}
	if strings.Contains(output.String(), "SENTINEL") {
		t.Fatal("raw provider data logged")
	}
}
