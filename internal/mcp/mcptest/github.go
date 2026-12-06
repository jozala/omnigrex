package mcptest

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
)

// ReplayMutation is a succeeded mutation reservation used as a replay source.
func ReplayMutation(id, tool, request, service, resource, expectedSHA, result string) store.MutationReservation {
	canonicalRequest := CanonicalJSON(json.RawMessage(request))
	return store.MutationReservation{
		ID: id, AgentTurnID: "source-turn", ExecutionEpoch: 1, OperationID: ReplayOperationID(canonicalRequest),
		ToolName: tool, Request: canonicalRequest, State: store.MutationSucceeded,
		ExternalService: service, ExternalResourceID: resource, ExpectedSHA: expectedSHA, Result: CanonicalJSON(json.RawMessage(result)),
	}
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
func ReplayInvocation(scope mcp.ToolScope, source store.MutationReservation) mcp.Invocation {
	return mcp.Invocation{
		Name: source.ToolName, Arguments: source.Request, Scope: scope, Class: mcp.MutationTool, OperationID: source.ID,
		Mutation: mcp.MutationMetadata{ExternalService: source.ExternalService, ExternalResourceID: source.ExternalResourceID, ExpectedSHA: source.ExpectedSHA},
	}
}

// HeadSHA is the scoped head revision of every fixture Turn.
const HeadSHA = "0123456789abcdef0123456789abcdef01234567"

// ToolScope is the fixture execution identity and GitHub Scope of role. Bind
// turns it into the tool scope of an invocation.
func ToolScope(role workflow.Role) mcpgithub.TurnScope {
	profile, display := "implementation-specialist", "Developer"
	if role == workflow.RoleReviewer {
		profile, display = "review-specialist", "Reviewer"
	}
	return mcpgithub.TurnScope{
		ToolScope: mcp.ToolScope{AgentParticipantID: "assignment-1", AgentSessionID: "session-1", AgentTurnID: "turn-1", ExecutionEpoch: 4},
		Scope: mcpgithub.Scope{
			WorkflowID: "workflow-1", Role: role, AgentProfileName: profile, RoleDisplayName: display,
			Repository: mcpgithub.RepositoryScope{ID: 9123, Owner: "acme", Name: "widgets"},
			Issue:      mcpgithub.IssueScope{ID: 456, Number: 12}, PullRequest: &mcpgithub.PullRequestScope{ID: 654, Number: 23},
			Branch: "omnigrex/issue-12", DefaultBranch: "main", HeadSHA: HeadSHA,
			TurnCreatedAt: time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC),
		},
	}
}

// Bind is the tool scope that carries scope's execution identity with its
// GitHub Scope bound as the legacy capability context.
func Bind(scope mcpgithub.TurnScope) mcp.ToolScope {
	tool := scope.ToolScope
	tool.Context = legacyworkflow.Context{GitHub: scope.Scope.Clone()}
	return tool
}

// Signature is the participant signature of role in ToolScope.
func Signature(role workflow.Role) string {
	if role == workflow.RoleReviewer {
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
	api.Record(mcp.ToolGetIssue, credential, owner, repository, number, "")
	return githubapi.Issue{ID: 456, Number: number, Title: "Issue"}, nil
}

func (api *GitHub) ListIssueComments(_ context.Context, credential, owner, repository string, number int) ([]githubapi.IssueComment, error) {
	api.Record(mcp.ToolListIssueComments, credential, owner, repository, number, "")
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
	return githubapi.PullRequest{ID: 654, Number: number, State: "open", Head: githubapi.PullRequestBranch{Ref: "omnigrex/issue-12", SHA: head}, Base: githubapi.PullRequestBranch{Ref: "main"}}, nil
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
	api.Record(mcp.ToolListPullRequestReviews, credential, owner, repository, number, "")
	if api.ListedReviews != nil {
		return api.ListedReviews, nil
	}
	return []githubapi.Review{}, nil
}

// PriorIntentReader serves prior terminal intent evidence.
type PriorIntentReader struct {
	Source         store.MutationReservation
	Calls          int
	Err            error
	HasPriorReview bool
	HasErr         error
	ReviewChecks   int
}

func (*PriorIntentReader) Authority() execution.TurnAuthority {
	return execution.TurnAuthority{}
}

func (reader *PriorIntentReader) HasPriorSuccessfulReview(context.Context) (bool, error) {
	reader.ReviewChecks++
	return reader.HasPriorReview, reader.HasErr
}

func (reader *PriorIntentReader) GetConfirmablePriorTerminalIntent(_ context.Context, sourceID string) (store.MutationReservation, error) {
	reader.Calls++
	if reader.Err != nil {
		return store.MutationReservation{}, reader.Err
	}
	if reader.Source.ID != sourceID {
		return store.MutationReservation{}, store.ErrMutationOperationConflict
	}
	return reader.Source, nil
}

func (api *GitHub) ListReviewThreads(_ context.Context, credential, owner, repository string, number int) ([]githubapi.ReviewThread, error) {
	api.Record(mcp.ToolListReviewThreads, credential, owner, repository, number, "")
	if api.ReadErr != nil {
		return nil, api.ReadErr
	}
	return []githubapi.ReviewThread{}, nil
}

func (api *GitHub) GetCheckRuns(_ context.Context, credential, owner, repository, head string) ([]githubapi.CheckRun, error) {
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

// Workflow records Workflow mutations.
type Workflow struct {
	Requested           mcpgithub.RequestReviewMutation
	RequestReviewResult json.RawMessage
	Err                 error
}

func (workflow *Workflow) RequestReview(_ context.Context, mutation mcpgithub.RequestReviewMutation) (json.RawMessage, error) {
	workflow.Requested = mutation
	if workflow.Err != nil {
		return nil, workflow.Err
	}
	if workflow.RequestReviewResult == nil {
		return nil, errors.New("unexpected RequestReview")
	}
	return workflow.RequestReviewResult, nil
}
