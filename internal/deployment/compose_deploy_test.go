package deployment

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/jozala/omnigrex/internal/store/postgrestest"
)

func TestPiDeploymentArtifacts(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "../..")
	load := func(name string) map[string]any {
		t.Helper()
		content, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		var document map[string]any
		if err := yaml.Unmarshal(content, &document); err != nil {
			t.Fatal(err)
		}
		return document
	}
	dev := load("compose.yaml")
	deploy := load("deploy/compose.pi.yaml")
	for _, key := range []string{"networks", "volumes"} {
		if !reflect.DeepEqual(dev[key], deploy[key]) {
			t.Errorf("%s differ across developer and published topology", key)
		}
	}
	for _, name := range []string{"compose.yaml", "deploy/compose.pi.yaml"} {
		document := load(name)
		services := document["services"].(map[string]any)
		// The UI is on a network that neither agents nor PostgreSQL join, and
		// Docker forwards a published port to it.
		for serviceName, value := range services {
			networks := value.(map[string]any)["networks"]
			attachment, _ := networks.(map[string]any)
			if serviceName == "orchestrator" {
				if want := (map[string]any{"aliases": []any{"omnigrex-ui"}, "gw_priority": 1}); !reflect.DeepEqual(attachment["ui"], want) {
					t.Errorf("%s attaches the orchestrator to the network ui as %v, want %v", name, attachment["ui"], want)
				}
			} else if strings.Contains(fmt.Sprint(networks), "ui") {
				t.Errorf("%s attaches %s to %v, want only the orchestrator on the network ui", name, serviceName, networks)
			}
		}
		if len(services) != 3 {
			t.Fatalf("%s has unexpected services: %v", name, services)
		}
		for _, serviceName := range []string{"postgres", "pi-image", "orchestrator"} {
			service, ok := services[serviceName].(map[string]any)
			if !ok {
				t.Fatalf("%s lacks %s", name, serviceName)
			}
			if name != "compose.yaml" && service["build"] != nil {
				t.Errorf("published %s has build context", serviceName)
			}
			image := service["image"].(string)
			if serviceName == "postgres" && !strings.Contains(image, "@sha256:") {
				t.Error("PostgreSQL is not pinned")
			}
			if serviceName == "pi-image" && !strings.Contains(image, "${OMNIGREX_PI_IMAGE:?") {
				t.Error("Pi validator does not require exact configured image")
			}
			if name != "compose.yaml" && serviceName == "orchestrator" && !strings.Contains(image, "${OMNIGREX_ORCHESTRATOR_IMAGE:?") {
				t.Error("published control plane has image fallback")
			}
			if service["read_only"] != true || service["user"] == nil {
				t.Errorf("%s lacks non-root read-only configuration", serviceName)
			}
		}
	}
	for _, name := range []string{".env.example", "deploy/.env.pi.example"} {
		content, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(content)
		for _, required := range []string{"OMNIGREX_PI_IMAGE=", "OMNIGREX_PI_PLATFORM=linux/amd64", "./secrets/database-password", "./secrets/github-developer-private-key.pem", "./secrets/github-reviewer-private-key.pem", "./secrets/github-webhook-secret", "./secrets/provider-credentials.json"} {
			if !strings.Contains(text, required) {
				t.Errorf("%s missing %s", name, required)
			}
		}
	}
}

func TestPostgresImageIsTheSameEverywhere(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "../..")
	image := regexp.MustCompile(`postgres:[0-9][^\s"'/]*@sha256:[0-9a-f]+`)
	for name, want := range map[string][]string{
		"compose.yaml":           {postgrestest.Image},
		"deploy/compose.pi.yaml": {postgrestest.Image},
		// It reads the image from compose.yaml instead of having its own.
		"scripts/test-pi-workflow.sh": nil,
	} {
		content, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := image.FindAllString(string(content), -1); !slices.Equal(got, want) {
			t.Errorf("%s has the PostgreSQL images %q, want %q as in postgrestest.Image", name, got, want)
		}
	}
}
