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

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

type requestRejectionGitHub struct {
	gatewayGitHub
	posts     int
	postError error
}

func (g *requestRejectionGitHub) CreateIssueComment(_ context.Context, _, _, _ string, _ int, r githubapi.CommentRequest) (githubapi.IssueComment, error) {
	g.posts++
	if g.postError != nil {
		return githubapi.IssueComment{}, g.postError
	}
	return githubapi.IssueComment{ID: int64(g.posts), NodeID: "IC_fixture", Body: githubapi.JoinBodyParts(r.Body, r.Marker), HTMLURL: "https://github.test/comment"}, nil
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
				receipt := state.Accept("A1", collaboration.Command{Kind: "answer", Target: "R1", Body: "Explain Q1 with simple examples. Q2: yes."}, collaboration.Admission{Active: true, Authorized: true, ParticipantID: lease.AgentParticipantID, Actor: collaboration.Actor{ID: "human"}, Source: collaboration.Source{Channel: "fixture", ID: "a1"}, At: time.Now()})
				if receipt.ResponseID != "A1" {
					t.Fatal(receipt)
				}
				state.Prepare(lease.AgentParticipantID, lease.ID)
				raw, _ := json.Marshal(state)
				if _, err := pool.Exec(ctx, `UPDATE work_item_collaboration SET state=$2 WHERE owner_id=$1`, fixture.owner.ID, raw); err != nil {
					t.Fatal(err)
				}
				api := &requestRejectionGitHub{}
				backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{GitHub: api, Credentials: gatewayCredentials{}, Publisher: &gatewayPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}, Publications: &mcptest.ReconciliationPublications{}})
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
				if !strings.Contains(first, "question_identity_content_changed") || strings.Contains(first, "CLARIFICATION_WAIT") || api.posts != 0 {
					t.Fatal(first, api.posts)
				}
				if replay := call(mcp.ToolRequestClarification, bad); !reflect.DeepEqual(requestResult(t, replay), requestResult(t, first)) {
					t.Fatal("replay changed", replay, first)
				}
				count := 51
				if r == role.Planner {
					count = 6
				}
				many := make([]collaboration.Question, count)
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
				if len(state.Rounds) != 1 || len(state.References) != 2 || len(state.Assessments) != 1 || len(state.Rounds[0].Resolutions) != 1 || len(state.RequestRejections) != 4 || len(state.RequestAdmissionRejections) != 1 || api.posts != 0 || state.Waiting || state.Rounds[0].Artifact != nil || state.Rounds[0].Questions[0] != original[0] {
					t.Fatal("rejection changed conversation", state, api.posts)
				}
				// Handled rejections must not project main's human-input waiting
				// overlay or schedule label writes while the Turn continues.
				var visibleWait bool
				var presentationRevision, labelJobs int
				if err = pool.QueryRow(ctx, `SELECT human_input_waiting,human_input_presentation_revision,(SELECT count(*) FROM jobs WHERE workflow_id=w.id AND idempotency_key LIKE 'human-input-presentation:%') FROM workflows w WHERE id=$1`, fixture.owner.ID).Scan(&visibleWait, &presentationRevision, &labelJobs); err != nil {
					t.Fatal(err)
				}
				if visibleWait || presentationRevision != 0 || labelJobs != 0 {
					t.Fatalf("rejection projected human-input waiting: waiting=%t revision=%d jobs=%d", visibleWait, presentationRevision, labelJobs)
				}
				corrected := []collaboration.Question{original[0]}
				if replacement {
					corrected = []collaboration.Question{{ID: "Q1-v2", Replaces: "Q1", Body: "Use one updated directory comment?"}}
				}
				good := call(mcp.ToolRequestClarification, request("corrected", corrected))
				if !strings.Contains(good, "CLARIFICATION_WAIT") || !strings.Contains(good, `\"reference\":\"R2\"`) || api.posts != 1 {
					t.Fatal(good, api.posts)
				}
				call(mcp.ToolRequestClarification, request("corrected", corrected))
				countReplay := call(mcp.ToolRequestClarification, request("count", many))
				if !strings.Contains(countReplay, "question_limit_exceeded") {
					t.Fatal(countReplay)
				}
				if replay := call(mcp.ToolRequestClarification, bad); !reflect.DeepEqual(requestResult(t, replay), requestResult(t, first)) || api.posts != 1 {
					t.Fatal("old rejection changed after publication", replay, api.posts)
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
	lease := acquireGatewayTurn(t, database, pool, fixture, "preflight-root").Lease
	api := &requestRejectionGitHub{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{GitHub: api, Credentials: gatewayCredentials{}, Publisher: &gatewayPublisher{}, Workflow: mcpgithub.LedgerWorkflowMutations{}, Publications: &mcptest.ReconciliationPublications{}})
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
	readState := func() collaboration.State {
		t.Helper()
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT COALESCE((SELECT state FROM work_item_collaboration WHERE owner_id=$1),'{}'::jsonb)`, fixture.owner.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var state collaboration.State
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	state := readState()
	if len(state.Rounds) != 0 || len(state.References) != 0 || state.Waiting || api.posts != 0 {
		t.Fatalf("failed preflight claimed domain state: rounds=%d references=%d waiting=%t posts=%d", len(state.Rounds), len(state.References), state.Waiting, api.posts)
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
	if !strings.Contains(result, "CLARIFICATION_WAIT") || api.posts != 1 || len(state.Rounds) != 1 || len(state.References) != 1 || state.Rounds[0].Reference != "R1" || state.Rounds[0].Artifact == nil || !reflect.DeepEqual(state.Rounds[0].Questions, questions) {
		t.Fatal(result, api.posts, state)
	}
	// A later uncertain POST must still retain its frozen artifact and fence
	// even oversized new requests; preflight rollback is not effect recovery.
	api.postError = context.DeadlineExceeded
	uncertain := append(append([]collaboration.Question(nil), questions...), collaboration.Question{ID: "Q10", Body: "Another question?"})
	callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, map[string]any{"operation_id": "uncertain-publication", "questions": uncertain}, true)
	before := readState()
	if api.posts != 2 || len(before.Rounds) != 2 || before.Rounds[1].Artifact == nil || before.Rounds[1].Published {
		t.Fatal(api.posts, before)
	}
	for i := range questions {
		questions[i].Body = strings.Repeat("x", 8000)
	}
	blocked := callGatewayTool(t, gateway, registration, mcp.ToolRequestClarification, map[string]any{"operation_id": "cannot-bypass-uncertain", "questions": questions}, false)
	if !strings.Contains(blocked, "earlier_publication_unsettled") || api.posts != 2 || !reflect.DeepEqual(readState().Rounds, before.Rounds) {
		t.Fatal(blocked, api.posts)
	}
	if err := gateway.CloseAndDrain(ctx, registration); err != nil {
		t.Fatal(err)
	}
}
