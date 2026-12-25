package ui

import (
	"cmp"
	"net/http"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The operations that move a Work Item forward (M9 slice U4). The types below are
// the schemas of api/openapi.yaml.

type actionList struct {
	Actions      []action `json:"actions"`
	ReviewCommit string   `json:"review_commit,omitempty"`
	// ReviewStarts is coordinator.Available.ReviewStarts.
	ReviewStarts []reviewStart `json:"review_starts,omitempty"`
	// Unavailable is why the declared actions are missing, and ReviewUnavailable why
	// ReviewCommit is not known.
	Unavailable       string `json:"unavailable,omitempty"`
	ReviewUnavailable string `json:"review_unavailable,omitempty"`
	// ReviewUnread is coordinator.Available.ReviewUnread.
	ReviewUnread string `json:"review_unread,omitempty"`
}

type action struct {
	Kind        string `json:"kind"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Input       string `json:"input,omitempty"`
	Admissible  bool   `json:"admissible"`
	Reason      string `json:"reason,omitempty"`
	Merged      bool   `json:"merged,omitempty"`
	Stage       string `json:"stage,omitempty"`
	Warning     string `json:"warning,omitempty"`
	Note        string `json:"note,omitempty"`
	Key         string `json:"key"`
}

type reviewStart struct {
	Verdict string `json:"verdict"`
	Stage   string `json:"stage,omitempty"`
	Warning string `json:"warning,omitempty"`
	Note    string `json:"note,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type actionInput struct {
	Text string `json:"text"`
}

type resumption struct {
	Note string `json:"note"`
}

type reviewSubmission struct {
	Verdict  string          `json:"verdict"`
	Text     string          `json:"text"`
	Commit   string          `json:"commit"`
	Comments []inlineComment `json:"comments"`
}

func (reviewSubmission) lacks(sent []byte) string {
	return cmp.Or(absent(sent, "verdict"), absentInList(sent, "comments", "path", "side", "text"))
}

// actions answers listActions.
func (handler handler) actions(response http.ResponseWriter, request *http.Request) {
	list, err := handler.actionList(request)
	if err != nil {
		handler.refuseFailed(response, request, "read what can be done now", err)
		return
	}
	answer(response, http.StatusOK, list)
}

// actionList is what a person can do with the Work Item of request, of what the
// core lists the actions that this page of the API has.
func (handler handler) actionList(request *http.Request) (actionList, error) {
	ctx := request.Context()
	workItem, err := handler.coordinator.WorkItemID(ctx, request.PathValue("reference"))
	if err != nil {
		return actionList{}, err
	}
	available, err := handler.coordinator.AvailableActions(ctx, workItem)
	if err != nil {
		return actionList{}, err
	}
	list := actionList{
		Actions: []action{}, ReviewCommit: available.ReviewCommit, ReviewUnavailable: handler.coordinator.Redacted(available.ReviewUnknown),
		ReviewUnread: handler.coordinator.Redacted(available.ReviewUnread),
	}
	for _, start := range available.ReviewStarts {
		list.ReviewStarts = append(list.ReviewStarts, reviewStart{
			Verdict: start.Verdict, Stage: start.Stage,
			Warning: handler.coordinator.Redacted(start.Warning), Note: handler.coordinator.Redacted(start.Note), Reason: handler.coordinator.Redacted(start.Reason),
		})
	}
	for _, offered := range available.Actions {
		shown := action{Kind: offered.Name, Admissible: offered.Admissible, Reason: handler.coordinator.Redacted(offered.Reason), Merged: offered.Merged, Stage: offered.Stage, Warning: handler.coordinator.Redacted(offered.Warning), Note: handler.coordinator.Redacted(offered.Note), Key: offered.Key}
		switch {
		case offered.Declared && offered.Name == "":
			list.Unavailable = shown.Reason
			continue
		case offered.Declared:
			shown.Kind, shown.Name, shown.Description, shown.Input = "declared", offered.Name, handler.coordinator.Redacted(offered.Description), offered.Input
		case offered.Name != coordinator.ActionResume && offered.Name != coordinator.ActionClose && offered.Name != coordinator.ActionReopen:
			continue
		}
		list.Actions = append(list.Actions, shown)
	}
	return list, nil
}

// runAction answers runAction.
func (handler handler) runAction(response http.ResponseWriter, request *http.Request) {
	var body actionInput
	handler.write(response, request, &body, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		submission.Text = body.Text
		return handler.coordinator.RunAction(request.Context(), workItem, request.PathValue("action"), submission)
	})
}

// resume answers resumeWork.
func (handler handler) resume(response http.ResponseWriter, request *http.Request) {
	var body resumption
	handler.write(response, request, &body, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		submission.Text = body.Note
		return handler.coordinator.ResumeWork(request.Context(), workItem, submission)
	})
}

// closeWorkItem answers closeWorkItem.
func (handler handler) closeWorkItem(response http.ResponseWriter, request *http.Request) {
	handler.write(response, request, nil, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		return handler.coordinator.Close(request.Context(), workItem, submission)
	})
}

// reopen answers reopenWorkItem.
func (handler handler) reopen(response http.ResponseWriter, request *http.Request) {
	handler.write(response, request, nil, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		return handler.coordinator.Reopen(request.Context(), workItem, submission)
	})
}

// submitReview answers submitReview.
func (handler handler) submitReview(response http.ResponseWriter, request *http.Request) {
	var body reviewSubmission
	handler.write(response, request, &body, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		submission.Text = body.Text
		review := repository.Review{Verdict: body.Verdict, Commit: body.Commit}
		for _, comment := range body.Comments {
			review.Comments = append(review.Comments, repository.InlineComment{
				Path: comment.Path, StartLine: comment.StartLine, Line: comment.Line, Side: storedSide(comment.Side), StartSide: storedSide(comment.StartSide), Text: comment.Text,
			})
		}
		return handler.coordinator.SubmitReview(request.Context(), workItem, submission, review)
	})
}

// storedSide is the side of a diff that the contract calls shown, "" for none, or
// shown itself for one that there is not, which the core refuses.
func storedSide(shown string) string {
	for stored, side := range diffSides {
		if side == shown {
			return stored
		}
	}
	if shown == "" {
		return ""
	}
	return "unknown side " + shown
}
