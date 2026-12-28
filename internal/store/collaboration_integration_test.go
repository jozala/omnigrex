//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

// TestClarificationDurableWaitAndInputFences covers human input admitted
// through the coordinator's repository.Collaboration, as the webhook intake
// admits it, around a clarification round of the Work Item's running
// Participant: an answer accepted while the question is published stays
// pending, a redelivery returns the same receipt, and inputs admitted
// through two Stores, concurrently and redelivered, serialize into the
// durable state.
func TestClarificationDurableWaitAndInputFences(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	admit := database.CoordinatorRepositories().Collaboration.AdmitHumanInput
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for n, roleID := range []role.ID{role.Developer, role.Reviewer} {
		t.Run(string(roleID), func(t *testing.T) {
			fixture, lease := openWorkItemCollaborationTurn(t, database, pool, ctx, 960+n, roleID)
			request := json.RawMessage(`{"operation_id":"question1","questions":[{"id":"Q1","body":"Compatibility?"},{"id":"Q2","body":"Retention?"}]}`)
			mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{ToolName: "request_clarification", OperationID: "question1", Request: request, ExternalService: "github", ExternalResourceID: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = database.StartMutation(ctx, lease, mutation.ID); err != nil {
				t.Fatal(err)
			}
			round, err := database.RequestClarification(ctx, lease, mutation.ID, "", []collaboration.Question{{ID: "Q1", Body: "Compatibility?"}, {ID: "Q2", Body: "Retention?"}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			input := collaboration.HumanInput{WorkItemID: fixture.owner.ID, Command: collaboration.Command{Kind: "answer", Target: round.Reference, Body: "1. Preserve compatibility. Cannot decide 2."}, Actor: collaboration.Actor{ID: "maintainer", Name: "M"}, Source: collaboration.Source{Channel: "fixture", ID: "reply-during-publication"}, At: time.Now()}
			receipt, err := admit(ctx, input)
			if err != nil || receipt.ResponseID == "" {
				t.Fatalf("admit = %+v %v", receipt, err)
			}
			replay, err := admit(ctx, input)
			if err != nil || replay.ResponseID != receipt.ResponseID {
				t.Fatalf("replay=%+v %v", replay, err)
			}
			if err = database.ConfirmClarificationPublication(ctx, fixture.owner.ID, round.ID, collaboration.Source{Channel: "fixture", ID: "published-question"}); err != nil {
				t.Fatal(err)
			}
			result, _ := json.Marshal(map[string]any{"outcome": "CLARIFICATION_WAIT", "round_id": round.ID})
			if err = database.CompleteMutation(ctx, lease, mutation.ID, result); err != nil {
				t.Fatal(err)
			}
			// Decision 0076 D4 removed the owner-neutral Store's request_review and
			// submit_review gate: the coordinator refuses submit_review while the
			// Reviewer has unassessed, pending, or uncertain input (conformance:
			// configurabletarget TestSubmitReviewIsRefusedWhile*, TestSubmitReviewIsAllowedWith*).
			// The Store still records the accepted input as pending for the
			// Participant, undelivered: the stored evidence that rule reads.
			wantUndelivered(t, storedCollaboration(t, pool, ctx, fixture.owner.ID), lease.AgentParticipantID, "accepted input during publication", receipt.ResponseID)
			endCollaborationTurn(t, database, ctx, lease)
			var stateRaw []byte
			if err = pool.QueryRow(ctx, `SELECT state FROM work_item_collaboration WHERE owner_id=$1`, fixture.owner.ID).Scan(&stateRaw); err != nil {
				t.Fatal(err)
			}
			var state collaboration.State
			if err = json.Unmarshal(stateRaw, &state); err != nil {
				t.Fatal(err)
			}
			if len(state.Inputs) != 1 || len(state.Rounds[0].Resolutions) != 0 || state.Inputs[0].DeliveredTo != "" {
				t.Fatalf("input state=%+v", state)
			}
			// A second accepted response joins the pending input of the Participant.
			input.Source.ID = "second"
			input.Command.Body = "2. Seven days."
			second, err := databases[1].CoordinatorRepositories().Collaboration.AdmitHumanInput(ctx, input)
			if err != nil || second.ResponseID == "" {
				t.Fatal(second, err)
			}
			// Concurrent and redelivered responses serialize into the durable state.
			var wg sync.WaitGroup
			outcomes := make(chan error, 4)
			for _, source := range []string{"concurrent-1", "concurrent-1", "concurrent-2", "concurrent-3"} {
				wg.Add(1)
				go func(source string) {
					defer wg.Done()
					submission := input
					submission.Source.ID = source
					submission.Command.Body = "A concurrent authorized answer."
					r, err := admit(ctx, submission)
					if err == nil && r.ResponseID == "" {
						err = fmt.Errorf("input rejected: %s", r.Feedback)
					}
					outcomes <- err
				}(source)
			}
			wg.Wait()
			close(outcomes)
			for err := range outcomes {
				if err != nil {
					t.Fatal(err)
				}
			}
			if err = pool.QueryRow(ctx, `SELECT state FROM work_item_collaboration WHERE owner_id=$1`, fixture.owner.ID).Scan(&stateRaw); err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(stateRaw, &state); err != nil {
				t.Fatal(err)
			}
			if len(state.Inputs) != 5 {
				t.Fatalf("concurrent input count=%d", len(state.Inputs))
			}
			ids := make([]string, 0, len(state.Inputs))
			for _, input := range state.Inputs {
				ids = append(ids, input.ID)
			}
			wantUndelivered(t, state, lease.AgentParticipantID, "accepted input", ids...)
		})
	}
}

// TestHumanInputBeforeFirstTurnReachesFirstPreparedTurn covers input
// admitted for a Work Item whose running Participant has no Turn yet: it
// waits for, and is delivered to, the Participant's first Turn that
// prepares.
func TestHumanInputBeforeFirstTurnReachesFirstPreparedTurn(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture := seedCollaboratingWorkItem(t, database, pool, ctx, 965, role.Developer)
	receipt, err := database.CoordinatorRepositories().Collaboration.AdmitHumanInput(ctx, collaboration.HumanInput{WorkItemID: fixture.owner.ID, Command: collaboration.Command{Kind: "steer", Body: "Review the compatibility edge case."}, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "before-first-turn"}, At: time.Now()})
	if err != nil || receipt.ResponseID == "" {
		t.Fatal(receipt, err)
	}
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	inputs := preparedCollaborationInputs(t, database, ctx, fixture.owner, fixture.assignmentID, turn.ID)
	if len(inputs) != 1 || inputs[0].ID != receipt.ResponseID || inputs[0].DeliveredTo != turn.ID || inputs[0].ParticipantID != fixture.assignmentID {
		t.Fatalf("misrouted input: %+v", inputs)
	}
}

// TestHumanInputDuringTurnFencesHandoffAndReachesNextTurn covers input
// accepted while a Turn runs: it stays pending for the Participant, the
// evidence that fences the Turn's handoff in the coordinator, and is
// delivered to the next Turn of the same retained Session.
func TestHumanInputDuringTurnFencesHandoffAndReachesNextTurn(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease := openWorkItemCollaborationTurn(t, database, pool, ctx, 966, role.Developer)
	receipt, err := database.CoordinatorRepositories().Collaboration.AdmitHumanInput(ctx, collaboration.HumanInput{WorkItemID: fixture.owner.ID, Command: collaboration.Command{Kind: "steer", Body: "Consider compatibility before review."}, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "during-turn"}, At: time.Now()})
	if err != nil || receipt.ResponseID == "" {
		t.Fatal(receipt, err)
	}
	// Decision 0076 D4 removed the owner-neutral Store's request_review and
	// submit_review gate: the coordinator refuses submit_review while the
	// Reviewer has unassessed, pending, or uncertain input (conformance:
	// configurabletarget TestSubmitReviewIsRefusedWhile*, TestSubmitReviewIsAllowedWith*).
	wantUndelivered(t, storedCollaboration(t, pool, ctx, fixture.owner.ID), lease.AgentParticipantID, "input accepted during the Turn", receipt.ResponseID)
	endCollaborationTurn(t, database, ctx, lease)
	next, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	inputs := preparedCollaborationInputs(t, database, ctx, fixture.owner, lease.AgentParticipantID, next.ID)
	if next.AgentSessionID != lease.AgentSessionID || len(inputs) != 1 || inputs[0].ID != receipt.ResponseID || inputs[0].DeliveredTo != next.ID {
		t.Fatalf("continuation did not deliver to the retained Session: %+v %+v", next, inputs)
	}
}

func TestKnownFailedQuestionPublicationDoesNotStrandClarificationRecovery(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, 967, role.Developer, "")
	request := func(operation string) collaboration.Round {
		mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{OperationID: operation, ToolName: "request_clarification", Request: json.RawMessage(`{"questions":[{"id":"Q1","body":"Compatibility policy?"}]}`), ExternalService: "github", ExternalResourceID: "fixture-issue"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = database.StartMutation(ctx, lease, mutation.ID); err != nil {
			t.Fatal(err)
		}
		round, err := database.RequestClarification(ctx, lease, mutation.ID, "", []collaboration.Question{{ID: "Q1", Body: "Compatibility policy?"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = database.FailMutation(ctx, lease, mutation.ID, errors.New("publication definitively rejected")); err != nil {
			t.Fatal(err)
		}
		return round
	}
	first := request("failed-publication")
	second := request("retry-after-proven-failure")
	restored, err := database.GetClarificationRound(ctx, fixture.owner.ID, first.ID)
	if err != nil || !restored.PublicationFailed || restored.Published || second.ID == first.ID {
		t.Fatalf("failed publication recovery: %+v %+v %v", restored, second, err)
	}
	if err = database.ConfirmClarificationPublication(ctx, fixture.owner.ID, first.ID, collaboration.Source{Channel: "fixture", ID: "unexpected"}); err == nil {
		t.Fatal("failed publication later became current")
	}
}

// A question round whose tool response was lost is proved absent only when it
// was not published: a published one stays, for the recovery to find.
func TestOnlyAnUnpublishedRoundIsProvedAbsent(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for number, published := range map[int]bool{968: true, 969: false} {
		fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, number, role.Developer, "")
		questions := []collaboration.Question{{ID: "Q1", Body: "Compatibility policy?"}}
		mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{OperationID: "ask", ToolName: "request_clarification", Request: json.RawMessage(`{"questions":[{"id":"Q1","body":"Compatibility policy?"}]}`), ExternalService: "github", ExternalResourceID: "fixture-issue"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = database.StartMutation(ctx, lease, mutation.ID); err != nil {
			t.Fatal(err)
		}
		round, err := database.RequestClarification(ctx, lease, mutation.ID, "", questions, nil)
		if err != nil {
			t.Fatal(err)
		}
		if published {
			if err := database.ConfirmClarificationPublication(ctx, fixture.owner.ID, round.ID, collaboration.Source{Channel: "fixture", ID: "published"}); err != nil {
				t.Fatal(err)
			}
		}
		if err := database.MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("response lost")); err != nil {
			t.Fatal(err)
		}
		expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
		if _, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch); err != nil {
			t.Fatal(err)
		}
		if _, err := database.ReconcileClarificationNonPublication(ctx, fixture.owner.ID, lease.ID, mutation.ID); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
			t.Errorf("published %t: proof before the Turn stopped = %v, want it unsettled", published, err)
		}
		stop, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.StopStaleRuntimeJobKind, "absence-stop", time.Minute)
		if err != nil || stop == nil {
			t.Fatal(stop, err)
		}
		if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, *stop); err != nil {
			t.Fatal(err)
		}
		absent, err := database.ReconcileClarificationNonPublication(ctx, fixture.owner.ID, lease.ID, mutation.ID)
		if err != nil || absent == published {
			t.Errorf("published %t: absent = %t, %v, want the opposite", published, absent, err)
		}
		after, err := database.GetClarificationRound(ctx, fixture.owner.ID, round.ID)
		if err != nil || after.Published != published || after.PublicationFailed == published {
			t.Errorf("published %t: round = %+v, %v", published, after, err)
		}
	}
}

