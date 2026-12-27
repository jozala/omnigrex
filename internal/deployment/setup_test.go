package deployment

import (
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

const setupBuild = `{
  "platform": "linux/amd64",
  "images": {
    "orchestrator": "ghcr.io/jozala/omnigrex/orchestrator@sha256:aaaa",
    "orchestrator-microsandbox": "ghcr.io/jozala/omnigrex/orchestrator-microsandbox@sha256:bbbb",
    "pi": "ghcr.io/jozala/omnigrex/pi@sha256:cccc"
  },
  "pi_bundle": {
    "image": "ghcr.io/jozala/omnigrex/pi@sha256:cccc"
  }
}
`

// setupHost is what setup.sh learns about the host, from stubs.
type setupHost struct{ group, dockerGroup, kvmGroup string }

var linuxHost = setupHost{group: "1000", dockerGroup: "998", kvmGroup: "992"}

// unpackedRelease is the deploy directory of an unpacked release payload.
func unpackedRelease(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	deploy := filepath.Join(root, "deploy")
	if err := os.Mkdir(deploy, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"setup.sh", ".env.pi.example"} {
		content, err := os.ReadFile(filepath.Join("..", "..", "deploy", name))
		if err != nil {
			t.Fatal(err)
		}
		writeSetupFile(t, filepath.Join(deploy, name), string(content))
	}
	writeSetupFile(t, filepath.Join(root, "build.json"), setupBuild)
	return deploy
}

func writeSetupFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runSetup runs setup.sh in deploy, answering its questions with answers.
func runSetup(t *testing.T, deploy string, host setupHost, answers ...string) (string, error) {
	t.Helper()
	stubs := t.TempDir()
	for name, script := range map[string]string{
		"uname": `case "$1" in -m) echo x86_64 ;; *) echo Linux ;; esac`,
		"id":    `echo ` + host.group,
		"stat":  `case "$3" in /var/run/docker.sock) echo ` + host.dockerGroup + ` ;; /dev/kvm) echo ` + host.kvmGroup + ` ;; *) exit 1 ;; esac`,
		"chgrp": `echo "$1" >> "` + filepath.Join(stubs, "groups") + `"`,
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("sh", filepath.Join(deploy, "setup.sh"))
	command.Env = append(os.Environ(), "PATH="+stubs+":"+os.Getenv("PATH"))
	command.Stdin = strings.NewReader(strings.Join(answers, "\n") + "\n")
	output, err := command.CombinedOutput()
	return string(output), err
}

func setupEnvironment(t *testing.T, deploy string) map[string]string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(deploy, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for line := range strings.Lines(string(content)) {
		if name, value, found := strings.Cut(strings.TrimSpace(line), "="); found && !strings.HasPrefix(name, "#") {
			if _, twice := values[name]; twice {
				t.Errorf(".env sets %s twice", name)
			}
			values[name] = value
		}
	}
	return values
}

func wantSettings(t *testing.T, deploy string, want map[string]string) {
	t.Helper()
	got := setupEnvironment(t, deploy)
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %q, want %q", name, got[name], value)
		}
	}
}

// newAppLinks are the links to GitHub's form for a new App in output.
func newAppLinks(t *testing.T, output string) []*url.URL {
	t.Helper()
	var links []*url.URL
	for _, match := range regexp.MustCompile(`https://github\.com/\S+/apps/new\?\S+`).FindAllString(output, -1) {
		link, err := url.Parse(match)
		if err != nil {
			t.Fatal(err)
		}
		links = append(links, link)
	}
	return links
}

// The links fill in exactly the permissions and events that doctor requires.
func wantAppLink(t *testing.T, link *url.URL, path string, permissions githubapi.InstallationPermissions, events []string, webhook string) {
	t.Helper()
	query := link.Query()
	if link.Path != path {
		t.Errorf("link path = %s, want %s", link.Path, path)
	}
	got := query["events[]"]
	slices.Sort(got)
	if want := slices.Sorted(slices.Values(events)); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
	if query.Get("webhook_url") != webhook || query.Get("webhook_active") != map[bool]string{true: "true", false: "false"}[webhook != ""] {
		t.Errorf("webhook = %q active %q, want %q", query.Get("webhook_url"), query.Get("webhook_active"), webhook)
	}
	if query.Get("public") != "false" || query.Get("url") == "" {
		t.Errorf("link %s does not name a private App with a homepage", link)
	}
	for _, other := range []string{"events[]", "webhook_url", "webhook_active", "public", "url"} {
		query.Del(other)
	}
	granted := githubapi.InstallationPermissions{}
	for name := range query {
		granted[name] = query.Get(name)
	}
	if !maps.Equal(granted, permissions) {
		t.Errorf("permissions = %v, want %v", granted, permissions)
	}
}

