package mcptest

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/workspace"
)

// ReplayMutation is a succeeded mutation reservation used as a replay source.
func ReplayMutation(id, tool, request, service, resource, expectedSHA, result string) mcpgithub.PublicationRecord {
	canonicalRequest := CanonicalJSON(json.RawMessage(request))
	return mcpgithub.PublicationRecord{MutationReservation: mcp.MutationReservation{
		ID: id, Provenance: mcp.MutationProvenance{AgentTurnID: "source-turn", ExecutionEpoch: 1}, OperationID: ReplayOperationID(canonicalRequest),
		ToolName: tool, Arguments: canonicalRequest, State: mcp.MutationSucceeded,
		Metadata: mcp.MutationMetadata{ExternalService: service, ExternalResourceID: resource, ExpectedSHA: expectedSHA},
		Result:   CanonicalJSON(json.RawMessage(result)),
	}}
}

// CanonicalJSON compacts raw for byte comparison.
func CanonicalJSON(raw json.RawMessage) json.RawMessage {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return raw
	}
	canonical, _ := json.Marshal(value)
	return canonical
}

// ReplayOperationID is the operation_id argument of request.
func ReplayOperationID(request json.RawMessage) string {
	var arguments struct {
		OperationID string `json:"operation_id"`
	}
	_ = json.Unmarshal(request, &arguments)
	return arguments.OperationID
}

// ReplayInvocation is the invocation that replays source in scope.
func ReplayInvocation(scope mcp.ToolScope, source mcpgithub.PublicationRecord) mcp.Invocation {
	return mcp.Invocation{
		Name: source.ToolName, Arguments: source.Arguments, Scope: scope, Class: mcp.MutationTool, OperationID: source.ID, Mutation: source.Metadata,
	}
}

// HeadSHA is the scoped head revision of every fixture Turn.
const HeadSHA = "0123456789abcdef0123456789abcdef01234567"

// ToolScope is the fixture execution identity and GitHub Scope of role. Bind
// turns it into the tool scope of an invocation.
func ToolScope(roleID role.ID) mcpgithub.TurnScope {
	profile, display := "implementation-specialist", "Developer"
	if roleID == role.Reviewer {
		profile, display = "review-specialist", "Reviewer"
	}
	return mcpgithub.TurnScope{
		ToolScope: mcp.ToolScope{AgentParticipantID: "assignment-1", AgentSessionID: "session-1", AgentTurnID: "turn-1", ExecutionEpoch: 4},
		Scope: mcpgithub.Scope{
			WorkflowID: "workflow-1", Role: roleID, AgentProfileName: profile, RoleDisplayName: display,
			Repository: mcpgithub.RepositoryScope{ID: 9123, Owner: "acme", Name: "widgets"},
			WorkItem:   "W-7",
			Issue:      mcpgithub.IssueScope{ID: 456, Number: 12}, PullRequest: &mcpgithub.PullRequestScope{ID: 654, Number: 23},
			Branch: "omnigrex/w-7", DefaultBranch: "main", HeadSHA: HeadSHA,
			TurnCreatedAt: time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC),
		},
	}
}

// Bind is the tool scope that carries scope's execution identity with its
// GitHub Scope bound as the registered capability context.
func Bind(scope mcpgithub.TurnScope) mcp.ToolScope {
	tool := scope.ToolScope
	tool.Context = Context{GitHub: scope.Scope.Clone()}
	return tool
}

// Signature is the participant signature of role in ToolScope.
func Signature(roleID role.ID) string {
	if roleID == role.Reviewer {
		return "_By Omnigrex: `review-specialist` [Reviewer]_"
	}
	return "_By Omnigrex: `implementation-specialist` [Developer]_"
}

// GitHubCall is one recorded GitHub API call.
type GitHubCall struct {
	Name, Credential, Owner, Repository, Head string
	Number                                    int
}

