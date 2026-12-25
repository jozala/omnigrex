package ui

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The operations that start work (M9 slice U5). The types are the schemas of
// api/openapi.yaml.

type repositoryList struct {
	Repositories []named `json:"repositories"`
	Unknown      bool    `json:"unknown,omitempty"`
	MirrorKind   string  `json:"mirror_kind,omitempty"`
}

type named struct {
	Name string `json:"name"`
}

type workflowList struct {
	Workflows  []named `json:"workflows"`
	Unreadable string  `json:"unreadable,omitempty"`
}

type workflowStartList struct {
	Workflows  []workflowStart `json:"workflows"`
	Unreadable string          `json:"unreadable,omitempty"`
}

type workflowStart struct {
	Name       string `json:"name"`
	Admissible bool   `json:"admissible"`
	Reason     string `json:"reason,omitempty"`
	Key        string `json:"key"`
}

type newWorkItem struct {
	Repository  string `json:"repository"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Workflow    string `json:"workflow"`
	Mirror      bool   `json:"mirror"`
}

func (newWorkItem) lacks(sent []byte) string { return absent(sent, "repository", "title") }

type textEdit struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
}

func (edit textEdit) lacks([]byte) string {
	if edit.Title == nil && edit.Description == nil {
		return "title and no description"
	}
	return ""
}

type workflowToStart struct {
	Workflow string `json:"workflow"`
}

func (workflowToStart) lacks(sent []byte) string { return absent(sent, "workflow") }

type existingMirror struct {
	Number int64 `json:"number"`
}

func (existingMirror) lacks(sent []byte) string { return absent(sent, "number") }

type creationResult struct {
	actionResult
	Reference string        `json:"reference,omitempty"`
	Start     *actionResult `json:"start,omitempty"`
	Mirror    *actionResult `json:"mirror,omitempty"`
}

type mirror struct {
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	URL     string `json:"url,omitempty"`
	Pending bool   `json:"pending,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Key     string `json:"key,omitempty"`
}

type mirrorFailure struct {
	Part     coordinator.MirrorPart `json:"part"`
	Reason   string                 `json:"reason"`
	Advice   string                 `json:"advice"`
	FailedAt time.Time              `json:"failed_at"`
}

func namesOf(names []string) []named {
	list := make([]named, 0, len(names))
	for _, name := range names {
		list = append(list, named{name})
	}
	return list
}

// repositories answers listRepositories.
func (handler handler) repositories(response http.ResponseWriter, request *http.Request) {
	names, known, err := handler.coordinator.InstalledRepositories(request.Context())
	if err != nil {
		handler.refuseFailed(response, request, "read the repositories", err)
		return
	}
	answer(response, http.StatusOK, repositoryList{Repositories: namesOf(names), Unknown: !known, MirrorKind: handler.coordinator.MirrorKind()})
}

// workflows answers listWorkflows.
func (handler handler) workflows(response http.ResponseWriter, request *http.Request) {
	query, err := url.ParseQuery(request.URL.RawQuery)
	in := query.Get("repository")
	if err != nil || in == "" || !storable(in) {
		refuse(response, http.StatusBadRequest, "The request names no repository.")
		return
	}
	offered, err := handler.coordinator.Workflows(request.Context(), in)
	switch {
	case errors.Is(err, coordinator.ErrNoRepository):
		refuse(response, http.StatusNotFound, fmt.Sprintf("Omnigrex is not installed on the repository %s.", in))
	case err != nil:
		handler.refuseFailed(response, request, "read the Workflows", err)
	default:
		answer(response, http.StatusOK, workflowList{Workflows: namesOf(offered.Names), Unreadable: offered.Unreadable})
	}
}

// createWorkItem answers createWorkItem.
func (handler handler) createWorkItem(response http.ResponseWriter, request *http.Request) {
	var wanted newWorkItem
	submission, valid := submissionOf(response, request, &wanted)
	if !valid {
		return
	}
	if wanted.Repository == "" {
		refuse(response, http.StatusBadRequest, "The request names no repository.")
		return
	}
	created, err := handler.coordinator.CreateWorkItem(request.Context(), coordinator.NewWorkItem(wanted), submission)
	if err != nil {
		handler.refuseWrite(response, request, err)
		return
	}
	result := creationResult{actionResult: handler.decided(created.ActionResult), Reference: created.Reference}
	for shown, became := range map[**actionResult]*coordinator.ActionResult{&result.Start: created.Start, &result.Mirror: created.Mirror} {
		if became != nil {
			decided := handler.decided(*became)
			*shown = &decided
		}
	}
	answer(response, http.StatusOK, result)
}

// editTexts answers editTexts.
func (handler handler) editTexts(response http.ResponseWriter, request *http.Request) {
	var texts textEdit
	handler.write(response, request, &texts, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		return handler.coordinator.ReplaceTexts(request.Context(), workItem, texts.Title, texts.Description, submission)
	})
}

// workflowStarts answers listWorkflowStarts.
func (handler handler) workflowStarts(response http.ResponseWriter, request *http.Request) {
	const read = "read the Workflows"
	workItem, err := handler.coordinator.WorkItemID(request.Context(), request.PathValue("reference"))
	if err != nil {
		handler.refuseFailed(response, request, read, err)
		return
	}
	offered, err := handler.coordinator.WorkflowStarts(request.Context(), workItem)
	if err != nil {
		handler.refuseFailed(response, request, read, err)
		return
	}
	list := workflowStartList{Workflows: make([]workflowStart, 0, len(offered.Starts)), Unreadable: offered.Unreadable}
	for _, start := range offered.Starts {
		list.Workflows = append(list.Workflows, workflowStart{Name: start.Workflow, Admissible: start.Admissible, Reason: handler.coordinator.Redacted(start.Reason), Key: start.Key})
	}
	answer(response, http.StatusOK, list)
}

// startWorkflow answers startWorkflow.
func (handler handler) startWorkflow(response http.ResponseWriter, request *http.Request) {
	var start workflowToStart
	handler.write(response, request, &start, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		return handler.coordinator.StartWorkflow(request.Context(), workItem, start.Workflow, submission)
	})
}

// createMirror answers createMirror.
func (handler handler) createMirror(response http.ResponseWriter, request *http.Request) {
	handler.write(response, request, nil, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		return handler.coordinator.CreateIssue(request.Context(), workItem, submission)
	})
}

// linkMirror answers linkMirror.
func (handler handler) linkMirror(response http.ResponseWriter, request *http.Request) {
	var existing existingMirror
	handler.write(response, request, &existing, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		if existing.Number <= 0 {
			return coordinator.ActionResult{}, fmt.Errorf("a number is positive: %w", repository.ErrInvalid)
		}
		return handler.coordinator.LinkIssue(request.Context(), workItem, existing.Number, submission)
	})
}

// mirroringOf adds what page tells of its mirroring to shown.
func mirroringOf(page coordinator.WorkItemPage, shown *workItemPage) {
	if page.Mirror != nil {
		mirror := mirror(*page.Mirror)
		shown.Mirror = &mirror
	}
	for _, failure := range page.MirrorFailures {
		failure.FailedAt = failure.FailedAt.UTC()
		shown.MirrorFailures = append(shown.MirrorFailures, mirrorFailure(failure))
	}
}