func TestCollaborationRecordRetrievalPreservesOversizedPreparedBatchAndScope(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	fixture, lease, _ := openCollaborationTurn(t, databases[0], pool, ctx, 9926, role.Developer, "head")
	var state collaboration.State
	const inputs = 3
	for i := range inputs {
		id := fmt.Sprint(i)
		receipt := state.Accept("A"+id, collaboration.Command{Kind: "steer", Body: strings.Repeat("\"\\\n<界", 3000)}, collaboration.Admission{Active: true, ParticipantID: lease.AgentParticipantID, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: id}, At: time.Now()})
		if receipt.ResponseID == "" {
			t.Fatal(receipt)
		}
	}
	saveCollaborationState(t, pool, ctx, fixture.owner, state)
	config, err := databases[0].PrepareCollaboration(ctx, fixture.owner, lease.AgentParticipantID, lease.ID)
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(config); len(encoded) > collaboration.MaxProjectionBytes {
		t.Fatal("unbounded configuration")
	}
	var projection collaboration.Projection
	if err := json.Unmarshal(config["collaboration_projection"], &projection); err != nil || !projection.RetrievalRequired {
		t.Fatalf("projection = %+v, %v; the batch must be too large to show", projection, err)
	}
	if err := pool.QueryRow(ctx, `SELECT state FROM work_item_collaboration WHERE owner_id=$1`, fixture.owner.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	for index := range inputs {
		var content strings.Builder
		offset := 0
		for {
			page, err := databases[0].GetCollaborationRecord(ctx, fixture.owner.ID, lease.AgentParticipantID, lease.ID, "human_input", index, offset)
			if err != nil {
				t.Fatal(err)
			}
			content.WriteString(page.Content)
			if page.NextOffset == nil {
				break
			}
			offset = *page.NextOffset
		}
		if offset == 0 {
			t.Fatalf("record %d has a single chunk, want several", index)
		}
		var input collaboration.Input
		if err := json.Unmarshal([]byte(content.String()), &input); err != nil {
			t.Fatal(err)
		}
		if input.ID != state.Inputs[index].ID || input.Body != state.Inputs[index].Body || input.Source != state.Inputs[index].Source {
			t.Fatal("accepted record changed")
		}
	}
	if _, err := databases[0].GetCollaborationRecord(ctx, fixture.owner.ID, lease.AgentParticipantID, lease.ID, "human_input", inputs, 0); err == nil {
		t.Fatal("read beyond frozen batch")
	}
	if _, err := databases[0].GetCollaborationRecord(ctx, fixture.owner.ID, "00000000-0000-4000-8000-000000000000", lease.ID, "human_input", 0, 0); err == nil {
		t.Fatal("cross-participant read")
	}
}

