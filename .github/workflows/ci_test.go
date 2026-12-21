package workflows

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type ciJob struct {
	If    string    `yaml:"if"`
	Needs yaml.Node `yaml:"needs"`
	Steps []ciStep  `yaml:"steps"`
}

type ciStep struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	With map[string]string `yaml:"with"`
}

func readCIJobs(t *testing.T) map[string]ciJob {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate CI workflow test")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(source), "ci.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]ciJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow.Jobs
}

func ciNeeds(t *testing.T, job ciJob) []string {
	t.Helper()
	switch job.Needs.Kind {
	case 0:
		return nil
	case yaml.ScalarNode:
		return []string{job.Needs.Value}
	case yaml.SequenceNode:
		var needs []string
		if err := job.Needs.Decode(&needs); err != nil {
			t.Fatal(err)
		}
		return needs
	default:
		t.Fatal("invalid CI needs")
		return nil
	}
}

func TestCIQualificationDependencies(t *testing.T) {
	jobs := readCIJobs(t)
	qualifications := []string{"docker-check", "development-qualification", "microsandbox"}
	for _, name := range qualifications {
		job, ok := jobs[name]
		if !ok {
			t.Fatalf("missing qualification %s", name)
		}
		if needs := ciNeeds(t, job); len(needs) != 0 || job.If != "" {
			t.Errorf("%s must run independently on every CI event, got needs %v, if %q", name, needs, job.If)
		}
	}
	if got := ciNeeds(t, jobs["check"]); !reflect.DeepEqual(got, qualifications) {
		t.Errorf("stable required check must gate all qualifications, got %v", got)
	}
	if got := jobs["check"].If; got != "always()" {
		t.Errorf("aggregate must run even when a qualification fails or is skipped, got %q", got)
	}
	if got := ciNeeds(t, jobs["publish"]); !reflect.DeepEqual(got, []string{"check"}) {
		t.Errorf("publication must require the aggregate, got %v", got)
	}
	if got := jobs["publish"].If; got != "github.event_name == 'push' && github.ref == 'refs/heads/main'" {
		t.Errorf("publication must remain main-push-only, got %q", got)
	}
}

func TestCIAggregateFailsClosed(t *testing.T) {
	job := readCIJobs(t)["check"]
	if len(job.Steps) != 1 || job.Steps[0].Run == "" {
		t.Fatal("expected one executable aggregate step")
	}
	step := job.Steps[0]
	// Execute the actual shell against every Actions prerequisite outcome.
	// Resolve the workflow's env expressions so a wrong needs reference fails too.
	results := []string{"success", "failure", "cancelled", "skipped", ""}
	for _, docker := range results {
		for _, development := range results {
			for _, microsandbox := range results {
				t.Run(fmt.Sprintf("docker=%s/development=%s/microsandbox=%s", docker, development, microsandbox), func(t *testing.T) {
					values := map[string]string{
						"${{ needs.docker-check.result }}":              docker,
						"${{ needs.development-qualification.result }}": development,
						"${{ needs.microsandbox.result }}":              microsandbox,
					}
					cmd := exec.Command("sh", "-ec", step.Run)
					cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
					for name, expression := range step.Env {
						value, ok := values[expression]
						if !ok {
							t.Fatalf("unexpected aggregate expression %q", expression)
						}
						cmd.Env = append(cmd.Env, name+"="+value)
					}
					output, err := cmd.CombinedOutput()
					wantSuccess := docker == "success" && development == "success" && microsandbox == "success"
					if (err == nil) != wantSuccess {
						t.Fatalf("success = %t, want %t: %s (%v)", err == nil, wantSuccess, output, err)
					}
				})
			}
		}
	}
}

