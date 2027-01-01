package environment

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootstrapTimingsKeepMiseOutputPrivate(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configured bool
		fail       string
	}{
		{"installed", true, ""}, {"unconfigured", false, ""}, {"install_failure", true, "install"}, {"env_failure", true, "env"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			checkout := filepath.Join(root, "checkout")
			if err := os.Mkdir(checkout, 0700); err != nil {
				t.Fatal(err)
			}
			if tc.configured {
				if err := os.WriteFile(filepath.Join(checkout, "mise.toml"), []byte("private-repository-text"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			mise := filepath.Join(root, "mise")
			script := fmt.Sprintf("#!/bin/sh\nprintf private-token >&2\nif [ \"$1\" = '%s' ]; then exit 23; fi\nif [ \"$1\" = env ]; then printf '{\"PROJECT_MODE\":\"private-repository-text\"}'; else printf private-install-output; fi\n", tc.fail)
			if err := os.WriteFile(mise, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			_, err := Bootstrap(context.Background(), checkout, filepath.Join(root, "data"), mise, BindEnvironment([]string{"HOME=/tmp", "OMNIGREX_TOKEN=private-token"}), &output)
			if (err != nil) != (tc.fail != "") {
				t.Fatalf("bootstrap error: %v", err)
			}
			if strings.Contains(output.String(), "private-") || strings.Contains(output.String(), root) {
				t.Fatalf("sensitive content reached diagnostics: %s", output.String())
			}
			type timingRow struct {
				Message    string  `json:"msg"`
				Step       string  `json:"step"`
				Outcome    string  `json:"outcome"`
				Duration   float64 `json:"duration_seconds"`
				InstallRan bool    `json:"install_ran"`
			}
			steps := map[string]timingRow{}
			scanner := bufio.NewScanner(&output)
			ready := false
			tools := 0
			for scanner.Scan() {
				line := scanner.Bytes()
				if strings.HasPrefix(string(line), "repository environment ready") {
					ready = true
					continue
				}
				var row timingRow
				if err := json.Unmarshal(line, &row); err != nil {
					t.Fatal(err)
				}
				if row.Message == "repository tool active" {
					tools++
					continue
				}
				steps[row.Step] = row
				if row.Duration < 0 || row.InstallRan != tc.configured {
					t.Fatalf("invalid timing: %+v", row)
				}
			}
			if ready != (tc.fail == "") {
				t.Fatal("readiness disagrees with bootstrap result")
			}
			wantTools := 2
			if tc.fail != "" {
				wantTools = 0
			}
			if tools != wantTools {
				t.Fatalf("tool records=%d, want %d", tools, wantTools)
			}
			if _, ok := steps["reset_tools"]; !ok {
				t.Fatal("missing tool deletion timing")
			}
			for _, step := range []string{"mise_install", "mise_env"} {
				row, ok := steps[step]
				want := tc.configured && !(step == "mise_env" && tc.fail == "install")
				if ok != want {
					t.Fatalf("step %s present=%t, want %t", step, ok, want)
				}
				if ok {
					outcome := "success"
					if strings.TrimPrefix(step, "mise_") == tc.fail {
						outcome = "failure"
					}
					if row.Outcome != outcome {
						t.Fatalf("%s outcome=%s", step, row.Outcome)
					}
				}
			}
		})
	}
}
