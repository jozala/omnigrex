package workflows

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type ciJob struct {
	If    string            `yaml:"if"`
	Needs yaml.Node         `yaml:"needs"`
	Env   map[string]string `yaml:"env"`
	Steps []ciStep          `yaml:"steps"`

	ContinueOnError string `yaml:"continue-on-error"`
}

type ciStep struct {
	ID              string            `yaml:"id"`
	Name            string            `yaml:"name"`
	Run             string            `yaml:"run"`
	Env             map[string]string `yaml:"env"`
	If              string            `yaml:"if"`
	Uses            string            `yaml:"uses"`
	With            map[string]string `yaml:"with"`
	ContinueOnError string            `yaml:"continue-on-error"`
	Background      bool              `yaml:"background"`
	Wait            []string          `yaml:"wait"`

	WorkingDirectory string `yaml:"working-directory"`
}

func readCIJobs(t *testing.T) map[string]ciJob {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repositoryRoot(t), ".github/workflows/ci.yaml"))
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

// afterNeedsSucceed is the condition of a job downstream of a conditional job.
// GitHub's implicit success() skips a job when any ancestor was skipped, even if its own needs succeeded, so such a job states its own status check.
func afterNeedsSucceed(needs []string, condition string) string {
	return "${{ " + needsSucceed(needs) + " && " + condition + " }}"
}

func needsSucceed(needs []string) string {
	checks := []string{"!cancelled()"}
	for _, need := range needs {
		checks = append(checks, "needs."+need+".result == 'success'")
	}
	return strings.Join(checks, " && ")
}

func TestCIJobsDownstreamOfConditionalJobsRequireTheirNeedsExplicitly(t *testing.T) {
	jobs := readCIJobs(t)
	var conditionalAncestor func(name string, seen map[string]bool) bool
	conditionalAncestor = func(name string, seen map[string]bool) bool {
		for _, need := range ciNeeds(t, jobs[name]) {
			if seen[need] {
				continue
			}
			seen[need] = true
			if jobs[need].If != "" || conditionalAncestor(need, seen) {
				return true
			}
		}
		return false
	}
	checked := 0
	for name, job := range jobs {
		// The aggregate runs always() and checks every qualification result itself (TestCIAggregateFailsClosed).
		if name == "check" || !conditionalAncestor(name, map[string]bool{}) {
			continue
		}
		checked++
		prefix := "${{ " + needsSucceed(ciNeeds(t, job)) + " && "
		if !strings.HasPrefix(job.If, prefix) || !strings.HasSuffix(job.If, " }}") {
			t.Errorf("%s follows a conditional job, so its condition must start with %q, got %q", name, prefix, job.If)
		}
	}
	if checked == 0 {
		t.Fatal("expected jobs downstream of conditional qualifications")
	}
}

// Only Pull Requests share a concurrency group: a run on main publishes images, so a newer push must never cancel it.
func TestCICancelsOnlyOutdatedPullRequestRuns(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repositoryRoot(t), ".github/workflows/ci.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Concurrency struct {
			Group            string `yaml:"group"`
			CancelInProgress string `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
		Jobs map[string]struct {
			Concurrency yaml.Node `yaml:"concurrency"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	if got, want := workflow.Concurrency.Group, "ci-${{ github.event_name == 'pull_request' && github.ref || github.run_id }}"; got != want {
		t.Errorf("concurrency group = %q, want %q", got, want)
	}
	if got := workflow.Concurrency.CancelInProgress; got != "true" {
		t.Errorf("cancel-in-progress = %q, want true", got)
	}
	for name, job := range workflow.Jobs {
		if !job.Concurrency.IsZero() {
			t.Errorf("%s has a concurrency group of its own, which could cancel a run on main", name)
		}
	}
}

