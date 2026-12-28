package workflows

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestReleaseWorkflowBoundaries(t *testing.T) {
	for _, channel := range []string{"alpha", "stable"} {
		b, err := os.ReadFile("release-" + channel + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		var w struct {
			On          map[string]interface{} `yaml:"on"`
			Permissions map[string]string      `yaml:"permissions"`
			Jobs        map[string]struct {
				If          string            `yaml:"if"`
				Permissions map[string]string `yaml:"permissions"`
				Steps       []ciStep          `yaml:"steps"`
			} `yaml:"jobs"`
			Concurrency struct {
				Group  string `yaml:"group"`
				Cancel bool   `yaml:"cancel-in-progress"`
			} `yaml:"concurrency"`
		}
		if err := yaml.Unmarshal(b, &w); err != nil {
			t.Fatal(err)
		}
		if len(w.On) != 1 || w.On["workflow_dispatch"] == nil || w.Permissions["contents"] != "read" || w.Concurrency.Group != "product-release" || w.Concurrency.Cancel {
			t.Fatal("manual serialized releases required")
		}
		job := w.Jobs["release"]
		if job.If != "github.ref == 'refs/heads/main'" || !reflect.DeepEqual(job.Permissions, map[string]string{"contents": "write", "actions": "read"}) {
			t.Fatal("release authority changed")
		}
		if len(job.Steps) != 3 || job.Steps[2].Run != "go run ./scripts/release "+channel+" release-assets" {
			t.Fatal("release must only designate existing artifacts")
		}
		if job.Steps[2].Env["GH_TOKEN"] != "${{ github.token }}" || job.Steps[2].Env["OMNIGREX_RELEASE_APP_ID"] != "${{ vars.OMNIGREX_RELEASE_APP_ID }}" || job.Steps[2].Env["OMNIGREX_RELEASE_APP_PRIVATE_KEY"] != "${{ secrets.OMNIGREX_RELEASE_APP_PRIVATE_KEY }}" {
			t.Fatal("release credentials must remain separated and explicit")
		}
		if !strings.HasPrefix(job.Steps[1].Uses, "actions/setup-go@") || job.Steps[1].With["go-version-file"] != "go.mod" {
			t.Fatal("release must use the pinned Go toolchain")
		}
		for _, step := range job.Steps {
			if strings.Contains(step.Run, "${{") {
				t.Fatal("dispatch input interpolated into shell")
			}
		}
	}
	jobs := readCIJobs(t)
	if got := ciNeeds(t, jobs["release-candidate"]); !reflect.DeepEqual(got, []string{"check", "publish", "deploy-smoke", "deploy-smoke-microsandbox", "development-smoke-microsandbox"}) {
		t.Fatal(got)
	}
	for _, name := range []string{"deploy-smoke", "deploy-smoke-microsandbox"} {
		found := false
		for _, step := range jobs[name].Steps {
			if strings.Contains(step.Run, "test-pi-deployment.sh") {
				found = true
				if !strings.Contains(step.Run, "go run ./scripts/release verify candidate") || !strings.Contains(step.Run, "tar -xzf candidate/payload.tar.gz") || step.Env["OMNIGREX_PI_DEPLOY_FILES"] == "" || strings.Contains(step.Run, ":sha-") {
					t.Fatal("smoke must use extracted payload and captured digest")
				}
			}
		}
		if !found {
			t.Fatal("missing smoke")
		}
	}
}

func TestDevelopmentSmokeQualifiesThePublishedImages(t *testing.T) {
	job := readCIJobs(t)["development-smoke-microsandbox"]
	if got := ciNeeds(t, job); !reflect.DeepEqual(got, []string{"publish"}) {
		t.Errorf("the smoke runs beside the deployment smokes, got needs %v", got)
	}
	for name, output := range map[string]string{
		"OMNIGREX_DEVELOPMENT_IMAGE":          "development_image",
		"OMNIGREX_MICROSANDBOX_RUNTIME_IMAGE": "orchestrator_microsandbox_image",
	} {
		if want := "${{ needs.publish.outputs." + output + " }}"; job.Env[name] != want {
			t.Errorf("%s = %q, want %q", name, job.Env[name], want)
		}
	}
	for _, step := range job.Steps {
		if step.Run == "sh scripts/test-development-image-microsandbox.sh" {
			return
		}
	}
	t.Error("missing the native qualification")
}

func TestAppCreatedTagsCannotTriggerReleaseOrCIBuildLoops(t *testing.T) {
	b, err := os.ReadFile("ci.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		On map[string]yaml.Node `yaml:"on"`
	}
	if err := yaml.Unmarshal(b, &workflow); err != nil {
		t.Fatal(err)
	}
	var push struct {
		Branches []string `yaml:"branches"`
		Tags     []string `yaml:"tags"`
	}
	node := workflow.On["push"]
	if err := node.Decode(&push); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(push.Branches, []string{"main"}) || len(push.Tags) != 0 {
		t.Fatal("App-created release tags must not cause new CI builds")
	}
	// The manual-only event check above covers both release entry points.
}

// Images are published beside the qualifications, so a successful publication does not imply a successful check.
func TestReleaseEvidenceNamesEveryJobThatTheCandidateNeeds(t *testing.T) {
	source, err := os.ReadFile(filepath.Join(repositoryRoot(t), "scripts/release/artifacts.go"))
	if err != nil {
		t.Fatal(err)
	}
	evidence := regexp.MustCompile(`(?m)^var requiredJobs = \[\]string\{(.*)\}$`).FindSubmatch(source)
	if evidence == nil {
		t.Fatal("missing the required jobs of the release evidence")
	}
	jobs := readCIJobs(t)
	for _, need := range ciNeeds(t, jobs["release-candidate"]) {
		if jobs[need].ContinueOnError != "" {
			t.Errorf("%s must not hide a failure", need)
		}
		if !strings.Contains(string(evidence[1]), strconv.Quote(need)) {
			t.Errorf("the release evidence does not name %s", need)
		}
	}
}

const unqualifiedEnvironment = "development-environment-unqualified-${{ github.run_id }}-${{ github.run_attempt }}"

// The development smoke runs beside the qualifications, so its environment gets its final name only in release-candidate.
func TestOnlyTheReleaseCandidateHandsOutTheQualifiedEnvironment(t *testing.T) {
	unqualified := false
	for name, job := range readCIJobs(t) {
		for _, step := range job.Steps {
			if !strings.HasPrefix(step.Uses, "actions/upload-artifact@") {
				continue
			}
			if step.With["name"] == "development-environment" && name != "release-candidate" {
				t.Errorf("%s uploads the qualified environment", name)
			}
			unqualified = unqualified || name == "development-smoke-microsandbox" && step.With["name"] == unqualifiedEnvironment
		}
	}
	if !unqualified {
		t.Error("the development smoke must upload the environment that it tested")
	}
}

func TestDeploymentGuidanceFollowsReadiness(t *testing.T) {
	job := readCIJobs(t)["release-candidate"]
	if job.If != afterNeedsSucceed([]string{"check", "publish", "deploy-smoke", "deploy-smoke-microsandbox", "development-smoke-microsandbox"}, "github.event_name == 'push' && github.ref == 'refs/heads/main'") {
		t.Fatal("guidance must remain main-push only and follow every qualification and smoke")
	}
	ready, download, environment, render, upload := -1, -1, -1, -1, -1
	for i, step := range job.Steps {
		if step.Run == "go run ./scripts/release ready candidate" {
			ready = i
		}
		if step.With["name"] == unqualifiedEnvironment {
			download = i
			if step.With["path"] != "qualified-development" {
				t.Fatal("wrong development source")
			}
		}
		if step.With["name"] == "development-environment" {
			environment = i
			if step.With["path"] != "qualified-development/development-environment.yaml" || step.If != "" {
				t.Fatal("the qualified environment must be the tested one")
			}
		}
		if strings.Contains(step.Run, "go run ./scripts/release guidance") {
			render = i
			if step.If != "" || !strings.Contains(step.Run, "guidance candidate qualified-development/development-environment.yaml > deployment-guidance.md") || !strings.Contains(step.Run, `cat deployment-guidance.md >> "$GITHUB_STEP_SUMMARY"`) {
				t.Fatal("guidance must fail closed and reuse verified inputs")
			}
		}
		if step.With["name"] == "deployment-guidance-${{ github.run_id }}-${{ github.run_attempt }}" {
			upload = i
			if step.With["path"] != "deployment-guidance.md" || step.With["retention-days"] != "14" || step.If != "" {
				t.Fatal("derived guidance must use existing retention and success gating")
			}
		}
	}
	if ready < 0 || download <= ready || environment <= download || render <= download || upload <= render {
		t.Fatal("guidance must follow readiness and qualified artifact download")
	}
}
