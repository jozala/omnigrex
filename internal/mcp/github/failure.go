package github

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/workspace"
)

// githubReadError carries only allowlisted diagnostics across the provider boundary.
type githubReadError struct {
	failure      readFailure
	precondition bool
}

func (err githubReadError) Error() string {
	if err.precondition {
		return mcp.ErrToolPrecondition.Error()
	}
	return mcp.ErrToolDependency.Error()
}
func (err githubReadError) Is(target error) bool {
	return err.precondition && target == mcp.ErrToolPrecondition || !err.precondition && target == mcp.ErrToolDependency
}

func (githubReadError) ToolMessage() string { return "" }

func (err githubReadError) ReadFailure() mcp.ReadFailure { return err.failure.classified() }

// readFailure is the allowlisted log diagnostic of one failed GitHub read.
type readFailure struct {
	code, stage, reason, field, requestID string
	httpStatus                            int
}

// classified is the sanitized gateway classification of failure, with its
// GitHub response metadata as further log attributes.
func (failure readFailure) classified() mcp.ReadFailure {
	detail := githubapi.SanitizeFailureDiagnostics(githubapi.FailureDiagnostics{
		Stage: failure.stage, Reason: failure.reason, Field: failure.field,
		HTTPStatus: failure.httpStatus, RequestID: failure.requestID,
	})
	if detail.Stage != "" {
		failure.stage = detail.Stage
	} else if !slices.Contains(readFailureStages, failure.stage) {
		failure.stage = "unclassified"
	}
	if detail.Reason != "unclassified" {
		failure.reason = detail.Reason
	} else if !slices.Contains(readFailureReasons, failure.reason) {
		failure.reason = "unclassified"
	}
	if !slices.Contains(readFailureCodes, failure.code) {
		failure.code = "unclassified"
	}
	var details []any
	if detail.Field != "" {
		details = append(details, "validation_field", detail.Field)
	}
	if detail.HTTPStatus != 0 {
		details = append(details, "github_http_status", detail.HTTPStatus)
	}
	if detail.RequestID != "" {
		details = append(details, "github_request_id", detail.RequestID)
	}
	return mcp.ReadFailure{Code: failure.code, Stage: failure.stage, Reason: failure.reason, Details: details}
}

var readFailureStages = strings.Fields(`github_read credential_acquisition scoped_identity_validation ci_diagnostics_read`)

var readFailureReasons = strings.Fields(`credential_unavailable pending missing expired unavailable unauthorized
	insufficient_permissions rate_limited transient scope_rejected invalid_continuation invalid_arguments canceled
	deadline_exceeded resource_exhausted step_filter_unsupported unclassified`)

var readFailureCodes = strings.Fields(`credential_unavailable canceled deadline_exceeded read_precondition_failed
	github_request_rejected github_graphql_errors_or_no_data github_invalid_response github_transport_failed github_read_failed
	diagnostic_pending diagnostic_missing diagnostic_expired diagnostic_unavailable diagnostic_unauthorized diagnostic_rate_limited
	diagnostic_transient diagnostic_scope_rejected diagnostic_invalid_continuation diagnostic_deadline_exceeded
	diagnostic_resource_exhausted diagnostic_step_filter_unsupported unclassified`)

func newGitHubReadError(cause error) error {
	detail := githubapi.SafeFailureDiagnostics(cause)
	failure := readFailure{stage: detail.Stage, reason: detail.Reason, field: detail.Field,
		httpStatus: detail.HTTPStatus, requestID: detail.RequestID}
	if failure.stage == "" {
		failure.stage = "github_read"
	}
	if reason := githubapi.CancellationReason(cause); reason != "" {
		failure.reason = reason
	}
	rejectedStatus, _ := githubFailureMetadata(cause)
	var transient *githubapi.TransientError
	switch {
	case failure.reason == "canceled" || failure.reason == "deadline_exceeded":
		failure.code = failure.reason
	case rejectedStatus != 0 || failure.reason == "http_rejected":
		failure.code = "github_request_rejected"
	case errors.Is(cause, githubapi.ErrGraphQLQueryFailed):
		failure.code = "github_graphql_errors_or_no_data"
	case errors.Is(cause, githubapi.ErrInvalidAPIResponse):
		failure.code = "github_invalid_response"
	case errors.As(cause, &transient):
		failure.code = "github_transport_failed"
	default:
		failure.code = "github_read_failed"
	}
	if failure.reason == "" {
		failure.reason = "unclassified"
	}
	return githubReadError{failure: failure}
}

