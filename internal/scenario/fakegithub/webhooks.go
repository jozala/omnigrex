package fakegithub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"time"
)

// SetWebhookReceiver sets the endpoint that receives webhook deliveries.
func (server *Server) SetWebhookReceiver(receiver http.Handler) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.receiver = receiver
}

// Sign returns the X-Hub-Signature-256 value of payload under the
// configured webhook secret.
func (server *Server) Sign(payload []byte) string {
	digest := hmac.New(sha256.New, server.secret)
	_, _ = digest.Write(payload)
	return "sha256=" + hex.EncodeToString(digest.Sum(nil))
}

// Send posts delivery to the receiver with the given X-Hub-Signature-256
// value, omitted when empty, and returns the receiver's HTTP status.
func (server *Server) Send(delivery Delivery, signature string) (int, error) {
	server.mutex.Lock()
	receiver := server.receiver
	server.mutex.Unlock()
	if receiver == nil {
		return 0, errors.New("fakegithub: no webhook receiver")
	}
	request := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(delivery.Payload))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "GitHub-Hookshot/fakegithub")
	request.Header.Set("X-GitHub-Delivery", delivery.ID)
	request.Header.Set("X-GitHub-Event", delivery.Event)
	request.Header.Set("X-GitHub-Hook-ID", "1")
	request.Header.Set("X-GitHub-Hook-Installation-Target-Type", "integration")
	request.Header.Set("X-GitHub-Hook-Installation-Target-ID", strconv.FormatInt(server.installations[0].app.ID, 10))
	if signature != "" {
		request.Header.Set("X-Hub-Signature-256", signature)
	}
	response := httptest.NewRecorder()
	receiver.ServeHTTP(response, request)
	return response.Code, nil
}

// ProcessNext posts the next undelivered webhook, signed, to the receiver.
// It reports false when every delivery was posted, and an error when the
// receiver does not accept the delivery with a 2xx status. GitHub does not
// retry a failed delivery, so it is not posted again. The webhooks of the
// repositories that AddRepository added follow this repository's.
func (server *Server) ProcessNext(ctx context.Context) (bool, error) {
	server.mutex.Lock()
	if server.delivered == len(server.deliveries) {
		server.mutex.Unlock()
		for _, added := range server.addedRepositories() {
			if processed, err := added.ProcessNext(ctx); processed || err != nil {
				return processed, err
			}
		}
		return false, nil
	}
	delivery := server.deliveries[server.delivered]
	server.delivered++
	server.mutex.Unlock()
	status, err := server.Send(delivery, server.Sign(delivery.Payload))
	if err != nil {
		return true, err
	}
	if status < 200 || status > 299 {
		return true, fmt.Errorf("fakegithub: receiver answered delivery %s (%s.%s) with status %d", delivery.ID, delivery.Event, delivery.Action, status)
	}
	return true, nil
}

// emit records one webhook delivery of event with the common repository,
// sender, and installation fields. Callers hold the mutex.
func (server *Server) emit(event, action string, sender *account, fields map[string]any) {
	payload := maps.Clone(fields)
	payload["repository"] = server.repositoryPayload()
	payload["sender"] = accountPayload(sender)
	payload["installation"] = map[string]any{"id": server.installations[0].app.InstallationID}
	server.deliver(event, action, payload)
}

// deliver records one webhook delivery of event with payload, to which it adds
// the action. Callers hold the mutex.
func (server *Server) deliver(event, action string, payload map[string]any) {
	if action != "" {
		payload["action"] = action
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		panic(fmt.Sprintf("fakegithub: encode %s webhook: %v", event, err))
	}
	id := fmt.Sprintf("d%07d-0000-4000-8000-%012d", server.ordinal, len(server.deliveries)+1)
	server.deliveries = append(server.deliveries, Delivery{ID: id, Event: event, Action: action, Payload: encoded})
}

// emitItem records an issues or pull_request delivery of target. Callers
// hold the mutex.
func (server *Server) emitItem(target *item, action string, sender *account, fields map[string]any) {
	payload := maps.Clone(fields)
	target.updatedAt = server.commentTime()
	if target.pull == nil {
		payload["issue"] = server.issuePayload(target)
		server.emit("issues", action, sender, payload)
		return
	}
	payload["number"] = target.number
	payload["pull_request"] = server.pullRequestPayload(target)
	server.emit("pull_request", action, sender, payload)
}

