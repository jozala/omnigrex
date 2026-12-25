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
	names, err := handler.coordinator.InstalledRepositories(request.Context())
	if err != nil {
		handler.refuseFailed(response, request, "read the repositories", err)
		return
	}
	answer(response, http.StatusOK, repositoryList{Repositories: namesOf(names), MirrorKind: handler.coordinator.MirrorKind()})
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

// submissionOf reads the submission that request makes and its JSON body into
// body, as handler.write does for a Work Item that there is already, or refuses
// the request and reports false.
func submissionOf(response http.ResponseWriter, request *http.Request, body any) (coordinator.Submission, bool) {
	key := request.Header.Get("Idempotency-Key")
	if key == "" || len(key) > coordinator.MaxSubmissionKey || !storable(key) {
		refuse(response, http.StatusBadRequest, fmt.Sprintf("A write needs an Idempotency-Key of at most %d bytes.", coordinator.MaxSubmissionKey))
		return coordinator.Submission{}, false
	}
	if !readBody(response, request, body) {
		refuse(response, http.StatusBadRequest, "The request is not the JSON that the API describes, or it is too large.")
		return coordinator.Submission{}, false
	}
	user := personOf(request)
	return coordinator.Submission{By: repository.Person{Kind: repository.PersonOmnigrexUser, Name: user.Name, ExternalID: user.ID}, Key: key}, true
}

// decided shows what the core decided.
func (handler handler) decided(result coordinator.ActionResult) actionResult {
	decided := actionResult{Accepted: result.Accepted, Reason: handler.coordinator.Redacted(result.Reason), Repeated: string(result.Repeated)}
	if result.By.Name != "" {
		decided.By = &author{Kind: authorKinds[result.By.Kind], Name: result.By.Name}
	}
	return decided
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
	var texts struct {
		Title       *string `json:"title"`
		Description *string `json:"description"`
	}
	handler.write(response, request, &texts, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		if texts.Title == nil || texts.Description == nil {
			return coordinator.ActionResult{}, fmt.Errorf("an edit has a title and a description: %w", repository.ErrInvalid)
		}
		return handler.coordinator.ReplaceTexts(request.Context(), workItem, *texts.Title, *texts.Description, submission)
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
	var start struct {
		Workflow string `json:"workflow"`
	}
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
	var existing struct {
		Number int64 `json:"number"`
	}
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