// GitHub is a recording GitHub API fake with configurable responses.
type GitHub struct {
	Calls                        []GitHubCall
	OpenCredential               string
	OpenRequest                  githubapi.OpenPullRequestRequest
	IssueCommentCredential       string
	IssueCommentNumber           int
	IssueCommentRequest          githubapi.CommentRequest
	PullRequestCommentCredential string
	PullRequestCommentNumber     int
	PullRequestCommentRequest    githubapi.CommentRequest
	ReviewCredential             string
	ReviewNumber                 int
	ReviewRequest                githubapi.ReviewRequest
	ReviewCalls                  int
	PullRequestFiles             []githubapi.PullRequestFile
	PullRequestFilesCredential   string
	PullRequestFilesNumber       int
	MutationErr                  error
	ReadErr                      error
	OpenHead                     string
	CurrentHead                  string
	ListedReviews                []githubapi.Review
}

func (api *GitHub) Record(name, credential, owner, repository string, number int, head string) {
	api.Calls = append(api.Calls, GitHubCall{Name: name, Credential: credential, Owner: owner, Repository: repository, Number: number, Head: head})
}

func (api *GitHub) GetIssue(_ context.Context, credential, owner, repository string, number int) (githubapi.Issue, error) {
	api.Record("get_issue", credential, owner, repository, number, "")
	return githubapi.Issue{ID: 456, Number: number, Title: "Issue"}, nil
}

func (api *GitHub) ListIssueComments(_ context.Context, credential, owner, repository string, number int) ([]githubapi.IssueComment, error) {
	api.Record("list_issue_comments", credential, owner, repository, number, "")
	return []githubapi.IssueComment{}, nil
}

func (api *GitHub) GetPullRequest(_ context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	api.Record(mcp.ToolGetPullRequest, credential, owner, repository, number, "")
	if api.ReadErr != nil {
		return githubapi.PullRequest{}, api.ReadErr
	}
	head := HeadSHA
	if api.CurrentHead != "" {
		head = api.CurrentHead
	}
	return githubapi.PullRequest{ID: 654, Number: number, State: "open", Head: githubapi.PullRequestBranch{Ref: "omnigrex/w-7", SHA: head}, Base: githubapi.PullRequestBranch{Ref: "main"}}, nil
}

func (api *GitHub) ListPullRequests(context.Context, string, string, string, githubapi.ListPullRequestsRequest) ([]githubapi.PullRequest, error) {
	return nil, nil
}

func (api *GitHub) ListPullRequestFiles(_ context.Context, credential, _, _ string, number int) ([]githubapi.PullRequestFile, error) {
	api.PullRequestFilesCredential, api.PullRequestFilesNumber = credential, number
	if api.PullRequestFiles != nil {
		return api.PullRequestFiles, nil
	}
	patch := "@@ -48,6 +48,6 @@\n line 48\n line 49\n line 50\n line 51\n line 52\n-old line 53\n+new line 53"
	return []githubapi.PullRequestFile{{Filename: "internal/mcp/backend.go", Status: githubapi.PullRequestFileModified, Patch: &patch}}, nil
}

func (api *GitHub) ListPullRequestReviews(_ context.Context, credential, owner, repository string, number int) ([]githubapi.Review, error) {
	api.Record("list_pull_request_reviews", credential, owner, repository, number, "")
	if api.ListedReviews != nil {
		return api.ListedReviews, nil
	}
	return []githubapi.Review{}, nil
}

// GetPullRequestReview returns the listed review with the ID, which the
// review input of a Turn's prompt reads (Q17).
func (api *GitHub) GetPullRequestReview(_ context.Context, credential, owner, repository string, number int, review int64) (githubapi.Review, error) {
	api.Record("get_pull_request_review", credential, owner, repository, number, "")
	for _, listed := range api.ListedReviews {
		if listed.ID == review {
			return listed, nil
		}
	}
	return githubapi.Review{}, errors.New("mcptest: no listed review with that ID")
}

// ListPullRequestReviewComments returns no inline comments.
func (api *GitHub) ListPullRequestReviewComments(_ context.Context, credential, owner, repository string, number int, _ int64) ([]githubapi.ReviewComment, error) {
	api.Record("list_pull_request_review_comments", credential, owner, repository, number, "")
	if api.ReadErr != nil {
		return nil, api.ReadErr
	}
	return []githubapi.ReviewComment{}, nil
}

// ReviewHistory reports whether the live Turn's lineage already submitted a
// review. It keeps no conversation.
type ReviewHistory struct {
	HasPriorReview bool
	HasErr         error
	ReviewChecks   int
}

