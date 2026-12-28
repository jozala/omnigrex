// Package fakegithub is the stateful in-memory GitHub of the phase-two
// scenario driver. It is test support and never imported by production code.
//
// One Server models one repository, to which AddRepository adds others of the
// same owner and Apps, with its default branch and other branches, commits whose contents are served at exact SHAs, Issues and Pull
// Requests sharing one number sequence, labels, comments, reviews, check runs,
// collaborator permissions, and the installations of GitHub Apps. The real
// github.APIClient reaches it through URL; installation tokens act as the
// App's bot account "<slug>[bot]" of type Bot, and an App's workspace
// publications push as that bot through Publisher. Humans act through the
// Server's methods. Every repository mutation, by a human or an App, is
// recorded in an ordered, normalized mutation log, and emits the signed
// webhook deliveries GitHub would send, which ProcessNext posts one at a time
// to the receiver. Token minting, reads, and webhook deliveries are not
// mutations.
//
// The Server is deterministic: identities, SHAs, delivery IDs, and timestamps
// derive only from the order of operations and the injected clock. Each kind
// of identity has its own sequence, so the mutation log never depends on
// token minting, reads, or unrelated objects.
package fakegithub

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// Permission is a collaborator's repository permission: a human's, or a bot's
// that AddAppCollaborator granted.
type Permission string

const (
	Read  Permission = "read"
	Write Permission = "write"
	// Maintain and Admin are the roles above write. GitHub's collaborator
	// permission endpoint reports a maintain collaborator's legacy
	// permission as write and the role as role_name maintain.
	Maintain Permission = "maintain"
	Admin    Permission = "admin"
)

// validPermission reports whether permission is a repository role the fake
// models.
func validPermission(permission Permission) bool {
	return permission == Read || permission == Write || permission == Maintain || permission == Admin
}

// legacyPermission is the permission field GitHub reports for a role: the
// legacy permission levels are read, write, and admin.
func legacyPermission(permission Permission) Permission {
	if permission == Maintain {
		return Write
	}
	return permission
}

// App is a GitHub App installed on the repository. The first configured App
// is the one whose installation the webhook deliveries name. Permissions
// are the installation permissions its tokens report; nil reports the
// fake's default set.
type App struct {
	Slug           string
	ID             int64
	InstallationID int64
	Permissions    map[string]string
}

// Config describes the repository and Apps of one Server.
type Config struct {
	Owner, Repository string
	RepositoryID      int64
	DefaultBranch     string
	// Files are the contents of the initial default-branch commit.
	Files         map[string]string
	Apps          []App
	WebhookSecret []byte
	// Now is the clock of timestamps and installation token expiry.
	Now func() time.Time
}

// User is a human account.
type User struct {
	ID    int64
	Login string
}

// Delivery is one webhook delivery the Server emitted.
type Delivery struct {
	ID, Event, Action string
	Payload           []byte
}

// Mutation is one normalized repository mutation: the acting login, the
// HTTP method, the unescaped REST path without query, and Details, its
// normalized semantic payload. A git push is recorded with method PUSH and
// the path of its branch ref. Paths carry no allocated object identity: a
// check-run update is PATCH of the check-runs collection, identified by its
// Details. Details keys are "labels" (label names in request order,
// comma-joined) for label additions and removals, "class" (the comment's
// marker class, never its text) for comments, together with "number" (the
// Issue or Pull Request a comment is on) for comment edits and deletions,
// which are PATCH and DELETE of the comments collection, "state" for reviews and for
// Issue state changes, "head" and "base" for opened Pull Requests, "name",
// "head_sha", "status", and "conclusion" for check runs, the last three
// also for check suites, "branch",
// "before", and "after" for pushes, whose before is the zero SHA when the
// push creates the branch, "sha" and "merge_method" for merges, "branch"
// for branch deletions, "branch" and "sha" for branch creations, and
// "branch", "path", and "message" for file writes through the contents
// API; other mutations have no Details.
type Mutation struct {
	Actor, Method, Path string
	Details             map[string]string
}

// CommentClass classifies a comment by its Omnigrex markers.
type CommentClass string

const (
	// CommentUnmarked has no Omnigrex marker.
	CommentUnmarked CommentClass = "unmarked"
	// CommentOmnigrex has only valid Omnigrex markers.
	CommentOmnigrex CommentClass = "omnigrex"
	// CommentUntrusted has a malformed Omnigrex-like marker.
	CommentUntrusted CommentClass = "untrusted"
)

// ProjectedComment is a comment's author and marker class.
type ProjectedComment struct {
	Author string
	Class  CommentClass
}

// ProjectedReview is a submitted review.
type ProjectedReview struct{ Author, State, CommitID string }

// ProjectedCheckRun is a check run.
type ProjectedCheckRun struct{ HeadSHA, Name, Status, Conclusion string }

// ProjectedIssue is an Issue with its sorted labels and ordered comments.
type ProjectedIssue struct {
	Number   int
	State    string
	Labels   []string
	Comments []ProjectedComment
}

// ProjectedPullRequest is a Pull Request with its sorted labels, ordered
// comments, and ordered reviews.
type ProjectedPullRequest struct {
	Number                             int
	State, Author, Head, HeadSHA, Base string
	Merged                             bool
	Labels                             []string
	Comments                           []ProjectedComment
	Reviews                            []ProjectedReview
}

