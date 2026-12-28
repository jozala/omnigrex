package ui

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator"
)

// The types below are the schemas of api/openapi.yaml.

type person struct {
	User        string    `json:"user"`
	Name        string    `json:"name"`
	Email       string    `json:"email,omitempty"`
	FirstSeenAt time.Time `json:"first_seen_at"`
}

type workItemList struct {
	WorkItems []workItem `json:"work_items"`
}

type workItem struct {
	Reference      string                    `json:"reference"`
	Title          string                    `json:"title"`
	Repository     string                    `json:"repository"`
	Workflow       string                    `json:"workflow,omitempty"`
	State          coordinator.WorkItemState `json:"state"`
	ActiveStage    string                    `json:"active_stage,omitempty"`
	StageWaits     *stageWaits               `json:"stage_waits,omitempty"`
	ChangeProposal *changeProposal           `json:"change_proposal,omitempty"`
	CIOutcome      string                    `json:"ci_outcome,omitempty"`
	Merged         bool                      `json:"merged,omitempty"`
	StartedAt      time.Time                 `json:"started_at,omitzero"`
	Usage          *usage                    `json:"usage,omitempty"`
}

type stageWaits struct {
	For   coordinator.StageWaitsFor `json:"for"`
	Since time.Time                 `json:"since,omitzero"`
}

type changeProposal struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func (handler handler) me(response http.ResponseWriter, request *http.Request) {
	user := personOf(request)
	answer(response, http.StatusOK, person{User: user.ID, Name: user.Name, Email: user.Email, FirstSeenAt: user.FirstSeen.UTC()})
}

func (handler handler) workItems(response http.ResponseWriter, request *http.Request) {
	query, err := url.ParseQuery(request.URL.RawQuery)
	filter := coordinator.OverviewFilter{State: coordinator.WorkItemState(query.Get("state")), Repository: query.Get("repository"), Workflow: query.Get("workflow")}
	if err != nil || !storable(filter.Repository) || !storable(filter.Workflow) {
		refuse(response, http.StatusBadRequest, "The filters are not readable text.")
		return
	}
	items, err := handler.coordinator.Overview(request.Context(), filter)
	switch {
	case errors.Is(err, coordinator.ErrUnknownState):
		refuse(response, http.StatusBadRequest, "No Work Item can have the state of the filter.")
		return
	case err != nil:
		handler.logFailed(request, "list the Work Items for the UI", err)
		refuse(response, http.StatusInternalServerError, "Omnigrex could not read the Work Items. Try again.")
		return
	}
	list := workItemList{WorkItems: make([]workItem, 0, len(items))}
	for _, item := range items {
		list.WorkItems = append(list.WorkItems, workItemOf(item))
	}
	answer(response, http.StatusOK, list)
}

func workItemOf(item coordinator.OverviewItem) workItem {
	row := workItem{
		Reference: item.Reference, Title: item.Title, Repository: item.Repository, Workflow: item.Workflow, State: item.State,
		ActiveStage: item.ActiveStage, CIOutcome: item.CIOutcome, Merged: item.Merged,
	}
	if !item.Started.IsZero() {
		row.StartedAt = item.Started.UTC()
	}
	if waits := item.StageWaits; waits != nil {
		row.StageWaits = &stageWaits{For: waits.For}
		if !waits.Since.IsZero() {
			row.StageWaits.Since = waits.Since.UTC()
		}
	}
	if item.Usage != nil {
		used := usageOf(*item.Usage)
		row.Usage = &used
	}
	if item.ChangeProposal != "" {
		row.ChangeProposal = &changeProposal{Name: item.ChangeProposal, URL: item.ChangeProposalURL}
	}
	return row
}

// storable tells whether text is one that PostgreSQL can compare with a stored
// text.
func storable(text string) bool { return utf8.ValidString(text) && !strings.ContainsRune(text, 0) }

// refuse answers with the Error schema of the contract.
func refuse(response http.ResponseWriter, status int, reason string) {
	answer(response, status, struct {
		Error string `json:"error"`
	}{reason})
}

// answer writes value as JSON. Writing fails only when the client is gone.
func answer(response http.ResponseWriter, status int, value any) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(value)
}