func TestRetrievalOnlyInputFencesHandoffUntilEveryChunkIsRecorded(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	for n, roleID := range []role.ID{role.Developer, role.Reviewer} {
		t.Run(string(roleID), func(t *testing.T) {
			database := databases[0]
			fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, 9930+n, roleID, "head")
			var state collaboration.State
			for _, id := range []string{"A1", "A2"} {
				receipt := state.Accept(id, collaboration.Command{Kind: "steer", Body: strings.Repeat("\\\"界", 8000)}, collaboration.Admission{Active: true, ParticipantID: lease.AgentParticipantID, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: id}, At: time.Now()})
				if receipt.ResponseID == "" {
					t.Fatal(receipt)
				}
			}
			saveCollaborationState(t, pool, ctx, fixture.owner, state)
			if _, err := database.PrepareCollaboration(ctx, fixture.owner, lease.AgentParticipantID, lease.ID); err != nil {
				t.Fatal(err)
			}
			// Decision 0076 D4 removed the owner-neutral Store's request_review and
			// submit_review gate: the coordinator refuses submit_review while the
			// Reviewer has unassessed, pending, or uncertain input (conformance:
			// configurabletarget TestSubmitReviewIsRefusedWhile*, TestSubmitReviewIsAllowedWith*).
			// Input stays pending, delivered to the Turn with its delivery
			// pending, until every chunk is durably recorded: the stored
			// evidence that rule reads. A1 is the input whose chunks stay
			// incomplete until the end.
			assertFenced := func() {
				t.Helper()
				wantDelivery(t, storedCollaboration(t, pool, ctx, fixture.owner.ID), lease.AgentParticipantID, lease.ID, true, "partly retrieved input", "A1")
			}
			assertFenced()
			read := func(index, offset int, mode string) collaboration.RecordPage {
				t.Helper()
				page, err := database.GetCollaborationRecord(ctx, fixture.owner.ID, lease.AgentParticipantID, lease.ID, "human_input", index, offset)
				if err != nil {
					t.Fatal(err)
				}
				args, _ := json.Marshal(map[string]any{"collection": "human_input", "index": index, "offset": offset})
				result, _ := json.Marshal(page)
				invocation := store.ReadInvocation{ToolName: "get_collaboration_record", Request: args, Result: result, StartedAt: time.Now(), FinishedAt: time.Now()}
				if mode == "failed" {
					invocation.Result = nil
					invocation.LastError = "read failed"
				}
				if mode == "forged" {
					fake := page
					fake.Content += "wrong"
					invocation.Result, _ = json.Marshal(fake)
				}
				if mode != "unrecorded" {
					_, err = databases[1].RecordReadInvocation(ctx, lease, invocation)
					if mode == "forged" {
						if err == nil {
							t.Fatal("forged content acknowledged")
						}
					} else if err != nil {
						t.Fatal(err)
					}
				}
				return page
			}
			first := read(0, 0, "unrecorded")
			assertFenced()
			if first.NextOffset == nil {
				t.Fatal("fixture must span several chunks")
			}
			read(0, 0, "failed")
			assertFenced()
			read(0, 0, "forged")
			assertFenced()
			// Last-chunk-first, duplicate reads, and a hole in the middle must not
			// acknowledge a record, even after every other record is delivered.
			var length int
			if err := pool.QueryRow(ctx, `SELECT char_length(((state->'inputs'->0)-'delivery_pending')::text) FROM work_item_collaboration WHERE owner_id=$1`, fixture.owner.ID).Scan(&length); err != nil {
				t.Fatal(err)
			}
			read(0, ((length-1)/collaboration.RecordChunkRunes)*collaboration.RecordChunkRunes, "")
			assertFenced()
			read(0, 0, "")
			read(0, 0, "")
			assertFenced()
			for index := 0; index < 2; index++ {
				offset := 0
				for {
					var page collaboration.RecordPage
					if index == 0 && offset == collaboration.RecordChunkRunes {
						page = read(index, offset, "unrecorded")
					} else {
						page = read(index, offset, "")
					}
					if page.NextOffset == nil {
						break
					}
					offset = *page.NextOffset
				}
			}
			assertFenced()
			read(0, collaboration.RecordChunkRunes, "failed")
			assertFenced()
			lastGap := read(0, collaboration.RecordChunkRunes, "")
			retried := read(0, collaboration.RecordChunkRunes, "")
			if retried.Content != lastGap.Content || retried.RecordSHA256 != lastGap.RecordSHA256 {
				t.Fatal("delivery bookkeeping changed retry contents")
			}
			// Complete durable coverage delivers every input.
			wantDelivery(t, storedCollaboration(t, pool, ctx, fixture.owner.ID), lease.AgentParticipantID, lease.ID, false, "completely retrieved input", "A1", "A2")
			tool := "complete_stage"
			if roleID == role.Reviewer {
				tool = "submit_review"
			}
			assessDeliveredFixtureInputs(t, database, ctx, lease, "assess-read-input", []string{"A1", "A2"})
			if _, err := database.ReserveMutation(ctx, lease, store.MutationSpec{ToolName: tool, OperationID: "complete", Request: json.RawMessage(`{"operation_id":"complete"}`), ExternalService: "fixture", ExternalResourceID: "resource"}); err != nil {
				t.Fatalf("fully delivered and assessed input blocked handoff: %v", err)
			}
		})
	}
}