// Projection is the semantic state of the repository: Issues and Pull
// Requests by number, and check runs in creation order.
type Projection struct {
	Issues       []ProjectedIssue
	PullRequests []ProjectedPullRequest
	CheckRuns    []ProjectedCheckRun
}

// sequence is a kind of allocated object identity. Each kind counts on its
// own, so no identity depends on token minting or on objects of another kind.
type sequence int

const (
	accountIDs sequence = iota
	itemIDs
	commentIDs
	reviewIDs
	checkRunIDs
	tokenIDs
	reviewCommentIDs
	checkSuiteIDs
	activityIDs
	sequenceKinds
)

// sequenceBase keeps the identities of different kinds apart.
var sequenceBase = [sequenceKinds]int64{
	accountIDs: 1000, itemIDs: 2_000_000, commentIDs: 3_000_000, reviewIDs: 4_000_000, checkRunIDs: 5_000_000,
	checkSuiteIDs: 6_000_000, reviewCommentIDs: 7_000_000, activityIDs: 8_000_000,
}

// ciLogin is the bot account that reports check runs.
const ciLogin = "github-actions[bot]"

const (
	htmlBase = "https://github.com"
	apiBase  = "https://api.github.com"
)

type account struct {
	id         int64
	login      string
	kind       string
	permission Permission
}

type installation struct {
	app App
	bot *account
}

type token struct {
	app       *installation
	expiresAt time.Time
	// repositories are the IDs that the token is limited to, or empty.
	repositories []int64
}

type comment struct {
	id        int64
	body      string
	author    *account
	createdAt time.Time
	updatedAt time.Time
}

type review struct {
	id          int64
	state       string
	body        string
	commitID    string
	author      *account
	submittedAt time.Time
	// comments are the review's inline comments, in the order submitted.
	comments []*reviewComment
}

// ReviewComment is one inline comment of a review that a human or an App
// submits (SubmitInlineReview, BotReview): its body on line Line of the file
// at Path in the reviewed commit, or on the lines from StartLine to Line when
// StartLine is set, on Side of the diff, LEFT or RIGHT, which is RIGHT by
// default.
type ReviewComment struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	Line      int    `json:"line"`
	Side      string `json:"side"`
	Body      string `json:"body"`
	// StartSide is the side of StartLine, by default Side.
	StartSide string `json:"start_side"`
	// SubjectType is "file" for a comment on the whole file, which names no
	// line, and by default "line".
	SubjectType string `json:"subject_type"`
}

// reviewComment is one recorded inline review comment.
type reviewComment struct {
	id        int64
	path      string
	startLine int
	startSide string
	line      int
	file      bool
	side      string
	body      string
	createdAt time.Time
}

type pullRequest struct {
	retainedMerge    string
	headRef, headSHA string
	baseRef, baseSHA string
	reviews          []*review
	merged           bool
	mergedAt         time.Time
}

// item is an Issue or, with pull set, a Pull Request.
type item struct {
	number    int
	id        int64
	title     string
	body      string
	state     string
	author    *account
	labels    []string
	assignees []*account
	comments  []*comment
	pull      *pullRequest
	createdAt time.Time
	// updatedAt is when the item last changed (emitItem), or got a comment
	// or a change of one, or the zero value for one that never did since it
	// was created.
	updatedAt time.Time
	// parent is the Issue whose sub-issue this Issue is, and subIssues
	// are this Issue's sub-issues in the order they were added.
	parent    *item
	subIssues []*item
}

type checkRun struct {
	id          int64
	app         int64
	headSHA     string
	name        string
	status      string
	conclusion  string
	startedAt   time.Time
	completedAt *time.Time
}

// Server is the fake GitHub. Its methods are safe for concurrent use.
type Server struct {
	owner, repository string
	repositoryID      int64
	defaultBranch     string
	secret            []byte
	now               func() time.Time
	// commentNow is the clock of comment times, now unless a target
	// stamps comments with its own clock (UseCommentClock).
	commentNow func() time.Time
	http       *httptest.Server

	mutex         sync.Mutex
	accounts      map[string]*account
	installations []*installation
	tokens        map[string]*token
	sequences     [sequenceKinds]int64
	nextNumber    int
	items         map[int]*item
	labels        []string
	commits       map[string]*commit
	commitCount   int
	// merges are the test merge commits of open Pull Requests by SHA, with
	// their base and head parents.
	merges   map[string][2]string
	branches map[string]string
	// protections are the required status checks of the protected
	// branches by name.
	protections map[string][]RequiredCheck
	// rules are the effective ruleset rules of branches by name.
	rules map[string][]RulesetRule
	// upToDate are the branches whose required status checks require
	// head branches to be up to date with them before merging.
	upToDate map[string]bool
	// blockedOverBehind makes a behind head on a branch of upToDate read
	// as blocked (ReportBlockedOverBehind).
	blockedOverBehind bool
	// referencesStayOpen makes merges close no referenced Issue
	// (KeepReferencedIssuesOpen).
	referencesStayOpen bool
	// mergeability is the mergeable state a scenario set for an open Pull
	// Request by number, for the head it was set on.
	mergeability map[int]mergeability
	// headLags are the stale heads that reads of a Pull Request by number
	// still report after its head moved (LagPullRequestHead).
	headLags map[int]*headLag
	// listLags are the stale heads that lists of Pull Requests still
	// report after a head moved (LagPullRequestListHead).
	listLags map[int]*headLag
	// reportsPatches makes the files of a Pull Request carry their patch
	// (ReportPatches).
	reportsPatches bool
	// blobs and trees are the git data API's objects by SHA (gitdata.go).
	blobs       map[string]string
	trees       map[string]map[string]string
	checkRuns   []*checkRun
	checkSuites []*checkSuite
	activities  []*activity
	// activityShown, when set, is how many recorded activities the
	// repository activity serves (DelayActivity).
	activityShown *int
	statuses      []*commitStatus
	mutations     []Mutation
	requests      []Request
	deliveries    []Delivery
	delivered     int
	receiver      http.Handler
	faults        []*injectedFault
	hooks         []callHook

	// added are the Servers of the further repositories that AddRepository
	// added to this one, and first is the Server that this one was added
	// to as its ordinal-th, nil for the first repository.
	added   []*Server
	first   *Server
	ordinal int
	// uninstalled is set while the repository is not in the installations of
	// the Apps (SetRepositoryInstalled). The first Server reads that of the
	// added ones, whose mutex it must not take.
	uninstalled atomic.Bool
	// installationState is what the owner last did with the installations, ""
	// while they are as New made them. Only the first Server's counts.
	installationState InstallationChange
}

