package ui

import (
	"bytes"
	"context"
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

// maxBody bounds the body of a write, in bytes. It leaves room for the longest
// description that Omnigrex takes (coordinator.MaxDescription), as JSON writes it.
const maxBody = 256 << 10

// actionResult is the schema of what Omnigrex decided.
type actionResult struct {
	Accepted bool    `json:"accepted"`
	Reason   string  `json:"reason,omitempty"`
	By       *author `json:"by,omitempty"`
	Repeated string  `json:"repeated,omitempty"`
	// DeliveredLater is coordinator.ActionResult.DeliveredLater.
	DeliveredLater bool `json:"delivered_later,omitempty"`
	// WaitsFor is coordinator.ActionResult.WaitsFor.
	WaitsFor string `json:"waits_for,omitempty"`
	// DroppedOnNewCommit is coordinator.ActionResult.DroppedOnNewCommit.
	DroppedOnNewCommit bool `json:"dropped_on_new_commit,omitempty"`
}

// write runs act for the person of request, with the ID of the Work Item that its
// path names and the submission that request makes, after reading its JSON body into
// body, or nil for a write that has none. It answers with what act decided. What is
// no valid input of the contract runs nothing.
func (handler handler) write(response http.ResponseWriter, request *http.Request, body any, act func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error)) {
	submission, valid := submissionOf(response, request, body)
	if !valid {
		return
	}
	workItem, err := handler.coordinator.WorkItemID(request.Context(), request.PathValue("reference"))
	if err != nil {
		handler.refuseWrite(response, request, err)
		return
	}
	result, err := act(workItem, submission)
	if err != nil {
		handler.refuseWrite(response, request, err)
		return
	}
	answer(response, http.StatusOK, handler.decided(result))
}

// submissionOf is the submission that the Idempotency-Key and the person of request
// make. It reads the JSON body into body, or nil for a write that has none. It
// refuses what is no valid input of the contract, and reports false.
func submissionOf(response http.ResponseWriter, request *http.Request, body any) (coordinator.Submission, bool) {
	key := request.Header.Get("Idempotency-Key")
	if strings.TrimSpace(key) == "" || len(key) > coordinator.MaxSubmissionKey || !storable(key) {
		refuse(response, http.StatusBadRequest, fmt.Sprintf("A write needs an Idempotency-Key of at most %d bytes.", coordinator.MaxSubmissionKey))
		return coordinator.Submission{}, false
	}
	if body != nil {
		if reason := readBody(response, request, body); reason != "" {
			refuse(response, http.StatusBadRequest, reason)
			return coordinator.Submission{}, false
		}
	}
	user := personOf(request)
	return coordinator.Submission{By: repository.Person{Kind: repository.PersonOmnigrexUser, Name: user.Name, ExternalID: user.ID}, Key: key}, true
}

// decided shows what the core decided.
func (handler handler) decided(result coordinator.ActionResult) actionResult {
	decided := actionResult{Accepted: result.Accepted, Reason: handler.coordinator.Redacted(result.Reason), Repeated: string(result.Repeated), DeliveredLater: result.DeliveredLater, WaitsFor: result.WaitsFor, DroppedOnNewCommit: result.DroppedOnNewCommit}
	if result.By.Name != "" {
		decided.By = &author{Kind: authorKinds[result.By.Kind], Name: result.By.Name}
	}
	return decided
}

// readBody reads the JSON of request into body, and returns why it is not one value
// with only what body has, or "". The API has no null, which Go would take for a
// field that is absent. A body with a method lacks has what the contract requires.
func readBody(response http.ResponseWriter, request *http.Request, body any) string {
	sent, err := io.ReadAll(http.MaxBytesReader(response, request.Body, maxBody))
	if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
		return fmt.Sprintf("The request is larger than %d KiB.", tooLarge.Limit>>10)
	}
	const invalid = "The request is not the JSON that the API describes"
	if err != nil {
		return invalid + "."
	}
	for tokens := json.NewDecoder(bytes.NewReader(sent)); ; {
		token, err := tokens.Token()
		if err != nil {
			// The decoder below tells the end from JSON that is broken.
			break
		}
		if token == nil {
			return invalid + ": it has a null."
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(sent))
	decoder.DisallowUnknownFields()
	err = decoder.Decode(body)
	if other := (*json.UnmarshalTypeError)(nil); errors.As(err, &other) && other.Field != "" {
		return fmt.Sprintf("%s: %s cannot be a %s.", invalid, other.Field, other.Value)
	}
	if err != nil {
		return invalid + "."
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return invalid + ": something follows it."
	}
	if asking, asks := body.(interface{ lacks(sent []byte) string }); asks {
		if name := asking.lacks(sent); name != "" {
			return invalid + ": it has no " + name + "."
		}
	}
	return ""
}

// absentInList is the first of names that an element of list, a member of object,
// does not have, or "".
func absentInList(object []byte, list string, names ...string) string {
	members, elements := map[string]json.RawMessage{}, []json.RawMessage{}
	_ = json.Unmarshal(object, &members)
	_ = json.Unmarshal(members[list], &elements)
	for _, element := range elements {
		if name := absent(element, names...); name != "" {
			return name
		}
	}
	return ""
}

// absent is the first of names that object, a JSON object, does not have, or "".
func absent(object []byte, names ...string) string {
	members := map[string]json.RawMessage{}
	_ = json.Unmarshal(object, &members)
	for _, name := range names {
		if members[name] == nil {
			return name
		}
	}
	return ""
}

// refuseWrite refuses a write that failed with err and changed nothing.
func (handler handler) refuseWrite(response http.ResponseWriter, request *http.Request, err error) {
	if invalid := repository.ErrInvalid.Error(); errors.Is(err, repository.ErrInvalid) {
		reason := strings.TrimSuffix(strings.TrimPrefix(err.Error(), invalid+": "), ": "+invalid)
		refuse(response, http.StatusBadRequest, "The request is no valid input: "+handler.coordinator.Redacted(reason)+".")
		return
	}
	handler.refuseFailed(response, request, "do this", err)
}

// refuseFailed refuses a request that could not do what, since its Work Item does
// not exist, the Code Host cannot be reached now or be read, or Omnigrex failed.
func (handler handler) refuseFailed(response http.ResponseWriter, request *http.Request, what string, err error) {
	switch {
	case errors.Is(err, coordinator.ErrNoWorkItem):
		refuse(response, http.StatusNotFound, fmt.Sprintf("There is no Work Item %s.", request.PathValue("reference")))
	case integration.Unreachable(err):
		handler.logger.WarnContext(request.Context(), "a UI request needs the Code Host, which cannot be reached now", "route", request.Pattern, "error", err)
		refuse(response, http.StatusServiceUnavailable, "The Code Host cannot be reached now. Try again later.")
	case coordinator.NeedsAccess(err):
		handler.logFailed(request, "a UI request needs the Code Host, which cannot be read", err)
		refuse(response, http.StatusInternalServerError, "The Code Host cannot be read. Whoever runs Omnigrex has to check its access to the repository.")
	default:
		handler.logFailed(request, "a UI request failed", err)
		refuse(response, http.StatusInternalServerError, "Omnigrex could not "+what+". Try again.")
	}
}

// logFailed logs with message that request failed with err. A read that the person gave
// up, such as by leaving the page, and a write that Omnigrex did not wait for when it
// stopped failed for that alone, which is no error. A write that took too long is one.
func (handler handler) logFailed(request *http.Request, message string, err error) {
	if !errors.Is(request.Context().Err(), context.Canceled) {
		handler.logger.ErrorContext(request.Context(), message, "route", request.Pattern, "error", err)
	}
}