func TestSetupPreparesADockerInstallation(t *testing.T) {
	deploy := unpackedRelease(t)
	output, err := runSetup(t, deploy, linuxHost, "", "", "", "omnigrex.example.com", "acme", "", "", "")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, output)
	}
	wantSettings(t, deploy, map[string]string{
		"COMPOSE_FILE":                "compose.pi.yaml:compose.pi-docker.yaml",
		"OMNIGREX_ORCHESTRATOR_IMAGE": "ghcr.io/jozala/omnigrex/orchestrator@sha256:aaaa",
		"OMNIGREX_PI_IMAGE":           "ghcr.io/jozala/omnigrex/pi@sha256:cccc",
		"OMNIGREX_PI_PLATFORM":        "linux/amd64",
		"OMNIGREX_DOCKER_GID":         "998",
		"OMNIGREX_SECRET_GID":         "1000",
		"OMNIGREX_OPENAI_AUTH_MODE":   "api_key",
		"OMNIGREX_HTTP_PORT":          "127.0.0.1:8080",
	})
	links := newAppLinks(t, output)
	if len(links) != 2 {
		t.Fatalf("setup prints %d links to a new App, want 2:\n%s", len(links), output)
	}
	const form = "/organizations/acme/settings/apps/new"
	wantAppLink(t, links[0], form, githubapi.DeveloperAppPermissions(), githubapi.DeveloperAppEvents(), "https://omnigrex.example.com/webhooks/github")
	wantAppLink(t, links[1], form, githubapi.ReviewerAppPermissions(), nil, "")
	for _, missing := range []string{"Developer App ID", "Reviewer App ID", "secrets/github-developer-private-key.pem", "secrets/github-reviewer-private-key.pem", "secrets/provider-credentials.json"} {
		if _, list, _ := strings.Cut(output, "Still missing"); !strings.Contains(list, missing) {
			t.Errorf("setup does not list %s as missing:\n%s", missing, output)
		}
	}
	for path, mode := range map[string]fs.FileMode{".env": 0o600, "secrets": 0o700, "secrets/database-password": 0o640, "secrets/github-webhook-secret": 0o640} {
		info, err := os.Stat(filepath.Join(deploy, path))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s has mode %o, want %o", path, info.Mode().Perm(), mode)
		}
	}
	password, webhook := readSecret(t, deploy, "database-password"), readSecret(t, deploy, "github-webhook-secret")
	if !regexp.MustCompile(`^[0-9a-f]{64}\n$`).MatchString(password) || password == webhook {
		t.Error("setup does not generate two independent secrets")
	}
	if strings.Contains(output, strings.TrimSpace(password)) || strings.Contains(output, strings.TrimSpace(webhook)) {
		t.Error("setup prints a secret")
	}

	// A later run keeps everything there is and asks only for what is missing.
	for _, name := range []string{"github-developer-private-key.pem", "github-reviewer-private-key.pem", "provider-credentials.json"} {
		writeSetupFile(t, filepath.Join(deploy, "secrets", name), "fixture")
	}
	output, err = runSetup(t, deploy, linuxHost, "12345", "67890")
	if err != nil {
		t.Fatalf("second setup: %v\n%s", err, output)
	}
	wantSettings(t, deploy, map[string]string{"OMNIGREX_GITHUB_DEVELOPER_APP_ID": "12345", "OMNIGREX_GITHUB_REVIEWER_APP_ID": "67890"})
	if readSecret(t, deploy, "database-password") != password || readSecret(t, deploy, "github-webhook-secret") != webhook {
		t.Error("a second setup replaces a secret")
	}
	if strings.Contains(output, "Still missing") || !strings.Contains(output, "docker compose up -d --no-build --wait") {
		t.Errorf("setup does not say how to start:\n%s", output)
	}
	if info, err := os.Stat(filepath.Join(deploy, "secrets", "github-developer-private-key.pem")); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("a key that was added later has mode %v, %v, want 0640", info.Mode().Perm(), err)
	}
	before, _ := os.ReadFile(filepath.Join(deploy, ".env"))
	if output, err = runSetup(t, deploy, linuxHost); err != nil {
		t.Fatalf("setup of a complete installation asks something: %v\n%s", err, output)
	}
	if after, _ := os.ReadFile(filepath.Join(deploy, ".env")); string(after) != string(before) {
		t.Error("setup changes the .env of a complete installation")
	}
}

