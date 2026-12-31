package deployment_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMSBImagePullScript(t *testing.T) {
	for _, mode := range []string{"recovery", "exhausted", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			scripts := map[string]string{
				"msb": `#!/bin/sh
root="${0%/*}"
printf '%s\n' "$*" >> "$root/calls"
n=0; if [ -f "$root/count" ]; then n=$(cat "$root/count"); fi
n=$((n+1)); echo "$n" > "$root/count"
if [ "$MODE" = timeout ]; then exec /bin/sleep 300; fi
if [ "$MODE" = recovery ] && [ "$n" -eq 3 ]; then exit 0; fi
printf 'error decoding response body https://user:password@registry.example/layer?signature=secret\n' >&2
exit 7
`,
				"sleep": "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"${0%/*}/delays\"\n",
				// Assert the real script's timeout policy, but use a short deadline for
				// the fake hung msb so the regression never waits two minutes.
				"timeout": `#!/bin/sh
[ "$1 $2" = '--kill-after=2s 120s' ] || exit 99
shift 2
if [ "$MODE" = timeout ]; then exec /usr/bin/timeout --kill-after=0.1s 0.02s "$@"; fi
exec "$@"
`,
			}
			for name, script := range scripts {
				if err := os.WriteFile(filepath.Join(root, name), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(deployTestRepositoryRoot(t), "scripts/msb-image-pull.sh"), "registry.example/image@sha256:abc")
			cmd.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "TMPDIR="+root, "MODE="+mode)
			output, err := cmd.CombinedOutput()
			if (err == nil) != (mode == "recovery") {
				t.Fatalf("err=%v output=%s", err, output)
			}
			calls, _ := os.ReadFile(filepath.Join(root, "calls"))
			if strings.Count(string(calls), "image pull registry.example/image@sha256:abc\n") != 3 {
				t.Fatalf("wrong attempts/arguments: %s", calls)
			}
			delays, _ := os.ReadFile(filepath.Join(root, "delays"))
			if string(delays) != "5\n20\n" {
				t.Fatalf("delays=%s", delays)
			}
			log := string(output)
			for _, secret := range []string{"secret", "password", "https:", "registry.example/layer"} {
				if strings.Contains(log, secret) {
					t.Errorf("leaked %q", secret)
				}
			}
			wants := []string{"elapsed=", "attempt 1/3", "attempt 2/3"}
			if mode == "timeout" {
				wants = append(wants, "timeout=true", "exit status 124")
			} else {
				wants = append(wants, "error decoding response body", "exit status 7")
			}
			for _, want := range wants {
				if !strings.Contains(log, want) {
					t.Errorf("missing %q: %s", want, log)
				}
			}
		})
	}
}
