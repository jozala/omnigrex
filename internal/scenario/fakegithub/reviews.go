package fakegithub

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// inlineComments are the inline comments of a review to submit.
func inlineComments(comments []ReviewComment) ([]*reviewComment, error) {
	inline := make([]*reviewComment, 0, len(comments))
	for _, comment := range comments {
		side := comment.Side
		if side == "" {
			side = "RIGHT"
		}
		file := comment.SubjectType == "file"
		if file && comment.Line == 0 && comment.StartLine == 0 {
			// GitHub reports the first line of the new file for it.
			comment.Line, side = 1, "RIGHT"
		} else if file || comment.SubjectType != "" && comment.SubjectType != "line" {
			return nil, fmt.Errorf("fakegithub: an inline review comment is on a line, or on a file without a line: %+v", comment)
		}
		if strings.TrimSpace(comment.Path) == "" || comment.Line <= 0 || strings.TrimSpace(comment.Body) == "" {
			return nil, fmt.Errorf("fakegithub: an inline review comment needs a path, a line, and a body: %+v", comment)
		}
		startSide := cmp.Or(comment.StartSide, side)
		if comment.StartLine < 0 || comment.StartLine >= comment.Line && startSide == side || side != "LEFT" && side != "RIGHT" || startSide != "LEFT" && startSide != "RIGHT" {
			return nil, fmt.Errorf("fakegithub: an inline review comment needs a start line before its line and a side of the diff: %+v", comment)
		}
		inline = append(inline, &reviewComment{path: comment.Path, startLine: comment.StartLine, startSide: startSide, line: comment.Line, file: file, side: side, body: comment.Body})
	}
	return inline, nil
}

// BotReview submits a review of Pull Request number's current head, with its
// inline comments, as the bot of the App slug, as the App's own REST call
// would.
func (server *Server) BotReview(slug string, number int, event githubapi.ReviewEvent, body string, comments ...ReviewComment) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	index := slices.IndexFunc(server.installations, func(installed *installation) bool { return installed.app.Slug == slug })
	if index < 0 {
		return fmt.Errorf("fakegithub: unknown App %q", slug)
	}
	target := server.items[number]
	if target == nil || target.pull == nil {
		return fmt.Errorf("fakegithub: no Pull Request #%d", number)
	}
	inline, err := inlineComments(comments)
	if err != nil {
		return err
	}
	bot := server.installations[index].bot
	submitted, err := server.submitReview(bot, target, event, body, target.pull.headSHA, inline...)
	if err != nil {
		return err
	}
	server.logMutation(bot, http.MethodPost, server.repositoryPath(fmt.Sprintf("/pulls/%d/reviews", number)), map[string]string{"state": submitted.state})
	return nil
}

// DismissReview dismisses the review id of Pull Request number as user, with
// message: GitHub keeps the review and its text, reports its state as
// DISMISSED from then on, and sends pull_request_review dismissed. Only a
// verdict can be dismissed.
func (server *Server) DismissReview(user User, number int, id int64, message string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull == nil {
		return fmt.Errorf("fakegithub: no Pull Request #%d", number)
	}
	if strings.TrimSpace(message) == "" {
		return errors.New("fakegithub: a dismissal needs a message")
	}
	dismissed := server.reviewOf(target, fmt.Sprint(id))
	if dismissed == nil {
		return fmt.Errorf("fakegithub: Pull Request #%d has no review %d", number, id)
	}
	if dismissed.state != "APPROVED" && dismissed.state != "CHANGES_REQUESTED" {
		return fmt.Errorf("fakegithub: a review that is %s cannot be dismissed", dismissed.state)
	}
	dismissed.state = "DISMISSED"
	server.emit("pull_request_review", "dismissed", actor, map[string]any{
		"pull_request": server.pullRequestSimplePayload(target), "review": server.reviewPayload(target, dismissed),
	})
	server.logMutation(actor, http.MethodPut, server.repositoryPath(fmt.Sprintf("/pulls/%d/reviews/dismissals", number)), nil)
	return nil
}

// EditReview replaces the text of the review id of Pull Request number as user,
// as a human edits it on GitHub, which sends pull_request_review edited.
func (server *Server) EditReview(user User, number int, id int64, body string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull == nil {
		return fmt.Errorf("fakegithub: no Pull Request #%d", number)
	}
	edited := server.reviewOf(target, fmt.Sprint(id))
	if edited == nil {
		return fmt.Errorf("fakegithub: Pull Request #%d has no review %d", number, id)
	}
	previous := edited.body
	edited.body = body
	server.emit("pull_request_review", "edited", actor, map[string]any{
		"pull_request": server.pullRequestSimplePayload(target), "review": server.reviewPayload(target, edited),
		"changes": map[string]any{"body": map[string]any{"from": previous}},
	})
	server.logMutation(actor, http.MethodPut, server.repositoryPath(fmt.Sprintf("/pulls/%d/reviews", number)), nil)
	return nil
}

// ReportPatches makes the files of every Pull Request carry their patch, one
// hunk that replaces the whole file, so an App can comment on their lines.
func (server *Server) ReportPatches() {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.reportsPatches = true
}

// addPatches sets the patch of each of changes between the files base and
// head.
func addPatches(changes []any, base, head map[string]string) {
	for _, change := range changes {
		file := change.(map[string]any)
		path := file["filename"].(string)
		if file["status"] == "renamed" {
			continue
		}
		removed, added := linesOf(base[path]), linesOf(head[path])
		var patch strings.Builder
		fmt.Fprintf(&patch, "@@ -%s +%s @@", hunkRange(len(removed)), hunkRange(len(added)))
		for _, line := range removed {
			patch.WriteString("\n-" + line)
		}
		for _, line := range added {
			patch.WriteString("\n+" + line)
		}
		file["patch"] = patch.String()
	}
}

func linesOf(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

func hunkRange(count int) string {
	if count == 0 {
		return "0,0"
	}
	return fmt.Sprintf("1,%d", count)
}
