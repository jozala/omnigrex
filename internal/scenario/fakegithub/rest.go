package fakegithub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// installationTokenLifetime is the lifetime of a minted installation token.
const installationTokenLifetime = time.Hour

// defaultPermissions are the installation permissions of an App configured
// without its own.
var defaultPermissions = map[string]string{"contents": "write", "issues": "write", "pull_requests": "write", "checks": "read", "metadata": "read"}

// apiError is an HTTP error answer of the REST API.
type apiError struct {
	status  int
	message string
}

func failure(status int, format string, arguments ...any) *apiError {
	return &apiError{status: status, message: fmt.Sprintf(format, arguments...)}
}

// request is one authenticated REST call.
type request struct {
	method   string
	segments []string
	query    url.Values
	body     []byte
	app      *installation
	actor    *account
	// details is the semantic payload a successful mutation records.
	details map[string]string
	// path, when set, is the identity-free path a successful mutation
	// records instead of the request path.
	path string
	// link, when set, is the Link header of a paginated answer.
	link string
}

// serveAPI answers one REST call under the Server mutex.
func (server *Server) serveAPI(response http.ResponseWriter, raw *http.Request) {
	call := request{method: raw.Method, query: raw.URL.Query()}
	for _, segment := range strings.Split(strings.TrimPrefix(raw.URL.EscapedPath(), "/"), "/") {
		unescaped, err := url.PathUnescape(segment)
		if err != nil {
			writeJSON(response, http.StatusBadRequest, map[string]any{"message": "invalid path"})
			return
		}
		call.segments = append(call.segments, unescaped)
	}
	if len(call.segments) >= 2 && call.segments[0] == "repositories" && call.segments[1] == strconv.FormatInt(server.repositoryID, 10) {
		// GitHub serves the repository's endpoints by its ID too, as it
		// links the pages of their collections.
		call.segments = append([]string{"repos", server.owner, server.repository}, call.segments[2:]...)
	}
	body, err := readBody(raw)
	if err != nil {
		writeJSON(response, http.StatusBadRequest, map[string]any{"message": "invalid body"})
		return
	}
	call.body = body
	credential, bearer := strings.CutPrefix(raw.Header.Get("Authorization"), "Bearer ")
	if hook := server.takeHook(raw.Method, raw.URL.Path); hook != nil {
		hook()
	}

	server.mutex.Lock()
	defer server.mutex.Unlock()
	var status int
	var result any
	var answer *apiError
	if len(call.segments) == 4 && call.segments[0] == "repos" && call.segments[3] == "installation" {
		// The repository installation endpoint authenticates the App by JWT.
		call.app = server.appOfJWT(credential)
		switch {
		case !bearer || call.app == nil:
			answer = failure(http.StatusUnauthorized, "A JSON web token could not be decoded")
		case raw.Method != http.MethodGet || call.segments[1] != server.owner || call.segments[2] != server.repository || !server.inInstallations():
			answer = failure(http.StatusNotFound, "Not Found")
		default:
			status, result = http.StatusOK, map[string]any{
				"id": call.app.app.InstallationID, "app_id": call.app.app.ID, "app_slug": call.app.app.Slug,
				"account": map[string]any{"login": server.owner, "type": "Organization"}, "repository_selection": "selected",
			}
		}
	} else if call.segments[0] == "app" {
		call.app = server.appOfJWT(credential)
		if !bearer || call.app == nil {
			answer = failure(http.StatusUnauthorized, "A JSON web token could not be decoded")
		} else {
			status, result, answer = server.serveApp(call)
		}
	} else {
		call.app = server.appOfToken(credential)
		if !bearer || call.app == nil {
			answer = failure(http.StatusUnauthorized, "Bad credentials")
		} else {
			call.actor = call.app.bot
			server.requests = append(server.requests, Request{Actor: call.actor.login, Method: raw.Method, Path: raw.URL.Path})
			fault := server.matchFault(raw.Method, raw.URL.Path, call.actor.login, body)
			switch {
			case (fault == nil || fault.AfterApply) && raw.Method == http.MethodGet && raw.URL.Path == "/installation/repositories":
				status, result, answer = server.listInstallationRepositories(&call, credential)
			case !server.reaches(credential) || server.uninstalled.Load():
				// The repository is private, so GitHub does not tell that it
				// exists.
				answer = failure(http.StatusNotFound, "Not Found")
			case fault == nil || fault.AfterApply:
				status, result, answer = server.serveRepository(&call, raw.URL.Path)
			}
			if fault != nil && fault.Truncated {
				response.Header().Set("Content-Type", "application/json; charset=utf-8")
				response.WriteHeader(http.StatusOK)
				_, _ = response.Write([]byte(`{"message":`))
				return
			}
			if fault != nil {
				message := fault.Message
				if message == "" {
					message = "fakegithub: injected fault"
				}
				answer = failure(fault.Status, "%s", message)
			}
		}
	}
	if answer != nil {
		writeJSON(response, answer.status, map[string]any{"message": answer.message})
		return
	}
	if call.link != "" {
		response.Header().Set("Link", call.link)
	}
	writeJSON(response, status, result)
}