// FailurePullRequestHeadMismatch is durable evidence of a definite, fresh
// identity/head conflict, unlike an unavailable GitHub observation.
const FailurePullRequestHeadMismatch = "pull_request_head_mismatch"

// FailurePublicationRemoteHeadMismatch is definite Git compare-and-swap
// evidence that a recovered head is no longer current.
const FailurePublicationRemoteHeadMismatch = "publication_remote_head_mismatch"

// failurePullRequestClosesOpenIssue refuses a Pull Request that would close the
// Issue that its Workflow keeps open.
const failurePullRequestClosesOpenIssue = "pull_request_closes_open_issue"

// mutationMessages is what the agent reads for each code of a mutationFailure,
// both on the first answer and when the durable record is replayed.
var mutationMessages = map[string]string{
	FailurePublicationRemoteHeadMismatch: "publication remote head mismatch",
	"github_request_rejected":            "GitHub rejected the mutation",
	"github_observation_unavailable":     "could not verify the Pull Request head",
	"github_dependency_failed":           "GitHub mutation failed",
	FailurePullRequestHeadMismatch:       "Pull Request head or identity changed during this turn",
	"pull_request_context_missing":       "Pull Request context is missing for this turn",
	"pull_request_already_bound":         "Pull Request is already bound to this turn",
	failurePullRequestClosesOpenIssue: "the title or the body closes Issue #%[1]d, which this Workflow keeps open after the merge; " +
		"open the Pull Request with a text that names Issue #%[1]d without closing it, such as Part of #%[1]d",
	"publication_tree_mismatch":         "workspace and publication trees differ",
	"publication_uncommitted_workspace": "commit staged, unstaged, and untracked changes before publishing",
	"publication_invalid_history":       "commit history must descend from the scoped head and merge only the verified default branch",
	"publication_dependency_failed":     "publication could not be prepared",
}

// mutationFailure contains only gateway-authored, credential-free diagnostics,
// with a code of mutationMessages.
// Never construct it from a dependency's error string or response body.
type mutationFailure struct {
	code        string
	httpCode    int
	requestID   string
	expectedSHA string
	observedSHA string
	// openIssue is the Issue number of failurePullRequestClosesOpenIssue.
	openIssue int64
}

func publicationHeadFailure(err error) mutationFailure {
	failure := mutationFailure{code: FailurePublicationRemoteHeadMismatch}
	var mismatch *workspace.UnexpectedHeadError
	if errors.As(err, &mismatch) {
		failure.expectedSHA, failure.observedSHA = mismatch.Expected, mismatch.Actual
	}
	return failure
}

func (failure mutationFailure) Error() string {
	fields := failure.safeFields()
	if len(fields) == 0 {
		return failure.code
	}
	return failure.code + " " + strings.Join(fields, " ")
}

func (failure mutationFailure) FailureCode() string { return failure.code }

// FailureDetails always carries the GitHub and publication diagnostic fields,
// empty when absent.
func (failure mutationFailure) FailureDetails() []any {
	return []any{"github_http_status", failure.httpCode, "github_request_id", failure.requestID,
		"expected_sha", failure.expectedSHA, "observed_sha", failure.observedSHA}
}

func (failure mutationFailure) ToolMessage() string {
	message := mutationMessages[failure.code]
	if failure.code == failurePullRequestClosesOpenIssue {
		return fmt.Sprintf(message, failure.openIssue)
	}
	fields := failure.safeFields()
	if len(fields) == 0 {
		return message
	}
	return message + " (" + strings.Join(fields, ", ") + ")"
}

