package legacytarget

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The outcomes a scripted Turn finishes with, as package baseline names them.
const (
	outcomePublished        = "published"
	outcomeApproved         = "approved"
	outcomeChangesRequested = "changes_requested"
	outcomeNeedsInput       = "needs_input"
	outcomeBlocked          = "blocked"
)

// questionID is the id of the one question a needs_input outcome asks.
const questionID = "question-1"

// bindIntent is the legacy intent binding. Comment binds to
// comment_on_issue, OpenChangeProposal to publish_changes and open_pr,
// PublishChanges to publish_changes, and AssessInput to assess_human_input
// for every human input the Turn's prompt delivers and resolve_clarification
// of every question of their rounds. Finish binds the outcome to the legacy
// terminal tool: published to request_review, approved and
// changes_requested to submit_review APPROVE and REQUEST_CHANGES with the
// summary as the review body, needs_input to request_clarification with the
// summary as its one question, and blocked to report_blocked. Each call
// gets a fresh operation id, so equal intents of different Turns are
// different operations.
func (target *target) bindIntent(turn scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
	switch intent.Kind {
	case scriptedagent.KindComment:
		return target.calls(call(mcp.ToolCommentOnIssue, "body", intent.Body)), nil
	case scriptedagent.KindOpenChangeProposal:
		return target.calls(call(mcp.ToolPublishChanges, "message", intent.Title), call(mcp.ToolOpenPR, "title", intent.Title, "body", intent.Body)), nil
	case scriptedagent.KindPublishChanges:
		return target.calls(call(mcp.ToolPublishChanges, "message", intent.Body)), nil
	case scriptedagent.KindAssessInput:
		return target.assessInput(turn, intent.Body)
	case scriptedagent.KindFinish:
		return target.finish(intent)
	default:
		return nil, fmt.Errorf("legacytarget: the legacy coordinator does not bind intent %q", intent.Kind)
	}
}

func (target *target) finish(intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
	switch intent.Outcome {
	case outcomePublished:
		return target.calls(call(mcp.ToolRequestReview, "summary", intent.Summary)), nil
	case outcomeApproved:
		return target.calls(call(mcp.ToolSubmitReview, "event", "APPROVE", "body", intent.Summary)), nil
	case outcomeChangesRequested:
		return target.calls(call(mcp.ToolSubmitReview, "event", "REQUEST_CHANGES", "body", intent.Summary)), nil
	case outcomeNeedsInput:
		question := map[string]any{"id": questionID, "body": intent.Summary}
		return target.calls(scriptedagent.ToolCall{Name: mcp.ToolRequestClarification, Arguments: map[string]any{"questions": []any{question}}}), nil
	case outcomeBlocked:
		return target.calls(call(mcp.ToolReportBlocked, "reason", intent.Summary)), nil
	default:
		return nil, fmt.Errorf("legacytarget: the legacy coordinator does not bind outcome %q", intent.Outcome)
	}
}

// assessInput assesses every human input the prompt delivers with
// explanation and resolves every question of their rounds with them.
func (target *target) assessInput(turn scriptedagent.Turn, explanation string) ([]scriptedagent.ToolCall, error) {
	var prompt struct {
		HumanInput    []humanInput `json:"human_input"`
		Clarification []struct {
			ID        string `json:"id"`
			Questions []struct {
				ID string `json:"id"`
			} `json:"questions"`
		} `json:"clarification_history"`
	}
	if err := json.Unmarshal([]byte(turn.Prompt), &prompt); err != nil {
		return nil, fmt.Errorf("legacytarget: read the delivered human input of the prompt: %w", err)
	}
	if len(prompt.HumanInput) == 0 {
		return nil, errors.New("legacytarget: the prompt delivers no human input to assess")
	}
	assessments := make([]any, 0, len(prompt.HumanInput))
	responses := map[string][]any{}
	var rounds []string
	for _, input := range prompt.HumanInput {
		assessments = append(assessments, map[string]any{
			"input_id": input.ID, "evidence_ids": []any{input.ID}, "disposition": "changed", "explanation": explanation,
		})
		if input.RoundID == "" {
			continue
		}
		if !slices.Contains(rounds, input.RoundID) {
			rounds = append(rounds, input.RoundID)
		}
		responses[input.RoundID] = append(responses[input.RoundID], input.ID)
	}
	calls := []scriptedagent.ToolCall{{Name: mcp.ToolAssessHumanInput, Arguments: map[string]any{"assessments": assessments}}}
	for _, round := range rounds {
		var resolutions []any
		for _, asked := range prompt.Clarification {
			if asked.ID != round {
				continue
			}
			for _, question := range asked.Questions {
				resolutions = append(resolutions, map[string]any{"question_id": question.ID, "response_ids": responses[round], "explanation": explanation})
			}
		}
		if len(resolutions) == 0 {
			return nil, fmt.Errorf("legacytarget: the prompt delivers no question of clarification round %s", round)
		}
		calls = append(calls, scriptedagent.ToolCall{Name: mcp.ToolResolveClarification, Arguments: map[string]any{"round_id": round, "resolutions": resolutions}})
	}
	return target.calls(calls...), nil
}

// calls gives each call a fresh operation id.
func (target *target) calls(calls ...scriptedagent.ToolCall) []scriptedagent.ToolCall {
	target.mutex.Lock()
	defer target.mutex.Unlock()
	for _, bound := range calls {
		target.operations++
		bound.Arguments["operation_id"] = fmt.Sprintf("scenario-operation-%d", target.operations)
	}
	return calls
}

// call is one tool call with the given argument names and values.
func call(tool string, arguments ...string) scriptedagent.ToolCall {
	bound := scriptedagent.ToolCall{Name: tool, Arguments: map[string]any{}}
	for index := 0; index+1 < len(arguments); index += 2 {
		bound.Arguments[arguments[index]] = arguments[index+1]
	}
	return bound
}

// humanInput is one human input record a Turn's configuration and prompt
// deliver.
type humanInput struct {
	ID      string `json:"id"`
	RoundID string `json:"round_id"`
	Source  struct {
		ID string `json:"id"`
	} `json:"source"`
}

// answerInputs are the input references of the human answers that the Turn
// configuration delivers, by the GitHub comment id of their source.
func answerInputs(configuration json.RawMessage) ([]scenario.Input, error) {
	if len(configuration) == 0 {
		return nil, nil
	}
	var delivered struct {
		HumanInput []humanInput `json:"human_input"`
	}
	if err := json.Unmarshal(configuration, &delivered); err != nil {
		return nil, fmt.Errorf("legacytarget: read the delivered human input: %w", err)
	}
	inputs := make([]scenario.Input, 0, len(delivered.HumanInput))
	for _, input := range delivered.HumanInput {
		id, err := strconv.ParseInt(input.Source.ID, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("legacytarget: human input %s has no GitHub comment source: %q", input.ID, input.Source.ID)
		}
		inputs = append(inputs, scenario.AnswerInput(id))
	}
	return inputs, nil
}
