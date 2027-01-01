package coordinator

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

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
	usage := agentevent.ModelUsage{StartedAt: new(time.UnixMilli(1798175865005).UTC()), DurationMS: new(int64(1250)), Call: "call-1", Model: "deployment-secret/turn-secret", InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4, CostUSD: "0.5"}
	if err := description.RecordUsage(t.Context(), usage); err != nil {
		t.Fatal(err)
	}
	want := []repository.ModelCall{{
		StartedAt: usage.StartedAt, DurationMS: usage.DurationMS, WorkItem: "work-item-1", Stage: "develop", Turn: "turn-1", Call: "call-1", Model: redacted + "/" + redacted,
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

// listedItems lists items, the newest first as the port does, and the usage of
// each.
type listedItems struct {
	repository.WorkItems
	repository.ModelCalls
	items []repository.ListedWorkItem
	used  []repository.ModelUsage
}

func (listed listedItems) List(context.Context, repository.ListFilter) ([]repository.ListedWorkItem, error) {
	return listed.items, nil
}

func (listed listedItems) Sum(context.Context, []int64) ([]repository.ModelUsage, error) {
	return listed.used, nil
}

func TestUsageOrdersTheRepositoriesByNameAndTheWorkItemsFromTheNewest(t *testing.T) {
	in := func(name string) repository.CodeRepository {
		return repository.CodeRepository{Owner: "acme", Name: name}
	}
	listed := listedItems{
		items: []repository.ListedWorkItem{
			{Number: 5, Repository: in("widgets")}, {Number: 4, Repository: in("gadgets")}, {Number: 3, Repository: in("widgets")},
			{Number: 2, Repository: in("unused")}, {Number: 1, Repository: in("gadgets")},
		},
		used: []repository.ModelUsage{{WorkItem: 1, Model: "p/a"}, {WorkItem: 3, Model: "p/a"}, {WorkItem: 4, Model: "p/a"}, {WorkItem: 5, Model: "p/a"}},
	}
	coordinator := &Coordinator{config: Config{Repositories: repository.Repositories{WorkItems: listed, ModelCalls: listed}}}
	usage, err := coordinator.Usage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, used := range usage {
		order = append(order, used.Repository)
		for _, item := range used.WorkItems {
			order = append(order, item.Reference)
		}
	}
	if want := []string{"acme/gadgets", "W-4", "W-1", "acme/widgets", "W-5", "W-3"}; !reflect.DeepEqual(order, want) {
		t.Errorf("Usage() is ordered as %v, want %v", order, want)
	}
}
