package coordinator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
)

type failedTimingSession struct{}

func (failedTimingSession) ProvisionSession(context.Context, coordinator.ParticipantSession) error {
	return errors.New("private-token")
}

func TestSubmissionStartupTimingsUseAcceptedTurnIdentity(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "provision_failure"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			var output bytes.Buffer
			h.config.Core.Logger = slog.New(slog.NewJSONHandler(&output, nil))
			if fail {
				h.config.Core.Sessions = failedTimingSession{}
			}
			if err := h.recompose(h.config); err != nil {
				t.Fatal(err)
			}
			issue := h.openIssue()
			delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
			if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
				t.Fatal(err)
			}
			var got []string
			decoder := json.NewDecoder(&output)
			requestID := ""
			for decoder.More() {
				var row struct {
					Component string `json:"component"`
					Step      string `json:"step"`
					Turn      string `json:"agent_turn_id"`
					Request   string `json:"turn_request_id"`
					Outcome   string `json:"outcome"`
				}
				var raw json.RawMessage
				if err := decoder.Decode(&raw); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(raw, &row); err != nil {
					t.Fatal(err)
				}
				if row.Component != "coordinator_submit" {
					continue
				}
				if strings.Contains(string(raw), "private-token") {
					t.Fatal("error text reached timing logs")
				}
				if row.Request == "" {
					t.Fatal("submission lacks request ID")
				}
				requestID = row.Request
				if fail {
					if row.Turn != "" {
						t.Fatal("failed provisioning invented a Turn ID")
					}
				} else if row.Turn != "turn-"+row.Request {
					t.Fatalf("not the platform-accepted Turn ID: %+v", row)
				}
				outcome := "success"
				if fail && row.Step == "provision_session" {
					outcome = "failure"
				}
				if row.Outcome != outcome {
					t.Fatalf("outcome: %+v", row)
				}
				got = append(got, row.Step)
			}
			want := []string{"provider_reads", "activation", "profile", "participant_binding", "turn_intent", "freeze_grant", "turn_inputs", "open_collaboration", "provision_session", "encode_request", "submit_request"}
			if fail {
				want = want[:9]
			}
			if !slices.Equal(got, want) {
				t.Fatalf("steps=%v, want %v", got, want)
			}
			if !fail {
				requests := h.turns.submitted()
				if len(requests) != 1 || requests[0].ID != requestID {
					t.Fatal("timing did not identify submitted request")
				}
			}
		})
	}
}