// New validates config, records the initial default-branch commit, and starts
// the HTTP API.
func New(config Config) (*Server, error) {
	if !validName(config.Owner) || !validName(config.Repository) || config.RepositoryID <= 0 {
		return nil, errors.New("fakegithub: repository owner, name, and ID are required")
	}
	if !validBranch(config.DefaultBranch) {
		return nil, fmt.Errorf("fakegithub: invalid default branch %q", config.DefaultBranch)
	}
	if len(config.Apps) == 0 || len(config.WebhookSecret) == 0 || config.Now == nil {
		return nil, errors.New("fakegithub: at least one App, a webhook secret, and a clock are required")
	}
	server := &Server{
		owner: config.Owner, repository: config.Repository, repositoryID: config.RepositoryID,
		defaultBranch: config.DefaultBranch, secret: slices.Clone(config.WebhookSecret), now: config.Now,
		accounts: map[string]*account{}, tokens: map[string]*token{},
		items: map[int]*item{}, commits: map[string]*commit{}, merges: map[string][2]string{}, branches: map[string]string{},
		protections: map[string][]RequiredCheck{},
		rules:       map[string][]RulesetRule{}, upToDate: map[string]bool{}, mergeability: map[int]mergeability{}, headLags: map[int]*headLag{}, listLags: map[int]*headLag{},
		blobs: map[string]string{}, trees: map[string]map[string]string{},
	}
	for _, app := range config.Apps {
		if !validName(app.Slug) || app.ID <= 0 || app.InstallationID <= 0 {
			return nil, fmt.Errorf("fakegithub: invalid App %+v", app)
		}
		for _, existing := range server.installations {
			if existing.app.Slug == app.Slug || existing.app.ID == app.ID || existing.app.InstallationID == app.InstallationID {
				return nil, fmt.Errorf("fakegithub: duplicate App %+v", app)
			}
		}
		server.installations = append(server.installations, &installation{app: app, bot: server.addAccount(app.Slug+"[bot]", "Bot", "")})
	}
	server.addAccount(ciLogin, "Bot", "")
	for path := range config.Files {
		if !validPath(path) {
			return nil, fmt.Errorf("fakegithub: invalid initial file path %q", path)
		}
	}
	server.branches[server.defaultBranch] = server.recordCommit("", config.Files)
	server.recordActivity(nil, server.defaultBranch, zeroSHA, server.branches[server.defaultBranch], "branch_creation")
	server.http = httptest.NewServer(http.HandlerFunc(server.serveAll))
	return server, nil
}

// Close stops the HTTP API.
func (server *Server) Close() {
	for _, added := range server.addedRepositories() {
		added.Close()
	}
	server.http.Close()
}

// URL is the base URL of the HTTP API for github.NewAPIClient.
func (server *Server) URL() string { return server.http.URL }

// Client is an HTTP client for the API that keeps its connections until Close. Those
// of http.DefaultClient end whenever any other fake GitHub of the test process closes,
// so that parallel scenarios would open thousands of them.
func (server *Server) Client() *http.Client { return server.http.Client() }

// AppJWT returns the App JWT of slug that the API accepts for App endpoints.
// An unknown slug yields a JWT the API rejects.
func (server *Server) AppJWT(slug string) string { return "fake-app-jwt." + slug }

// App returns the configured App of slug.
func (server *Server) App(slug string) (App, bool) {
	for _, installed := range server.installations {
		if installed.app.Slug == slug {
			return installed.app, true
		}
	}
	return App{}, false
}

// AddUser adds a human collaborator with permission. An invalid or
// duplicate login is a programming error of the scenario and panics.
func (server *Server) AddUser(login string, permission Permission) User {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if !validName(login) || strings.HasSuffix(login, "[bot]") || server.accounts[login] != nil {
		panic(fmt.Sprintf("fakegithub: invalid or duplicate user %q", login))
	}
	if !validPermission(permission) {
		panic(fmt.Sprintf("fakegithub: invalid permission %q", permission))
	}
	added := server.addAccount(login, "User", permission)
	return User{ID: added.id, Login: added.login}
}