// A cache does not say which run saved it, so no job of these workflows may use one.
func TestCIUsesNoCache(t *testing.T) {
	for _, file := range []string{"ci.yaml", "release-alpha.yaml", "release-stable.yaml"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			CacheMode string `yaml:"cache-mode"`
			Jobs      map[string]struct {
				CacheMode string   `yaml:"cache-mode"`
				Steps     []ciStep `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(data, &workflow); err != nil {
			t.Fatal(err)
		}
		if workflow.CacheMode != "none" {
			t.Errorf("cache-mode of %s = %q, want none", file, workflow.CacheMode)
		}
		for name, job := range workflow.Jobs {
			if job.CacheMode != "" {
				t.Errorf("%s: %s declares the cache-mode %s", file, name, job.CacheMode)
			}
			for _, step := range job.Steps {
				// actions/setup-go keeps a cache unless it is told not to.
				if strings.HasPrefix(step.Uses, "actions/cache") || strings.HasPrefix(step.Uses, "actions/setup-go@") && step.With["cache"] != "false" {
					t.Errorf("%s: %s uses a cache in step %q", file, name, step.Name)
				}
			}
		}
	}
}

func TestCIReusesOnlyWhatMainCompiled(t *testing.T) {
	// The name of agentd covers all of its sources, because a wrong agentd would skip its compilation and its tests.
	const agentd = "agentd-${{ hashFiles('Dockerfile.microsandbox', 'agent/microsandbox/**') }}"
	uploads := map[string]string{"docker-check": "go-packages", "microsandbox": agentd}
	reuses := map[string]string{"docker-check": "go-packages", "postgres-scenarios": "go-packages", "microsandbox": agentd, "microsandbox-pi": agentd}
	uploaded, reused := map[string]string{}, map[string]string{}
	for name, job := range readCIJobs(t) {
		for index, step := range job.Steps {
			if artifact := step.With["name"]; strings.HasPrefix(step.Uses, "actions/upload-artifact@") && (artifact == "go-packages" || strings.HasPrefix(artifact, "agentd")) {
				uploaded[name] = artifact
				id, _, _ := strings.Cut(artifact, "-$")
				pack := job.Steps[index-1]
				if pack.ID != id || pack.If != "github.event_name == 'push' && github.ref == 'refs/heads/main'" || step.If != "steps."+id+".outcome == 'success'" {
					t.Errorf("%s: %q after %q must run only on main, and only for a complete file", name, step.Name, pack.Name)
				}
				if pack.ContinueOnError != "true" || step.ContinueOnError != "true" {
					t.Errorf("%s: %q and %q must not fail main", name, pack.Name, step.Name)
				}
			}
			if _, arguments, found := strings.Cut(step.Run, "sh scripts/ci-reuse-from-main.sh "); found {
				reused[name] = strings.Fields(arguments)[0]
				if reused[name] == `"$NAME"` {
					reused[name] = step.Env["NAME"]
				}
				if step.If != "github.event_name == 'pull_request'" {
					t.Errorf("%s: %q runs when %q, want only for Pull Requests", name, step.Name, step.If)
				}
			}
			if _, ok := step.Env["OMNIGREX_MICROSANDBOX_AGENTD"]; ok {
				t.Errorf("%s: %q names an agentd of its own", name, step.Name)
			}
		}
	}
	if !reflect.DeepEqual(uploaded, uploads) || !reflect.DeepEqual(reused, reuses) {
		t.Errorf("main uploads %v and Pull Requests reuse %v, want %v and %v", uploaded, reused, uploads, reuses)
	}
	dockerfile, err := os.ReadFile(filepath.Join(repositoryRoot(t), "Dockerfile.microsandbox"))
	if err != nil {
		t.Fatal(err)
	}
	stages, _, found := strings.Cut(string(dockerfile), "\nFROM scratch AS agentd\n")
	if !found {
		t.Fatal("Dockerfile.microsandbox has no agentd stage")
	}
	if strings.Contains(stages, "--mount") {
		t.Error("a mounted file goes into agentd, but its cache key does not cover it")
	}
	for _, line := range strings.Split(strings.ReplaceAll(stages, "\\\n", " "), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] != "COPY" && fields[0] != "ADD" || strings.HasPrefix(fields[1], "--from=") {
			continue
		}
		for _, source := range fields[1 : len(fields)-1] {
			if !strings.HasPrefix(source, "agent/microsandbox/") {
				t.Errorf("agentd is built from %s, which its cache key does not cover", source)
			}
		}
	}
}

// GitHub downloads a ZIP containing the tar archive uploaded by CI.
func writeReuseArtifact(t *testing.T, path, id string) {
	t.Helper()
	var packed, downloaded bytes.Buffer
	tarWriter := tar.NewWriter(&packed)
	content := id + "\n"
	if err := tarWriter.WriteHeader(&tar.Header{Name: "reused", Mode: 0o600, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarWriter.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	zipWriter := zip.NewWriter(&downloaded)
	member, err := zipWriter.Create("packed.tar")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(packed.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, downloaded.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReuseFromMainAcceptsOnlyArtifactsOfMain(t *testing.T) {
	artifact := func(id int, branch string, headRepository int, expired bool) string {
		return fmt.Sprintf(`{"id": %d, "expired": %t, "created_at": "2026-01-0%dT00:00:00Z", "workflow_run": {"head_sha": "commit", "head_branch": %q, "repository_id": 1, "head_repository_id": %d}}`, id, expired, id, branch, headRepository)
	}
	for name, tc := range map[string]struct {
		artifacts []string
		failure   string
		want      string
		fails     bool
	}{
		"nothing uploaded":            {},
		"main":                        {artifacts: []string{artifact(1, "main", 1, false)}, want: "1"},
		"newest of main":              {artifacts: []string{artifact(2, "main", 1, false), artifact(3, "main", 1, false), artifact(1, "main", 1, false)}, want: "3"},
		"tag named main":              {artifacts: []string{artifact(1, "main", 1, false)}, failure: "tag"},
		"GitHub does not compare":     {artifacts: []string{artifact(1, "main", 1, false)}, failure: "compare"},
		"another branch":              {artifacts: []string{artifact(2, "feature", 1, false)}},
		"main of a fork":              {artifacts: []string{artifact(2, "main", 9, false)}},
		"expired":                     {artifacts: []string{artifact(2, "main", 1, true)}},
		"newer from another branch":   {artifacts: []string{artifact(1, "main", 1, false), artifact(2, "feature", 1, false)}, want: "1"},
		"GitHub does not list":        {artifacts: []string{artifact(1, "main", 1, false)}, failure: "list"},
		"GitHub does not deliver":     {artifacts: []string{artifact(1, "main", 1, false)}, failure: "zip"},
		"GitHub delivers a torn file": {artifacts: []string{artifact(1, "main", 1, false)}, failure: "torn", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir, target := t.TempDir(), t.TempDir()
			for _, id := range []string{"1", "2", "3"} {
				writeReuseArtifact(t, filepath.Join(dir, id+".zip"), id)
			}
			for file, content := range map[string]string{
				"zip":       "#!/bin/sh\necho external zip invoked >&2\ntouch \"$FIXTURE/zip-invoked\"\nexit 99\n",
				"list.json": `{"artifacts": [` + strings.Join(tc.artifacts, ",") + `]}`,
				"gh": `#!/bin/sh
set -eu
case "$*" in
  "api --method GET repos/owner/name/actions/artifacts --raw-field name=an-artifact --raw-field per_page=100")
    test "$FAILURE" != list; cat "$FIXTURE/list.json" ;;
  "api repos/owner/name/compare/commit...heads/main --jq .behind_by")
    test "$FAILURE" != compare; if [ "$FAILURE" = tag ]; then echo 3; else echo 0; fi ;;
  "api repos/owner/name/actions/artifacts/"*"/zip")
    test "$FAILURE" != zip
    if [ "$FAILURE" = torn ]; then echo torn; exit; fi
    id="${2#*/artifacts/}"; cat "$FIXTURE/${id%/zip}.zip" ;;
  *) echo "unexpected gh $*" >&2; exit 2 ;;