// readBody reads a request body, which must be empty or one JSON value.
func readBody(raw *http.Request) ([]byte, error) {
	body, err := io.ReadAll(raw.Body)
	if err != nil {
		return nil, err
	}
	if len(body) != 0 && !json.Valid(body) {
		return nil, errors.New("request body is not JSON")
	}
	return body, nil
}

func writeJSON(response http.ResponseWriter, status int, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		http.Error(response, err.Error(), http.StatusInternalServerError)
		return
	}
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("X-GitHub-Request-Id", "FAKE")
	response.WriteHeader(status)
	_, _ = response.Write(encoded)
}

func (server *Server) appOfJWT(credential string) *installation {
	slug, found := strings.CutPrefix(credential, "fake-app-jwt.")
	if !found {
		return nil
	}
	for _, installed := range server.installations {
		if installed.app.Slug == slug {
			return installed
		}
	}
	return nil
}

func (server *Server) appOfToken(credential string) *installation {
	if server.first != nil {
		return server.installationOf(credential)
	}
	minted := server.tokens[credential]
	if minted == nil || !server.now().Before(minted.expiresAt) {
		return nil
	}
	return minted.app
}

// reaches reports whether an installation token is for this repository, too.
func (server *Server) reaches(credential string) bool {
	minter := server
	if server.first != nil {
		minter = server.first
		minter.mutex.Lock()
		defer minter.mutex.Unlock()
	}
	minted := minter.tokens[credential]
	return minted != nil && (len(minted.repositories) == 0 || slices.Contains(minted.repositories, server.repositoryID))
}

// serveApp answers the App JWT endpoints.
func (server *Server) serveApp(call request) (int, any, *apiError) {
	segments := call.segments
	if call.method == http.MethodGet && len(segments) == 2 && segments[1] == "installations" {
		return server.listInstallations(call)
	}
	if call.method == http.MethodPost && len(segments) == 4 && segments[1] == "installations" && segments[3] == "access_tokens" {
		id, err := strconv.ParseInt(segments[2], 10, 64)
		if err != nil || id != call.app.app.InstallationID {
			return 0, nil, failure(http.StatusNotFound, "Not Found")
		}
		if missing := server.installationMissing(); missing != nil {
			return 0, nil, missing
		}
		var limit struct {
			RepositoryIDs []int64 `json:"repository_ids"`
		}
		if len(call.body) != 0 && json.Unmarshal(call.body, &limit) != nil {
			return 0, nil, failure(http.StatusBadRequest, "Problems parsing JSON")
		}
		for _, id := range limit.RepositoryIDs {
			if len(server.installedRepositories([]int64{id})) == 0 {
				return 0, nil, failure(http.StatusUnprocessableEntity, "There is at least one repository that does not exist or is not accessible to the parent installation.")
			}
		}
		expiresAt := server.now().Add(installationTokenLifetime)
		permissions := call.app.app.Permissions
		if permissions == nil {
			permissions = defaultPermissions
		}
		minted := fmt.Sprintf("ghs_fake_%s_%d", strings.ReplaceAll(call.app.app.Slug, "-", "_"), server.newID(tokenIDs))
		server.tokens[minted] = &token{app: call.app, expiresAt: expiresAt, repositories: limit.RepositoryIDs}
		return http.StatusCreated, map[string]any{
			"token": minted, "expires_at": expiresAt, "repository_selection": "selected",
			"permissions": permissions,
		}, nil
	}
	return 0, nil, failure(http.StatusNotFound, "Not Found")
}

