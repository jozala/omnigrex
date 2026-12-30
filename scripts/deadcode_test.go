package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the shell gate without loading or compiling the repository's graph.
func TestDeadcodeGate(t *testing.T) {
	for _, test := range []struct {
		name         string
		packagesOnly bool
		scenario     string
		want         string
		fail         bool
	}{
		{name: "packages only", packagesOnly: true},
		{name: "production imports test support", packagesOnly: true, scenario: "import", want: "production source imports test-support packages:", fail: true},
		{name: "orphan package", packagesOnly: true, scenario: "orphan", want: "packages that no production root reaches", fail: true},
		{name: "functions checked on demand", want: "analysis invoked"},
		{name: "unreachable function", scenario: "function", want: "unreachable func: unused", fail: true},
		{name: "formatting exceptions", scenario: "exception", want: "analysis invoked"},
		{name: "analysis failure", scenario: "failure", want: "analysis invoked", fail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			bin := t.TempDir()
			fakeGo := `#!/bin/sh
case "$1" in
 list)
  case "$2" in
   -deps) echo github.com/jozala/omnigrex/cmd/omnigrex ;;
   -f)
    case "$3" in
     *Imports*)
      if [ "$SCENARIO" = import ]; then
       echo 'github.com/jozala/omnigrex/cmd/omnigrex github.com/jozala/omnigrex/internal/mcp/mcptest'
      fi ;;
     *)
      echo github.com/jozala/omnigrex/cmd/omnigrex
      echo github.com/jozala/omnigrex/internal/mcp/mcptest/nested
      if [ "$SCENARIO" = orphan ]; then echo github.com/jozala/omnigrex/internal/orphan; fi ;;
    esac ;;
  esac ;;
 run)
  case "$2" in golang.org/x/tools/cmd/deadcode@v*) ;; *) exit 99 ;; esac
  echo 'analysis invoked' >&2
  case "$SCENARIO" in
   function) echo 'internal/example.go:1:1: unreachable func: unused' ;;
   exception) echo 'internal/turnexecution/execution_worker.go:1:1: unreachable func: ExecutionWorker.String' ;;
   failure) exit 17 ;;
  esac ;;
 *) exit 98 ;;
esac
`
			if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fakeGo), 0700); err != nil {
				t.Fatal(err)
			}
			args := []string{"deadcode.sh"}
			if test.packagesOnly {
				args = append(args, "--packages-only")
			}
			cmd := exec.CommandContext(t.Context(), "sh", args...)
			cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "SCENARIO=" + test.scenario}
			output, err := cmd.CombinedOutput()
			if (err != nil) != test.fail {
				t.Fatalf("exit = %v; output: %s", err, output)
			}
			if !strings.Contains(string(output), test.want) {
				t.Fatalf("output = %s; want %q", output, test.want)
			}
			if test.packagesOnly && strings.Contains(string(output), "analysis invoked") {
				t.Fatalf("package check invoked function analysis: %s", output)
			}
		})
	}
}