func TestRetrievalOnlyInputReachesNextTurnOfRetainedSession(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, 9932, role.Developer, "")
	var state collaboration.State
	state.Accept("A1", collaboration.Command{Kind: "steer", Body: strings.Repeat("large direction ", 8000)}, collaboration.Admission{Active: true, ParticipantID: lease.AgentParticipantID, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "input"}, At: time.Now()})
	saveCollaborationState(t, pool, ctx, fixture.owner, state)
	if _, err := database.PrepareCollaboration(ctx, fixture.owner, lease.AgentParticipantID, lease.ID); err != nil {
		t.Fatal(err)
	}
	// Decision 0076 D4 removed the owner-neutral Store's request_review and
	// submit_review gate: the coordinator refuses submit_review while the
	// Reviewer has unassessed, pending, or uncertain input (conformance:
	// configurabletarget TestSubmitReviewIsRefusedWhile*, TestSubmitReviewIsAllowedWith*).
	wantDelivery(t, storedCollaboration(t, pool, ctx, fixture.owner.ID), lease.AgentParticipantID, lease.ID, true, "unretrieved input", "A1")
	endCollaborationTurn(t, database, ctx, lease)
	next, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	if next.AgentSessionID != lease.AgentSessionID {
		t.Fatal("undelivered input lost Session continuity")
	}
	config, err := database.PrepareCollaboration(ctx, fixture.owner, lease.AgentParticipantID, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	var projection collaboration.Projection
	if err = json.Unmarshal(config["collaboration_projection"], &projection); err != nil {
		t.Fatal(err)
	}
	if !projection.RetrievalRequired || projection.Counts["human_input"] != 1 {
		t.Fatal("unread input not carried forward", projection)
	}
	if err = pool.QueryRow(ctx, `SELECT state FROM work_item_collaboration WHERE owner_id=$1`, fixture.owner.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if !state.Inputs[0].DeliveryPending || state.Inputs[0].DeliveredTo != next.ID {
		t.Fatal("re-preparation dropped unread contents")
	}
}

func TestObsoleteQuestionRenewalPersistsAfterRequiredEvidenceDelivery(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for n, roleID := range []role.ID{role.Developer, role.Reviewer} {
		t.Run(string(roleID), func(t *testing.T) {
			fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, 9934+n, roleID, "restored-premise-head")
			var state collaboration.State
			questions := []collaboration.Question{{ID: "Q1", Body: "Artifact retention?"}}
			if _, err := state.Request("R1", lease.AgentParticipantID, "previous-turn", "old-head", questions); err != nil {
				t.Fatal(err)
			}
			if err := state.Publish("R1", collaboration.Source{Channel: "fixture", ID: "pub1"}); err != nil {
				t.Fatal(err)
			}
			admission := collaboration.Admission{Active: true, ParticipantID: lease.AgentParticipantID, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "answer"}, At: time.Now()}
			if receipt := state.Accept("A1", collaboration.Command{Kind: "answer", Target: "R1", Body: "Seven days"}, admission); receipt.ResponseID != "A1" {
				t.Fatal(receipt)
			}
			state.Prepare(lease.AgentParticipantID, "previous-interpretation")
			for _, resolution := range []collaboration.Resolution{{QuestionID: "Q1", ResponseIDs: []string{"A1"}, Explanation: "Seven days"}, {QuestionID: "Q1", Obsolete: true, Explanation: "Repository removed the artifact"}} {
				if err := state.Resolve("R1", "previous-interpretation", []collaboration.Resolution{resolution}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := state.Request("R2", lease.AgentParticipantID, "replacement-turn", "restored-premise-head", questions); err != nil {
				t.Fatal(err)
			}
			if err := state.Publish("R2", collaboration.Source{Channel: "fixture", ID: "pub2"}); err != nil {
				t.Fatal(err)
			}
			admission.Source.ID = "amendment"
			if receipt := state.Accept("A2", collaboration.Command{Kind: "amend", Target: "A1", Body: strings.Repeat("Restored artifact: fourteen days. ", 4000)}, admission); receipt.ResponseID != "A2" {
				t.Fatal(receipt)
			}
			saveCollaborationState(t, pool, ctx, fixture.owner, state)
			if _, err := database.PrepareCollaboration(ctx, fixture.owner, lease.AgentParticipantID, lease.ID); err != nil {
				t.Fatal(err)
			}
			resolution := []collaboration.Resolution{{QuestionID: "Q1", ResponseIDs: []string{"A2"}, Explanation: "Current Change Proposal restores the unchanged artifact; the delivered amendment now governs retention"}}
			unreadOperation := startClarificationResolutionMutation(t, database, ctx, lease, "unread-renewal", "R2", resolution)
			if err := database.ResolveClarification(ctx, lease, unreadOperation.ID, "R2", resolution); !errors.Is(err, collaboration.ErrInvalid) {
				t.Fatalf("unread response supported renewal: %v", err)
			}
			if err := database.FailMutation(ctx, lease, unreadOperation.ID, errors.New("unread response")); err != nil {
				t.Fatal(err)
			}
			for offset := 0; ; {
				page, err := database.GetCollaborationRecord(ctx, fixture.owner.ID, lease.AgentParticipantID, lease.ID, "human_input", 0, offset)
				if err != nil {
					t.Fatal(err)
				}
				request, _ := json.Marshal(map[string]any{"collection": "human_input", "index": 0, "offset": offset})
				result, _ := json.Marshal(page)
				if _, err = database.RecordReadInvocation(ctx, lease, store.ReadInvocation{ToolName: "get_collaboration_record", Request: request, Result: result, StartedAt: time.Now(), FinishedAt: time.Now()}); err != nil {
					t.Fatal(err)
				}
				if page.NextOffset == nil {
					break
				}
				offset = *page.NextOffset
			}
			appliedOperation := startClarificationResolutionMutation(t, database, ctx, lease, "delivered-renewal", "R2", resolution)
			if err := database.ResolveClarification(ctx, lease, appliedOperation.ID, "R2", resolution); err != nil {
				t.Fatal(err)
			}
			if err := database.CompleteMutation(ctx, lease, appliedOperation.ID, json.RawMessage(`{"round_id":"R2","recorded":true}`)); err != nil {
				t.Fatal(err)
			}
			first, err := database.GetClarificationRound(ctx, fixture.owner.ID, "R1")
			if err != nil {
				t.Fatal(err)
			}
			renewed, err := database.GetClarificationRound(ctx, fixture.owner.ID, "R2")
			if err != nil {
				t.Fatal(err)
			}
			if len(first.Resolutions) != 2 || first.Resolutions[0].ResponseIDs[0] != "A1" || !first.Resolutions[1].Obsolete || len(renewed.Resolutions) != 2 || !renewed.Resolutions[0].Obsolete || renewed.Resolutions[1].Obsolete || renewed.Resolutions[1].ResponseIDs[0] != "A2" || renewed.Resolutions[1].OriginOperationID != appliedOperation.ID {
				t.Fatal("renewal lost append-only history", first, renewed)
			}
			tool := "complete_stage"
			if roleID == role.Reviewer {
				tool = "submit_review"
			}
			assessDeliveredFixtureInputs(t, database, ctx, lease, "assess-renewal", []string{"A1", "A2"})
			if _, err = database.ReserveMutation(ctx, lease, store.MutationSpec{ToolName: tool, OperationID: "renewed-handoff", Request: json.RawMessage(`{"operation_id":"renewed-handoff"}`), ExternalService: "fixture", ExternalResourceID: "resource"}); err != nil {
				t.Fatalf("delivered renewed interpretation failed handoff: %v", err)
			}
		})
	}
}

// endCollaborationTurn ends the live Turn with a recorded prompt failure and
// consumes its technical result.
func endCollaborationTurn(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease) {
	t.Helper()
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "", "FAILURE"); err != nil {
		t.Fatal(err)
	}
	consumeLiveTurn(t, database, ctx, lease, failedLiveTechnicalResult("fixture turn ended"))
}