esac
`,
			} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			command := exec.Command("sh", "scripts/ci-reuse-from-main.sh", "an-artifact", target)
			command.Dir = repositoryRoot(t)
			command.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "FIXTURE=" + dir, "FAILURE=" + tc.failure, "GITHUB_REPOSITORY=owner/name", "TMPDIR=" + dir}
			output, err := command.CombinedOutput()
			if _, statErr := os.Stat(filepath.Join(dir, "zip-invoked")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("fixture invoked external zip: %v: %s", statErr, output)
			}
			if (err != nil) != tc.fails {
				t.Fatalf("result %v, want failure %t: %s", err, tc.fails, output)
			}
			got, err := os.ReadFile(filepath.Join(target, "reused"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(got)) != tc.want {
				t.Errorf("reused artifact %q, want %q: %s", got, tc.want, output)
			}
		})
	}
}

func TestCIQualificationDependencies(t *testing.T) {
	jobs := readCIJobs(t)
	if job := jobs["changes"]; len(ciNeeds(t, job)) != 0 || job.If != "" {
		t.Errorf("change detection must run on every CI event, got needs %v, if %q", ciNeeds(t, job), job.If)
	}
	qualifications := []string{"docker-check", "postgres-scenarios", "development-qualification", "microsandbox", "microsandbox-pi"}
	for _, name := range qualifications {
		job, ok := jobs[name]
		if !ok {
			t.Fatalf("missing qualification %s", name)
		}
		if needs := ciNeeds(t, job); !reflect.DeepEqual(needs, []string{"changes"}) || job.If != "needs.changes.outputs.code_qualification == 'required'" {
			t.Errorf("%s must run independently whenever code qualification is required, got needs %v, if %q", name, needs, job.If)
		}
		if job.ContinueOnError != "" {
			t.Errorf("%s must not hide a failure", name)
		}
	}
	nonCode := jobs["non-code-qualification"]
	if needs := ciNeeds(t, nonCode); !reflect.DeepEqual(needs, []string{"changes"}) || nonCode.If != "needs.changes.outputs.code_qualification == 'not-required'" {
		t.Errorf("non-code qualification must replace code qualification only when it is not required, got needs %v, if %q", needs, nonCode.If)
	}
	want := append([]string{"changes"}, append(qualifications, "non-code-qualification")...)
	if got := ciNeeds(t, jobs["check"]); !reflect.DeepEqual(got, want) {
		t.Errorf("stable required check must gate change detection and every qualification, got %v", got)
	}
	if got := jobs["check"].If; got != "always()" {
		t.Errorf("aggregate must run even when a qualification fails or is skipped, got %q", got)
	}
	if got := ciNeeds(t, jobs["publish"]); len(got) != 0 {
		t.Errorf("publication must run beside the qualifications, got needs %v", got)
	}
	if got := jobs["publish"].If; got != "github.event_name == 'push' && github.ref == 'refs/heads/main'" {
		t.Errorf("publication must remain main-push-only, got %q", got)
	}
}

func TestCINonCodeQualificationRunsExistingTests(t *testing.T) {
	var commands []string
	for _, step := range readCIJobs(t)["non-code-qualification"].Steps {
		if step.Run != "" {
			commands = append(commands, step.Run)
		}
	}
	want := []string{
		"go test -count=1 ./...",
		"sh scripts/test-documentation-context.sh",
		"go test -race -count=1 ./.github/workflows",
		"go test -tags=integration -count=1 ./internal/deployment -run '^(TestPiOperatorExamplesPreserveComposeSelection|TestQualificationContextKeepsWebsiteFixtures)$'",
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("non-code qualification commands = %q, want %q", commands, want)
	}
	// go test passes when -run matches nothing, so a renamed test would silently stop running.
	pattern := regexp.MustCompile(`-run '\^\(([^)]*)\)\$'`).FindStringSubmatch(commands[3])
	if pattern == nil {
		t.Fatal("missing named integration tests")
	}
	requireTests(t, "internal/deployment", strings.Split(pattern[1], "|"))
}

func TestDevelopmentSmokeRunsExistingStoreTests(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(repositoryRoot(t), "scripts/qualify-development-guest.sh"))
	if err != nil {
		t.Fatal(err)
	}
	names := regexp.MustCompile(`store_tests='([^']+)'`).FindSubmatch(script)
	if names == nil {
		t.Fatal("missing named store tests")
	}
	requireTests(t, "internal/store", strings.Fields(string(names[1])))
}