// Only typed scalar fields go into durable and agent-facing diagnostics.
func (failure mutationFailure) safeFields() []string {
	var fields []string
	if failure.httpCode >= 400 && failure.httpCode <= 599 {
		fields = append(fields, "http_status="+strconv.Itoa(failure.httpCode))
	}
	if safeRequestID(failure.requestID) {
		fields = append(fields, "request_id="+failure.requestID)
	}
	if (failure.expectedSHA != "" || failure.observedSHA != "") && (failure.expectedSHA == "" || validRevision(failure.expectedSHA)) {
		if failure.observedSHA == "" || validRevision(failure.observedSHA) {
			if failure.code == FailurePublicationRemoteHeadMismatch {
				fields = append(fields, fmt.Sprintf("expected_sha=%s", failure.expectedSHA), fmt.Sprintf("observed_sha=%s", failure.observedSHA))
			}
		}
	}
	if failure.openIssue > 0 {
		fields = append(fields, "issue="+strconv.FormatInt(failure.openIssue, 10))
	}
	return fields
}

func safeRequestID(value string) bool {
	return value != "" && len(value) <= 128 && strings.Trim(value, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-:_") == ""
}

// failureRecordMessage renders a durable record of a provider mutation
// failure. A cached failure may predate safe diagnostics or contain data from
// an old implementation, so only canonical, known provider-authored fields are
// replayed.
func failureRecordMessage(lastError string) (string, bool) {
	if len(lastError) > 512 {
		return "", false
	}
	parts := strings.Fields(lastError)
	if len(parts) == 0 {
		return "", false
	}
	failure := mutationFailure{code: parts[0]}
	if _, known := mutationMessages[failure.code]; !known {
		return "", false
	}
	for _, part := range parts[1:] {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			return "", false
		}
		switch key {
		case "http_status":
			if failure.code != "github_request_rejected" && failure.code != "github_observation_unavailable" {
				return "", false
			}
			status, err := strconv.Atoi(value)
			if err != nil {
				return "", false
			}
			failure.httpCode = status
		case "request_id":
			if failure.code != "github_request_rejected" && failure.code != "github_observation_unavailable" {
				return "", false
			}
			failure.requestID = value
		case "expected_sha":
			if failure.code != FailurePublicationRemoteHeadMismatch {
				return "", false
			}
			failure.expectedSHA = value
		case "observed_sha":
			if failure.code != FailurePublicationRemoteHeadMismatch {
				return "", false
			}
			failure.observedSHA = value
		case "issue":
			number, err := strconv.ParseInt(value, 10, 64)
			if err != nil || failure.code != failurePullRequestClosesOpenIssue {
				return "", false
			}
			failure.openIssue = number
		default:
			return "", false
		}
	}
	// A record of an earlier release does not have the number of the Issue.
	if failure.Error() != lastError || failure.code == failurePullRequestClosesOpenIssue && failure.openIssue == 0 {
		return "", false
	}
	return failure.ToolMessage(), true
}

func sanitizeCIDiagnosticReason(reason string) string {
	switch reason {
	case "pending", "missing", "expired", "unavailable", "unauthorized", "insufficient_permissions",
		"rate_limited", "transient", "scope_rejected", "invalid_continuation",
		"invalid_arguments", "canceled", "deadline_exceeded", "resource_exhausted",
		"step_filter_unsupported":
		return reason
	default:
		if len(reason) == 0 || len(reason) > 64 {
			return "unclassified"
		}
		for _, character := range reason {
			if character < 'a' || character > 'z' {
				if character != '_' {
					return "unclassified"
				}
			}
		}
		return reason
	}
}

func githubMutationFailure(err error) mutationFailure {
	httpCode, requestID := githubFailureMetadata(err)
	if httpCode == 0 {
		return mutationFailure{code: "github_dependency_failed"}
	}
	return mutationFailure{code: "github_request_rejected", httpCode: httpCode, requestID: requestID}
}

func githubObservationFailure(err error) mutationFailure {
	httpCode, requestID := githubFailureMetadata(err)
	return mutationFailure{code: "github_observation_unavailable", httpCode: httpCode, requestID: requestID}
}

func githubFailureMetadata(err error) (int, string) {
	var api *githubapi.APIError
	if !errors.As(err, &api) {
		var permission *githubapi.PermissionError
		var rateLimit *githubapi.RateLimitError
		switch {
		case errors.As(err, &permission):
			api = permission.APIError
		case errors.As(err, &rateLimit):
			api = rateLimit.APIError
		}
	}
	if api == nil || api.StatusCode < 400 || api.StatusCode > 599 {
		return 0, ""
	}
	if safeRequestID(api.RequestID) {
		return api.StatusCode, api.RequestID
	}
	return api.StatusCode, ""
}
