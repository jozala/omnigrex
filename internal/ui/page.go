package ui

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The types below are the schemas of api/openapi.yaml.

type workItemPage struct {
	WorkItem      workItem        `json:"work_item"`
	Description   string          `json:"description,omitempty"`
	Timeline      []timelineEntry `json:"timeline"`
	PlanRevisions []planRevision  `json:"plan_revisions"`
	// What starts work (starting.go).
	Mirror         *mirror         `json:"mirror,omitempty"`
	MirrorFailures []mirrorFailure `json:"mirror_failures,omitempty"`
	// SteeringRefusal is coordinator.WorkItemPage.SteeringRefusal.
	SteeringRefusal string       `json:"steering_refusal,omitempty"`
	AfterMerge      string       `json:"after_merge,omitempty"`
	StageUsage      []stageUsage `json:"stage_usage,omitempty"`
}

type planRevision struct {
	Reference string    `json:"reference"`
	WrittenAt time.Time `json:"written_at"`
	Published bool      `json:"published"`
}

type planText struct {
	Reference string `json:"reference"`
	Text      string `json:"text"`
}

type timelineEntry struct {
	Kind         coordinator.TimelineKind `json:"kind"`
	At           time.Time                `json:"at"`
	Author       *author                  `json:"author,omitempty"`
	Text         string                   `json:"text,omitempty"`
	URL          string                   `json:"url,omitempty"`
	Edited       bool                     `json:"edited,omitempty"`
	Deleted      bool                     `json:"deleted,omitempty"`
	Attempt      int                      `json:"attempt,omitempty"`
	Stage        string                   `json:"stage,omitempty"`
	OutcomeKind  string                   `json:"outcome_kind,omitempty"`
	Outcome      string                   `json:"outcome,omitempty"`
	PlanRevision string                   `json:"plan_revision,omitempty"`
	Cause        string                   `json:"cause,omitempty"`
	Reference    string                   `json:"reference,omitempty"`
	Target       string                   `json:"target,omitempty"`
	Questions    []question               `json:"questions,omitempty"`
	Open         bool                     `json:"open,omitempty"`
	Answers      []questionAnswer         `json:"answers,omitempty"`
	Review       *review                  `json:"review,omitempty"`
	// AmendmentRefusal is coordinator.TimelineEntry.AmendmentRefusal.
	AmendmentRefusal string `json:"amendment_refusal,omitempty"`
}

type author struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type question struct {
	ID          string   `json:"id"`
	Text        string   `json:"text"`
	Options     []option `json:"options,omitempty"`
	Recommended string   `json:"recommended,omitempty"`
}

type option struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type questionAnswer struct {
	Question string `json:"question"`
	Option   string `json:"option,omitempty"`
	Text     string `json:"text,omitempty"`
}

type review struct {
	Verdict  string          `json:"verdict"`
	Commit   string          `json:"commit,omitempty"`
	Comments []inlineComment `json:"comments,omitempty"`
}

type inlineComment struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line,omitempty"`
	Line      int    `json:"line,omitempty"`
	Side      string `json:"side"`
	StartSide string `json:"start_side,omitempty"`
	Text      string `json:"text"`
}

// authorKinds and diffSides are what the contract calls them, "" for none.
var (
	authorKinds = map[repository.PersonKind]string{
		repository.PersonOmnigrexUser: "user", repository.PersonGitHubUser: "code_host_user", repository.PersonAgent: "agent",
		repository.PersonOmnigrex: "omnigrex", repository.PersonBot: "bot",
	}
	diffSides = map[string]string{repository.ReviewSideLeft: "before", repository.ReviewSideRight: "after"}
)

