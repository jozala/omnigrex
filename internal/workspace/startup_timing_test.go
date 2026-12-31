package workspace_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestWorkspaceStartupTimingsSplitGitAndStorage(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "fetch_failure"
		}
		t.Run(name, func(t *testing.T) {
			fixture := newGitFixture(t)
			lifecycle := newLifecycle(t)
			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			key := execution.Key{AssignmentID: assignmentID, AgentSessionID: "20000000-0000-4000-8000-000000000001", AgentTurnID: "30000000-0000-4000-8000-000000000001", ExecutionEpoch: 1, RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2"}
			revision := fixture.first
			if fail {
				revision = strings.Repeat("f", 40)
			}
			_, err := lifecycle.Prepare(context.Background(), workspace.Preparation{Key: key, Checkout: workspace.Checkout{AssignmentID: assignmentID, RepositoryURL: fixture.remote, Credential: "private-token", Revision: revision, ExecutionEpoch: 1}})
			if (err != nil) != fail {
				t.Fatalf("prepare: %v", err)
			}
			if strings.Contains(output.String(), "private-token") || strings.Contains(output.String(), fixture.remote) {
				t.Fatal("Git inputs reached timing logs")
			}
			var gitSteps, workspaceSteps []string
			decoder := json.NewDecoder(&output)
			for decoder.More() {
				var row struct {
					Component string `json:"component"`
					Step      string `json:"step"`
					Turn      string `json:"agent_turn_id"`
					Outcome   string `json:"outcome"`
				}
				if err := decoder.Decode(&row); err != nil {
					t.Fatal(err)
				}
				if row.Turn != key.AgentTurnID {
					t.Fatalf("missing Turn correlation: %+v", row)
				}
				switch row.Component {
				case "workspace_prepare":
					gitSteps = append(gitSteps, row.Step)
					outcome := "success"
					if fail && row.Step == "fetch" {
						outcome = "failure"
					}
					if row.Outcome != outcome {
						t.Fatalf("wrong outcome: %+v", row)
					}
				case "workspace":
					workspaceSteps = append(workspaceSteps, row.Step)
				}
			}
			want := []string{"directories", "clone", "configure_git", "fetch", "checkout", "promote", "remove_retired"}
			if fail {
				want = want[:4]
			}
			if !slices.Equal(gitSteps, want) || !slices.Equal(workspaceSteps, []string{"storage_writer", "prepare"}) {
				t.Fatalf("git=%v, workspace=%v", gitSteps, workspaceSteps)
			}
		})
	}
}