// requireTests fails for each name that is no test of the package directory.
func requireTests(t *testing.T, directory string, names []string) {
	t.Helper()
	sources, err := filepath.Glob(filepath.Join(repositoryRoot(t), directory, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	var code strings.Builder
	for _, source := range sources {
		data, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		code.Write(data)
	}
	for _, name := range names {
		if !strings.Contains(code.String(), "func "+name+"(t *testing.T)") {
			t.Errorf("CI names the missing test %s of %s", name, directory)
		}
	}
}

// cartesianProduct returns every combination that takes one value from each dimension, in order.
func cartesianProduct(dimensions ...[]string) [][]string {
	combinations := [][]string{{}}
	for _, values := range dimensions {
		var next [][]string
		for _, prefix := range combinations {
			for _, value := range values {
				next = append(next, append(slices.Clone(prefix), value))
			}
		}
		combinations = next
	}
	return combinations
}

func TestCIAggregateFailsClosed(t *testing.T) {
	job := readCIJobs(t)["check"]
	if len(job.Steps) != 1 || job.Steps[0].Run == "" {
		t.Fatal("expected one executable aggregate step")
	}
	step := job.Steps[0]
	// Each case gives one value per expression, in this order.
	expressions := []string{
		"${{ github.event_name }}",
		"${{ needs.changes.result }}",
		"${{ needs.changes.outputs.code_qualification }}",
		"${{ needs.docker-check.result }}",
		"${{ needs.postgres-scenarios.result }}",
		"${{ needs.development-qualification.result }}",
		"${{ needs.microsandbox.result }}",
		"${{ needs.microsandbox-pi.result }}",
		"${{ needs.non-code-qualification.result }}",
	}
	position := map[string]int{}
	for index, expression := range expressions {
		position[expression] = index
	}
	// Resolve the workflow's env expressions so a wrong needs reference fails too.
	for name, expression := range step.Env {
		if _, ok := position[expression]; !ok {
			t.Fatalf("unexpected aggregate expression %q in %s", expression, name)
		}
	}
	results := []string{"success", "failure", "cancelled", "skipped", ""}
	// All combinations of all results would take minutes. These find each check that forgives one bad result in any
	// number of jobs, or two different ones in two jobs.
	var jobResults [][]string
	bad := []string{"failure", "cancelled", ""}
	for _, result := range bad {
		values := []string{"success", "skipped", result}
		jobResults = append(jobResults, cartesianProduct(values, values, values, values, values, values)...)
	}
	for _, passing := range [][]string{
		{"success", "success", "success", "success", "success", "skipped"},
		{"skipped", "skipped", "skipped", "skipped", "skipped", "success"},
	} {
		for first := range passing {
			for second := range first {
				for _, pair := range cartesianProduct(bad, bad) {
					jobs := slices.Clone(passing)
					jobs[first], jobs[second] = pair[0], pair[1]
					jobResults = append(jobResults, jobs)
				}
			}
		}
	}
	for _, outer := range cartesianProduct([]string{"pull_request", "push"}, results, []string{"required", "not-required", ""}) {
		event, changes, code := outer[0], outer[1], outer[2]
		t.Run(fmt.Sprintf("event=%s/changes=%s/code_qualification=%s", event, changes, code), func(t *testing.T) {
			t.Parallel()
			// Execute the actual shell for every job outcome, each in its own subshell of one process,
			// because thousands of separate processes make the suite slow.
			var script strings.Builder
			script.WriteString("aggregate() { (\nset -e\n" + step.Run + "\n) }\n")
			for _, jobs := range jobResults {
				values := append(slices.Clone(outer), jobs...)
				for name, expression := range step.Env {
					fmt.Fprintf(&script, "%s='%s'\n", name, values[position[expression]])
				}
				script.WriteString("aggregate >/dev/null 2>&1; echo $?\n")
			}
			cmd := exec.Command("sh")
			cmd.Stdin = strings.NewReader(script.String())
			output, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			exits := strings.Fields(string(output))
			if len(exits) != len(jobResults) {
				t.Fatalf("got %d aggregate results, want %d", len(exits), len(jobResults))
			}
			for index, jobs := range jobResults {
				docker, scenarios, development, microsandbox, pi, nonCode := jobs[0], jobs[1], jobs[2], jobs[3], jobs[4], jobs[5]
				full := code == "required" && docker == "success" && scenarios == "success" && development == "success" && microsandbox == "success" && pi == "success" && nonCode == "skipped"
				light := code == "not-required" && event == "pull_request" && nonCode == "success" && docker == "skipped" && scenarios == "skipped" && development == "skipped" && microsandbox == "skipped" && pi == "skipped"
				wantSuccess := changes == "success" && (full || light)
				if (exits[index] == "0") != wantSuccess {
					t.Errorf("docker=%q scenarios=%q development=%q microsandbox=%q microsandbox-pi=%q non-code=%q: exit %s, want success %t", docker, scenarios, development, microsandbox, pi, nonCode, exits[index], wantSuccess)
				}
			}
		})
	}
}

// TestCIRunsEveryPostgresScenario keeps the two halves of the scenarios
// complements: one runs a pattern, and the other skips that pattern alone
// beside the in-memory subtests, which both skip.
func TestCIRunsEveryPostgresScenario(t *testing.T) {
	root := repositoryRoot(t)
	workflow, err := os.ReadFile(filepath.Join(root, ".github/workflows/ci.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(workflow), "half: [first, rest]") || !strings.Contains(string(workflow), "sh scripts/test-postgres-scenarios.sh ${{ matrix.half }} ") {
		t.Fatal("CI must run both halves of the PostgreSQL scenarios")
	}
	stub := t.TempDir()
	if err := os.WriteFile(filepath.Join(stub, "go"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	flags := func(half string) (run, skip string) {
		cmd := exec.Command("sh", "scripts/test-postgres-scenarios.sh", half, "-json")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "PATH="+stub+":"+os.Getenv("PATH"))
		output, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		arguments := strings.Split(strings.TrimSpace(string(output)), "\n")
		if !slices.Contains(arguments, "-json") || !slices.Contains(arguments, "-tags=integration") || arguments[len(arguments)-1] != "./internal/scenario/configurabletarget" {
			t.Errorf("%s runs go with %q", half, arguments)
		}
		for index, argument := range arguments[:len(arguments)-1] {
			switch argument {
			case "-run":
				run = arguments[index+1]
			case "-skip":
				skip = arguments[index+1]
			}
		}
		return run, skip
	}
	allRun, memory := flags("all")
	firstRun, firstSkip := flags("first")
	restRun, restSkip := flags("rest")
	if allRun != "" || restRun != "" || firstRun == "" || firstSkip != memory || restSkip != firstRun+"|"+memory {
		t.Errorf("the halves do not add up to all scenarios: first runs %q and skips %q, rest runs %q and skips %q, all skips %q", firstRun, firstSkip, restRun, restSkip, memory)
	}
}

// TestPostgresScenariosSkipInMemorySubtests applies the skip pattern of
// scripts/test-postgres-scenarios.sh with go test itself, because the order of
// its alternatives decides whether a subtest is skipped.
func TestPostgresScenariosSkipInMemorySubtests(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(repositoryRoot(t), "scripts/test-postgres-scenarios.sh"))
	if err != nil {
		t.Fatal(err)
	}
	definitions := regexp.MustCompile(`(?m)^(memory|skip)=.*$`).FindAllString(string(script), -1)
	if len(definitions) != 2 {
		t.Fatalf("found the pattern definitions %q, want memory and skip", definitions)
	}
	pattern, err := exec.Command("sh", "-c", strings.Join(definitions, "\n")+"\nprintf %s \"$skip\"").Output()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := `package sample

import "testing"

func nest(t *testing.T, depth int) {
	t.Run("memory", func(t *testing.T) {})
	t.Run("memory", func(t *testing.T) {})
	t.Run("postgres", func(t *testing.T) {})
	if depth < 5 {
		t.Run("case", func(t *testing.T) { nest(t, depth+1) })
	}
}

func TestSample(t *testing.T) { nest(t, 1) }
`
	for name, content := range map[string]string{"go.mod": "module sample\n", "sample_test.go": source} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "test", "-v", "-count=1", "-skip", string(pattern), ".")
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if strings.Contains(string(output), "/memory") || strings.Count(string(output), "=== RUN") != 1+5+4 {
		t.Errorf("want every postgres subtest and no memory subtest, got\n%s", output)
	}
}

func TestCIDocumentationContextChecksLinksInTheQualificationContext(t *testing.T) {
	root := repositoryRoot(t)
	dockerfile, err := os.ReadFile(filepath.Join(root, "agent/environments/omnigrex/Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	qualificationGo := regexp.MustCompile(`(?m)^FROM (golang:\S+) AS qualification-go$`).FindSubmatch(dockerfile)
	if qualificationGo == nil {
		t.Fatal("missing the qualification-go stage")
	}
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail=%t", fail), func(t *testing.T) {
			dir := t.TempDir()
			stub := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$STUB_DIR/arguments\"\ncat > \"$STUB_DIR/dockerfile\"\ntest -z \"$STUB_FAIL\"\n"
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			failure := ""
			if fail {
				failure = "1"
			}
			cmd := exec.Command("sh", "scripts/test-documentation-context.sh")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "STUB_DIR="+dir, "STUB_FAIL="+failure)
			output, err := cmd.CombinedOutput()
			if (err == nil) == fail {
				t.Fatalf("build failure propagation: %v\n%s", err, output)
			}
			arguments, err := os.ReadFile(filepath.Join(dir, "arguments"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(string(arguments)); got != "build --file - --build-context development-docs=./docs --progress plain ." {
				t.Errorf("docker arguments = %q, want the repository context with docs/ added back", got)
			}
			generated, err := os.ReadFile(filepath.Join(dir, "dockerfile"))
			if err != nil {
				t.Fatal(err)
			}
			want := "FROM " + string(qualificationGo[1]) + "\nWORKDIR /workspace\nCOPY . .\nCOPY --from=development-docs / docs/\nRUN go test -count=1 ./internal/documentation\n"
			if string(generated) != want {
				t.Errorf("generated Dockerfile = %q, want %q", generated, want)
			}
		})
	}
}

// Website sources skip code qualification only because the Website workflow qualifies them.
func TestCIWebsitePathsStayQualifiedByTheWebsiteWorkflow(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repositoryRoot(t), "website/scripts/changes.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, covered := range []string{"file.startsWith('website/')"} {
		if !strings.Contains(string(data), covered) {
			t.Errorf("the Website workflow no longer builds on %s, which scripts/ci-changes.sh treats as non-code", covered)
		}
	}
}

func TestCIChangesSkipsCodeQualificationOnlyForDocumentationAndWebsitePullRequests(t *testing.T) {
	git := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=CI", "GIT_AUTHOR_EMAIL=ci@example.invalid", "GIT_COMMITTER_NAME=CI", "GIT_COMMITTER_EMAIL=ci@example.invalid")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	write := func(t *testing.T, dir, name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"README.md", "THIRD_PARTY_NOTICES.md", "docs/guide.md", "internal/code.go", "internal/agentinstructions/ci.md"}
	for _, tc := range []struct {
		name    string
		event   string
		changed []string
		rename  [2]string
		merge   bool
		want    string
		fail    bool
	}{
		{name: "documentation Pull Request", event: "pull_request", changed: []string{"README.md", "CONTEXT.md", "docs/guide.md", "docs/plans/milestone-1.md", "docs/images/flow.png", "docs/diagram.svg"}, merge: true, want: "not-required"},
		{name: "website Pull Request", event: "pull_request", changed: []string{"website/src/pages/index.astro", "website/package.json", "website/README.md", "website/scripts/deploy.sh"}, merge: true, want: "not-required"},
		{name: "documentation and website Pull Request", event: "pull_request", changed: []string{"docs/guide.md", "website/src/styles/site.css"}, merge: true, want: "not-required"},
		{name: "code Pull Request", event: "pull_request", changed: []string{"docs/guide.md", "internal/code.go"}, merge: true, want: "required"},
		{name: "website and code", event: "pull_request", changed: []string{"website/package.json", "internal/code.go"}, merge: true, want: "required"},
		{name: "UI sources", event: "pull_request", changed: []string{"ui/src/App.tsx", "ui/package-lock.json"}, merge: true, want: "required"},
		{name: "API contract", event: "pull_request", changed: []string{"docs/guide.md", "api/openapi.yaml"}, merge: true, want: "required"},
		{name: "code under docs", event: "pull_request", changed: []string{"docs/tool.go"}, merge: true, want: "required"},
		{name: "script under docs", event: "pull_request", changed: []string{"docs/setup.sh"}, merge: true, want: "required"},
		{name: "Go under website", event: "pull_request", changed: []string{"website/tools/check.go"}, merge: true, want: "required"},
		{name: "website change detector", event: "pull_request", changed: []string{"website/scripts/changes.mjs"}, merge: true, want: "required"},
		{name: "website page mapping used by the detector", event: "pull_request", changed: []string{"website/scripts/publication.mjs"}, merge: true, want: "required"},
		{name: "embedded Markdown", event: "pull_request", changed: []string{"internal/agentinstructions/ci.md"}, merge: true, want: "required"},
		{name: "image license notice", event: "pull_request", changed: []string{"THIRD_PARTY_NOTICES.md"}, merge: true, want: "required"},
		{name: "root configuration", event: "pull_request", changed: []string{"mise.toml"}, merge: true, want: "required"},
		{name: "CI workflow", event: "pull_request", changed: []string{".github/workflows/ci.yaml"}, merge: true, want: "required"},
		{name: "website workflow test", event: "pull_request", changed: []string{".github/workflows/website_test.go"}, merge: true, want: "required"},
		{name: "website workflow", event: "pull_request", changed: []string{".github/workflows/website.yaml"}, merge: true, want: "required"},
		{name: "code moved into docs", event: "pull_request", rename: [2]string{"internal/code.go", "docs/code.md"}, merge: true, want: "required"},
		{name: "empty Pull Request", event: "pull_request", merge: true, want: "required"},
		{name: "documentation push to main", event: "push", changed: []string{"docs/guide.md"}, want: "required"},
		{name: "documentation dispatch", event: "workflow_dispatch", changed: []string{"docs/guide.md"}, want: "required"},
		{name: "single commit instead of merge", event: "pull_request", changed: []string{"docs/guide.md"}, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			git(t, dir, "init", "--quiet", "--initial-branch=main")
			for _, name := range base {
				write(t, dir, name, "base\n")
			}
			git(t, dir, "add", ".")
			git(t, dir, "commit", "--quiet", "--message=base")
			if tc.merge {
				git(t, dir, "checkout", "--quiet", "-b", "topic")
			}
			for _, name := range tc.changed {
				write(t, dir, name, "changed\n")
			}
			if tc.rename[0] != "" {
				git(t, dir, "mv", tc.rename[0], tc.rename[1])
			}
			git(t, dir, "add", ".")
			git(t, dir, "commit", "--quiet", "--allow-empty", "--message=change")
			if tc.merge {
				// Move the base on, so the merge commit's first parent differs from the topic's fork point.
				git(t, dir, "checkout", "--quiet", "main")
				write(t, dir, "internal/base-moved.go", "base moved\n")
				git(t, dir, "add", ".")
				git(t, dir, "commit", "--quiet", "--message=base moved")
				git(t, dir, "merge", "--quiet", "--no-ff", "--message=merge", "topic")
			}
			output := filepath.Join(t.TempDir(), "output")
			cmd := exec.Command("sh", filepath.Join(repositoryRoot(t), "scripts/ci-changes.sh"))
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GITHUB_EVENT_NAME="+tc.event, "GITHUB_OUTPUT="+output)
			log, err := cmd.CombinedOutput()
			if tc.fail {
				if err == nil {
					t.Fatalf("classified a checkout that is not a merge commit: %s", log)
				}
				return
			}
			if err != nil {
				t.Fatalf("classify: %v\n%s", err, log)
			}
			got, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "code_qualification="+tc.want+"\n" {
				t.Fatalf("output = %q, want code_qualification=%s", got, tc.want)
			}
		})
	}
}

