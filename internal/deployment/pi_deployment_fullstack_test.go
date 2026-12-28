package deployment_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the actual disposable gate across controlled process/HTTP boundaries.
// Live deployment qualification remains a separate Docker/KVM gate.
//
// V1 PostgreSQL part: the deployment composes the configurable coordinator,
// so the gate tells a supported event, which the coordinator consumes and
// completes as PROCESSED, from an unsupported one, which is IGNORED. A
// deployment whose supported event is still IGNORED, as the inert
// coordinator left it, fails the gate (mode inert-coordinator).
func TestPiDeploymentFullStackFailureBarriers(t *testing.T) {
	for _, mode := range []string{"success", "success-signature-collision", "duplicate-event", "inert-coordinator", "invalid-signature", "lost-storage", "reachable-postgres", "readiness-still-healthy", "ui-without-person", "ui-not-built", "ui-without-font", "reachable-ui", "unreachable-mcp"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			docker := `#!/bin/sh
root="${0%/*}"
printf '%s|%s|%s\n' "$COMPOSE_PROJECT_NAME" "$COMPOSE_FILE" "$*" >> "$root/calls"
case "$1 $2" in
  'image inspect') printf 'amd64\n';;
  'compose port') if [ "$4" = 8082 ]; then printf '127.0.0.1:18082\n'; elif [ -f "$root/recreated" ]; then printf '127.0.0.1:18081\n'; else printf '127.0.0.1:18080\n'; fi;;
  'compose up')
    # Docker 28 can give random ports on different addresses the same number.
    grep -qx 'OMNIGREX_HTTP_PORT=127.0.0.1:0' .env && grep -qF 'ports: ["127.0.0.1:0:8082"]' smoke.yaml || exit 42
    case "$*" in *'--force-recreate'*orchestrator*) touch "$root/recreated";; esac;;
  'compose exec')
    case "$*" in
      *' doctor '*)
        for check in runtime-profile-contract runtime-profile-image pi-runtime postgres-connectivity postgres-schema protected-runtime-profiles pending-runtime-profile-compatibility mcp-endpoint docker-resources 'ui: OMNIGREX_UI_URL is not set'; do printf 'PASS %s\n' "$check"; done;;
      *"status || ':' || attempt_count"*)
        if [ MODE = duplicate-event ]; then printf 'PROCESSED:2\n'
        elif [ MODE = inert-coordinator ]; then printf 'IGNORED:1\n'
        else printf 'PROCESSED:1\n'; fi;;
      *"SELECT status"*"323e4567"*) printf 'IGNORED\n';;
      *"SELECT status"*) if [ MODE = inert-coordinator ]; then printf 'IGNORED\n'; else printf 'PROCESSED\n'; fi;;
      *"SELECT count(*)"*) printf '0\n';;
      *'SELECT value FROM deployment_marker'*) printf 'persistent-ledger\n';;
      *'test "$(cat'*'.pi-deployment-marker'*) if [ MODE = lost-storage ]; then exit 42; fi;;
    esac;;
  'compose ps') printf 'disposable-postgres-id\n';;
  'inspect --format') printf '172.30.0.2\n';;
  'compose stop') touch "$root/stopped";;
  'compose start') rm -f "$root/stopped";;
  'run --rm')
    case "$*" in
      *'require("net").connect'*' 5432') if [ MODE = reachable-postgres ]; then echo open; else echo closed; fi;;
      *'require("net").connect'*' 8081') if [ MODE = unreachable-mcp ]; then echo closed; else echo open; fi;;
      *'require("net").connect'*' 172.30.0.2 8082') if [ MODE = reachable-ui ]; then echo open; else echo closed; fi;;
      *'require("net").connect'*' 8082') echo closed;;
    esac;;
esac
`
			curl := `#!/bin/sh
root="${0%/*}"
printf '%s\n' "$*" >> "$root/http"
# Match protocol fields, not random HMAC/key substrings in other arguments.
url=
delivery=
person=
http_code=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    -w) shift; [ "$1" != '%{http_code}' ] || http_code=1;;
    -H) shift; case "$1" in 'X-GitHub-Delivery: '*) delivery="${1#X-GitHub-Delivery: }";; 'Remote-User: '*) person="${1#Remote-User: }";; esac;;
    http://*) url="$1";;
  esac
  shift
done
case "$url" in
  http://127.0.0.1:18082/*)
    if [ -z "$person" ]; then if [ MODE = ui-without-person ]; then printf 200; else printf 401; fi; exit; fi
    case "$url" in
      */api/me) printf '{"user":"%s","name":"%s"}\n' "$person" "$person";;
      */api/work-items) printf '{"work_items":[]}\n';;
      */) if [ MODE = ui-not-built ]; then printf 'mise run ui-build\n'; else printf '<script src="/assets/index-1a2b.js"></script>\n<link rel="stylesheet" href="/assets/index-1a2b.css">\n'; fi;;
      */assets/index-1a2b.css) if [ MODE = ui-without-font ]; then printf 'body{font-family:sans-serif}\n'; else printf '@font-face{font-family:Inter;src:url(/assets/inter-1a2b.woff2)}\n'; fi;;
    esac;;
  */webhooks/github)
    case "$delivery" in
      223e4567-e89b-42d3-a456-426614174000) if [ MODE = invalid-signature ]; then printf 202; else printf 401; fi;;
      *) printf 202;;
    esac;;
  *readyz*)
    if [ -f "$root/stopped" ]; then
      if [ MODE = readiness-still-healthy ]; then printf 200; else printf 503; fi
    fi;;
  *healthz*) if [ "$http_code" = 1 ]; then printf 200; fi;;
esac
if [ -f "$root/recreated" ]; then
  case "$url" in http://127.0.0.1:18080/*) exit 43;; esac
fi
`
			// An HMAC can contain the sentinel used by the HTTP fixture.
			// Keep this deterministic rather than waiting for random fixture keys.
			openssl, err := exec.LookPath("openssl")
			if err != nil {
				t.Fatal(err)
			}
			opensslScript := "#!/bin/sh\nexec '" + openssl + "' \"$@\"\n"
			if mode == "success-signature-collision" {
				opensslScript = "#!/bin/sh\nif [ \"$1\" = dgst ]; then printf 'SHA2-256(stdin)= 223eaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\\n'; else exec '" + openssl + "' \"$@\"; fi\n"
			}
			for name, script := range map[string]string{"openssl": opensslScript, "docker": docker, "curl": curl, "sleep": "#!/bin/sh\nexit 0\n"} {
				script = strings.ReplaceAll(script, "MODE", mode)
				if err := os.WriteFile(filepath.Join(root, name), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			image := "registry.example/pi@sha256:" + strings.Repeat("a", 64)
			command := exec.CommandContext(t.Context(), "sh", "scripts/test-pi-deployment.sh")
			command.Dir = deployTestRepositoryRoot(t)
			command.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"), "TMPDIR="+root,
				"OMNIGREX_PI_BACKEND=docker", "OMNIGREX_PI_DEPLOY_RECOVERY=0", "COMPOSE_PROJECT_NAME=production",
				"OMNIGREX_PI_DEPLOY_IMAGE="+image, "OMNIGREX_PI_DEPLOY_ORCHESTRATOR_IMAGE="+image)
			output, err := command.CombinedOutput()
			if strings.HasPrefix(mode, "success") {
				if err != nil {
					t.Fatalf("disposable full-stack gate failed: %v\n%s", err, output)
				}
				if !strings.Contains(string(output), "PASS durable authenticated webhooks") {
					t.Fatal("full-stack coverage did not complete")
				}
			} else if err == nil || strings.Contains(string(output), "PASS image-only Pi deployment") {
				t.Fatalf("%s produced false deployment success: %s", mode, output)
			}
			if !strings.HasPrefix(mode, "success") {
				step := map[string]string{
					"duplicate-event":         "webhook deduplication",
					"inert-coordinator":       "webhook deduplication",
					"invalid-signature":       "invalid webhook signature rejection",
					"lost-storage":            "runtime storage persistence",
					"reachable-postgres":      "agent network isolation",
					"reachable-ui":            "agent network isolation",
					"unreachable-mcp":         "agent network isolation",
					"readiness-still-healthy": "readiness during database outage",
					"ui-without-person":       "UI for the person whom a proxy names",
					"ui-not-built":            "UI for the person whom a proxy names",
					"ui-without-font":         "stylesheet and font of the UI",
				}[mode]
				if !strings.Contains(string(output), "FAIL Pi deployment step: "+step+" (exit ") {
					t.Fatalf("missing failure step %q: %s", step, output)
				}
			}
			calls, err := os.ReadFile(filepath.Join(root, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(calls), "\n") {
				if strings.Contains(line, "|compose ") && !strings.HasPrefix(line, "pi-deploy-") {
					t.Fatalf("touched ambient deployment: %s", line)
				}
			}
			if !strings.Contains(string(calls), "|compose.pi.yaml:compose.pi-docker.yaml:smoke.yaml|compose down --volumes --remove-orphans --timeout 10") {
				t.Fatal("fixture cleanup was not attempted")
			}
		})
	}
}