// workItemPage answers getWorkItem.
func (handler handler) workItemPage(response http.ResponseWriter, request *http.Request) {
	reference := request.PathValue("reference")
	page, err := handler.coordinator.Page(request.Context(), reference)
	if err != nil {
		handler.refusePage(response, request, "Work Item", err)
		return
	}
	shown := workItemPage{
		WorkItem: workItemOf(page.WorkItem), Description: page.Description,
		Timeline: make([]timelineEntry, 0, len(page.Timeline)), PlanRevisions: make([]planRevision, 0, len(page.PlanRevisions)),
		SteeringRefusal: page.SteeringRefusal, AfterMerge: string(page.AfterMerge),
	}
	for _, entry := range page.Timeline {
		shown.Timeline = append(shown.Timeline, timelineEntryOf(entry))
	}
	for _, revision := range page.PlanRevisions {
		shown.PlanRevisions = append(shown.PlanRevisions, planRevision{Reference: revision.Reference, WrittenAt: revision.WrittenAt.UTC(), Published: revision.Published})
	}
	mirroringOf(page, &shown)
	for _, stage := range page.StageUsage {
		shown.StageUsage = append(shown.StageUsage, stageUsage{Stage: stage.Stage, Usage: usageOf(stage.Usage)})
	}
	answer(response, http.StatusOK, shown)
}

// planRevision answers getPlanRevision.
func (handler handler) planRevision(response http.ResponseWriter, request *http.Request) {
	revision := request.PathValue("revision")
	text, err := handler.coordinator.PlanText(request.Context(), request.PathValue("reference"), revision)
	if err != nil {
		handler.refusePage(response, request, "plan revision", err)
		return
	}
	answer(response, http.StatusOK, planText{Reference: revision, Text: text})
}

// refusePage refuses a request whose Work Item, or whose plan revision, does not
// exist, or that failed with err, as it read what.
func (handler handler) refusePage(response http.ResponseWriter, request *http.Request, what string, err error) {
	switch {
	case errors.Is(err, coordinator.ErrNoWorkItem):
		refuse(response, http.StatusNotFound, fmt.Sprintf("There is no Work Item %s.", request.PathValue("reference")))
	case errors.Is(err, coordinator.ErrNoPlanRevision):
		refuse(response, http.StatusNotFound, fmt.Sprintf("%s has no plan revision %s.", request.PathValue("reference"), request.PathValue("revision")))
	default:
		handler.logFailed(request, "read a "+what+" for the UI", err)
		refuse(response, http.StatusInternalServerError, "Omnigrex could not read the "+what+". Try again.")
	}
}

func timelineEntryOf(entry coordinator.TimelineEntry) timelineEntry {
	shown := timelineEntry{
		Kind: entry.Kind, At: entry.At.UTC(), Text: entry.Text, URL: entry.URL, Edited: entry.Edited, Deleted: entry.Deleted,
		Attempt: entry.Attempt, Stage: entry.Stage, Outcome: entry.Outcome, OutcomeKind: entry.OutcomeKind, PlanRevision: entry.PlanRevision, Cause: entry.Cause,
		Reference: entry.Reference, Target: entry.Target, Open: entry.Open, AmendmentRefusal: entry.AmendmentRefusal,
	}
	if entry.Author.Name != "" {
		shown.Author = &author{Kind: authorKinds[entry.Author.Kind], Name: entry.Author.Name}
	}
	for _, asked := range entry.Questions {
		shownQuestion := question{ID: asked.ID, Text: asked.Body, Recommended: asked.Recommended}
		for _, offered := range asked.Options {
			shownQuestion.Options = append(shownQuestion.Options, option{ID: offered.ID, Label: offered.Label})
		}
		shown.Questions = append(shown.Questions, shownQuestion)
	}
	for _, given := range entry.Answers {
		shown.Answers = append(shown.Answers, questionAnswer{Question: given.QuestionID, Option: given.Option, Text: given.Text})
	}
	if entry.Review != nil {
		shown.Review = &review{Verdict: entry.Review.Verdict, Commit: entry.Review.Commit}
		for _, comment := range entry.Review.Comments {
			shown.Review.Comments = append(shown.Review.Comments, inlineComment{
				Path: comment.Path, StartLine: comment.StartLine, Line: comment.Line, Side: diffSides[comment.Side],
				StartSide: diffSides[comment.StartSide], Text: comment.Text,
			})
		}
	}
	return shown
}