func TestCITimingCaptureAndPublicationStayOnTheDockerRunner(t *testing.T) {
	const run = `"$RUNNER_TEMP/omnigrex-test-timings" run "$RUNNER_TEMP/test-timings" `
	var captured []string
	reported, uploaded := "", false
	for name, job := range readCIJobs(t) {
		if name == "postgres-scenarios" {
			continue
		}
		for _, step := range job.Steps {
			if name != "docker-check" {
				if strings.Contains(step.Run, "test-timings") {
					t.Errorf("%s must leave the test timings to docker-check", name)
				}
				continue
			}
			for _, command := range strings.Split(step.Run, run)[1:] {
				label, rest, _ := strings.Cut(command, " -- ")
				if !strings.HasPrefix(rest, "go test ") || !strings.Contains(rest, " -race -tags=integration ") || !strings.Contains(rest, " -count=1 -json ") {
					t.Errorf("capture %s must run fresh integration tests as JSON with the race detector", label)
				}
				captured = append(captured, label)
			}
			if _, labels, found := strings.Cut(step.Run, `report "$RUNNER_TEMP/test-timings" `); found {
				reported, _, _ = strings.Cut(labels, ` >> "$GITHUB_STEP_SUMMARY"`)
				if step.If != "always()" {
					t.Error("timing summary must run even after a failure")
				}
			}
			if strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
				uploaded = step.If == "always()" && step.With["name"] == "check-test-timings" && step.With["path"] == "${{ runner.temp }}/test-timings/" && step.With["retention-days"] == "7"
			}
		}
	}
	if len(captured) == 0 || reported != strings.Join(captured, " ") {
		t.Errorf("timing summary reports %q, but the job captures %v", reported, captured)
	}
	if !uploaded {
		t.Error("timing artifacts must retain the capture directory even after failure")
	}
}