func TestCITimingCaptureAndPublicationStayOnTheDockerRunner(t *testing.T) {
	jobs := readCIJobs(t)
	wantSteps := []string{"Build test timing tool", "Run unit tests", "Run Docker-backed integration tests", "Summarize test timings", "Upload test timings"}
	var found []string
	for jobName, job := range jobs {
		for _, step := range job.Steps {
			for _, name := range wantSteps {
				if step.Name != name {
					continue
				}
				if jobName != "docker-check" {
					t.Errorf("%s must run alongside its captures in docker-check, not %s", name, jobName)
					continue
				}
				found = append(found, name)
				switch name {
				case "Build test timing tool":
					if !strings.Contains(step.Run, `go build -o "$RUNNER_TEMP/omnigrex-test-timings" ./scripts/test-timings`) {
						t.Error("missing timing executable build")
					}
				case "Run unit tests":
					if !strings.Contains(step.Run, `run "$RUNNER_TEMP/test-timings" unit -- go test -race -count=1 -json ./...`) {
						t.Error("unit timing capture lost")
					}
				case "Run Docker-backed integration tests":
					for _, label := range []string{"integration", "pi-protocol"} {
						if !strings.Contains(step.Run, `run "$RUNNER_TEMP/test-timings" `+label+` -- go test`) {
							t.Errorf("%s timing capture lost", label)
						}
					}
				case "Summarize test timings":
					if step.If != "always()" || !strings.Contains(step.Run, `report "$RUNNER_TEMP/test-timings" unit integration pi-protocol >> "$GITHUB_STEP_SUMMARY"`) {
						t.Error("timing summary must retain all captures even after failure")
					}
				case "Upload test timings":
					if step.If != "always()" || !strings.HasPrefix(step.Uses, "actions/upload-artifact@") || step.With["name"] != "check-test-timings" || step.With["path"] != "${{ runner.temp }}/test-timings/" || step.With["retention-days"] != "7" {
						t.Error("timing artifacts must retain the capture directory even after failure")
					}
				}
			}
		}
	}
	if !reflect.DeepEqual(found, wantSteps) {
		t.Errorf("Docker timing steps = %v, want %v in that order", found, wantSteps)
	}
}

func TestCIDevelopmentQualificationUsesSelectedGoldenAndPropagatesFailures(t *testing.T) {
	job := readCIJobs(t)["development-qualification"]
	var commands []string
	for _, step := range job.Steps {
		if step.Run != "" {
			commands = append(commands, step.Run)
		}
	}
	if len(commands) == 0 {
		t.Fatal("missing development qualification commands")
	}
	for _, fail := range []string{"", "golden", "development", "module-source", "unit-suite"} {
		t.Run("fail="+fail, func(t *testing.T) {
			dir := t.TempDir()
			golden := "ghcr.io/jozala/omnigrex/pi@sha256:" + strings.Repeat("b", 64)
			selection := []byte(fmt.Sprintf(`{"image":%q}`, golden))
			if err := os.MkdirAll(filepath.Join(dir, "agent/pi"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "agent/pi/selected-bundle.json"), selection, 0600); err != nil {
				t.Fatal(err)
			}
			// An empty runner must pull the selected immutable baseline, not build checkout Pi.
			stub := `#!/bin/sh
set -eu
case "$*" in
  "pull $EXPECTED_GOLDEN")
    stage=golden ;;
  "build --platform linux/amd64 --file agent/environments/omnigrex/Dockerfile --target development --build-arg OMNIGREX_GOLDEN_IMAGE=$EXPECTED_GOLDEN --tag omnigrex/development:dev .")
    test -f golden
    stage=development ;;
  *) echo "unexpected Docker command: $*" >&2; exit 2 ;;
esac
echo "$stage" >> events
test "$FAIL" != "$stage"
touch "$stage"
`
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(dir, "scripts"), 0o700); err != nil {
				t.Fatal(err)
			}
			for script, stage := range map[string]string{"test-development-image-cache.sh": "module-source", "test-development-image-unit.sh": "unit-suite"} {
				body := "set -eu\ntest -f development\necho " + stage + " >> events\ntest \"$FAIL\" != " + stage + "\n"
				if err := os.WriteFile(filepath.Join(dir, "scripts", script), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			for _, run := range commands {
				cmd := exec.Command("sh", "-ec", run)
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "FAIL=" + fail, "EXPECTED_GOLDEN=" + golden}
				if output, runErr := cmd.CombinedOutput(); runErr != nil {
					t.Logf("qualification stopped: %s (%v)", output, runErr)
					err = runErr
					break
				}
			}
			if (err == nil) != (fail == "") {
				t.Fatalf("failure %q: result %v", fail, err)
			}
			data, readErr := os.ReadFile(filepath.Join(dir, "events"))
			if readErr != nil {
				t.Fatal(readErr)
			}
			want := []string{"golden", "development", "module-source", "unit-suite"}
			for index, stage := range want {
				if stage == fail {
					want = want[:index+1]
					break
				}
			}
			if got := strings.Fields(string(data)); !reflect.DeepEqual(got, want) {
				t.Fatalf("qualification events = %v, want %v", got, want)
			}
		})
	}
}