// AddAppCollaborator makes the bot account of the installed App slug a
// repository collaborator with permission, as a repository can grant a bot
// account write access: the collaborator permission API then reports the
// bot's permission as it reports a human's. The bot stays a Bot, never a
// User.
func (server *Server) AddAppCollaborator(slug string, permission Permission) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if !validPermission(permission) {
		return fmt.Errorf("fakegithub: invalid permission %q", permission)
	}
	for _, installed := range server.installations {
		if installed.app.Slug == slug {
			installed.bot.permission = permission
			return nil
		}
	}
	return fmt.Errorf("fakegithub: unknown App %q", slug)
}

// addAccount registers an account. Callers hold the mutex or construct.
func (server *Server) addAccount(login, kind string, permission Permission) *account {
	added := &account{id: server.newID(accountIDs), login: login, kind: kind, permission: permission}
	server.accounts[login] = added
	return added
}

// newID allocates the next identity of kind. Callers hold the mutex or
// construct.
func (server *Server) newID(kind sequence) int64 {
	if server.first != nil {
		return server.sharedID(kind)
	}
	server.sequences[kind]++
	return sequenceBase[kind] + server.sequences[kind]
}

// human resolves the account of a human collaborator: a User, or an
// Organization that AddOrganization added. Callers hold the mutex.
func (server *Server) human(user User) (*account, error) {
	found := server.accounts[user.Login]
	if found == nil || found.kind != "User" && found.kind != "Organization" || found.id != user.ID {
		return nil, fmt.Errorf("fakegithub: unknown user %+v", user)
	}
	return found, nil
}

// CreateIssue opens an Issue as user and returns its number.
func (server *Server) CreateIssue(user User, title, body string) (int, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	author, err := server.human(user)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(title) == "" {
		return 0, errors.New("fakegithub: Issue title is required")
	}
	created := server.createIssue(author, title, body)
	server.logMutation(author, http.MethodPost, server.repositoryPath("/issues"), nil)
	return created.number, nil
}

// AddLabel adds label to the Issue or Pull Request number as user.
func (server *Server) AddLabel(user User, number int, label string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil {
		return fmt.Errorf("fakegithub: no Issue or Pull Request #%d", number)
	}
	if !validLabel(label) {
		return fmt.Errorf("fakegithub: invalid label %q", label)
	}
	server.addLabels(actor, target, []string{label})
	server.logMutation(actor, http.MethodPost, server.repositoryPath(fmt.Sprintf("/issues/%d/labels", number)), map[string]string{"labels": label})
	return nil
}

// RemoveLabel removes label from the Issue or Pull Request number as user,
// as DELETE /repos/{owner}/{repo}/issues/{number}/labels/{name} does. An
// absent label is an error and changes nothing.
func (server *Server) RemoveLabel(user User, number int, label string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil {
		return fmt.Errorf("fakegithub: no Issue or Pull Request #%d", number)
	}
	if !server.removeLabel(actor, target, label) {
		return fmt.Errorf("fakegithub: #%d has no label %q", number, label)
	}
	server.logMutation(actor, http.MethodDelete, server.repositoryPath(fmt.Sprintf("/issues/%d/labels/%s", number, label)), map[string]string{"labels": label})
	return nil
}

// CreateLabel creates the repository label name as user, as POST
// /repos/{owner}/{repo}/labels does: a name that differs from an existing
// label only in case already exists, so it is an error and changes nothing.
func (server *Server) CreateLabel(user User, name string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	if !validLabel(name) {
		return fmt.Errorf("fakegithub: invalid label %q", name)
	}
	if server.hasRepositoryLabel(name) {
		return fmt.Errorf("fakegithub: the label %q already exists", name)
	}
	server.labels = append(server.labels, name)
	server.emit("label", "created", actor, map[string]any{"label": labelPayload(name)})
	server.logMutation(actor, http.MethodPost, server.repositoryPath("/labels"), map[string]string{"labels": name})
	return nil
}

// hasRepositoryLabel reports whether the repository has a label of name, in
// any case. Callers hold the mutex.
func (server *Server) hasRepositoryLabel(name string) bool {
	return slices.ContainsFunc(server.labels, func(label string) bool { return strings.EqualFold(label, name) })
}

// Assign assigns the Issue or Pull Request number to assignee as user, as
// POST /repos/{owner}/{repo}/issues/{number}/assignees does.
func (server *Server) Assign(user, assignee User, number int) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	assigned, err := server.human(assignee)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil {
		return fmt.Errorf("fakegithub: no Issue or Pull Request #%d", number)
	}
	// The request body names its assignees as an array.
	body, err := json.Marshal([]string{assigned.login})
	if err != nil {
		return err
	}
	if !slices.Contains(target.assignees, assigned) {
		target.assignees = append(target.assignees, assigned)
		server.emitItem(target, "assigned", actor, map[string]any{"assignee": accountPayload(assigned)})
	}
	server.logMutation(actor, http.MethodPost, server.repositoryPath(fmt.Sprintf("/issues/%d/assignees", number)), map[string]string{"assignees": string(body)})
	return nil
}

// Comment comments on the Issue or Pull Request number as user.
func (server *Server) Comment(user User, number int, body string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	author, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil {
		return fmt.Errorf("fakegithub: no Issue or Pull Request #%d", number)
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("fakegithub: comment body is required")
	}
	server.createComment(author, target, body)
	server.logMutation(author, http.MethodPost, server.repositoryPath(fmt.Sprintf("/issues/%d/comments", number)), map[string]string{"class": string(classify(body))})
	return nil
}