func accountPayload(owner *account) map[string]any {
	return map[string]any{"id": owner.id, "login": owner.login, "node_id": fmt.Sprintf("U_%d", owner.id), "type": owner.kind}
}

func assigneesPayload(assignees []*account) []map[string]any {
	payload := make([]map[string]any, 0, len(assignees))
	for _, assignee := range assignees {
		payload = append(payload, accountPayload(assignee))
	}
	return payload
}

func labelPayload(name string) map[string]any {
	return map[string]any{"name": name, "color": "ededed", "default": false}
}

func (server *Server) labelsPayload(target *item) []any {
	labels := make([]any, 0, len(target.labels))
	for _, name := range target.labels {
		labels = append(labels, labelPayload(name))
	}
	return labels
}

func (server *Server) repositoryPayload() map[string]any {
	return map[string]any{
		"id": server.repositoryID, "node_id": fmt.Sprintf("R_%d", server.repositoryID), "name": server.repository,
		"full_name": server.owner + "/" + server.repository, "private": true, "default_branch": server.defaultBranch,
		"owner":    map[string]any{"login": server.owner, "id": 1, "type": "Organization"},
		"html_url": fmt.Sprintf("%s/%s/%s", htmlBase, server.owner, server.repository),
		"url":      fmt.Sprintf("%s/repos/%s/%s", apiBase, server.owner, server.repository),
	}
}

func (server *Server) apiURL(suffix string) string {
	return fmt.Sprintf("%s/repos/%s/%s%s", apiBase, server.owner, server.repository, suffix)
}

func (server *Server) htmlURL(suffix string) string {
	return fmt.Sprintf("%s/%s/%s%s", htmlBase, server.owner, server.repository, suffix)
}

// lastChanged is updated_at, which GitHub moves with every change of an Issue
// or Pull Request and with its comments.
func (target *item) lastChanged() time.Time {
	if target.updatedAt.IsZero() {
		return target.createdAt
	}
	return target.updatedAt
}

// issuePayload is the Issue object of target, including a Pull Request's
// Issue view.
func (server *Server) issuePayload(target *item) map[string]any {
	payload := map[string]any{
		"id": target.id, "node_id": fmt.Sprintf("I_%d", target.id), "number": target.number, "title": target.title, "body": target.body,
		"state": target.state, "user": accountPayload(target.author), "labels": server.labelsPayload(target), "created_at": target.createdAt, "updated_at": target.lastChanged(),
		"assignees": assigneesPayload(target.assignees),
		"url":       server.apiURL(fmt.Sprintf("/issues/%d", target.number)), "html_url": server.htmlURL(fmt.Sprintf("/issues/%d", target.number)),
	}
	if target.pull != nil {
		payload["html_url"] = server.htmlURL(fmt.Sprintf("/pull/%d", target.number))
		payload["pull_request"] = map[string]any{
			"url": server.apiURL(fmt.Sprintf("/pulls/%d", target.number)), "html_url": server.htmlURL(fmt.Sprintf("/pull/%d", target.number)),
		}
	}
	return payload
}

func (server *Server) pullRequestPayload(target *item) map[string]any {
	payload := server.pullRequestSimplePayload(target)
	payload["merged"] = target.pull.merged
	return payload
}

// pullRequestSimplePayload is GitHub's pull-request-simple shape, which the
// list endpoint returns and the review events carry: a merged Pull Request is told by merged_at, and
// the shape has no merged field.
func (server *Server) pullRequestSimplePayload(target *item) map[string]any {
	branch := func(ref, sha string) map[string]any {
		return map[string]any{"label": server.owner + ":" + ref, "ref": ref, "sha": sha, "repo": server.repositoryPayload()}
	}
	var mergedAt any
	if target.pull.merged {
		mergedAt = target.pull.mergedAt
	}
	return map[string]any{
		"id": target.id, "node_id": fmt.Sprintf("PR_%d", target.id), "number": target.number, "title": target.title, "body": target.body,
		"state": target.state, "user": accountPayload(target.author), "labels": server.labelsPayload(target), "created_at": target.createdAt, "updated_at": target.lastChanged(),
		"assignees": assigneesPayload(target.assignees),
		"draft":     false, "merged_at": mergedAt, "head": branch(target.pull.headRef, target.pull.headSHA), "base": branch(target.pull.baseRef, target.pull.baseSHA),
		"url": server.apiURL(fmt.Sprintf("/pulls/%d", target.number)), "html_url": server.htmlURL(fmt.Sprintf("/pull/%d", target.number)),
	}
}

