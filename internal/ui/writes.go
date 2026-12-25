package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// What every write of the API has in common: its key, its body, and its answer.

// maxBody bounds the body of a write, in bytes, as the contract says.
const maxBody = 256 << 10

// actionResult is the schema of what Omnigrex decided.
type actionResult struct {
	Accepted bool    `json:"accepted"`
	Reason   string  `json:"reason,omitempty"`
	By       *author `json:"by,omitempty"`
	Repeated string  `json:"repeated,omitempty"`
}

// write runs act for the person of request, with the ID of the Work Item that its
// path names and the submission that its Idempotency-Key makes, after reading its
// JSON body into body, or nil for a write that has none. It answers with what act
// decided. What is no valid input of the contract runs nothing.
func (handler handler) write(response http.ResponseWriter, request *http.Request, body any, act func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error)) {
	key := request.Header.Get("Idempotency-Key")
	if strings.TrimSpace(key) == "" || len(key) > coordinator.MaxSubmissionKey || !storable(key) {
		refuse(response, http.StatusBadRequest, fmt.Sprintf("A write needs an Idempotency-Key of at most %d bytes.", coordinator.MaxSubmissionKey))
		return
	}
	if body != nil && !readBody(response, request, body) {
		refuse(response, http.StatusBadRequest, "The request is not the JSON that the API describes, or it is too large.")
		return
	}
	workItem, err := handler.coordinator.WorkItemID(request.Context(), request.PathValue("reference"))
	if err != nil {
		handler.refuseWrite(response, request, err)
		return
	}
	user := personOf(request)
	result, err := act(workItem, coordinator.Submission{By: repository.Person{Kind: repository.PersonOmnigrexUser, Name: user.Name, ExternalID: user.ID}, Key: key})
	if err != nil {
		handler.refuseWrite(response, request, err)
		return
	}
	decided := actionResult{Accepted: result.Accepted, Reason: handler.coordinator.Redacted(result.Reason), Repeated: string(result.Repeated)}
	if result.By.Name != "" {
		decided.By = &author{Kind: authorKinds[result.By.Kind], Name: result.By.Name}
	}
	answer(response, http.StatusOK, decided)
}

// readBody reads the JSON of request into body and reports whether it is one value
// with nothing that body does not have.
func readBody(response http.ResponseWriter, request *http.Request, body any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxBody))
	decoder.DisallowUnknownFields()
	if decoder.Decode(body) != nil {
		return false
	}
	_, err := decoder.Token()
	return errors.Is(err, io.EOF)
}

// refuseWrite refuses a write that failed with err and changed nothing.
func (handler handler) refuseWrite(response http.ResponseWriter, request *http.Request, err error) {
	if errors.Is(err, repository.ErrInvalid) {
		refuse(response, http.StatusBadRequest, "The request is no valid input.")
		return
	}
	handler.refuseFailed(response, request, "do this", err)
}

// refuseFailed refuses a request that could not do what, since its Work Item does
// not exist, the Code Host cannot be reached now, or Omnigrex failed.
func (handler handler) refuseFailed(response http.ResponseWriter, request *http.Request, what string, err error) {
	switch {
	case errors.Is(err, coordinator.ErrNoWorkItem):
		refuse(response, http.StatusNotFound, fmt.Sprintf("There is no Work Item %s.", request.PathValue("reference")))
	case integration.Unreachable(err):
		handler.logger.WarnContext(request.Context(), "a UI request needs the Code Host, which cannot be reached now", "route", request.Pattern, "error", err)
		refuse(response, http.StatusServiceUnavailable, "The Code Host cannot be reached now. Try again later.")
	default:
		handler.logger.ErrorContext(request.Context(), "a UI request failed", "route", request.Pattern, "error", err)
		refuse(response, http.StatusInternalServerError, "Omnigrex could not "+what+". Try again.")
	}
}
