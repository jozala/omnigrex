package ui

import (
	"encoding/json"
	"net/http"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
)

// The types below are the schemas of api/openapi.yaml.

// message is the body of a comment and of an instruction.
type message struct {
	Text string `json:"text"`
}

func (message) lacks(sent []byte) string { return absent(sent, "text") }

type amendment struct {
	Target string `json:"target"`
	Text   string `json:"text"`
}

func (amendment) lacks(sent []byte) string { return absent(sent, "target", "text") }

// roundAnswer names the questions and options as the page shows them. One whose
// ID holds a credential of the deployment is shown without it, so it cannot be
// answered here.
type roundAnswer struct {
	Target  string           `json:"target"`
	Answers []questionAnswer `json:"answers"`
}

func (roundAnswer) lacks(sent []byte) string {
	if name := absent(sent, "target", "answers"); name != "" {
		return name
	}
	var body struct {
		Answers []json.RawMessage `json:"answers"`
	}
	_ = json.Unmarshal(sent, &body)
	for _, answer := range body.Answers {
		if name := absent(answer, "question"); name != "" {
			return name
		}
	}
	return ""
}

// comment answers writeComment.
func (handler handler) comment(response http.ResponseWriter, request *http.Request) {
	var body message
	handler.write(response, request, &body, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		submission.Text = body.Text
		return handler.coordinator.Comment(request.Context(), workItem, submission)
	})
}

// answerRound answers the operation of its name.
func (handler handler) answerRound(response http.ResponseWriter, request *http.Request) {
	var body roundAnswer
	handler.write(response, request, &body, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		for _, given := range body.Answers {
			submission.Answers = append(submission.Answers, collaboration.QuestionAnswer{QuestionID: given.Question, Option: given.Option, Text: given.Text})
		}
		return handler.coordinator.GiveInput(request.Context(), workItem, coordinator.ActionAnswer, body.Target, submission)
	})
}

// amend answers amendInput.
func (handler handler) amend(response http.ResponseWriter, request *http.Request) {
	var body amendment
	handler.write(response, request, &body, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		submission.Text = body.Text
		return handler.coordinator.GiveInput(request.Context(), workItem, coordinator.ActionAmend, body.Target, submission)
	})
}

// steer answers steerAgent.
func (handler handler) steer(response http.ResponseWriter, request *http.Request) {
	var body message
	handler.write(response, request, &body, func(workItem string, submission coordinator.Submission) (coordinator.ActionResult, error) {
		submission.Text = body.Text
		return handler.coordinator.GiveInput(request.Context(), workItem, coordinator.ActionSteer, "", submission)
	})
}
