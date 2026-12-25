package coordinator

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// recordedCalls keeps the calls that it is given.
type recordedCalls struct {
	repository.ModelCalls
	calls []repository.ModelCall
}

func (recorded *recordedCalls) Record(_ context.Context, call repository.ModelCall) error {
	recorded.calls = append(recorded.calls, call)
	return nil
}

// The agent runtime names the model, and nothing else of what is stored, so a
// secret of the deployment or of the Turn cannot reach the UI in that name.
func TestAModelCallBelongsToTheClaimedTurnAndHoldsNoSecret(t *testing.T) {
	recorded := &recordedCalls{}
	config := Config{
		Repositories: repository.Repositories{ModelCalls: recorded},
		Redact:       func(text string) string { return strings.ReplaceAll(text, "deployment-secret", redacted) },
	}
	turn := &application{
		coordinator: &Coordinator{config: config}, claimed: ClaimedTurn{Key: execution.Key{AgentTurnID: "turn-1"}},
		turn: Turn{WorkItem: "work-item-1", Stage: "develop"},
	}
	turn.secrets.keep("turn-secret")
	description, err := turn.Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	usage := agentevent.ModelUsage{Call: "call-1", Model: "deployment-secret/turn-secret", InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4, CostUSD: "0.5"}
	if err := description.RecordUsage(t.Context(), usage); err != nil {
		t.Fatal(err)
	}
	want := []repository.ModelCall{{
		WorkItem: "work-item-1", Stage: "develop", Turn: "turn-1", Call: "call-1", Model: redacted + "/" + redacted,
		Usage: repository.Usage{InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4, CostUSD: "0.5"},
	}}
	if !reflect.DeepEqual(recorded.calls, want) {
		t.Errorf("recorded = %+v, want %+v", recorded.calls, want)
	}
}

func TestStageUsageFollowsTheFirstStartOfEachStage(t *testing.T) {
	item := repository.WorkItem{Attempts: []repository.Attempt{
		{Activations: []repository.Activation{{Stage: "review"}, {Stage: "ci"}, {Stage: "develop"}, {Stage: "review"}}},
		{Activations: []repository.Activation{{Stage: "develop"}, {Stage: "audit"}}},
	}}
	var stages []string
	for _, stage := range stageUsage(item, []repository.ModelUsage{{Stage: "audit"}, {Stage: "develop"}, {Stage: "review"}}) {
		stages = append(stages, stage.Stage)
	}
	if want := []string{"review", "develop", "audit"}; !reflect.DeepEqual(stages, want) {
		t.Errorf("the Stages with usage are %v, want %v", stages, want)
	}
}