func (server *Server) commentPayload(target *item, posted *comment) map[string]any {
	return map[string]any{
		"id": posted.id, "node_id": fmt.Sprintf("IC_%d", posted.id), "body": posted.body, "user": accountPayload(posted.author),
		"created_at": posted.createdAt, "updated_at": posted.updatedAt,
		"html_url":  server.htmlURL(fmt.Sprintf("/issues/%d#issuecomment-%d", target.number, posted.id)),
		"issue_url": server.apiURL(fmt.Sprintf("/issues/%d", target.number)),
		"url":       server.apiURL(fmt.Sprintf("/issues/comments/%d", posted.id)),
	}
}

// reviewPayload is the review object of a webhook, whose state GitHub
// reports in lower case.
func (server *Server) reviewPayload(target *item, submitted *review) map[string]any {
	payload := server.reviewObject(target, submitted)
	payload["state"] = map[string]string{"APPROVED": "approved", "CHANGES_REQUESTED": "changes_requested", "COMMENTED": "commented", "DISMISSED": "dismissed"}[submitted.state]
	return payload
}

func (server *Server) reviewObject(target *item, submitted *review) map[string]any {
	return map[string]any{
		"id": submitted.id, "node_id": fmt.Sprintf("PRR_%d", submitted.id), "state": submitted.state, "body": submitted.body,
		"commit_id": submitted.commitID, "user": accountPayload(submitted.author), "submitted_at": submitted.submittedAt,
		"html_url":         server.htmlURL(fmt.Sprintf("/pull/%d#pullrequestreview-%d", target.number, submitted.id)),
		"pull_request_url": server.apiURL(fmt.Sprintf("/pulls/%d", target.number)),
	}
}

// reviewCommentPayload is GitHub's pull request review comment of an inline
// comment of a review at the reviewed commit, as the list of all inline
// comments of the Pull Request has it.
func (server *Server) reviewCommentPayload(target *item, submitted *review, posted *reviewComment) map[string]any {
	payload := map[string]any{
		"id": posted.id, "node_id": fmt.Sprintf("PRRC_%d", posted.id), "pull_request_review_id": submitted.id,
		"body": posted.body, "path": posted.path, "line": posted.line, "original_line": posted.line, "side": posted.side,
		"commit_id": submitted.commitID, "original_commit_id": submitted.commitID, "subject_type": "line",
		"user": accountPayload(submitted.author), "created_at": posted.createdAt, "updated_at": posted.createdAt,
		"html_url":         server.htmlURL(fmt.Sprintf("/pull/%d#discussion_r%d", target.number, posted.id)),
		"pull_request_url": server.apiURL(fmt.Sprintf("/pulls/%d", target.number)),
	}
	if posted.file {
		payload["subject_type"] = "file"
	}
	if posted.startLine != 0 {
		payload["start_line"], payload["original_start_line"], payload["start_side"] = posted.startLine, posted.startLine, posted.startSide
	}
	return payload
}

func (server *Server) checkRunPayload(run *checkRun) map[string]any {
	payload := map[string]any{
		"id": run.id, "node_id": fmt.Sprintf("CR_%d", run.id), "name": run.name, "head_sha": run.headSHA,
		"status": run.status, "conclusion": nil, "started_at": run.startedAt, "completed_at": nil,
		"html_url": server.htmlURL(fmt.Sprintf("/runs/%d", run.id)),
		"app":      map[string]any{"id": ActionsAppID, "slug": "github-actions", "name": "GitHub Actions"},
	}
	if run.app != ActionsAppID {
		payload["app"] = map[string]any{"id": run.app, "slug": fmt.Sprintf("ci-app-%d", run.app), "name": fmt.Sprintf("CI App %d", run.app)}
	}
	if run.completedAt != nil {
		payload["conclusion"], payload["completed_at"] = run.conclusion, *run.completedAt
	}
	return payload
}