// serveRepository answers the installation-token endpoints of the one
// repository and records successful mutations.
func (server *Server) serveRepository(call *request, path string) (int, any, *apiError) {
	segments := call.segments
	if len(segments) < 3 || segments[0] != "repos" || segments[1] != server.owner || segments[2] != server.repository {
		return 0, nil, failure(http.StatusNotFound, "Not Found")
	}
	status, result, answer := server.route(call, segments[3:])
	if call.path != "" {
		path = call.path
	}
	if answer == nil && call.method != http.MethodGet {
		server.logMutation(call.actor, call.method, path, call.details)
	}
	return status, result, answer
}

func (server *Server) route(call *request, rest []string) (int, any, *apiError) {
	get := call.method == http.MethodGet
	post := call.method == http.MethodPost
	switch {
	case len(rest) == 0 && get:
		return ok(server.repositoryPayload())
	case len(rest) == 2 && rest[0] == "commits" && get:
		sha := server.resolveRef(rest[1])
		if sha == "" {
			return 0, nil, failure(http.StatusNotFound, "No commit found for SHA: %s", rest[1])
		}
		return ok(server.commitPayload(sha))
	case len(rest) == 3 && rest[0] == "commits" && rest[2] == "check-runs" && get:
		return server.listCheckRuns(call, rest[1])
	case len(rest) == 1 && rest[0] == "activity" && get:
		return server.listActivity(call)
	case len(rest) == 3 && rest[0] == "commits" && rest[2] == "check-suites" && get:
		return server.listCheckSuites(rest[1])
	case len(rest) == 3 && rest[0] == "commits" && rest[2] == "statuses" && get:
		return server.listStatuses(rest[1])
	case len(rest) == 2 && rest[0] == "git" && rest[1] == "refs" && post:
		return server.createBranchAsApp(call)
	case len(rest) >= 4 && rest[0] == "git" && rest[1] == "refs" && rest[2] == "heads" && call.method == http.MethodDelete:
		return server.deleteBranchAsApp(call, strings.Join(rest[3:], "/"))
	case len(rest) >= 4 && rest[0] == "git" && rest[1] == "refs" && rest[2] == "heads" && call.method == http.MethodPatch:
		return server.updateBranchAsApp(call, strings.Join(rest[3:], "/"))
	case len(rest) == 2 && rest[0] == "git" && rest[1] == "blobs" && post:
		return server.createBlob(call)
	case len(rest) == 2 && rest[0] == "git" && rest[1] == "trees" && post:
		return server.createTree(call)
	case len(rest) == 2 && rest[0] == "git" && rest[1] == "commits" && post:
		return server.createGitCommit(call)
	case len(rest) >= 2 && rest[0] == "compare" && get:
		return server.compare(strings.Join(rest[1:], "/"))
	case len(rest) == 3 && rest[0] == "git" && rest[1] == "commits" && get:
		object, found := server.gitCommit(rest[2])
		if !found {
			return 0, nil, failure(http.StatusNotFound, "Not Found")
		}
		return ok(object)
	case len(rest) == 2 && rest[0] == "branches" && get:
		head, found := server.branches[rest[1]]
		if !found {
			return 0, nil, failure(http.StatusNotFound, "Branch not found")
		}
		_, protected := server.protections[rest[1]]
		return ok(map[string]any{"name": rest[1], "commit": map[string]any{"sha": head, "url": server.apiURL("/commits/" + head)}, "protected": protected})
	case len(rest) == 3 && rest[0] == "branches" && rest[2] == "protection" && get:
		return server.branchProtection(rest[1])
	case len(rest) == 3 && rest[0] == "rules" && rest[1] == "branches" && get:
		return ok(server.branchRules(rest[2]))
	case len(rest) >= 2 && rest[0] == "contents" && get:
		return server.serveContents(strings.Join(rest[1:], "/"), call.query.Get("ref"))
	case len(rest) >= 2 && rest[0] == "contents" && call.method == http.MethodPut:
		return server.writeContentsAsApp(call, strings.Join(rest[1:], "/"))
	case len(rest) == 1 && rest[0] == "labels" && get:
		labels := make([]any, 0, len(server.labels))
		for _, name := range server.labels {
			labels = append(labels, labelPayload(name))
		}
		return ok(labels)
	case len(rest) == 1 && rest[0] == "labels" && post:
		return server.createRepositoryLabel(call)
	case len(rest) == 3 && rest[0] == "collaborators" && rest[2] == "permission" && get:
		collaborator := server.accounts[rest[1]]
		if collaborator == nil || collaborator.permission == "" {
			return 0, nil, failure(http.StatusNotFound, "Not Found")
		}
		return ok(map[string]any{"permission": string(legacyPermission(collaborator.permission)), "role_name": string(collaborator.permission), "user": accountPayload(collaborator)})
	case len(rest) == 1 && rest[0] == "issues" && get:
		return server.listIssues(call)
	case len(rest) == 1 && rest[0] == "issues" && post:
		return server.createIssueAsApp(call)
	case len(rest) == 3 && rest[0] == "issues" && rest[1] == "comments":
		return server.routeComment(call, rest[2])
	case len(rest) >= 2 && rest[0] == "issues":
		target, answer := server.itemOf(rest[1], false)
		if answer != nil {
			return 0, nil, answer
		}
		return server.routeIssue(call, target, rest[2:])
	case len(rest) == 1 && rest[0] == "pulls" && get:
		return server.listPullRequests(call.query)
	case len(rest) == 1 && rest[0] == "pulls" && post:
		return server.openPullRequest(call)
	case len(rest) >= 2 && rest[0] == "pulls":
		target, answer := server.itemOf(rest[1], true)
		if answer != nil {
			return 0, nil, answer
		}
		return server.routePullRequest(call, target, rest[2:])
	}
	return 0, nil, failure(http.StatusNotFound, "Not Found")
}