func readSecret(t *testing.T, deploy, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(deploy, "secrets", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestSetupPreparesAMicrosandboxInstallationWithASubscription(t *testing.T) {
	deploy := unpackedRelease(t)
	output, err := runSetup(t, deploy, linuxHost, "microsandbox", "chatgpt", "", "https://omnigrex.example.com/", "", "1", "2")
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, output)
	}
	wantSettings(t, deploy, map[string]string{
		"COMPOSE_FILE":                       "compose.pi.yaml:compose.pi-microsandbox.yaml",
		"OMNIGREX_ORCHESTRATOR_IMAGE":        "ghcr.io/jozala/omnigrex/orchestrator-microsandbox@sha256:bbbb",
		"OMNIGREX_MICROSANDBOX_KVM_GID":      "992",
		"OMNIGREX_OPENAI_AUTH_MODE":          "subscription",
		"OMNIGREX_PROVIDER_CREDENTIALS_FILE": "",
		"OMNIGREX_GITHUB_DEVELOPER_APP_ID":   "1",
		"OMNIGREX_GITHUB_REVIEWER_APP_ID":    "2",
	})
	links := newAppLinks(t, output)
	if len(links) != 1 {
		t.Fatalf("setup prints %d links, want one for the App without an ID:\n%s", len(links), output)
	}
	wantAppLink(t, links[0], "/settings/apps/new", githubapi.DeveloperAppPermissions(), githubapi.DeveloperAppEvents(), "https://omnigrex.example.com/webhooks/github")
	if strings.Contains(output, "provider-credentials.json") {
		t.Errorf("setup asks a subscription installation for API keys:\n%s", output)
	}
}

func TestSetupChoosesTheGroupOfTheSecrets(t *testing.T) {
	answers := []string{"", "", "1", "2"}
	root := unpackedRelease(t)
	if output, err := runSetup(t, root, setupHost{group: "0", dockerGroup: "998"}, answers...); err != nil {
		t.Fatalf("setup as root: %v\n%s", err, output)
	}
	wantSettings(t, root, map[string]string{"OMNIGREX_SECRET_GID": "10001"})

	// The group of the Docker socket has authority over the host.
	shared := unpackedRelease(t)
	output, err := runSetup(t, shared, setupHost{group: "998", dockerGroup: "998"}, answers...)
	if err == nil || !strings.Contains(output, "OMNIGREX_SECRET_GID") {
		t.Errorf("setup with the group of the Docker socket: error = %v, want a refusal that names the setting\n%s", err, output)
	}
	settings := filepath.Join(shared, ".env")
	content, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	writeSetupFile(t, settings, strings.Replace(string(content), "OMNIGREX_SECRET_GID=\n", "OMNIGREX_SECRET_GID=1234\n", 1))
	if output, err := runSetup(t, shared, setupHost{group: "998", dockerGroup: "998"}, answers...); err != nil {
		t.Fatalf("setup with a chosen group: %v\n%s", err, output)
	}
	wantSettings(t, shared, map[string]string{"OMNIGREX_SECRET_GID": "1234"})
}

func TestSetupRefusesWrongAnswers(t *testing.T) {
	for name, answers := range map[string][]string{
		"backend":  {"podman"},
		"provider": {"", "gemini"},
		"host":     {"", "", "", "localhost"},
		"path":     {"", "", "", "example.com/omnigrex"},
		"owner":    {"", "", "", "omnigrex.example.com", "acme/repository"},
		"App ID":   {"", "", "Iv1.abc"},
	} {
		if output, err := runSetup(t, unpackedRelease(t), linuxHost, answers...); err == nil {
			t.Errorf("setup accepts a wrong %s:\n%s", name, output)
		}
	}
}
