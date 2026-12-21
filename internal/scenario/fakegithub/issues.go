package fakegithub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxIssueBody is GitHub's limit of an Issue body, in characters.
const maxIssueBody = 65_536

// List defaults and limits of GitHub's paginated REST collections.
const (
	defaultPerPage = 30
	maxPerPage     = 100
)

// pageOf returns the page size and the page of a list that query asks
// for: per_page items, 30 by default and at most 100, on page, the first
// by default.
func pageOf(query url.Values) (perPage, page int, answer *apiError) {
	perPage, page = defaultPerPage, 1
	if value := query.Get("per_page"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 {
			return 0, 0, failure(http.StatusUnprocessableEntity, "Validation Failed: per_page %q", value)
		}
		perPage = min(parsed, maxPerPage)
	}
	if value := query.Get("page"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 {
			return 0, 0, failure(http.StatusUnprocessableEntity, "Validation Failed: page %q", value)
		}
		page = parsed
	}
	return perPage, page, nil
}

// nextPage is the Link header of a list that query asked for, whose page
// is followed by another at path.
func (server *Server) nextPage(path string, query url.Values, page int) string {
	next := url.Values{}
	for parameter, values := range query {
		next[parameter] = slices.Clone(values)
	}
	next.Set("page", strconv.Itoa(page+1))
	return fmt.Sprintf(`<%s%s?%s>; rel="next"`, server.http.URL, path, next.Encode())
}

// createIssueAsApp answers POST /repos/{owner}/{repo}/issues for an App, as
// GitHub's REST API creates an Issue: a title that is not blank, an
// optional body of at most 65,536 characters, and the labels, which an App
// with Issue write access sets at creation, creating unknown repository
// labels. The fake models only these fields and refuses any other. The
// issues.opened delivery carries the labels, and an issues.labeled delivery
// follows for each, as on GitHub. The mutation is POST of the Issues
// collection with Details "labels" when labels were set.
func (server *Server) createIssueAsApp(call *request) (int, any, *apiError) {
	var input struct {
		Title  string   `json:"title"`
		Body   string   `json:"body"`
		Labels []string `json:"labels"`
	}
	decoder := json.NewDecoder(bytes.NewReader(call.body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "fakegithub models only the title, body, and labels of a new Issue")
	}
	if strings.TrimSpace(input.Title) == "" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: title can't be blank")
	}
	if utf8.RuneCountInString(input.Body) > maxIssueBody {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: body is too long (maximum is %d characters)", maxIssueBody)
	}
	for _, label := range input.Labels {
		if !validLabel(label) {
			return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid label %q", label)
		}
	}
	server.nextNumber++
	created := &item{number: server.nextNumber, id: server.newID(itemIDs), title: input.Title, body: input.Body, state: "open", author: call.actor, createdAt: server.commentTime()}
	for _, requested := range input.Labels {
		if label := server.repositoryLabel(requested); !slices.Contains(created.labels, label) {
			created.labels = append(created.labels, label)
		}
	}
	server.items[created.number] = created
	server.emit("issues", "opened", call.actor, map[string]any{"issue": server.issuePayload(created)})
	for _, label := range created.labels {
		server.emitItem(created, "labeled", call.actor, map[string]any{"label": labelPayload(label)})
	}
	if len(input.Labels) != 0 {
		call.details = map[string]string{"labels": strings.Join(input.Labels, ",")}
	}
	return http.StatusCreated, server.issuePayload(created), nil
}

// listIssues answers GET /repos/{owner}/{repo}/issues as GitHub's REST API
// lists a repository's Issues, Pull Requests included: by state (open by
// default, closed, or all), by creator login, and by labels that each
// listed Issue has, sorted by creation, newest first unless direction is
// asc, in pages of per_page (30 by default, at most 100) with a Link header
// to the next page. The fake models only these parameters and refuses any
// other, such as since, whose filter by update time it does not model.
func (server *Server) listIssues(call *request) (int, any, *apiError) {
	for parameter := range call.query {
		switch parameter {
		case "state", "creator", "labels", "sort", "direction", "per_page", "page":
		default:
			return 0, nil, failure(http.StatusUnprocessableEntity, "fakegithub does not model the Issue list parameter %s", parameter)
		}
	}
	state := call.query.Get("state")
	if state == "" {
		state = "open"
	}
	if state != "open" && state != "closed" && state != "all" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: state %q", state)
	}
	if sort := call.query.Get("sort"); sort != "" && sort != "created" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "fakegithub models only sort=created of the Issue list")
	}
	direction := call.query.Get("direction")
	if direction != "" && direction != "asc" && direction != "desc" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Validation Failed: direction %q", direction)
	}
	perPage, page, answer := pageOf(call.query)
	if answer != nil {
		return 0, nil, answer
	}
	var labels []string
	if value := call.query.Get("labels"); value != "" {
		labels = strings.Split(value, ",")
	}
	creator := call.query.Get("creator")
	var listed []*item
	for number := 1; number <= server.nextNumber; number++ {
		found := server.items[number]
		if state != "all" && found.state != state || creator != "" && !strings.EqualFold(found.author.login, creator) {
			continue
		}
		hasAll := true
		for _, label := range labels {
			hasAll = hasAll && slices.ContainsFunc(found.labels, func(has string) bool { return strings.EqualFold(has, strings.TrimSpace(label)) })
		}
		if hasAll {
			listed = append(listed, found)
		}
	}
	if direction != "asc" {
		slices.Reverse(listed)
	}
	start := min((page-1)*perPage, len(listed))
	end := min(start+perPage, len(listed))
	if end < len(listed) {
		call.link = server.nextPage(server.repositoryPath("/issues"), call.query, page)
	}
	issues := make([]any, 0, end-start)
	for _, found := range listed[start:end] {
		issues = append(issues, server.issuePayload(found))
	}
	return ok(issues)
}