func TestPreAdoptionQualificationCannotPublishOrOverrideProduction(t *testing.T) {
	jobs := readCIJobs(t)
	for _, backend := range []string{"docker", "microsandbox"} {
		j := jobs["qualify-pi-bundle-"+backend]
		if j.If != "github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main' && inputs.pi_mode == 'qualify-candidate'" || !reflect.DeepEqual(ciNeeds(t, j), []string{"validate-pi-dispatch"}) {
			t.Fatal("qualification must be explicit, main-source-only and independent of publication")
		}
		tested, receipt := false, false
		for _, step := range j.Steps {
			if strings.Contains(step.Run, "${{") || strings.Contains(step.Run, "publish-pi-images") {
				t.Fatal("qualification executes dispatch shell or publishes images")
			}
			if strings.Contains(step.Run, "qualify-pi-bundle.sh") {
				tested = true
				if step.Env["OMNIGREX_PI_BACKEND"] != backend || step.Env["PI_CANDIDATE"] != "${{ inputs.pi_candidate }}" {
					t.Fatal("candidate not passed as data")
				}
			}
			if strings.Contains(step.Uses, "upload-artifact") {
				receipt = true
				if step.If != "" || step.With["name"] != "pi-bundle-"+backend+"-${{ github.run_id }}-${{ github.run_attempt }}" {
					t.Fatal("receipt must follow success and bind exact run/attempt/backend")
				}
			}
		}
		if !tested || !receipt {
			t.Fatal("missing qualification/evidence")
		}
	}
}

func TestPublicationCapturesCandidateOriginWithoutChangingProductSelection(t *testing.T) {
	jobs := readCIJobs(t)
	for _, step := range jobs["publish"].Steps {
		if strings.Contains(step.Run, "candidate-record") || strings.HasPrefix(step.With["name"], "pi-candidate-build-") {
			t.Fatal("ordinary publication must not capture or upload candidate")
		}
	}
	job := jobs["build-pi-candidate"]
	if !reflect.DeepEqual(ciNeeds(t, job), []string{"validate-pi-dispatch", "check"}) || job.If != "github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main' && inputs.pi_mode == 'build-candidate'" {
		t.Fatal("candidate publication must be explicit, validated and qualified on trusted main")
	}
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "candidate-record") {
			if step.Env["OMNIGREX_PI_CANDIDATE_IMAGE"] != "${{ steps.images.outputs.pi_candidate_image }}" || step.Env["OMNIGREX_PI_CANDIDATE_SOURCE_COMMIT"] != "${{ github.sha }}" {
				t.Fatal("candidate must capture its own actual build origin, not selected-image provenance")
			}
			return
		}
	}
	t.Fatal("publication must retain an unqualified exact candidate record")
}

func TestRequiredGatesDoNotRequireCrossImageSessionMigration(t *testing.T) {
	found := false
	for _, step := range readCIJobs(t)["docker-check"].Steps {
		for _, line := range strings.Split(step.Run, "\n") {
			if strings.Contains(line, "sh scripts/test-pi-upgrade.sh") {
				found = true
				if !strings.Contains(line, "OMNIGREX_PI_UPGRADE_MODE=bundle") {
					t.Fatal("required Docker gate must not default to optional Session migration")
				}
			}
		}
	}
	if !found {
		t.Fatal("missing retained/fresh Docker qualification")
	}
	mise, err := os.ReadFile("../../mise.toml")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"test-pi-upgrade", "test-pi-microsandbox-upgrade"} {
		if !strings.Contains(string(mise), "OMNIGREX_PI_UPGRADE_MODE=bundle mise run "+task+"\n") {
			t.Fatalf("required aggregate must qualify independent Sessions: %s", task)
		}
	}
}

func TestDispatchRejectsContradictoryOrUntrustedIntent(t *testing.T) {
	for _, event := range []string{"workflow_dispatch", "push", "pull_request", ""} {
		for _, ref := range []string{"refs/heads/main", "refs/heads/topic", "refs/tags/v1", ""} {
			for _, mode := range []string{"build-candidate", "qualify-candidate", "", "product", "unknown"} {
				for _, candidate := range []string{"", `{"image":"captured"}`} {
					cmd := exec.Command("sh", "../../scripts/validate-pi-dispatch.sh")
					cmd.Env = []string{"GITHUB_EVENT_NAME=" + event, "GITHUB_REF=" + ref, "PI_MODE=" + mode, "PI_CANDIDATE=" + candidate}
					output, err := cmd.CombinedOutput()
					want := event == "workflow_dispatch" && ref == "refs/heads/main" && ((mode == "build-candidate" && candidate == "") || (mode == "qualify-candidate" && candidate != ""))
					if (err == nil) != want {
						t.Fatalf("event=%q ref=%q mode=%q candidate=%q: %v %s", event, ref, mode, candidate, err, output)
					}
				}
			}
		}
	}
}