// Every package with integration tests runs them in one job, and docker-check repeats no package without them.
func TestCIRunsTheIntegrationTestsOfEveryPackage(t *testing.T) {
	// postgres-scenarios and microsandbox run these two.
	elsewhere := []string{"internal/runtime/microsandbox", "internal/scenario/configurabletarget"}
	root := repositoryRoot(t)
	want := map[string]bool{}
	for _, directory := range []string{"agent", "cmd", "internal", "scripts"} {
		if err := filepath.WalkDir(filepath.Join(root, directory), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(path, "_test.go") {
				return err
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if integrationTests.Match(source) {
				pkg, err := filepath.Rel(root, filepath.Dir(path))
				if err != nil {
					return err
				}
				want[filepath.ToSlash(pkg)] = true
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, pkg := range elsewhere {
		if !want[pkg] {
			t.Errorf("%s has no integration tests", pkg)
		}
		delete(want, pkg)
	}
	got := map[string]bool{}
	for _, step := range readCIJobs(t)["docker-check"].Steps {
		for line := range strings.Lines(step.Run) {
			if _, arguments, found := strings.Cut(line, " go test "); found && strings.Contains(arguments, " -tags=integration ") {
				// TestCISplitsTheStoreTestsWithOnePattern checks how the store's tests are divided.
				if selection := storeSelection.ReplaceAllString(arguments, ""); strings.Contains(selection, " -run") || strings.Contains(selection, " -skip") {
					t.Errorf("docker-check must run every integration test, not a selection: %s", line)
				}
				for _, argument := range strings.Fields(arguments) {
					if pkg, isPackage := strings.CutPrefix(argument, "./"); isPackage {
						got[pkg] = true
					}
				}
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("docker-check runs the integration tests of %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}

var storeSelection = regexp.MustCompile(` -(run|skip) "\$STORE_CONTAINER_TESTS"`)

var integrationTests = regexp.MustCompile(`(?m)^//go:build (.* )?integration\b`)

// No condition may skip a test, and no step may hide its failure.
func TestCIAlwaysRunsTheTestsOfAJob(t *testing.T) {
	found := 0
	for name, job := range readCIJobs(t) {
		for _, step := range job.Steps {
			if !strings.Contains(step.Run, "go test ") && !strings.Contains(step.Run, "sh scripts/test-") && !strings.Contains(step.Run, "mise run test-") {
				continue
			}
			found++
			if step.If != "" || step.ContinueOnError != "" {
				t.Errorf("%s: step %q runs tests only if %q, with continue-on-error %q", name, step.Name, step.If, step.ContinueOnError)
			}
		}
	}
	if found == 0 {
		t.Error("found no step with tests")
	}
}

// Later steps use what the background steps leave, such as images, timings, and Go packages, so a step must wait for each of them.
func TestCIWaitsForEveryBackgroundStep(t *testing.T) {
	background := 0
	for name, job := range readCIJobs(t) {
		running := map[string]bool{}
		for _, step := range job.Steps {
			if step.Background {
				background++
				if step.ID == "" || running[step.ID] {
					t.Errorf("%s: background step %q needs an id of its own", name, step.Name)
				}
				running[step.ID] = true
			}
			if (step.Background || len(step.Wait) > 0) && step.ContinueOnError != "" {
				t.Errorf("%s: step %q must not hide a failure", name, step.Name)
			}
			for _, id := range step.Wait {
				if !running[id] {
					t.Errorf("%s: step %q waits for %q, which is not running", name, step.Name, id)
				}
				delete(running, id)
			}
			if len(running) > 0 && strings.HasPrefix(step.Name, "Pack ") {
				t.Errorf("%s: %q packs files that %v may still write", name, step.Name, running)
			}
		}
		if len(running) > 0 {
			t.Errorf("%s: no step waits for %v", name, running)
		}
	}
	if background == 0 {
		t.Error("found no background step")
	}
}

// The gate for a host with KVM is too slow for one machine, so CI runs its two parts in two jobs.
func TestCIRunsBothPartsOfTheMicrosandboxGate(t *testing.T) {
	mise, err := os.ReadFile(filepath.Join(repositoryRoot(t), "mise.toml"))
	if err != nil {
		t.Fatal(err)
	}
	_, gate, found := strings.Cut(string(mise), "\n[tasks.test-microsandbox]\n")
	if !found {
		t.Fatal("mise.toml has no task test-microsandbox")
	}
	gate, _, _ = strings.Cut(gate, "\n[")
	parts := regexp.MustCompile(`test-microsandbox-[a-z]+`).FindAllString(gate, -1)
	var jobs []string
	for _, name := range []string{"microsandbox", "microsandbox-pi"} {
		for _, step := range readCIJobs(t)[name].Steps {
			for line := range strings.Lines(step.Run) {
				if task, found := strings.CutPrefix(line, "mise run "); found {
					jobs = append(jobs, strings.TrimSpace(task))
				}
			}
		}
	}
	if len(parts) != 2 || !slices.Equal(parts, jobs) {
		t.Errorf("CI runs %q, want both parts of the gate: %q", jobs, parts)
	}
}

// The development image runs every unit test, and docker-check only those that skip there.
func TestCIRunsTheUnitTestsOnce(t *testing.T) {
	t.Run("qualification command", testDevelopmentUnitQualification)
	const skipped = "TestDefaultSnapshotResolvesFilesRefAndRejectsReftable"
	requireTests(t, "internal/workspace", []string{skipped})
	suites, named := 0, 0
	for name, job := range readCIJobs(t) {
		for _, step := range job.Steps {
			if name == "development-qualification" {
				suites += strings.Count(step.Run, "sh scripts/test-development-image-unit.sh")
			}
			if name == "docker-check" {
				named += strings.Count(step.Run, "go test -race -count=1 -run '^"+skipped+"$' ./internal/workspace\n")
				for line := range strings.Lines(step.Run) {
					if strings.Contains(line, "go test ") && (strings.Contains(line, " ./...") || strings.Contains(line, "./.github/workflows")) || strings.Contains(line, "scripts/go-test.sh") {
						t.Errorf("step %q runs the unit tests again", step.Name)
					}
				}
			}
		}
	}
	if suites != 1 || named != 1 {
		t.Errorf("found %d unit suites and %d runs of %s, want one each", suites, named, skipped)
	}
}

// Exercise the real qualification entrypoint and wrapper without starting containers.
func testDevelopmentUnitQualification(t *testing.T) {
	root := repositoryRoot(t)
	dockerfile, err := os.ReadFile(filepath.Join(root, "agent/environments/omnigrex/Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	published, disposable, ok := strings.Cut(string(dockerfile), "FROM cache-qualification AS repository-qualification\n")
	if !ok {
		t.Fatal("missing disposable repository target")
	}
	for _, copy := range []string{
		"COPY --from=development-docs / /workspace/docs/",
		"COPY --from=development-workflows / /workspace/.github/",
		"COPY --from=development-website /Dockerfile /workspace/website/Dockerfile",
		"COPY --from=development-website /scripts/build.sh /scripts/changes.mjs /workspace/website/scripts/",
	} {
		if !strings.Contains(disposable, copy) || strings.Contains(published, copy) {
			t.Errorf("qualification-only source copy misplaced: %s", copy)
		}
	}
	var entrypoint []string
	for line := range strings.Lines(disposable) {
		if value, ok := strings.CutPrefix(line, "ENTRYPOINT "); ok {
			if err := json.Unmarshal([]byte(value), &entrypoint); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(entrypoint) == 0 {
		t.Fatal("missing qualification entrypoint")
	}
	for _, fail := range []string{"", "build", "run"} {
		t.Run("docker failure="+fail, func(t *testing.T) {
			dir := t.TempDir()
			stub := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$CAPTURE\"\n[ \"$1\" != \"$FAIL\" ] || exit 23\n"
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "scripts/test-development-image-unit.sh", "-count=1", "-run", "Test with spaces")
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "CAPTURE="+filepath.Join(dir, "arguments"), "FAIL="+fail,
				"OMNIGREX_DEVELOPMENT_IMAGE=fixture/development", "OMNIGREX_DEVELOPMENT_UNIT_IMAGE=fixture/unit")
			output, err := cmd.CombinedOutput()
			if fail == "" && err != nil || fail != "" && (err == nil || cmd.ProcessState.ExitCode() != 23) {
				t.Fatalf("failure propagation: %v: %s", err, output)
			}
			got, err := os.ReadFile(filepath.Join(dir, "arguments"))
			if err != nil {
				t.Fatal(err)
			}
			want := "build --platform linux/amd64 --file agent/environments/omnigrex/Dockerfile --target repository-qualification --build-context development-docs=./docs --build-context development-workflows=./.github --build-context development-website=./website --build-arg OMNIGREX_DEVELOPMENT_IMAGE=fixture/development --tag fixture/unit .\n"
			if fail != "build" {
				want += "run --rm --platform linux/amd64 --cpus 4 --memory 4g --pids-limit 128 fixture/unit -count=1 -run Test-with-spaces\n"
			}
			want = strings.Join(strings.Fields(want), "\n") + "\n"
			want = strings.ReplaceAll(want, "Test-with-spaces", "Test with spaces")
			if string(got) != want {
				t.Fatalf("Docker arguments = %q, want %q", got, want)
			}
		})
	}
	for _, fail := range []string{"0", "23"} {
		t.Run("go exit="+fail, func(t *testing.T) {
			dir := t.TempDir()
			stub := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$CAPTURE\"\nexit \"$FAIL\"\n"
			if err := os.WriteFile(filepath.Join(dir, "go"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(entrypoint[:min(3, len(entrypoint))], []string{"mise", "exec", "--"}) {
				t.Fatal("repository qualification must activate the working-revision toolchains")
			}
			if err := os.WriteFile(filepath.Join(dir, "mise"), []byte("#!/bin/sh\ntest \"$1:$2\" = exec:-- || exit 99\nshift 2\nexec \"$@\"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(filepath.Join(dir, "mise"), append(entrypoint[1:], "-count=1", "-run", "Test with spaces")...)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "CAPTURE="+filepath.Join(dir, "arguments"), "FAIL="+fail)
			output, err := cmd.CombinedOutput()
			if fail == "0" && err != nil || fail == "23" && (err == nil || cmd.ProcessState.ExitCode() != 23) {
				t.Fatalf("Go test failure propagation: %v: %s", err, output)
			}
			got, err := os.ReadFile(filepath.Join(dir, "arguments"))
			if err != nil {
				t.Fatal(err)
			}
			const want = "test\n-race\n./...\n./.github/workflows\n-count=1\n-run\nTest with spaces\n"
			if string(got) != want {
				t.Fatalf("Go arguments = %q, want %q", got, want)
			}
		})
	}
}

// The store tests that start Runtime Processes run with the container tests, and all others with the database tests.
func TestCISplitsTheStoreTestsWithOnePattern(t *testing.T) {
	job := readCIJobs(t)["docker-check"]
	names, ok := strings.CutPrefix(job.Env["STORE_CONTAINER_TESTS"], "^(")
	names, closed := strings.CutSuffix(names, ")$")
	if !ok || !closed {
		t.Fatalf("STORE_CONTAINER_TESTS = %q, want ^(Name|...)$", job.Env["STORE_CONTAINER_TESTS"])
	}
	requireTests(t, "internal/store", strings.Split(names, "|"))
	selected, skipped := 0, 0
	for _, step := range job.Steps {
		for _, line := range strings.Split(step.Run, "\n") {
			if !strings.Contains(line, "go test ") || !strings.HasSuffix(line, " ./internal/store") && !strings.Contains(line, " ./internal/store ") {
				continue
			}
			switch {
			case strings.Contains(line, ` -run "$STORE_CONTAINER_TESTS" `) && !step.Background:
				selected++
			case strings.Contains(line, ` -skip "$STORE_CONTAINER_TESTS" `):
				skipped++
			default:
				t.Errorf("step %q must select or skip STORE_CONTAINER_TESTS: %s", step.Name, line)
			}
		}
	}
	if selected != 1 || skipped != 1 {
		t.Errorf("the store tests run %d times with STORE_CONTAINER_TESTS and %d times without, want once each", selected, skipped)
	}
}

// Omnigrex recovers every Runtime Process on its Docker host, so commands that start them would remove each other's containers side by side.
func TestCIRunsTheContainerTestsOneAfterAnother(t *testing.T) {
	job := readCIJobs(t)["docker-check"]
	for _, command := range []string{
		" ./internal/runtime/docker ",
		" -run \"$STORE_CONTAINER_TESTS\" ./internal/store ",
		" ./internal/runtime/pi ",
		" sh scripts/test-pi-workflow.sh ",
		" sh scripts/test-pi-upgrade.sh ",
		" sh scripts/test-pi-bundle-requalification.sh ",
		" sh scripts/test-pi-deployment.sh ",
	} {
		runs := 0
		for _, step := range job.Steps {
			found := strings.Count(strings.ReplaceAll(step.Run+"\n", "\n", " \n"), command)
			runs += found
			if found > 0 && step.Background {
				t.Errorf("step %q must not run %q in the background", step.Name, strings.TrimSpace(command))
			}
		}
		if runs != 1 {
			t.Errorf("docker-check runs %q %d times, want once", strings.TrimSpace(command), runs)
		}
	}
}

func TestCIDevelopmentQualificationUsesSelectedGoldenAndPropagatesFailures(t *testing.T) {
	job := readCIJobs(t)["development-qualification"]
	var commands []string
	for _, step := range job.Steps {
		// TestCIChecksTheUI covers the steps in ui.
		if step.Run != "" && step.WorkingDirectory != "ui" {
			commands = append(commands, step.Run)
		}
	}
	if len(commands) == 0 {
		t.Fatal("missing development qualification commands")
	}
	for _, fail := range []string{"", "golden", "development", "module-source", "browser", "unit-suite"} {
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
			if err := os.WriteFile(filepath.Join(dir, "scripts/docker-pull.sh"), []byte("exec docker pull \"$@\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for script, stage := range map[string]string{"test-development-image-cache.sh": "module-source", "test-development-image-browser.sh": "browser", "test-development-image-unit.sh": "unit-suite"} {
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
			want := []string{"golden", "development", "module-source", "browser", "unit-suite"}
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
		if j.If != afterNeedsSucceed([]string{"validate-pi-dispatch"}, "github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main' && inputs.pi_mode == 'qualify-candidate'") || !reflect.DeepEqual(ciNeeds(t, j), []string{"validate-pi-dispatch"}) {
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
	if !reflect.DeepEqual(ciNeeds(t, job), []string{"validate-pi-dispatch", "check"}) || job.If != afterNeedsSucceed([]string{"validate-pi-dispatch", "check"}, "github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main' && inputs.pi_mode == 'build-candidate'") {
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

// The UI has the same gate in CI as in mise run check, with the Node version that mise.toml pins, whose major version is also that of the website and of the image that builds the UI.
func TestCIChecksTheUI(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(repositoryRoot(t), name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	mise := read("mise.toml")
	pinned := regexp.MustCompile(`(?m)^node = "((\d+)\.\d+\.\d+)"$`).FindStringSubmatch(mise)
	if pinned == nil {
		t.Fatal("mise.toml pins no exact Node version")
	}
	version, major := pinned[1], pinned[2]
	var commands strings.Builder
	node := ""
	running := map[string]bool{}
	for _, step := range readCIJobs(t)["development-qualification"].Steps {
		if step.ContinueOnError != "" || step.If != "" {
			t.Errorf("step %q must always run and must not hide a failure", step.Name)
		}
		if strings.HasPrefix(step.Uses, "actions/setup-node@") {
			node = step.With["node-version"]
		}
		if step.WorkingDirectory == "ui" {
			commands.WriteString(step.Run + "\n")
		}
		if step.Background {
			running[step.ID] = true
		}
		for _, id := range step.Wait {
			delete(running, id)
		}
		// Browser tests that open many pages can run out of time next to other work.
		if strings.Contains(step.Run, "npm run test:browser") && len(running) > 0 {
			t.Errorf("the browser suite runs beside %v", running)
		}
	}
	if node != version {
		t.Errorf("development-qualification sets up Node %q, want %s of mise.toml", node, version)
	}
	for _, command := range []string{"npm ci ", "npm run check\n", "npm run build\n", "npx playwright install --with-deps --only-shell chromium\n", "npm run test:browser\n"} {
		if !strings.Contains("\n"+commands.String(), "\n"+command) {
			t.Errorf("no step in ui runs %q", strings.TrimSpace(command))
		}
	}
	if !regexp.MustCompile(`(?m)^\[tasks\.check\]\n(?:.*\n)?depends = \[.*"ui-check".*\]$`).MatchString(mise) {
		t.Error("mise run check does not include ui-check")
	}
	for _, name := range []string{"Dockerfile", "Dockerfile.microsandbox", "website/Dockerfile"} {
		if !regexp.MustCompile(`(?m)^FROM .*\bnode:` + major + `-\S+@sha256:[0-9a-f]{64}`).MatchString(read(name)) {
			t.Errorf("%s does not build with a pinned image of Node %s", name, major)
		}
	}
}

// A checkout pin bump must update the image distributions too. Runtime fallback
// remains legal; this contract concerns only publication of a new image.
func developmentToolDrift(mise, dockerfile string) error {
	for _, tool := range []struct{ name, image, stage string }{
		{"go", "golang", "qualification-go"}, {"node", "node", "repository-node"},
	} {
		pin := regexp.MustCompile(`(?m)^` + tool.name + ` = "([0-9]+\.[0-9]+\.[0-9]+)"$`).FindStringSubmatch(mise)
		image := regexp.MustCompile(`(?m)^FROM ` + tool.image + `:([0-9]+\.[0-9]+\.[0-9]+)-bookworm@sha256:[a-f0-9]{64} AS ` + tool.stage + `$`).FindStringSubmatch(dockerfile)
		if len(pin) != 2 || len(image) != 2 || pin[1] != image[1] {
			return fmt.Errorf("%s pin/image drift: update the digest-pinned target-platform %s stage and shared installation destination in agent/environments/omnigrex/Dockerfile with mise.toml", tool.name, tool.stage)
		}
		source := "/usr/local/"
		if tool.name == "go" {
			source += "go/"
		}
		copy := "COPY --chown=0:0 --chmod=0555 --from=" + tool.stage + " " + source + " /usr/local/share/mise/installs/" + tool.name + "/" + pin[1] + "/"
		if !strings.Contains(dockerfile, copy+"\n") {
			return fmt.Errorf("%s image distribution must use %s", tool.name, copy)
		}
	}
	return nil
}

func TestDevelopmentImageToolPins(t *testing.T) {
	root := repositoryRoot(t)
	mise, err := os.ReadFile(filepath.Join(root, "mise.toml"))
	if err != nil {
		t.Fatal(err)
	}
	dockerfile, err := os.ReadFile(filepath.Join(root, "agent/environments/omnigrex/Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if err := developmentToolDrift(string(mise), string(dockerfile)); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"go", "node"} {
		t.Run(tool+" pin-only bump", func(t *testing.T) {
			changed := regexp.MustCompile(`(?m)^`+tool+` = ".*"$`).ReplaceAllString(string(mise), tool+` = "99.0.0"`)
			if err := developmentToolDrift(changed, string(dockerfile)); err == nil || !strings.Contains(err.Error(), tool+" pin/image drift") {
				t.Fatalf("pin-only bump should explain image drift: %v", err)
			}
		})
	}
	if strings.Contains(string(dockerfile), "/opt/qualification/go/") {
		t.Fatal("qualification must not inject a replacement Go distribution")
	}
}
