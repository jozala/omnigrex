package configurabletarget

import (
	"context"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
)

// RoundAnswer is one submission of a person that answers a question round, as
// the API of milestone M9 will pass it to the core (M8 slice S8; M8 plan
// section 2.9; UI-Q9, Q39). It holds either Questions or Text.
type RoundAnswer struct {
	// Round is the short reference of the question round, such as R1.
	Round string
	// Questions are the answers to single questions. A question of the round
	// that none of them names was left open.
	Questions []QuestionAnswer
	// Text is one free text for the whole round.
	Text string
	// By is the person who answers.
	By Person
	// Key is the idempotency key of the submission (M8 plan section 2.4).
	Key string
}

// QuestionAnswer answers one question of a round with a chosen option, free
// text, or both.
type QuestionAnswer struct {
	// Question is the ID of the question, and Option the ID of the chosen one
	// of its options, "" for none.
	Question, Option string
	Text             string
}

// AnswerResult is what became of a RoundAnswer.
type AnswerResult struct {
	// Accepted reports that the core admitted the answer. Reason is why it
	// did not, for the person to read, and "" for an accepted one.
	Accepted bool
	Reason   string
}

// AnswerRound answers a question round of the Work Item workItem, such as
// W-1, through the core operation that the M9 API will call, on the target
// that records its intake in observed. It is the one operation of the M8 S8
// acceptance scenarios (m8_s8_test.go).
//
// It must admit the submission as one answer of its person to the round, so
// that the waiting Stage continues with it as with an answer from GitHub. An
// answer that leaves questions open is admitted, because asking for a
// confirmation is the UI's (UI-Q39). An answer that names a question which
// the round does not have, or an option which its question does not have, is
// refused with a reason and changes nothing. An error is a failure of
// Omnigrex, never a refusal.
func AnswerRound(ctx context.Context, observed *Intake, workItem string, answer RoundAnswer) (AnswerResult, error) {
	actions := HumanActionsOf(observed)
	id, err := actions.find(ctx, workItem)
	if err != nil {
		return AnswerResult{}, err
	}
	submission := submissionOf(answer.By, answer.Key, answer.Text)
	for _, question := range answer.Questions {
		submission.Answers = append(submission.Answers, collaboration.QuestionAnswer{QuestionID: question.Question, Option: question.Option, Text: question.Text})
	}
	result, err := actions.adapter.Coordinator().GiveInput(ctx, id, coordinator.ActionAnswer, answer.Round, submission)
	return AnswerResult{Accepted: result.Accepted, Reason: result.Reason}, err
}
