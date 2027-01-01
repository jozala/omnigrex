package coordinator

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

// Usage is a sum of model calls (UI-Q34), with its parts by model.
type Usage struct {
	repository.Usage
	Models []ModelUsage
}

// ModelUsage is what the calls of one model used.
type ModelUsage struct {
	Model string
	repository.Usage
}

// StageUsage is what the Turns of a Stage used, in all Attempts together.
type StageUsage struct {
	Stage string
	Usage Usage
}

// RepositoryUsage is what the Work Items of a repository, named as owner/name,
// used, with those of them that used something, the newest first.
type RepositoryUsage struct {
	Repository string
	Usage      Usage
	WorkItems  []WorkItemUsage
}

// WorkItemUsage is what one Work Item used.
type WorkItemUsage struct {
	Reference, Title string
	Usage            Usage
}

// Usage returns what the agents used so far, by the names of the repositories.
// A repository or a Work Item that used nothing is not in it.
func (coordinator *Coordinator) Usage(ctx context.Context) ([]RepositoryUsage, error) {
	listed, err := coordinator.config.Repositories.WorkItems.List(ctx, repository.ListFilter{})
	if err != nil {
		return nil, fmt.Errorf("read the usage: %w", err)
	}
	used, err := coordinator.usedBy(ctx, listed)
	if err != nil {
		return nil, err
	}
	calls, items := map[string][]repository.ModelUsage{}, map[string][]WorkItemUsage{}
	for _, item := range listed {
		usage := sumOf(used[item.Number])
		if usage == nil {
			continue
		}
		name := item.Repository.Owner + "/" + item.Repository.Name
		calls[name] = append(calls[name], used[item.Number]...)
		items[name] = append(items[name], WorkItemUsage{Reference: repository.WorkItemName(item.Number), Title: coordinator.redact(item.Title), Usage: *usage})
	}
	repositories := make([]RepositoryUsage, 0, len(items))
	for name := range items {
		repositories = append(repositories, RepositoryUsage{Repository: name, Usage: *sumOf(calls[name]), WorkItems: items[name]})
	}
	slices.SortFunc(repositories, func(left, right RepositoryUsage) int { return cmp.Compare(left.Repository, right.Repository) })
	return repositories, nil
}

// usedBy returns what each of items used by Stage and model, by its number.
func (coordinator *Coordinator) usedBy(ctx context.Context, items []repository.ListedWorkItem) (map[int64][]repository.ModelUsage, error) {
	numbers := make([]int64, 0, len(items))
	for _, item := range items {
		numbers = append(numbers, item.Number)
	}
	sums, err := coordinator.config.Repositories.ModelCalls.Sum(ctx, numbers)
	if err != nil {
		return nil, fmt.Errorf("read the usage: %w", err)
	}
	used := map[int64][]repository.ModelUsage{}
	for _, sum := range sums {
		used[sum.WorkItem] = append(used[sum.WorkItem], sum)
	}
	return used, nil
}

// sumOf adds up parts, or returns nil when there are none, which is no usage of
// zero.
func sumOf(parts []repository.ModelUsage) *Usage {
	if len(parts) == 0 {
		return nil
	}
	sum := &Usage{}
	for _, part := range parts {
		sum.Usage = sum.Usage.Plus(part.Usage)
		index, found := slices.BinarySearchFunc(sum.Models, part.Model, func(model ModelUsage, name string) int { return cmp.Compare(model.Model, name) })
		if !found {
			sum.Models = slices.Insert(sum.Models, index, ModelUsage{Model: part.Model})
		}
		sum.Models[index].Usage = sum.Models[index].Usage.Plus(part.Usage)
	}
	return sum
}

// stageUsage sums parts, which are those of item, by Stage, in the order in which
// the Stages of item first came.
func stageUsage(item repository.WorkItem, parts []repository.ModelUsage) []StageUsage {
	byStage := map[string][]repository.ModelUsage{}
	for _, part := range parts {
		byStage[part.Stage] = append(byStage[part.Stage], part)
	}
	var stages []StageUsage
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if usage := sumOf(byStage[activation.Stage]); usage != nil {
				stages = append(stages, StageUsage{Stage: activation.Stage, Usage: *usage})
				delete(byStage, activation.Stage)
			}
		}
	}
	return stages
}

// recordUsage keeps a finished model call of the Turn. The agent runtime names
// the model, so that name loses the secrets that the agent holds.
func (application *application) recordUsage(ctx context.Context, usage agentevent.ModelUsage) error {
	return application.coordinator.config.Repositories.ModelCalls.Record(ctx, repository.ModelCall{
		WorkItem: application.turn.WorkItem, Stage: application.turn.Stage, Turn: application.claimed.Key.AgentTurnID, Call: usage.Call,
		Model:     application.coordinator.redact(usage.Model, application.secrets.all()...),
		StartedAt: usage.StartedAt, DurationMS: usage.DurationMS,
		Usage: repository.Usage{
			InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CacheReadTokens: usage.CacheReadTokens,
			CacheWriteTokens: usage.CacheWriteTokens, CostUSD: usage.CostUSD,
		},
	})
}