func ok(value any) (int, any, *apiError) { return http.StatusOK, value, nil }

func (server *Server) itemOf(number string, pull bool) (*item, *apiError) {
	parsed, err := strconv.Atoi(number)
	found := server.items[parsed]
	if err != nil || found == nil || pull && found.pull == nil {
		return nil, failure(http.StatusNotFound, "Not Found")
	}
	return found, nil
}

func (server *Server) routeIssue(call *request, target *item, rest []string) (int, any, *apiError) {
	switch {
	case len(rest) == 0 && call.method == http.MethodGet:
		return ok(server.issuePayload(target))
	case len(rest) == 0 && call.method == http.MethodPatch:
		var input struct {
			State *string `json:"state"`
			Title *string `json:"title"`
			Body  *string `json:"body"`
		}
		decoder := json.NewDecoder(bytes.NewReader(call.body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || input.State == nil && input.Title == nil && input.Body == nil ||
			input.State != nil && *input.State != "open" && *input.State != "closed" {
			return 0, nil, failure(http.StatusUnprocessableEntity, "fakegithub models only the state, the title, and the body of an Issue update")
		}
		if input.Title != nil && strings.TrimSpace(*input.Title) == "" {
			return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: title can't be blank")
		}
		call.details = map[string]string{}
		server.setTexts(call.actor, target, input.Title, input.Body)
		if input.Body != nil {
			call.details["class"] = string(classify(*input.Body))
		}
		if input.State != nil {
			server.setState(call.actor, target, *input.State)
			call.details["state"] = *input.State
		}
		return ok(server.issuePayload(target))
	case len(rest) == 1 && rest[0] == "comments" && call.method == http.MethodGet:
		comments := make([]any, 0, len(target.comments))
		for _, posted := range target.comments {
			comments = append(comments, server.commentPayload(target, posted))
		}
		return ok(comments)
	case len(rest) == 1 && rest[0] == "comments" && call.method == http.MethodPost:
		var input struct {
			Body string `json:"body"`
		}
		if err := json.Unmarshal(call.body, &input); err != nil || strings.TrimSpace(input.Body) == "" {
			return 0, nil, failure(http.StatusUnprocessableEntity, "Body cannot be blank")
		}
		call.details = map[string]string{"class": string(classify(input.Body))}
		return http.StatusCreated, server.commentPayload(target, server.createComment(call.actor, target, input.Body)), nil
	case len(rest) == 1 && rest[0] == "labels" && call.method == http.MethodGet:
		return ok(server.labelsPayload(target))
	case len(rest) == 1 && rest[0] == "labels" && call.method == http.MethodPost:
		var input struct {
			Labels []string `json:"labels"`
		}
		if err := json.Unmarshal(call.body, &input); err != nil || len(input.Labels) == 0 {
			return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request")
		}
		for _, label := range input.Labels {
			if !validLabel(label) {
				return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid label %q", label)
			}
		}
		server.addLabels(call.actor, target, input.Labels)
		call.details = map[string]string{"labels": strings.Join(input.Labels, ",")}
		return ok(server.labelsPayload(target))
	case len(rest) == 1 && rest[0] == "sub_issues" && call.method == http.MethodGet:
		return server.listSubIssues(call, target)
	case len(rest) == 1 && rest[0] == "sub_issues" && call.method == http.MethodPost:
		return server.addSubIssue(call, target)
	case len(rest) == 1 && rest[0] == "parent" && call.method == http.MethodGet:
		if target.parent == nil {
			return 0, nil, failure(http.StatusNotFound, "Not Found")
		}
		return ok(server.issuePayload(target.parent))
	case len(rest) == 2 && rest[0] == "labels" && call.method == http.MethodDelete:
		if !server.removeLabel(call.actor, target, rest[1]) {
			return 0, nil, failure(http.StatusNotFound, "Label does not exist")
		}
		call.details = map[string]string{"labels": rest[1]}
		return ok(server.labelsPayload(target))
	}
	return 0, nil, failure(http.StatusNotFound, "Not Found")
}

// routeComment answers the endpoints of one Issue or Pull Request comment by
// its id. An edit or deletion records the identity-free path of the comments
// collection with the comment's marker class and the number of the Issue or
// Pull Request it belongs to, and emits issue_comment edited or deleted.
func (server *Server) routeComment(call *request, id string) (int, any, *apiError) {
	parsed, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 0, nil, failure(http.StatusNotFound, "Not Found")
	}
	target, index := server.commentOf(parsed)
	if index < 0 {
		return 0, nil, failure(http.StatusNotFound, "Not Found")
	}
	posted := target.comments[index]
	call.path = server.repositoryPath("/issues/comments")
	switch call.method {
	case http.MethodGet:
		return ok(server.commentPayload(target, posted))
	case http.MethodPatch:
		var input struct {
			Body string `json:"body"`
		}
		if err := json.Unmarshal(call.body, &input); err != nil || strings.TrimSpace(input.Body) == "" {
			return 0, nil, failure(http.StatusUnprocessableEntity, "Body cannot be blank")
		}
		call.details = server.editComment(call.actor, target, posted, input.Body)
		return ok(server.commentPayload(target, posted))
	case http.MethodDelete:
		call.details = server.deleteComment(call.actor, target, index)
		return http.StatusNoContent, nil, nil
	}
	return 0, nil, failure(http.StatusNotFound, "Not Found")
}

func (server *Server) routePullRequest(call *request, target *item, rest []string) (int, any, *apiError) {
	switch {
	case len(rest) == 0 && call.method == http.MethodGet:
		// The single Pull Request endpoint reports mergeability, which GitHub
		// has computed by the time anyone reads it in a scenario.
		payload := server.pullRequestPayload(target)
		if head := server.laggedHead(server.headLags, target); head != target.pull.headSHA {
			payload["head"].(map[string]any)["sha"] = head
		}
		payload["mergeable"], payload["merge_commit_sha"] = nil, nil
		if target.state == "open" {
			state, mergeable := server.mergeableState(target)
			if state == "behind" && server.blockedOverBehind && server.upToDate[target.pull.baseRef] {
				state = "blocked"
			}
			payload["mergeable"], payload["mergeable_state"] = mergeable, state
			if mergeable == true {
				payload["merge_commit_sha"] = server.testMerge(server.branches[target.pull.baseRef], target.pull.headSHA)
			}
		}
		return ok(payload)
	case len(rest) == 1 && rest[0] == "merge" && call.method == http.MethodPut:
		return server.mergeAsApp(call, target)
	case len(rest) == 1 && rest[0] == "files" && call.method == http.MethodGet:
		return ok(server.changedFiles(target))
	case len(rest) == 1 && rest[0] == "reviews" && call.method == http.MethodGet:
		reviews := make([]any, 0, len(target.pull.reviews))
		for _, submitted := range target.pull.reviews {
			reviews = append(reviews, server.reviewObject(target, submitted))
		}
		return ok(reviews)
	case len(rest) == 2 && rest[0] == "reviews" && call.method == http.MethodGet:
		submitted := server.reviewOf(target, rest[1])
		if submitted == nil {
			return 0, nil, failure(http.StatusNotFound, "Not Found")
		}
		return ok(server.reviewObject(target, submitted))
	case len(rest) == 3 && rest[0] == "reviews" && rest[2] == "comments" && call.method == http.MethodGet:
		submitted := server.reviewOf(target, rest[1])
		if submitted == nil {
			return 0, nil, failure(http.StatusNotFound, "Not Found")
		}
		comments := make([]any, 0, len(submitted.comments))
		for _, comment := range submitted.comments {
			// GitHub tells the lines and sides only in the list of all inline
			// comments of the Pull Request.
			payload := server.reviewCommentPayload(target, submitted, comment)
			for _, omitted := range []string{"line", "original_line", "start_line", "original_start_line", "side", "start_side", "subject_type"} {
				delete(payload, omitted)
			}
			comments = append(comments, payload)
		}
		return ok(comments)
	case len(rest) == 1 && rest[0] == "comments" && call.method == http.MethodGet:
		comments := []any{}
		for _, submitted := range target.pull.reviews {
			for _, comment := range submitted.comments {
				comments = append(comments, server.reviewCommentPayload(target, submitted, comment))
			}
		}
		return ok(comments)
	case len(rest) == 1 && rest[0] == "reviews" && call.method == http.MethodPost:
		var input struct {
			Body     string                `json:"body"`
			CommitID string                `json:"commit_id"`
			Event    githubapi.ReviewEvent `json:"event"`
			Comments []ReviewComment       `json:"comments"`
		}
		if err := json.Unmarshal(call.body, &input); err != nil {
			return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request")
		}
		inline, err := inlineComments(input.Comments)
		if err != nil {
			return 0, nil, failure(http.StatusUnprocessableEntity, "%v", err)
		}
		if input.CommitID == "" {
			input.CommitID = target.pull.headSHA
		}
		submitted, err := server.submitReview(call.actor, target, input.Event, input.Body, input.CommitID, inline...)
		if err != nil {
			return 0, nil, failure(http.StatusUnprocessableEntity, "%v", err)
		}
		call.details = map[string]string{"state": submitted.state}
		return ok(server.reviewObject(target, submitted))
	}
	return 0, nil, failure(http.StatusNotFound, "Not Found")
}

func (server *Server) listPullRequests(query url.Values) (int, any, *apiError) {
	head, base := query.Get("head"), query.Get("base")
	state := query.Get("state")
	if state == "" {
		state = "open"
	}
	pulls := []any{}
	for number := 1; number <= server.nextNumber; number++ {
		found := server.items[number]
		if found.pull == nil || state != "all" && found.state != state ||
			head != "" && head != server.owner+":"+found.pull.headRef || base != "" && base != found.pull.baseRef {
			continue
		}
		payload := server.pullRequestSimplePayload(found)
		if lagged := server.laggedHead(server.listLags, found); lagged != found.pull.headSHA {
			payload["head"].(map[string]any)["sha"] = lagged
		}
		pulls = append(pulls, payload)
	}
	return ok(pulls)
}

func (server *Server) openPullRequest(call *request) (int, any, *apiError) {
	var input struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Head  string `json:"head"`
		Base  string `json:"base"`
	}
	if err := json.Unmarshal(call.body, &input); err != nil || strings.TrimSpace(input.Title) == "" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request")
	}
	headSHA, headFound := server.branches[input.Head]
	baseSHA, baseFound := server.branches[input.Base]
	if !headFound || !baseFound || input.Head == input.Base {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: head and base must be different existing branches")
	}
	for number := 1; number <= server.nextNumber; number++ {
		if found := server.items[number]; found.pull != nil && found.state == "open" && found.pull.headRef == input.Head && found.pull.baseRef == input.Base {
			return 0, nil, failure(http.StatusUnprocessableEntity, "A pull request already exists for %s:%s.", server.owner, input.Head)
		}
	}
	server.nextNumber++
	opened := &item{
		number: server.nextNumber, id: server.newID(itemIDs), title: input.Title, body: input.Body, state: "open", author: call.actor, createdAt: server.commentTime(),
		pull: &pullRequest{headRef: input.Head, headSHA: headSHA, baseRef: input.Base, baseSHA: baseSHA},
	}
	server.items[opened.number] = opened
	server.emit("pull_request", "opened", call.actor, map[string]any{"number": opened.number, "pull_request": server.pullRequestPayload(opened)})
	call.details = map[string]string{"head": input.Head, "base": input.Base}
	return http.StatusCreated, server.pullRequestPayload(opened), nil
}