// EditComment replaces the body of the Issue or Pull Request comment id as
// user, as a human edits it on GitHub. The mutation is the one of an edit
// through the REST API (routeComment).
func (server *Server) EditComment(user User, id int64, body string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target, index := server.commentOf(id)
	if index < 0 {
		return fmt.Errorf("fakegithub: no comment %d", id)
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("fakegithub: comment body is required")
	}
	details := server.editComment(actor, target, target.comments[index], body)
	server.logMutation(actor, http.MethodPatch, server.repositoryPath("/issues/comments"), details)
	return nil
}

// DeleteComment deletes the Issue or Pull Request comment id as user, as a
// human deletes it on GitHub. The mutation is the one of a deletion through
// the REST API (routeComment).
func (server *Server) DeleteComment(user User, id int64) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target, index := server.commentOf(id)
	if index < 0 {
		return fmt.Errorf("fakegithub: no comment %d", id)
	}
	details := server.deleteComment(actor, target, index)
	server.logMutation(actor, http.MethodDelete, server.repositoryPath("/issues/comments"), details)
	return nil
}

// CloseIssue closes the open Issue number as user.
func (server *Server) CloseIssue(user User, number int) error {
	return server.changeIssueState(user, number, "closed")
}

// ReopenIssue reopens the closed Issue number as user.
func (server *Server) ReopenIssue(user User, number int) error {
	return server.changeIssueState(user, number, "open")
}

// EditIssueBody replaces the description of the Issue number as user, as a
// human edits it on GitHub. The mutation's Details carry the marker class of
// the new body, never its text.
func (server *Server) EditIssueBody(user User, number int, body string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull != nil {
		return fmt.Errorf("fakegithub: no Issue #%d", number)
	}
	server.setBody(actor, target, body)
	server.logMutation(actor, http.MethodPatch, server.repositoryPath(fmt.Sprintf("/issues/%d", number)), map[string]string{"class": string(classify(body))})
	return nil
}

// EditPullRequestBody replaces the description of the Pull Request number as
// user, as a human edits it on GitHub, with whatever marker it carried.
func (server *Server) EditPullRequestBody(user User, number int, body string) error {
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
	server.setBody(actor, target, body)
	server.logMutation(actor, http.MethodPatch, server.repositoryPath(fmt.Sprintf("/pulls/%d", number)), map[string]string{"class": string(classify(body))})
	return nil
}

// EditIssueTitle renames the Issue number as user, as a human edits its
// title on GitHub.
func (server *Server) EditIssueTitle(user User, number int, title string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull != nil {
		return fmt.Errorf("fakegithub: no Issue #%d", number)
	}
	if strings.TrimSpace(title) == "" {
		return errors.New("fakegithub: Issue title is required")
	}
	if from := target.title; from != title {
		target.title = title
		server.emitItem(target, "edited", actor, map[string]any{"changes": map[string]any{"title": map[string]any{"from": from}}})
	}
	server.logMutation(actor, http.MethodPatch, server.repositoryPath(fmt.Sprintf("/issues/%d", number)), nil)
	return nil
}

func (server *Server) changeIssueState(user User, number int, state string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	actor, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull != nil {
		return fmt.Errorf("fakegithub: no Issue #%d", number)
	}
	if target.state == state {
		return fmt.Errorf("fakegithub: Issue #%d is already %s", number, state)
	}
	server.setState(actor, target, state)
	server.logMutation(actor, http.MethodPatch, server.repositoryPath(fmt.Sprintf("/issues/%d", number)), map[string]string{"state": state})
	return nil
}

// BotComment comments body on the Issue or Pull Request number as the bot of
// the App slug, as the App's own REST call would.
func (server *Server) BotComment(slug string, number int, body string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	var bot *account
	for _, installed := range server.installations {
		if installed.app.Slug == slug {
			bot = installed.bot
		}
	}
	if bot == nil {
		return fmt.Errorf("fakegithub: unknown App %q", slug)
	}
	target := server.items[number]
	if target == nil {
		return fmt.Errorf("fakegithub: no Issue or Pull Request #%d", number)
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("fakegithub: comment body is required")
	}
	server.createComment(bot, target, body)
	server.logMutation(bot, http.MethodPost, server.repositoryPath(fmt.Sprintf("/issues/%d/comments", number)), map[string]string{"class": string(classify(body))})
	return nil
}

// BotIssue opens an Issue as the bot of the App slug, as the App's own REST
// call would, and returns its number.
func (server *Server) BotIssue(slug, title, body string) (int, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	index := slices.IndexFunc(server.installations, func(installed *installation) bool { return installed.app.Slug == slug })
	if index < 0 {
		return 0, fmt.Errorf("fakegithub: unknown App %q", slug)
	}
	if strings.TrimSpace(title) == "" {
		return 0, errors.New("fakegithub: Issue title is required")
	}
	bot := server.installations[index].bot
	created := server.createIssue(bot, title, body)
	server.logMutation(bot, http.MethodPost, server.repositoryPath("/issues"), nil)
	return created.number, nil
}

