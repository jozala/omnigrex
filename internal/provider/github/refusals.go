package github

import (
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
)

// maxReportedReason bounds the reason a refusal report quotes.
const maxReportedReason = 2000

// Refuse implements integration.Provider: it reports a refused trigger in
// one Omnigrex comment on the Work Item's Issue under the refusal's key, so
// a retried delivery never reports it twice. A binding that does not bind
// is reported with the binding label its delivery added, which the core
// consumed, and a new Attempt that cannot start with what starts it once
// the cause is gone: the label of the binding, the resume label, or the
// trigger again.
func (provider *Integration) Refuse(ctx context.Context, refusal integration.Refusal) (string, error) {
	label, _ := deliveredLabel(ctx, refusal.Delivery)
	var body string
	if refusal.Binding {
		reason := bindingReason(refusal)
		if runes := []rune(reason); len(runes) > maxReportedReason {
			reason = string(runes[:maxReportedReason]) + "..."
		}
		body = fmt.Sprintf("Omnigrex did not bind this Issue to Workflow `%s` and removed the label `%s`: %s", refusal.Workflow, label, reason)
	} else {
		body = fmt.Sprintf("Omnigrex did not start a new Attempt of Workflow `%s`: %s", refusal.Workflow, bounded(attemptReason(refusal, label), maxReportedReason))
	}
	if !linked(refusal.WorkItem) {
		// The conversation alone tells it.
		return body, nil
	}
	issue, err := provider.issue(ctx, refusal.Delivery, refusal.WorkItem, 0)
	if err != nil {
		return "", err
	}
	return issue.comment(ctx, refusal.WorkItem.ID, refusal.Key, fixedText(body))
}

// bindingReason is why a binding did not bind.
func bindingReason(refusal integration.Refusal) string {
	switch refusal.Cause {
	case integration.RefusedSubjectClosed:
		return "the Issue is closed, and a closed Issue starts no work. Reopen it, then add the label again."
	case integration.RefusedActive:
		return fmt.Sprintf("Attempt %d of Workflow `%s` is active on this Issue. Add the label again once it has ended, or close and reopen the Issue to end it.", refusal.Attempt, refusal.Active)
	}
	return attemptReason(refusal, "")
}

// attemptReason is why a new Attempt did not start, with what starts it
// once the cause is gone, for the binding of label, the resume label, or
// any other trigger.
func attemptReason(refusal integration.Refusal, label string) string {
	subject := subjectNoun(refusal.WorkItem)
	switch refusal.Cause {
	case integration.RefusedSubjectClosed:
		again := "Reopen it, then trigger it again."
		if refusal.Trigger == integration.TriggerBinding {
			again = fmt.Sprintf("Reopen the Issue, then remove the label `%s` and add it again.", label)
		}
		return fmt.Sprintf("the %[1]s is closed, and a closed %[1]s starts no work. %[2]s", subject, again)
	case integration.RefusedFinishing:
		again := "Trigger it again once it has finished."
		switch refusal.Trigger {
		case integration.TriggerBinding:
			again = fmt.Sprintf("Remove the label `%s` and add it again once it has finished.", label)
			if refusal.Binding {
				again = "Add the label again once it has finished."
			}
		case integration.TriggerResume:
			again = fmt.Sprintf("Add `%s` again once it has finished.", resumeLabel)
		}
		if refusal.Closure {
			return fmt.Sprintf("the Turn that the closure of the %s stopped in Attempt %d is still finishing. %s", subject, refusal.Attempt, again)
		}
		return fmt.Sprintf("the Turn that the Human Handoff of Attempt %d stopped is still finishing. %s", refusal.Attempt, again)
	case integration.RefusedMerged:
		proposal := "its Change Proposal"
		if refusal.ChangeProposal != 0 {
			proposal = fmt.Sprintf("its Change Proposal, Pull Request #%d,", refusal.ChangeProposal)
		}
		return fmt.Sprintf("%s was merged, so no Stage works on it again. Open a new %s for further work.", proposal, subject)
	case integration.RefusedAbandoned:
		return fmt.Sprintf("its Change Proposal, Pull Request #%d, was closed without being merged, so the %s starts no Stage on it. "+
			"Reopen the Pull Request to work on it again.", refusal.ChangeProposal, definition.TriggerNoun(refusal.Trigger))
	}
	return refusal.Reason
}
