//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

// published is how many rounds of state are published, which they are in
// Omnigrex and not on GitHub (UI-Q41).
func published(state collaboration.State) int {
	count := 0
	for _, round := range state.Rounds {
		if round.Published {
			count++
		}
	}
	return count
}

// collaborationState is the collaboration of the Work Item of owner as it is
// stored.
func collaborationState(t *testing.T, pool *pgxpool.Pool, owner string) collaboration.State {
	t.Helper()
	var raw []byte
	if err := pool.QueryRow(t.Context(), `SELECT COALESCE((SELECT state FROM work_item_collaboration WHERE owner_id=$1),'{}'::jsonb)`, owner).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var state collaboration.State
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestRequestRejectionGatewayConversationAndCorrection(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	number := 9970
	for _, r := range []role.ID{role.Planner, role.Developer, role.Reviewer} {
		for _, replacement := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/replacement=%t", r, replacement), func(t *testing.T) {
				number++
				database := databases[0]
				fixture, lease, proposal := openCollaborationTurn(t, database, pool, ctx, number, r, strings.Repeat("a", 40))
				var state collaboration.State
				original := []collaboration.Question{{ID: "Q1", Body: "Use a received-input index?"}, {ID: "Q2", Body: "Keep substantive status comments?"}}
				if _, err := state.Request("R1", lease.AgentParticipantID, lease.ID, "head", original); err != nil {
					t.Fatal(err)
				}
				if err := state.Publish("R1", collaboration.Source{Channel: "fixture", ID: "r1"}); err != nil {
					t.Fatal(err)
				}
				receipt := state.Accept("A1", collaboration.Command{Kind: "answer", Target: "R1", Body: "Explain Q1 with simple examples. Q2: yes."}, collaboration.Admission{Active: true, ParticipantID: lease.AgentParticipantID, Actor: collaboration.Actor{ID: "human"}, Source: collaboration.Source{Channel: "fixture", ID: "a1"}, At: time.Now()})
				if receipt.ResponseID != "A1" {
					t.Fatal(receipt)
				}
				state.Prepare(lease.AgentParticipantID, lease.ID)
				raw, _ := json.Marshal(state)
				if _, err := pool.Exec(ctx, `UPDATE work_item_collaboration SET state=$2 WHERE owner_id=$1`, fixture.owner.ID, raw); err != nil {
					t.Fatal(err)
				}
				// The first round is published by the fixture.
				count := func() int { return published(collaborationState(t, pool, fixture.owner.ID)) }
				backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{GitHub: &gatewayGitHub{}, Credentials: gatewayCredentials{}, Policies: mcptest.Policies(), Publisher: &gatewayPublisher{}, Publications: &mcptest.ReconciliationPublications{}})
				if err != nil {
					t.Fatal(err)
				}
				scope := fixtureGatewayScope(bindGatewayTurn(t, database, lease), strings.Repeat("a", 40))
				scope.Role = r
				scope.PullRequest = &mcpgithub.PullRequestScope{ID: proposal.PullRequestID, Number: proposal.PullRequestNumber}
				scope.Branch = proposal.HeadRef
				gateway, registration := openGateway(t, backend, scope)
				call := func(tool string, args map[string]any) string {
					return callGatewayTool(t, gateway, registration, tool, args, false)
				}
				call(mcp.ToolAssessHumanInput, map[string]any{"operation_id": "assess", "assessments": []map[string]any{{"input_id": "A1", "evidence_ids": []string{"A1"}, "disposition": "changed", "explanation": "Q1 needs examples; Q2 accepted."}}})
				call(mcp.ToolResolveClarification, map[string]any{"operation_id": "resolve-q2", "round_id": "R1", "resolutions": []collaboration.Resolution{{QuestionID: "Q2", ResponseIDs: []string{"A1"}, Explanation: "Keep substantive status comments."}}})
				request := func(op string, questions []collaboration.Question) map[string]any {
					return map[string]any{"operation_id": op, "introduction": "One updated directory comment can list A2 so people can find an answer.", "questions": questions}
				}
				bad := request("changed-body", []collaboration.Question{{ID: "Q1", Body: "Use one updated directory comment?"}})
				first := call(mcp.ToolRequestClarification, bad)
				if !strings.Contains(first, "question_identity_content_changed") || strings.Contains(first, "CLARIFICATION_WAIT") || count() != 1 {
					t.Fatal(first, count())
				}
				if replay := call(mcp.ToolRequestClarification, bad); !reflect.DeepEqual(requestResult(t, replay), requestResult(t, first)) {
					t.Fatal("replay changed", replay, first)
				}
				// The platform bounds every Role's round at 50 questions.
				many := make([]collaboration.Question, 51)
				for i := range many {
					many[i] = collaboration.Question{ID: fmt.Sprint("Q", i), Body: "Private source body"}
				}
				for _, tc := range []struct {
					op, reason string
					qs         []collaboration.Question
				}{
					{"duplicate", "duplicate_question", []collaboration.Question{original[0], original[0]}},
					{"drop", "unresolved_question_dropped", []collaboration.Question{original[1]}},
					{"empty", "empty_questions_without_wait", []collaboration.Question{}},
					{"count", "question_limit_exceeded", many},
				} {
					result := call(mcp.ToolRequestClarification, request(tc.op, tc.qs))
					if !strings.Contains(result, tc.reason) || strings.Contains(result, "CLARIFICATION_WAIT") || strings.Contains(result, "Private source body") {
						t.Fatal(result)
					}
					if tc.op == "count" {
						replay := call(mcp.ToolRequestClarification, request(tc.op, tc.qs))
						if !reflect.DeepEqual(requestResult(t, result), requestResult(t, replay)) {
							t.Fatal(result, replay)
						}
						var allocated int
						if err = pool.QueryRow(ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND operation_id='count'`, lease.ID).Scan(&allocated); err != nil || allocated != 0 {
							t.Fatal(allocated, err)
						}
						callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, request("count", []collaboration.Question{original[0]}), true)
					}
				}
				if err = pool.QueryRow(ctx, `SELECT state FROM work_item_collaboration WHERE owner_id=$1`, fixture.owner.ID).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				if err = json.Unmarshal(raw, &state); err != nil {
					t.Fatal(err)
				}
				if len(state.Rounds) != 1 || len(state.References) != 2 || len(state.Assessments) != 1 || len(state.Rounds[0].Resolutions) != 1 || len(state.RequestRejections) != 4 || len(state.RequestAdmissionRejections) != 1 || published(state) != 1 || state.Rounds[0].Artifact != nil || state.Rounds[0].Questions[0] != original[0] {
					t.Fatal("rejection changed conversation", state)
				}
				corrected := []collaboration.Question{original[0]}
				if replacement {
					corrected = []collaboration.Question{{ID: "Q1-v2", Replaces: "Q1", Body: "Use one updated directory comment?"}}
				}
				good := call(mcp.ToolRequestClarification, request("corrected", corrected))
				if !strings.Contains(good, "CLARIFICATION_WAIT") || !strings.Contains(good, `\"reference\":\"R2\"`) || count() != 2 {
					t.Fatal(good, count())
				}
				call(mcp.ToolRequestClarification, request("corrected", corrected))
				countReplay := call(mcp.ToolRequestClarification, request("count", many))
				if !strings.Contains(countReplay, "question_limit_exceeded") {
					t.Fatal(countReplay)
				}
				if replay := call(mcp.ToolRequestClarification, bad); !reflect.DeepEqual(requestResult(t, replay), requestResult(t, first)) || count() != 2 {
					t.Fatal("old rejection changed after publication", replay, count())
				}
				callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, request("changed-body", corrected), true)
				if err = gateway.CloseAndDrain(ctx, registration); err != nil {
					t.Fatal(err)
				}
				if err = database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "completed", ""); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func requestResult(t *testing.T, response string) any {
	t.Helper()
	var envelope struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(response), &envelope); err != nil || len(envelope.Result.Content) != 1 {
		t.Fatal(response, err)
	}
	return requestJSON(t, []byte(envelope.Result.Content[0].Text))
}
func requestJSON(t *testing.T, raw []byte) any {
	t.Helper()
	var result any
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func startQuestionRequest(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease, operation string, qs []collaboration.Question) store.MutationReservation {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"operation_id": operation, "questions": qs})
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{OperationID: operation, ToolName: mcp.ToolRequestClarification, Request: raw, ExternalService: "omnigrex", ExternalResourceID: lease.Owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	mutation, err = database.StartMutation(ctx, lease, mutation.ID)
	if err != nil {
		t.Fatal(err)
	}
	return mutation
}

func TestClarificationRenderPreflightDoesNotClaimQuestionIdentities(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx := t.Context()
	fixture := seedAgentSession(t, pool, 9992)
	if err := database.OpenWorkItemCollaboration(ctx, fixture.owner, fixtureWorkItemIssue(9992).channel()); err != nil {
		t.Fatal(err)
	}
	lease := acquireGatewayTurn(t, database, pool, fixture, "preflight-root").Lease
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{GitHub: &gatewayGitHub{}, Credentials: gatewayCredentials{}, Policies: mcptest.Policies(), Publisher: &gatewayPublisher{}, Publications: &mcptest.ReconciliationPublications{}})
	if err != nil {
		t.Fatal(err)
	}
	gateway, registration := openGateway(t, backend, fixtureGatewayScope(bindGatewayTurn(t, database, lease), strings.Repeat("a", 40)))
	questions := make([]collaboration.Question, 9)
	for i := range questions {
		questions[i] = collaboration.Question{ID: fmt.Sprintf("Q%d", i+1), Body: strings.Repeat("x", 8000)}
	}
	args := map[string]any{"operation_id": "too-large", "questions": questions}
	first := callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, args, true)
	if !strings.Contains(first, "invalid tool invocation") {
		t.Fatal(first)
	}
	if replay := callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, args, true); replay != first {
		t.Fatal("failed preflight replay changed", replay, first)
	}
	readState := func() collaboration.State { return collaborationState(t, pool, fixture.owner.ID) }
	state := readState()
	if len(state.Rounds) != 0 || len(state.References) != 0 {
		t.Fatalf("failed preflight claimed domain state: rounds=%d references=%d", len(state.Rounds), len(state.References))
	}
	// Authoritative question validation must still win over render limits.
	duplicate := append([]collaboration.Question(nil), questions...)
	duplicate[8].ID = duplicate[0].ID
	result := callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, map[string]any{"operation_id": "duplicate-before-render", "questions": duplicate}, false)
	if !strings.Contains(result, "duplicate_question") {
		t.Fatal(result)
	}
	for i := range questions {
		questions[i].Body = "Short question?"
	}
	result = callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, map[string]any{"operation_id": "shortened-fresh-operation", "questions": questions}, false)
	state = readState()
	if !strings.Contains(result, "CLARIFICATION_WAIT") || published(state) != 1 || len(state.Rounds) != 1 || len(state.References) != 1 || state.Rounds[0].Reference != "R1" || !reflect.DeepEqual(state.Rounds[0].Questions, questions) {
		t.Fatal(result, state)
	}
	// A later round whose publication could not be confirmed must stay reserved
	// and fence even oversized new requests; preflight rollback is not effect
	// recovery.
	if _, err := pool.Exec(ctx, `CREATE FUNCTION fail_publication() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF (NEW.state #>> '{rounds,1,published}')::boolean THEN RAISE EXCEPTION 'controlled publication failure'; END IF;
	RETURN NEW;
END;
$$;
CREATE TRIGGER fail_publication BEFORE UPDATE ON work_item_collaboration FOR EACH ROW EXECUTE FUNCTION fail_publication();`); err != nil {
		t.Fatal(err)
	}
	uncertain := append(append([]collaboration.Question(nil), questions...), collaboration.Question{ID: "Q10", Body: "Another question?"})
	callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, map[string]any{"operation_id": "uncertain-publication", "questions": uncertain}, true)
	before := readState()
	if len(before.Rounds) != 2 || !reflect.DeepEqual(before.Rounds[1].Questions, uncertain) || before.Rounds[1].Published {
		t.Fatal(before)
	}
	for i := range questions {
		questions[i].Body = strings.Repeat("x", 8000)
	}
	blocked := callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, map[string]any{"operation_id": "cannot-bypass-uncertain", "questions": questions}, false)
	if !strings.Contains(blocked, "earlier_publication_unsettled") || !reflect.DeepEqual(readState().Rounds, before.Rounds) {
		t.Fatal(blocked)
	}
	if err := gateway.CloseAndDrain(ctx, registration); err != nil {
		t.Fatal(err)
	}
}
