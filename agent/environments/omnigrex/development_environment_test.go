package development_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevelopmentEnvironmentDefaultsAndPreservation(t *testing.T) {
	script := "/opt/qualification/development-environment.sh"
	if os.Getenv("OMNIGREX_DEVELOPMENT_CACHE_TEST") != "1" {
		script = "../../../scripts/development-environment.sh"
	}
	content, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	// Substitute only the image marker so ordinary tests need neither Docker
	// nor permission to create /opt/omnigrex/go-proxy.
	marker := filepath.Join(t.TempDir(), "go-proxy")
	if strings.Count(string(content), "[ -d /opt/omnigrex/go-proxy ]") != 1 {
		t.Fatal("expected one image-detection guard")
	}
	fixture := filepath.Join(t.TempDir(), "environment.sh")
	content = []byte(strings.Replace(string(content), "[ -d /opt/omnigrex/go-proxy ]", "[ -d '"+marker+"' ]", 1))
	if err := os.WriteFile(fixture, content, 0600); err != nil {
		t.Fatal(err)
	}
	const cache = "/home/omnigrex/.local/share/omnigrex-tool-data/assignment/npm-cache"
	const local = "file:///opt/omnigrex/go-proxy"
	for _, image := range []bool{false, true} {
		if image {
			if err := os.Mkdir(marker, 0700); err != nil {
				t.Fatal(err)
			}
		}
		for _, initial := range []string{"unset", "", "/custom cache/npm"} {
			for _, proxy := range []string{"", "https://proxy.example.invalid,direct", local, local + ",https://proxy.example.invalid,direct"} {
				t.Run(strings.Join([]string{map[bool]string{false: "ordinary", true: "image"}[image], initial, proxy}, "/"), func(t *testing.T) {
					environment := []string{"PATH=/usr/bin:/bin", "HOME=/original/home", "TMPDIR=/original/tmp", "GOPROXY=" + proxy}
					wantCache := initial
					if initial != "unset" {
						environment = append(environment, "NPM_CONFIG_CACHE="+initial)
					}
					wantProxy := proxy
					if image {
						if initial == "unset" || initial == "" {
							wantCache = cache
						}
						if !strings.HasPrefix(proxy, local) {
							if proxy == "" {
								wantProxy = "https://proxy.golang.org,direct"
							}
							wantProxy = local + "," + wantProxy
						}
					}
					// Check exported child values after both the first and second sourcing.
					command := exec.CommandContext(t.Context(), "sh", "-ec", `
for activation in 1 2; do
  . "$1"
  sh -c 'printf "%s\n" "${NPM_CONFIG_CACHE-unset}" "$GOPROXY" "$HOME" "$TMPDIR"'
done`, "sh", fixture)
					command.Env = environment
					output, err := command.CombinedOutput()
					if err != nil {
						t.Fatalf("source script: %v\n%s", err, output)
					}
					want := strings.Join([]string{wantCache, wantProxy, "/original/home", "/original/tmp", ""}, "\n")
					if string(output) != want+want {
						t.Fatalf("activation output = %q; want %q", output, want+want)
					}
				})
			}
		}
	}
}