func (server *Server) createRepositoryLabel(call *request) (int, any, *apiError) {
	var input struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(call.body, &input); err != nil || !validLabel(input.Name) {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid label")
	}
	if server.hasRepositoryLabel(input.Name) {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: label already_exists")
	}
	server.labels = append(server.labels, input.Name)
	call.details = map[string]string{"labels": input.Name}
	server.emit("label", "created", call.actor, map[string]any{"label": labelPayload(input.Name)})
	return http.StatusCreated, labelPayload(input.Name), nil
}

// listCheckRuns answers the check runs of the commit ref names, in the
// order they were created, per_page at a time, 30 by default and at most
// 100, with a Link header to the next page, which GitHub links by the
// repository's ID.
func (server *Server) listCheckRuns(call *request, ref string) (int, any, *apiError) {
	sha := server.resolveRef(ref)
	if sha == "" {
		return 0, nil, failure(http.StatusNotFound, "No commit found for SHA: %s", ref)
	}
	perPage, page, answer := pageOf(call.query)
	if answer != nil {
		return 0, nil, answer
	}
	var listed []*checkRun
	for _, run := range server.checkRuns {
		if run.headSHA == sha {
			listed = append(listed, run)
		}
	}
	start := min((page-1)*perPage, len(listed))
	end := min(start+perPage, len(listed))
	if end < len(listed) {
		call.link = server.nextPage(fmt.Sprintf("/repositories/%d/commits/%s/check-runs", server.repositoryID, url.PathEscape(ref)), call.query, page)
	}
	runs := make([]any, 0, end-start)
	for _, run := range listed[start:end] {
		runs = append(runs, server.checkRunPayload(run))
	}
	return ok(map[string]any{"total_count": len(listed), "check_runs": runs})
}

func (server *Server) serveContents(path, ref string) (int, any, *apiError) {
	if !validPath(path) {
		return 0, nil, failure(http.StatusNotFound, "Not Found")
	}
	content, file, children, err := server.contents(path, ref)
	if err != nil {
		return 0, nil, failure(http.StatusNotFound, "Not Found")
	}
	if file {
		name := path[strings.LastIndex(path, "/")+1:]
		return ok(map[string]any{
			"type": "file", "path": path, "name": name, "sha": blobSHA(content), "encoding": "base64", "size": len(content),
			"content": base64.StdEncoding.EncodeToString([]byte(content)),
		})
	}
	entries := make([]any, 0, len(children))
	for _, child := range children {
		entries = append(entries, map[string]any{"type": child[1], "path": child[0], "name": child[0][strings.LastIndex(child[0], "/")+1:]})
	}
	return ok(entries)
}

// reviewOf returns the review of target whose ID is id, or nil.
func (server *Server) reviewOf(target *item, id string) *review {
	parsed, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil
	}
	index := slices.IndexFunc(target.pull.reviews, func(submitted *review) bool { return submitted.id == parsed })
	if index < 0 {
		return nil
	}
	return target.pull.reviews[index]
}