// SubmitReview submits a review of Pull Request number's current head as user.
func (server *Server) SubmitReview(user User, number int, event githubapi.ReviewEvent, body string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	author, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull == nil {
		return fmt.Errorf("fakegithub: no Pull Request #%d", number)
	}
	submitted, err := server.submitReview(author, target, event, body, target.pull.headSHA)
	if err != nil {
		return err
	}
	server.logMutation(author, http.MethodPost, server.repositoryPath(fmt.Sprintf("/pulls/%d/reviews", number)), map[string]string{"state": submitted.state})
	return nil
}

// SubmitInlineReview submits a review of Pull Request number's current head
// as user, with its inline comments, as one review with comments is
// submitted on GitHub: the review's webhook follows, and the comments are
// read through the review comment endpoints.
func (server *Server) SubmitInlineReview(user User, number int, event githubapi.ReviewEvent, body string, comments ...ReviewComment) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	author, err := server.human(user)
	if err != nil {
		return err
	}
	target := server.items[number]
	if target == nil || target.pull == nil {
		return fmt.Errorf("fakegithub: no Pull Request #%d", number)
	}
	inline, err := inlineComments(comments)
	if err != nil {
		return err
	}
	submitted, err := server.submitReview(author, target, event, body, target.pull.headSHA, inline...)
	if err != nil {
		return err
	}
	server.logMutation(author, http.MethodPost, server.repositoryPath(fmt.Sprintf("/pulls/%d/reviews", number)), map[string]string{"state": submitted.state})
	return nil
}

// SetCheckRun creates or updates the check run name of commit headSHA as the
// CI bot, produced by the GitHub Actions App. Its conclusion is required
// exactly when status is completed.
func (server *Server) SetCheckRun(headSHA, name, status, conclusion string) error {
	return server.SetAppCheckRun(ActionsAppID, headSHA, name, status, conclusion)
}

// ActionsAppID is the ID of the GitHub Actions App, which produces the check
// runs SetCheckRun sets.
const ActionsAppID int64 = 15368

// SetAppCheckRun creates or updates the check run name of commit headSHA
// that the GitHub App app produces, as SetCheckRun does for GitHub Actions:
// check runs of different Apps with one name are different check runs.
func (server *Server) SetAppCheckRun(app int64, headSHA, name, status, conclusion string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if app <= 0 {
		return fmt.Errorf("fakegithub: invalid App ID %d", app)
	}
	if _, merge := server.merges[headSHA]; server.commits[headSHA] == nil && !merge {
		return fmt.Errorf("fakegithub: unknown commit %q", headSHA)
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("fakegithub: check run name is required")
	}
	switch status {
	case "queued", "in_progress":
		if conclusion != "" {
			return errors.New("fakegithub: only a completed check run has a conclusion")
		}
	case "completed":
		switch conclusion {
		case "success", "failure", "neutral", "cancelled", "skipped", "timed_out", "action_required":
		default:
			return fmt.Errorf("fakegithub: invalid check run conclusion %q", conclusion)
		}
	default:
		return fmt.Errorf("fakegithub: invalid check run status %q", status)
	}
	ci := server.accounts[ciLogin]
	var run *checkRun
	for _, existing := range server.checkRuns {
		if existing.headSHA == headSHA && existing.name == name && existing.app == app {
			run = existing
		}
	}
	created := run == nil
	method := http.MethodPatch
	if created {
		run = &checkRun{id: server.newID(checkRunIDs), app: app, headSHA: headSHA, name: name, startedAt: server.now()}
		server.checkRuns = append(server.checkRuns, run)
		method = http.MethodPost
	}
	server.logMutation(ci, method, server.repositoryPath("/check-runs"), map[string]string{
		"name": name, "head_sha": headSHA, "status": status, "conclusion": conclusion,
	})
	run.status, run.conclusion, run.completedAt = status, conclusion, nil
	if status == "completed" {
		completed := server.now()
		run.completedAt = &completed
		server.emit("check_run", "completed", ci, map[string]any{"check_run": server.checkRunPayload(run)})
	} else if created {
		server.emit("check_run", "created", ci, map[string]any{"check_run": server.checkRunPayload(run)})
	}
	return nil
}

// Deliveries returns every emitted webhook delivery in order.
func (server *Server) Deliveries() []Delivery {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	deliveries := make([]Delivery, len(server.deliveries))
	for index, delivery := range server.deliveries {
		delivery.Payload = slices.Clone(delivery.Payload)
		deliveries[index] = delivery
	}
	return deliveries
}

// Mutations returns the ordered mutation log.
func (server *Server) Mutations() []Mutation {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	mutations := make([]Mutation, len(server.mutations))
	for index, mutation := range server.mutations {
		mutation.Details = maps.Clone(mutation.Details)
		mutations[index] = mutation
	}
	return mutations
}

// Request is one REST call of an App on the repository, read or mutation,
// by the bot login of the App whose installation token made it, its method,
// and its request path without the query.
type Request struct {
	Actor, Method, Path string
}

// Requests returns every REST call the Apps made on the repository so far,
// in order, so a scenario can count the reads a behavior costs.
func (server *Server) Requests() []Request {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	return slices.Clone(server.requests)
}