func (*ReviewHistory) Authority() execution.TurnAuthority {
	return execution.TurnAuthority{}
}

func (history *ReviewHistory) HasPriorSuccessfulReview(context.Context) (bool, error) {
	history.ReviewChecks++
	return history.HasPriorReview, history.HasErr
}

// RecordMessage records nothing.
func (*ReviewHistory) RecordMessage(context.Context, string, string, int64) error { return nil }

// RecordNativeReview records nothing.
func (*ReviewHistory) RecordNativeReview(context.Context, string, githubapi.ReviewRequest, int64) error {
	return nil
}

func (api *GitHub) ListReviewThreads(_ context.Context, credential, owner, repository string, number int) ([]githubapi.ReviewThread, error) {
	api.Record(mcp.ToolListReviewThreads, credential, owner, repository, number, "")
	if api.ReadErr != nil {
		return nil, api.ReadErr
	}
	return []githubapi.ReviewThread{}, nil
}

func (api *GitHub) GetCheckRuns(_ context.Context, credential, owner, repository string, _ int64, head string) ([]githubapi.CheckRun, error) {
	api.Record(mcp.ToolGetCheckRuns, credential, owner, repository, 0, head)
	return []githubapi.CheckRun{}, nil
}

func (api *GitHub) GetCheckRunDiagnostics(_ context.Context, _, _, _ string, checkID int64, _ string, _ int64, _ string) (githubapi.CheckDiagnostics, error) {
	if api.ReadErr != nil {
		return githubapi.CheckDiagnostics{}, api.ReadErr
	}
	return githubapi.CheckDiagnostics{CheckID: checkID, HeadSHA: HeadSHA}, nil
}

func (api *GitHub) ListWorkflowRunsForHead(_ context.Context, _, _, _, head, _ string, _ int64) (githubapi.CIRunList, error) {
	if api.ReadErr != nil {
		return githubapi.CIRunList{}, api.ReadErr
	}
	return githubapi.CIRunList{HeadSHA: head}, nil
}

func (api *GitHub) GetWorkflowRun(_ context.Context, _, _, _ string, runID int64) (githubapi.CIRun, error) {
	if api.ReadErr != nil {
		return githubapi.CIRun{}, api.ReadErr
	}
	return githubapi.CIRun{ID: runID, HeadSHA: HeadSHA}, nil
}

func (api *GitHub) GetWorkflowRunDetail(_ context.Context, _, _, _ string, runID int64, attempt int, _ string, _ int64, head string) (githubapi.CIRunDetail, error) {
	if api.ReadErr != nil {
		return githubapi.CIRunDetail{}, api.ReadErr
	}
	if head == "" {
		head = HeadSHA
	}
	return githubapi.CIRunDetail{Run: githubapi.CIRun{ID: runID, HeadSHA: head, RunAttempt: attempt}}, nil
}

func (api *GitHub) GetCIJob(_ context.Context, _, _, _ string, jobID int64) (githubapi.CIJob, error) {
	if api.ReadErr != nil {
		return githubapi.CIJob{}, api.ReadErr
	}
	return githubapi.CIJob{ID: jobID, HeadSHA: HeadSHA}, nil
}

func (api *GitHub) GetCIJobLogExcerpt(_ context.Context, _, _, _ string, scope githubapi.JobScope, _ string, _ int, _ int64) (githubapi.CILogExcerpt, error) {
	if api.ReadErr != nil {
		return githubapi.CILogExcerpt{}, api.ReadErr
	}
	return githubapi.CILogExcerpt{HeadSHA: HeadSHA, JobID: scope.ID}, nil
}

func (api *GitHub) SearchCIJobLogs(_ context.Context, _, _, _ string, scope githubapi.JobScope, query string, _ int, _ string, _ int64) (githubapi.CILogSearchResult, error) {
	if api.ReadErr != nil {
		return githubapi.CILogSearchResult{}, api.ReadErr
	}
	return githubapi.CILogSearchResult{HeadSHA: HeadSHA, JobID: scope.ID, Query: query}, nil
}

