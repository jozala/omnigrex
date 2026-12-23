//go:build integration

package configurabletarget_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// posted-message-is-recorded-by-recovery (UI-Q7, Q8): GitHub posts the comment
// of post_message and the response is lost. Whatever finds the comment, the
// conversation holds the message once, and GitHub shows one comment. The
// memory platform recovers no mutation of a completed Turn, so the scenario
// runs on PostgreSQL alone.
func TestAMessageWhoseResponseWasLostIsRecordedOnce(t *testing.T) {
	t.Parallel()
	const message = "I start with the README."
	run := newConversationRun(t, conversationTargets["postgres"], conversationFiles())
	number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
	hits := run.GitHub().InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/comments", Status: http.StatusBadGateway, AfterApply: true, Times: 1,
	})
	run.look(scriptedagent.Invoke(postMessage, map[string]any{"body": message}))
	run.bind(run.GitHub(), number, bindingLabelX)
	for range 10 {
		run.AdvanceClock(10 * time.Minute)
		run.Step()
	}
	settle(run.Run)

	if hits() != 1 {
		t.Fatalf("lost responses = %d, want one", hits())
	}
	var posted, recorded int
	for _, comment := range run.commentsOn(number) {
		if strings.Contains(comment.Body, message) {
			posted++
		}
	}
	for _, entry := range run.conversation() {
		if entry.Text == message {
			recorded++
			if entry.Kind != configurabletarget.EntryAgentMessage || entry.CommentID != 0 {
				t.Errorf("entry of the message = %+v, want an agent message", entry)
			}
		}
	}
	if posted != 1 || recorded != 1 {
		t.Errorf("the message is posted %d times and recorded %d times, want once each", posted, recorded)
	}
}

// questions-are-recorded-by-recovery (UI-Q7): GitHub posts the comment of a
// question round and the response is lost. Once recovery found the comment,
// the conversation holds the round once.
func TestAQuestionRoundWhoseResponseWasLostIsRecordedOnce(t *testing.T) {
	t.Parallel()
	run := newConversationRun(t, conversationTargets["postgres"], workflowFile(kindsWorkflow))
	number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
	hits := run.GitHub().InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: "/repos/acme/widgets/issues/1/comments", Body: baseline.Question, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
	})
	run.Script(baseline.Developer, scriptedagent.Ask("language", baseline.Question), scriptedagent.Finish("waiting", "Asked."))
	run.bind(run.GitHub(), number, bindingLabelX)
	for range 10 {
		run.AdvanceClock(10 * time.Minute)
		run.Step()
	}
	settle(run.Run)

	if hits() != 1 {
		t.Fatalf("lost responses = %d, want one", hits())
	}
	rounds := 0
	for _, entry := range run.conversation() {
		if entry.Kind == "question round" {
			rounds++
		}
	}
	if rounds != 1 {
		t.Errorf("entries of the question round = %d, want one in %+v", rounds, run.conversation())
	}
}