// Projection returns the semantic state of the repository.
func (server *Server) Projection() Projection {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	var projection Projection
	for number := 1; number <= server.nextNumber; number++ {
		found := server.items[number]
		comments := make([]ProjectedComment, 0, len(found.comments))
		for _, posted := range found.comments {
			comments = append(comments, ProjectedComment{Author: posted.author.login, Class: classify(posted.body)})
		}
		labels := slices.Sorted(slices.Values(found.labels))
		if found.pull == nil {
			projection.Issues = append(projection.Issues, ProjectedIssue{Number: number, State: found.state, Labels: labels, Comments: comments})
			continue
		}
		reviews := make([]ProjectedReview, 0, len(found.pull.reviews))
		for _, submitted := range found.pull.reviews {
			reviews = append(reviews, ProjectedReview{Author: submitted.author.login, State: submitted.state, CommitID: submitted.commitID})
		}
		projection.PullRequests = append(projection.PullRequests, ProjectedPullRequest{
			Number: number, State: found.state, Author: found.author.login, Head: found.pull.headRef, HeadSHA: found.pull.headSHA,
			Base: found.pull.baseRef, Merged: found.pull.merged, Labels: labels, Comments: comments, Reviews: reviews,
		})
	}
	for _, run := range server.checkRuns {
		projection.CheckRuns = append(projection.CheckRuns, ProjectedCheckRun{HeadSHA: run.headSHA, Name: run.name, Status: run.status, Conclusion: run.conclusion})
	}
	return projection
}

func classify(body string) CommentClass {
	inspection := githubapi.InspectMarkers(body)
	switch {
	case inspection.Untrusted:
		return CommentUntrusted
	case len(inspection.Markers) != 0:
		return CommentOmnigrex
	default:
		return CommentUnmarked
	}
}

// createIssue records a new Issue. Callers hold the mutex.
func (server *Server) createIssue(author *account, title, body string) *item {
	server.nextNumber++
	created := &item{number: server.nextNumber, id: server.newID(itemIDs), title: title, body: body, state: "open", author: author, createdAt: server.commentTime()}
	server.items[created.number] = created
	server.emit("issues", "opened", author, map[string]any{"issue": server.issuePayload(created)})
	return created
}

// addLabels adds the labels target does not have yet, creating unknown
// repository labels as GitHub does. GitHub names a repository label
// case-insensitively: a label that differs from an existing one only in case
// is that label, so the Issue gets the repository's label, spelt as the
// repository spells it. Callers hold the mutex.
func (server *Server) addLabels(actor *account, target *item, labels []string) {
	for _, requested := range labels {
		label := server.repositoryLabel(requested)
		if slices.Contains(target.labels, label) {
			continue
		}
		target.labels = append(target.labels, label)
		server.emitItem(target, "labeled", actor, map[string]any{"label": labelPayload(label)})
	}
}

// repositoryLabel returns the repository's label of name, matched
// case-insensitively as GitHub matches it, and creates it as name when the
// repository has none. Callers hold the mutex.
func (server *Server) repositoryLabel(name string) string {
	if index := slices.IndexFunc(server.labels, func(label string) bool { return strings.EqualFold(label, name) }); index >= 0 {
		return server.labels[index]
	}
	server.labels = append(server.labels, name)
	return name
}

// setState moves target to state, open or closed, and emits closed or
// reopened. A target already in state changes nothing, as on GitHub.
// Callers hold the mutex.
func (server *Server) setState(actor *account, target *item, state string) {
	if target.state == state {
		return
	}
	target.state = state
	action := "closed"
	if state == "open" {
		action = "reopened"
	}
	server.emitItem(target, action, actor, map[string]any{})
}

// setBody replaces the body of target and emits edited with the former
// body as its changes. A body that does not change emits nothing. Callers
// hold the mutex.
func (server *Server) setBody(actor *account, target *item, body string) {
	if target.body == body {
		return
	}
	from := target.body
	target.body = body
	server.emitItem(target, "edited", actor, map[string]any{"changes": map[string]any{"body": map[string]any{"from": from}}})
}

// removeLabel removes label from target. Callers hold the mutex.
func (server *Server) removeLabel(actor *account, target *item, label string) bool {
	index := slices.Index(target.labels, label)
	if index < 0 {
		return false
	}
	target.labels = slices.Delete(target.labels, index, index+1)
	server.emitItem(target, "unlabeled", actor, map[string]any{"label": labelPayload(label)})
	return true
}

// commentTime is the time of a comment posted now, or of an Issue or Pull
// Request created now, which GitHub stamps with the same clock. Callers
// hold the mutex.
func (server *Server) commentTime() time.Time {
	if server.commentNow != nil {
		return server.commentNow()
	}
	return server.now()
}

// UseCommentClock stamps every comment posted from now on, on an Issue or
// Pull Request or inline in a review, every review, the creation of every
// Issue and Pull Request from now on, and every change of a branch that the repository
// activity records and every commit from now on, with now instead of the
// scenario clock. A target whose platform records times with a clock of
// its own, such as the PostgreSQL target's real-time coordinator, uses it so a
// comment's time compares with the times the platform recorded (the V9
// resume context compares them with handoff_at, and mirroring compares an
// Issue's creation with when it was asked for), and keeps both consistent
// with ShiftCommentTimes when the scenario clock advances.
func (server *Server) UseCommentClock(now func() time.Time) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.commentNow = now
}

