package ui

import (
	"net/http"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The types below are the schemas of api/openapi.yaml.

type tokens struct {
	InputTokens      uint64 `json:"input_tokens"`
	OutputTokens     uint64 `json:"output_tokens"`
	CacheReadTokens  uint64 `json:"cache_read_tokens"`
	CacheWriteTokens uint64 `json:"cache_write_tokens"`
	Cost             string `json:"cost,omitempty"`
}

type usage struct {
	tokens
	Models []modelUsage `json:"models"`
}

type modelUsage struct {
	Model string `json:"model"`
	tokens
}

type stageUsage struct {
	Stage string `json:"stage"`
	Usage usage  `json:"usage"`
}

type usageByRepository struct {
	Repositories []repositoryUsage `json:"repositories"`
}

type repositoryUsage struct {
	Repository string          `json:"repository"`
	Usage      usage           `json:"usage"`
	WorkItems  []workItemUsage `json:"work_items"`
}

type workItemUsage struct {
	Reference string `json:"reference"`
	Title     string `json:"title"`
	Usage     usage  `json:"usage"`
}

// usage answers getUsage.
func (handler handler) usage(response http.ResponseWriter, request *http.Request) {
	repositories, err := handler.coordinator.Usage(request.Context())
	if err != nil {
		handler.logger.ErrorContext(request.Context(), "read the usage for the UI", "error", err)
		refuse(response, http.StatusInternalServerError, "Omnigrex could not read the usage. Try again.")
		return
	}
	shown := usageByRepository{Repositories: make([]repositoryUsage, 0, len(repositories))}
	for _, used := range repositories {
		row := repositoryUsage{Repository: used.Repository, Usage: usageOf(used.Usage)}
		for _, item := range used.WorkItems {
			row.WorkItems = append(row.WorkItems, workItemUsage{Reference: item.Reference, Title: item.Title, Usage: usageOf(item.Usage)})
		}
		shown.Repositories = append(shown.Repositories, row)
	}
	answer(response, http.StatusOK, shown)
}

func usageOf(used coordinator.Usage) usage {
	shown := usage{tokens: tokensOf(used.Usage)}
	for _, model := range used.Models {
		shown.Models = append(shown.Models, modelUsage{Model: model.Model, tokens: tokensOf(model.Usage)})
	}
	return shown
}

func tokensOf(used repository.Usage) tokens {
	return tokens{
		InputTokens: used.InputTokens, OutputTokens: used.OutputTokens, CacheReadTokens: used.CacheReadTokens,
		CacheWriteTokens: used.CacheWriteTokens, Cost: used.CostUSD,
	}
}
