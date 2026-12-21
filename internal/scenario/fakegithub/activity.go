package fakegithub

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// activity is one change of a branch that GitHub's repository activity
// records: at timestamp, to the second, actor moved the branch from before
// to after.
type activity struct {
	id            int64
	branch        string
	before, after string
	kind          string
	actor         *account
	timestamp     time.Time
}

// recordActivity records the change of branch from before to after as
// actor, as GitHub's repository activity does: a branch_creation when
// before is the zero SHA, a branch_deletion when after is, and otherwise a
// change of kind, such as push or pr_merge. GitHub stamps it with the clock
// of its comments, which a target may set to its platform's clock
// (UseCommentClock), so a github_checks activation compares it with its own
// start. Callers hold the mutex.
func (server *Server) recordActivity(actor *account, branch, before, after, kind string) {
	switch {
	case before == zeroSHA:
		kind = "branch_creation"
	case after == zeroSHA:
		kind = "branch_deletion"
	}
	server.activities = append(server.activities, &activity{
		id: server.newID(activityIDs), branch: branch, before: before, after: after, kind: kind, actor: actor,
		timestamp: server.commentTime().UTC().Truncate(time.Second),
	})
}

// DelayActivity makes the repository activity lag behind the branches, as
// GitHub's may shortly after a change: the changes recorded from now on are
// withheld from the activity until release is called, while the branches
// already show them.
func (server *Server) DelayActivity() (release func()) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	shown := len(server.activities)
	server.activityShown = &shown
	return func() {
		server.mutex.Lock()
		defer server.mutex.Unlock()
		server.activityShown = nil
	}
}

// WithholdActivity makes the repository activity record no change at all
// until release is called, as GitHub's may hold none for a branch whose
// changes it has not recorded, while the branches show every change.
func (server *Server) WithholdActivity() (release func()) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	shown := 0
	server.activityShown = &shown
	return func() {
		server.mutex.Lock()
		defer server.mutex.Unlock()
		server.activityShown = nil
	}
}

// listActivity answers the repository activity of the branch that query's
// ref names, as refs/heads/<branch> or <branch>, newest first, per_page at
// a time, 30 by default and at most 100, continued from the cursor after,
// which the Link header of the previous page gives. The fake models only
// that filter and order.
func (server *Server) listActivity(call *request) (int, any, *apiError) {
	query := call.query
	for parameter := range query {
		if !slices.Contains([]string{"ref", "per_page", "after", "direction"}, parameter) || parameter == "direction" && query.Get(parameter) != "desc" {
			return 0, nil, failure(http.StatusUnprocessableEntity, "fakegithub models only the ref filter of the activity, newest first")
		}
	}
	branch := strings.TrimPrefix(query.Get("ref"), "refs/heads/")
	perPage := 30
	if value := query.Get("per_page"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 100 {
			return 0, nil, failure(http.StatusUnprocessableEntity, "per_page must be from 1 to 100")
		}
		perPage = parsed
	}
	start := 0
	if cursor := query.Get("after"); cursor != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cursor)
		parsed, parseErr := strconv.Atoi(strings.TrimPrefix(string(decoded), "cursor:"))
		if err != nil || parseErr != nil || parsed < 0 {
			return 0, nil, failure(http.StatusUnprocessableEntity, "invalid cursor")
		}
		start = parsed
	}
	recorded := server.activities
	if server.activityShown != nil {
		recorded = recorded[:*server.activityShown]
	}
	var listed []*activity
	for _, recorded := range slices.Backward(recorded) {
		if branch == "" || recorded.branch == branch {
			listed = append(listed, recorded)
		}
	}
	start = min(start, len(listed))
	end := min(start+perPage, len(listed))
	if end < len(listed) {
		next := query
		next.Set("after", base64.RawURLEncoding.EncodeToString([]byte("cursor:"+strconv.Itoa(end))))
		call.link = fmt.Sprintf(`<%s/repositories/%d/activity?%s>; rel="next"`, server.http.URL, server.repositoryID, next.Encode())
	}
	payload := make([]any, 0, end-start)
	for _, recorded := range listed[start:end] {
		entry := map[string]any{
			"id": recorded.id, "node_id": fmt.Sprintf("PSH_%d", recorded.id), "before": recorded.before, "after": recorded.after,
			"ref": "refs/heads/" + recorded.branch, "timestamp": recorded.timestamp.Format(time.RFC3339), "activity_type": recorded.kind,
			"actor": nil,
		}
		if recorded.actor != nil {
			entry["actor"] = accountPayload(recorded.actor)
		}
		payload = append(payload, entry)
	}
	return ok(payload)
}