// ShiftCommentTimes moves the time of every comment and review, the creation
// of every Issue and Pull Request, the time of every recorded change of a branch,
// and the committer date of every commit back by d, as a target that moves its persisted times back to
// advance its clock moves them.
func (server *Server) ShiftCommentTimes(d time.Duration) {
	for _, added := range server.addedRepositories() {
		added.ShiftCommentTimes(d)
	}
	server.mutex.Lock()
	defer server.mutex.Unlock()
	for _, recorded := range server.activities {
		recorded.timestamp = recorded.timestamp.Add(-d)
	}
	for _, recorded := range server.commits {
		recorded.committedAt = recorded.committedAt.Add(-d)
	}
	for _, target := range server.items {
		target.createdAt = target.createdAt.Add(-d)
		if !target.updatedAt.IsZero() {
			target.updatedAt = target.updatedAt.Add(-d)
		}
		for _, posted := range target.comments {
			posted.createdAt, posted.updatedAt = posted.createdAt.Add(-d), posted.updatedAt.Add(-d)
		}
		if target.pull == nil {
			continue
		}
		for _, submitted := range target.pull.reviews {
			submitted.submittedAt = submitted.submittedAt.Add(-d)
			for _, inline := range submitted.comments {
				inline.createdAt = inline.createdAt.Add(-d)
			}
		}
	}
}

// createComment records a comment on target. Callers hold the mutex.
func (server *Server) createComment(author *account, target *item, body string) *comment {
	stamped := server.commentTime()
	posted := &comment{id: server.newID(commentIDs), body: body, author: author, createdAt: stamped, updatedAt: stamped}
	target.comments, target.updatedAt = append(target.comments, posted), stamped
	server.emit("issue_comment", "created", author, map[string]any{"issue": server.issuePayload(target), "comment": server.commentPayload(target, posted)})
	return posted
}

// commentOf returns the Issue or Pull Request that has the comment id and
// the comment's index in it, or -1 when none has it. Callers hold the mutex.
func (server *Server) commentOf(id int64) (*item, int) {
	for number := 1; number <= server.nextNumber; number++ {
		target := server.items[number]
		if index := slices.IndexFunc(target.comments, func(posted *comment) bool { return posted.id == id }); index >= 0 {
			return target, index
		}
	}
	return nil, -1
}

// editComment replaces the body of the comment posted on target, emits
// issue_comment edited with the former body, and returns the Details of the
// mutation. Callers hold the mutex.
func (server *Server) editComment(actor *account, target *item, posted *comment, body string) map[string]string {
	previous := posted.body
	posted.body, posted.updatedAt = body, server.commentTime()
	target.updatedAt = posted.updatedAt
	server.emit("issue_comment", "edited", actor, map[string]any{
		"issue": server.issuePayload(target), "comment": server.commentPayload(target, posted),
		"changes": map[string]any{"body": map[string]any{"from": previous}},
	})
	return map[string]string{"class": string(classify(body)), "number": strconv.Itoa(target.number)}
}

// deleteComment removes the comment at index of target, emits issue_comment
// deleted, and returns the Details of the mutation. Callers hold the mutex.
func (server *Server) deleteComment(actor *account, target *item, index int) map[string]string {
	posted := target.comments[index]
	target.comments, target.updatedAt = slices.Delete(target.comments, index, index+1), server.commentTime()
	server.emit("issue_comment", "deleted", actor, map[string]any{"issue": server.issuePayload(target), "comment": server.commentPayload(target, posted)})
	return map[string]string{"class": string(classify(posted.body)), "number": strconv.Itoa(target.number)}
}

// submitReview records a review of commitID on target. Callers hold the mutex.
func (server *Server) submitReview(author *account, target *item, event githubapi.ReviewEvent, body, commitID string, comments ...*reviewComment) (*review, error) {
	if target.state != "open" {
		return nil, fmt.Errorf("fakegithub: Pull Request #%d is not open", target.number)
	}
	state := ""
	switch event {
	case githubapi.ReviewApprove:
		state = "APPROVED"
	case githubapi.ReviewRequestChanges:
		state = "CHANGES_REQUESTED"
		if strings.TrimSpace(body) == "" {
			return nil, errors.New("fakegithub: a change request needs a body")
		}
	case "COMMENT":
		state = "COMMENTED"
	default:
		return nil, fmt.Errorf("fakegithub: invalid review event %q", event)
	}
	if server.commits[commitID] == nil {
		return nil, fmt.Errorf("fakegithub: unknown review commit %q", commitID)
	}
	submitted := &review{id: server.newID(reviewIDs), state: state, body: body, commitID: commitID, author: author, submittedAt: server.commentTime(), comments: comments}
	for _, comment := range comments {
		comment.id, comment.createdAt = server.newID(reviewCommentIDs), server.commentTime()
	}
	target.pull.reviews = append(target.pull.reviews, submitted)
	server.emit("pull_request_review", "submitted", author, map[string]any{
		"pull_request": server.pullRequestSimplePayload(target), "review": server.reviewPayload(target, submitted),
	})
	return submitted, nil
}

// logMutation appends one normalized mutation with its details, which may
// be nil. Callers hold the mutex.
func (server *Server) logMutation(actor *account, method, path string, details map[string]string) {
	server.mutations = append(server.mutations, Mutation{Actor: actor.login, Method: method, Path: path, Details: details})
}

func (server *Server) repositoryPath(suffix string) string {
	return "/repos/" + server.owner + "/" + server.repository + suffix
}

func validName(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && !strings.ContainsAny(value, "/\\ ")
}

func validLabel(value string) bool {
	return strings.TrimSpace(value) == value && value != "" && len(value) <= 50 && !strings.ContainsAny(value, "\r\n,")
}
