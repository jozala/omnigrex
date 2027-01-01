package turnexecution_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

func TestLauncherStartupTimingsAreTurnScopedAndStopAtFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "credential_failure"
		}
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			fixture := newLaunchFixture(t)
			if fail {
				fixture.hooks.credentialErr = errors.New(launchFreshCredential)
			}
			handle, err := fixture.launch()
			if (err != nil) != fail {
				t.Fatalf("launch error: %v", err)
			}
			if handle != nil {
				_, _ = io.WriteString(fixture.factory.engine.stderr, "private-runtime-output\n")
				_, _ = io.WriteString(fixture.factory.engine.stderr, `{"msg":"startup step finished","component":"repository_environment","step":"mise_install","duration_seconds":2.5,"outcome":"success","install_ran":true}`+"\n")
				_, _ = io.WriteString(fixture.factory.engine.stderr, `{"msg":"repository tool active","component":"repository_environment","tool":"node","version":"24.14.1","source":"image"}`+"\n")
				defer func() {
					if err := handle.Cleanup(t.Context()); err != nil {
						t.Error(err)
					}
				}()
			}
			want := []string{"validate_fence", "launch_intent", "runtime_binding", "workspace", "turn_configuration", "turn_paths", "refresh_lease", "register_mcp", "runtime_state", "compile_process", "repository_credential", "execution_engine", "create_process", "start_process", "materialize_inputs", "prepare_session"}
			if fail {
				want = want[:11]
			}
			for _, secret := range []string{launchCredential, launchFreshCredential, launchProviderKey, launchMCPSecret, "git.example.test", "private-runtime-output"} {
				if strings.Contains(output.String(), secret) {
					t.Fatalf("launch timing leaked %q", secret)
				}
			}
			var got []string
			forwarded := false
			toolForwarded := false
			decoder := json.NewDecoder(&output)
			for decoder.More() {
				var row struct {
					Tool      string  `json:"tool"`
					Version   string  `json:"version"`
					Source    string  `json:"source"`
					Message   string  `json:"msg"`
					Component string  `json:"component"`
					Step      string  `json:"step"`
					Turn      string  `json:"agent_turn_id"`
					Epoch     int64   `json:"execution_epoch"`
					Duration  float64 `json:"duration_seconds"`
					Outcome   string  `json:"outcome"`
				}
				if err := decoder.Decode(&row); err != nil {
					t.Fatal(err)
				}
				if row.Component == "repository_environment" && row.Step == "mise_install" && row.Duration == 2.5 && row.Turn == launchTurnID {
					forwarded = true
				}
				if row.Message == "repository tool active" && row.Tool == "node" && row.Version == "24.14.1" && row.Source == "image" && row.Turn == launchTurnID && row.Epoch == launchEpoch {
					toolForwarded = true
				}
				if row.Component != "launcher" {
					continue
				}
				if row.Turn != launchTurnID || row.Epoch != launchEpoch || row.Duration < 0 {
					t.Fatalf("invalid correlation or duration: %+v", row)
				}
				outcome := "success"
				if fail && row.Step == "repository_credential" {
					outcome = "failure"
				}
				if row.Outcome != outcome {
					t.Fatalf("unexpected outcome: %+v", row)
				}
				got = append(got, row.Step)
			}
			if toolForwarded == fail {
				t.Fatal("production tool diagnostic forwarding disagrees with launch result")
			}
			if forwarded == fail {
				t.Fatal("production stderr timing forwarding disagrees with launch result")
			}
			if !slices.Equal(got, want) {
				t.Fatalf("timed startup steps=%v, want %v", got, want)
			}
			if err != nil && strings.Contains(err.Error(), launchFreshCredential) {
				t.Fatal("credential-bearing error escaped")
			}
		})
	}
}