func (api *GitHub) OpenPullRequest(_ context.Context, credential, _, _ string, request githubapi.OpenPullRequestRequest) (githubapi.PullRequest, error) {
	api.OpenCredential, api.OpenRequest = credential, request
	if api.MutationErr != nil {
		return githubapi.PullRequest{}, api.MutationErr
	}
	head := api.OpenHead
	if head == "" {
		head = HeadSHA
	}
	return githubapi.PullRequest{ID: 654, NodeID: "PR_654", Number: 23, State: "open", HTMLURL: "https://github.test/acme/widgets/pull/23", Head: githubapi.PullRequestBranch{Ref: request.Head, SHA: head}, Base: githubapi.PullRequestBranch{Ref: request.Base, SHA: HeadSHA}}, nil
}

func (api *GitHub) CreateIssueComment(_ context.Context, credential, _, _ string, number int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	api.IssueCommentCredential, api.IssueCommentNumber, api.IssueCommentRequest = credential, number, request
	if api.MutationErr != nil {
		return githubapi.IssueComment{}, api.MutationErr
	}
	return githubapi.IssueComment{ID: 701, NodeID: "IC_701", HTMLURL: "https://github.test/acme/widgets/issues/12#issuecomment-701"}, nil
}

func (api *GitHub) CreatePullRequestComment(_ context.Context, credential, _, _ string, number int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	api.PullRequestCommentCredential, api.PullRequestCommentNumber, api.PullRequestCommentRequest = credential, number, request
	if api.MutationErr != nil {
		return githubapi.IssueComment{}, api.MutationErr
	}
	return githubapi.IssueComment{ID: 702, NodeID: "IC_702", HTMLURL: "https://github.test/acme/widgets/pull/23#issuecomment-702", Body: githubapi.JoinBodyParts(request.Body, request.Marker)}, nil
}

func (api *GitHub) SubmitReview(_ context.Context, credential, _, _ string, number int, request githubapi.ReviewRequest) (githubapi.Review, error) {
	api.ReviewCalls++
	api.ReviewCredential, api.ReviewNumber, api.ReviewRequest = credential, number, request
	if api.MutationErr != nil {
		return githubapi.Review{}, api.MutationErr
	}
	state := "CHANGES_REQUESTED"
	if request.Event == githubapi.ReviewApprove {
		state = "APPROVED"
	}
	return githubapi.Review{ID: 801, NodeID: "PRR_801", State: state, CommitID: request.CommitID, User: githubapi.User{ID: 91, Login: "reviewer-app"}, HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-801"}, nil
}

// Credentials returns fixed Role credentials or an injected error.
// ReviewerLogin is the bot login of the Reviewer App.
const ReviewerLogin = "reviewer-app[bot]"

type Credentials struct {
	Developer, Reviewer           string
	DeveloperCalls, ReviewerCalls int
	Err                           error
}

func (credentials *Credentials) DeveloperCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	credentials.DeveloperCalls++
	if credentials.Err != nil {
		return "", credentials.Err
	}
	return credentials.Developer, nil
}

func (credentials *Credentials) ReviewerCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	credentials.ReviewerCalls++
	if credentials.Err != nil {
		return "", credentials.Err
	}
	return credentials.Reviewer, nil
}

// ReviewerLogin returns ReviewerLogin, the login of the Reviewer App in the
// fixtures.
func (credentials *Credentials) ReviewerLogin(context.Context) (string, error) {
	return ReviewerLogin, credentials.Err
}

// Publisher records branch publications and returns queued results.
type Publisher struct {
	Publications []workspace.Publication
	Results      []workspace.PublicationResult
	Err          error
}

func (publisher *Publisher) Publish(ctx context.Context, publication workspace.Publication) (workspace.PublicationResult, error) {
	publisher.Publications = append(publisher.Publications, publication)
	if publisher.Err != nil {
		return workspace.PublicationResult{}, publisher.Err
	}
	if len(publisher.Results) == 0 {
		return workspace.PublicationResult{}, errors.New("unexpected Publish")
	}
	result := publisher.Results[0]
	publisher.Results = publisher.Results[1:]
	if result.Changed && publication.RecordProposedTip != nil {
		if err := publication.RecordProposedTip(ctx, result.Head); err != nil {
			return workspace.PublicationResult{}, err
		}
	}
	return result, nil
}
