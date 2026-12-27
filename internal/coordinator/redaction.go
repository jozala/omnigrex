package coordinator

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// redacted replaces each secret that the core leaves out of agent text.
const redacted = "[REDACTED]"

// redact returns text without the deployment's secrets, which the Redact
// port removes (Config.Redact), and without secrets, such as the repository
// credentials of the Turn that wrote it (LL3).
func (coordinator *Coordinator) redact(text string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, redacted)
		}
	}
	if coordinator.config.Redact != nil {
		text = coordinator.config.Redact(text)
	}
	return text
}

// Redacted is text as people may read it, without the deployment's secrets.
func (coordinator *Coordinator) Redacted(text string) string { return coordinator.redact(text) }

// redactedReview is review without secrets in its inline comments, as redact
// leaves them out.
func (coordinator *Coordinator) redactedReview(review repository.Review, secrets ...string) repository.Review {
	review.Comments = slices.Clone(review.Comments)
	for index := range review.Comments {
		comment := &review.Comments[index]
		comment.Path, comment.Text = coordinator.redact(comment.Path, secrets...), coordinator.redact(comment.Text, secrets...)
	}
	return review
}

// redactedQuestions are questions, and answers to single ones, without the
// deployment's secrets. An agent chose the IDs, so they lose them, too, and an
// answer still names its question and its option.
func (coordinator *Coordinator) redactedQuestions(questions []collaboration.Question, answers []collaboration.QuestionAnswer) ([]collaboration.Question, []collaboration.QuestionAnswer) {
	questions, answers = slices.Clone(questions), slices.Clone(answers)
	for index := range questions {
		question := &questions[index]
		question.ID, question.Body, question.Recommended = coordinator.redact(question.ID), coordinator.redact(question.Body), coordinator.redact(question.Recommended)
		question.Options = slices.Clone(question.Options)
		for index := range question.Options {
			option := &question.Options[index]
			option.ID, option.Label = coordinator.redact(option.ID), coordinator.redact(option.Label)
		}
	}
	for index := range answers {
		answer := &answers[index]
		answer.QuestionID, answer.Option, answer.Text = coordinator.redact(answer.QuestionID), coordinator.redact(answer.Option), coordinator.redact(answer.Text)
	}
	return questions, answers
}

// redactedCopy returns the copy of text that an activation records beside
// it (repository.Activation): the text without the deployment's secrets and
// secrets, or "" when it held none (repository.Redacted).
func (coordinator *Coordinator) redactedCopy(text string, secrets ...string) string {
	if redacted := coordinator.redact(text, secrets...); redacted != text {
		return redacted
	}
	return ""
}

// turnSecrets are the repository credentials that the provider resolved for
// one claimed Turn and the Turn's MCP authorization, which its agent holds,
// so the core leaves them out of the redacted copy of the summary that the
// Turn declares (LL3). They live only in the memory of the Turn's
// application, never in a record.
type turnSecrets struct {
	mutex  sync.Mutex
	values []string
}

// keep adds a credential of the Turn.
func (secrets *turnSecrets) keep(secret string) {
	if secret == "" {
		return
	}
	secrets.mutex.Lock()
	defer secrets.mutex.Unlock()
	if !slices.Contains(secrets.values, secret) {
		secrets.values = append(secrets.values, secret)
	}
}

// all returns the Turn's credentials.
func (secrets *turnSecrets) all() []string {
	secrets.mutex.Lock()
	defer secrets.mutex.Unlock()
	return slices.Clone(secrets.values)
}

// blockedDetail is the detail of the Human Handoff of a blocked declaration
// of outcome in stage, with the declaration's summary (Q12).
func blockedDetail(stage, outcome, summary string) string {
	return fmt.Sprintf("Stage %s declared %s: %s", stage, outcome, summary)
}

// redactedHandoffDetail returns the detail of the Human Handoff of attempt
// without the deployment's credentials (LL3). The detail of a blocked
// declaration quotes the declaration's summary, whose redacted copy the
// core computed when it accepted the declaration, with the credentials of
// the Turn that declared it, so the detail is rendered again from that
// copy; every detail then loses the deployment's secrets.
func (coordinator *Coordinator) redactedHandoffDetail(attempt repository.Attempt) string {
	handoff := attempt.Handoff
	if handoff == nil {
		return ""
	}
	detail := handoff.Detail
	if handoff.Cause == repository.HandoffBlocked {
		index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.ID == handoff.Activation })
		if index < 0 {
			return ""
		}
		activation := attempt.Activations[index]
		summary := repository.Redacted(activation.OutcomeSummary, activation.RedactedOutcomeSummary)
		detail = bounded(blockedDetail(activation.Stage, activation.Outcome, summary), repository.MaxHandoffDetail)
	}
	return coordinator.redact(detail)
}
