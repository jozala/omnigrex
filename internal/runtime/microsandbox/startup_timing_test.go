package microsandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	piresources "github.com/jozala/omnigrex/agent/pi"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

func TestCreateStartupTimingsSplitProvisioningAndGuest(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "creation_failure"
		}
		t.Run(name, func(t *testing.T) {
			output := captureDiagnostics(t)
			backend, driver, ledger := testBackend(t)
			request := testRequest()
			request.GoldenResources = true
			request.Key.RuntimeProfileName = "pi-rpc"
			request.GoldenResourceContract = piresources.CandidateContract("amd64")
			request.Requirements = []execution.Requirement{execution.NestedContainers}
			for _, resource := range []string{"workspace", "state", "mise", "tool-data"} {
				request.Attachments = append(request.Attachments, execution.Attachment{Resource: resource, Target: "/" + resource})
				if err := os.MkdirAll(backend.location(request.Key, resource), 0700); err != nil {
					t.Fatal(err)
				}
			}
			request.Environment = []string{"PRIVATE=private-token"}
			// Creation failure includes the diagnostic dispatch, before main creation.
			if fail {
				driver.createErr = errors.New("private-token")
			}
			engine, err := backend.New(request, ledger)
			if err != nil {
				t.Fatal(err)
			}
			_, err = engine.Create(context.Background(), request, io.Discard)
			if (err != nil) != fail {
				t.Fatalf("create: %v", err)
			}
			if strings.Contains(output.String(), "private-token") {
				t.Fatal("request or error text reached timings")
			}
			got := map[string][]string{}
			decoder := json.NewDecoder(strings.NewReader(output.String()))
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
				if row.Component == "" {
					continue
				}
				if row.Turn != request.Key.AgentTurnID {
					t.Fatalf("missing Turn: %+v", row)
				}
				if fail && row.Step == "diagnostic_microvm" && row.Outcome != "failure" {
					t.Fatal("diagnostic failure recorded as success")
				}
				got[row.Component] = append(got[row.Component], row.Step)
			}
			want := []string{"validate_inputs", "image_check", "creation_lock", "reserve_execution", "diagnostic_microvm", "sandbox_definition", "admit_creation", "sandbox_create", "bind_execution", "inspect_sandbox", "guest_preparation", "persist_creation"}
			guest := []string{"prepare_guest", "dockerd"}
			if fail {
				want = want[:5]
				guest = nil
			}
			if !slices.Equal(got["microsandbox_create"], want) || !slices.Equal(got["microsandbox_guest"], guest) {
				t.Fatalf("steps=%v", got)
			}
		})
	}
}
