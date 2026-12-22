package deployment

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestComposePiValidatorAdmitsSelectedVersion(t *testing.T) {
	for _, name := range []string{"compose.yaml", "deploy/compose.pi.yaml"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("../..", name))
			if err != nil {
				t.Fatal(err)
			}
			var document struct {
				Services map[string]struct{ Command []string }
			}
			if err := yaml.Unmarshal(data, &document); err != nil {
				t.Fatal(err)
			}
			commands := document.Services["pi-image"].Command
			if len(commands) != 1 {
				t.Fatal("missing Pi image admission command")
			}
			dir := t.TempDir()
			for tool, script := range map[string]string{
				"id":   `case "$1" in -u|-g) echo 10001 ;; *) exit 2 ;; esac`,
				"node": `case "$1" in --version) echo v24.14.1 ;; -p) echo "$PI_VERSION" ;; *) exit 2 ;; esac`,
				"mise": "exit 0", "git": "exit 0", "touch": "exit 0", "rm": "exit 0",
			} {
				if err := os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, version := range []string{"1.10.0", "1.4.0"} {
				command := exec.Command("/bin/sh", "-ec", strings.ReplaceAll(commands[0], "$$", "$"))
				command.Env = []string{"PATH=" + dir, "PI_VERSION=" + version}
				output, err := command.CombinedOutput()
				if (err == nil) != (version == "1.10.0") {
					t.Fatalf("Pi %s admission: %v: %s", version, err, output)
				}
			}
		})
	}
}