// saveCollaborationState replaces the owner's durable collaboration state.
func saveCollaborationState(t *testing.T, pool *pgxpool.Pool, ctx context.Context, owner store.Owner, state collaboration.State) {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE work_item_collaboration SET state=$2 WHERE owner_kind=$1 AND owner_id=$3`, owner.Kind, raw, owner.ID); err != nil {
		t.Fatal(err)
	}
}

// seedPendingSteer stores an accepted steering message for participant in
// the owner's collaboration, undelivered, as admission leaves it, and
// returns its receipt.
func seedPendingSteer(t *testing.T, pool *pgxpool.Pool, ctx context.Context, owner store.Owner, participant, source, body string) collaboration.Receipt {
	t.Helper()
	state := storedCollaboration(t, pool, ctx, owner.ID)
	receipt := state.Accept("A"+uuid.NewString(), collaboration.Command{Kind: "steer", Body: body}, collaboration.Admission{Active: true, ParticipantID: participant, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: source}, At: time.Now()})
	if receipt.ResponseID == "" {
		t.Fatalf("steer for %s not accepted: %+v", participant, receipt)
	}
	saveCollaborationState(t, pool, ctx, owner, state)
	return receipt
}

// preparedCollaborationInputs prepares the Turn's collaboration and returns
// the owner's durable inputs.
func preparedCollaborationInputs(t *testing.T, database *store.Store, ctx context.Context, owner store.Owner, participantID, turnID string) []collaboration.Input {
	t.Helper()
	if _, err := database.PrepareCollaboration(ctx, owner, participantID, turnID); err != nil {
		t.Fatalf("PrepareCollaboration() error = %v", err)
	}
	state, err := database.GetCollaboration(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	return state.Inputs
}

// TestWorkItemCollaborationHasOneOwnerPerIssue covers the routing invariant
// of human input: an Issue's collaboration belongs to exactly one owner, so
// FindCollaborationWorkItem resolves it deterministically. Opening
// collaboration for a second owner on the same (repository, Issue) conflicts
// and records nothing, while owners race to open it or open it one after
// another; the first owner's own replay stays a no-op. The Issue number is no
// part of the Issue's channel (identity.IssueChannel), so a claim under
// another number is the same channel and conflicts the same way.
func TestWorkItemCollaborationHasOneOwnerPerIssue(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	issue := fixtureWorkItemIssue(971)
	first := seedAgentSession(t, pool, 971)
	if err := database.OpenWorkItemCollaboration(ctx, first.owner, issue.channel()); err != nil {
		t.Fatalf("OpenWorkItemCollaboration(first owner) error = %v", err)
	}
	second := seedAgentSession(t, pool, 972)
	renumbered := issue
	renumbered.IssueNumber++
	for name, claimed := range map[string]fixtureIssue{"same Issue": issue, "same Issue under another number": renumbered} {
		if err := database.OpenWorkItemCollaboration(ctx, second.owner, claimed.channel()); !errors.Is(err, store.ErrParticipantConfigurationConflict) {
			t.Fatalf("OpenWorkItemCollaboration(second owner, %s) error = %v, want ErrParticipantConfigurationConflict", name, err)
		}
	}
	if err := database.OpenWorkItemCollaboration(ctx, first.owner, issue.channel()); err != nil {
		t.Fatalf("replayed OpenWorkItemCollaboration(first owner) error = %v", err)
	}
	requireOneCollaborationOwner(t, database, pool, ctx, issue, first.owner)

	// Owners racing to open one Issue: exactly one wins, every other one
	// conflicts, on both Store instances.
	contested := fixtureWorkItemIssue(973)
	const racers = 8
	owners := make([]store.Owner, racers)
	for i := range owners {
		owners[i] = seedAgentSession(t, pool, 980+i).owner
	}
	errs := make([]error, racers)
	start := make(chan struct{})
	var wait sync.WaitGroup
	for i := range owners {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			errs[i] = databases[i%len(databases)].OpenWorkItemCollaboration(ctx, owners[i], contested.channel())
		}()
	}
	close(start)
	wait.Wait()
	winner := -1
	for i, err := range errs {
		switch {
		case err == nil && winner < 0:
			winner = i
		case err == nil:
			t.Fatalf("owners %s and %s both opened collaboration on one Issue", owners[winner].ID, owners[i].ID)
		case !errors.Is(err, store.ErrParticipantConfigurationConflict):
			t.Fatalf("racing OpenWorkItemCollaboration(%s) error = %v, want ErrParticipantConfigurationConflict", owners[i].ID, err)
		}
	}
	if winner < 0 {
		t.Fatal("no racing owner opened the Issue's collaboration")
	}
	requireOneCollaborationOwner(t, database, pool, ctx, contested, owners[winner])
}

// requireOneCollaborationOwner requires that exactly one collaboration row
// is bound to the Issue, that it is owner's, and that every lookup of the
// Issue resolves to owner.
func requireOneCollaborationOwner(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, issue fixtureIssue, owner store.Owner) {
	t.Helper()
	channel := issue.channel()
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM work_item_collaboration WHERE channel_provider = $1 AND channel_id = $2`,
		channel.Provider, channel.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("collaboration rows bound to Issue %d = %d, want exactly one owner's", issue.IssueID, rows)
	}
	for range 5 {
		found, err := database.FindCollaborationWorkItem(ctx, channel)
		if err != nil || found != owner.ID {
			t.Fatalf("FindCollaborationWorkItem() = (%q, %v), want the one owner %q", found, err, owner.ID)
		}
	}
}