func TestCandidatePublicationAuthorityAndCapture(t *testing.T) {
	data, err := os.ReadFile("ci.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			Permissions map[string]string `yaml:"permissions"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	if workflow.Permissions["packages"] != "" {
		t.Fatal("package write must be job scoped")
	}
	for name, job := range workflow.Jobs {
		if job.Permissions["packages"] == "write" && name != "publish" && name != "build-pi-candidate" {
			t.Fatalf("unexpected publisher: %s", name)
		}
	}
	if workflow.Jobs["build-pi-candidate"].Permissions["packages"] != "write" {
		t.Fatal("candidate job cannot publish")
	}
	job := readCIJobs(t)["build-pi-candidate"]
	validated, published, captured, uploaded := false, false, false, false
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "validate-pi-dispatch.sh") {
			validated = true
		}
		if strings.Contains(step.Run, "docker login") && !validated {
			t.Fatal("registry login before validation")
		}
		if step.Run == "sh scripts/publish-pi-images.sh candidate" {
			published = true
			if !validated || step.Env["OMNIGREX_RELEASE_COMMIT"] != "${{ github.sha }}" || step.Env["PI_MODE"] != "${{ inputs.pi_mode }}" || step.Env["PI_CANDIDATE"] != "${{ inputs.pi_candidate }}" {
				t.Fatal("publication must validate actual inputs and use checkout commit")
			}
		}
		if strings.Contains(step.Run, "candidate-record > pi-candidate.json") {
			captured = published && step.If == ""
		}
		if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
			uploaded = captured && step.If == "" && step.With["name"] == "pi-candidate-build-${{ github.run_id }}-${{ github.run_attempt }}" && step.With["path"] == "pi-candidate.json" && step.With["if-no-files-found"] == "error"
		}
	}
	if !uploaded {
		t.Fatal("candidate artifact must follow successful publication and capture with exact run/attempt identity")
	}
}

func TestDispatchRequiresIntentAfterWorkflowDefaultResolution(t *testing.T) {
	data, err := os.ReadFile("ci.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		On struct {
			Dispatch struct {
				Inputs map[string]struct {
					Default string `yaml:"default"`
				} `yaml:"inputs"`
			} `yaml:"workflow_dispatch"`
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		inputs      map[string]string
		wantSuccess bool
	}{
		{name: "omitted mode and candidate", inputs: map[string]string{}},
		{name: "omitted mode with captured candidate", inputs: map[string]string{"pi_candidate": `{"image":"captured"}`}},
		{name: "explicit empty mode", inputs: map[string]string{"pi_mode": "", "pi_candidate": `{"image":"captured"}`}},
		{name: "explicit build", inputs: map[string]string{"pi_mode": "build-candidate"}, wantSuccess: true},
		{name: "explicit qualification", inputs: map[string]string{"pi_mode": "qualify-candidate", "pi_candidate": `{"image":"captured"}`}, wantSuccess: true},
		{name: "qualification missing candidate", inputs: map[string]string{"pi_mode": "qualify-candidate"}},
		{name: "build with candidate", inputs: map[string]string{"pi_mode": "build-candidate", "pi_candidate": `{"image":"captured"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GitHub substitutes workflow defaults for omitted dispatch inputs.
			// Read those defaults from the real workflow, not a hard-coded sentinel.
			resolved := map[string]string{}
			for name, input := range workflow.On.Dispatch.Inputs {
				resolved[name] = input.Default
			}
			for name, value := range tc.inputs {
				resolved[name] = value
			}
			cmd := exec.Command("sh", "../../scripts/validate-pi-dispatch.sh")
			cmd.Env = []string{"GITHUB_EVENT_NAME=workflow_dispatch", "GITHUB_REF=refs/heads/main", "PI_MODE=" + resolved["pi_mode"], "PI_CANDIDATE=" + resolved["pi_candidate"]}
			output, err := cmd.CombinedOutput()
			if (err == nil) != tc.wantSuccess {
				t.Fatalf("resolved mode %q: success=%t, want %t: %s", resolved["pi_mode"], err == nil, tc.wantSuccess, output)
			}
		})
	}
}

func TestPiSourceUpgradeKeepsBundleAndCopiedStateGatesSeparate(t *testing.T) {
	var commands string
	for _, step := range readCIJobs(t)["docker-check"].Steps {
		commands += step.Run + "\n"
	}
	for _, expected := range []string{
		"--target golden --tag omnigrex/pi:1.10.0",
		"OMNIGREX_PI_UPGRADE_MODE=bundle OMNIGREX_PI_BACKEND=docker sh scripts/test-pi-upgrade.sh",
	} {
		if !strings.Contains(commands, expected) {
			t.Errorf("missing independent source-upgrade gate %q", expected)
		}
	}
}