// TestWorkItemCollaborationOwnerIdentityIsUniqueAcrossKinds covers the owner
// identity rule of collaboration persistence, whose reads are keyed by owner
// identity: an owner identity already used under one kind cannot open
// collaboration, or provision a Participant, under another kind. This passes
// today through the owner lock; it guards the identity that collaboration
// reads rely on.
func TestWorkItemCollaborationOwnerIdentityIsUniqueAcrossKinds(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture := seedAgentSession(t, pool, 975)
	if err := database.OpenWorkItemCollaboration(ctx, fixture.owner, fixtureWorkItemIssue(975).channel()); err != nil {
		t.Fatal(err)
	}
	impostor := store.Owner{Kind: "other", ID: fixture.owner.ID}
	if err := database.OpenWorkItemCollaboration(ctx, impostor, fixtureWorkItemIssue(976).channel()); !errors.Is(err, store.ErrInvalidOwner) {
		t.Fatalf("OpenWorkItemCollaboration(same identity, another kind) error = %v, want ErrInvalidOwner", err)
	}
	if err := database.ProvisionAgentSession(ctx, store.AgentSessionProvision{
		Owner: impostor, ParticipantID: "49000000-0000-4000-8000-000000009751", SessionID: "49000000-0000-4000-8000-000000009752", Runtime: fixtureRuntimeBinding(),
	}); !errors.Is(err, store.ErrInvalidOwner) {
		t.Fatalf("ProvisionAgentSession(same identity, another kind) error = %v, want ErrInvalidOwner", err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM work_item_collaboration WHERE owner_id = $1`, fixture.owner.ID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("collaboration rows of owner identity %q = %d (%v), want one", fixture.owner.ID, rows, err)
	}
}

// storedCollaboration reads the owner's durable collaboration state. Since
// decision 0076 D4 the Store fences no review tool; the coordinator's human
// input rule reads these stored fields.
func storedCollaboration(t *testing.T, pool *pgxpool.Pool, ctx context.Context, owner string) collaboration.State {
	t.Helper()
	var raw []byte
	if err := pool.QueryRow(ctx, `SELECT state FROM work_item_collaboration WHERE owner_id=$1`, owner).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var state collaboration.State
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

// storedInput is the stored input whose identity or short reference is id.
func storedInput(t *testing.T, state collaboration.State, id string) collaboration.Input {
	t.Helper()
	for _, input := range state.Inputs {
		if input.ID == id || input.Reference == id {
			return input
		}
	}
	t.Fatalf("inputs = %+v, want input %s stored", state.Inputs, id)
	return collaboration.Input{}
}

// wantUndelivered checks that each input is stored for the Participant and
// not yet delivered to any Turn.
func wantUndelivered(t *testing.T, state collaboration.State, participant, what string, ids ...string) {
	t.Helper()
	if len(ids) == 0 {
		t.Fatalf("%s: no input to check", what)
	}
	for _, id := range ids {
		if input := storedInput(t, state, id); input.ParticipantID != participant || input.DeliveredTo != "" || input.DeliveryPending {
			t.Fatalf("%s: input %s = %+v, want it stored for %s and undelivered", what, id, input, participant)
		}
	}
}

// wantDelivery checks that each input is stored for the Participant,
// delivered to turn, and with its delivery pending or complete.
func wantDelivery(t *testing.T, state collaboration.State, participant, turn string, pending bool, what string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if input := storedInput(t, state, id); input.ParticipantID != participant || input.DeliveredTo != turn || input.DeliveryPending != pending {
			t.Fatalf("%s: input %s = %+v, want it stored for %s, delivered to %s, delivery pending %t", what, id, input, participant, turn, pending)
		}
	}
}
