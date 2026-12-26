package mcp

import (
	"context"
	"errors"
	"slices"
	"strings"
)

var (
	ErrInvalidInvocation = errors.New("invalid tool invocation")
	ErrToolNotAuthorized = errors.New("tool is not authorized")
	ErrToolPrecondition  = errors.New("tool precondition failed")
	ErrToolDependency    = errors.New("tool dependency failed")
)

// MaxToolMessageLength bounds, in bytes, a refusal that an agent can read: the MCP
// extension of the Agent Image shows one line of up to this length, and hides
// any other. A capability writes its messages itself, and quotes only what the
// agent sent and numbers and identifiers that Omnigrex checked, never an error,
// an answer, or a file of anybody else (decision 0114).
const MaxToolMessageLength = 1024

// ReadFailure is the safe log classification of one failed read call. A
// capability authors it only from its own allowlisted vocabulary, never from
// a dependency's error string or response body.
type ReadFailure struct {
	Code, Stage, Reason string
	// Details are further allowlisted log attributes, as alternating keys and values.
	Details []any
}

// ClassifiedReadFailure is a capability read error that carries its own
// rejection mapping. The gateway logs its classification and returns its
// agent-visible message instead of the generic one.
type ClassifiedReadFailure interface {
	error
	ReadFailure() ReadFailure
	// ToolMessage is the safe agent-visible message (MaxToolMessageLength), or empty
	// for the generic one.
	ToolMessage() string
}

// MutationFailure is a definite mutation failure that a capability classified
// itself, with credential-free diagnostics only. Error returns the durable
// failure record of the mutation.
type MutationFailure interface {
	error
	FailureCode() string
	// ToolMessage is the safe agent-visible message (MaxToolMessageLength).
	ToolMessage() string
	// FailureDetails are further allowlisted log attributes, as alternating keys and values.
	FailureDetails() []any
}

// FailureRecordRenderer renders the agent-visible message of a durable
// failure record that the capability authored as a MutationFailure, so an
// identical retry returns the original message. It reports false for a record
// it does not recognize exactly.
type FailureRecordRenderer interface {
	FailureRecordMessage(record string) (string, bool)
}

// gatewayFailure is a gateway-authored mutation failure of the generic
// vocabulary below.
type gatewayFailure struct{ code, message string }

func (failure gatewayFailure) Error() string         { return failure.code }
func (failure gatewayFailure) FailureCode() string   { return failure.code }
func (failure gatewayFailure) ToolMessage() string   { return failure.message }
func (failure gatewayFailure) FailureDetails() []any { return nil }

var (
	failureInvalidInvocation = gatewayFailure{code: "invalid_tool_invocation", message: "invalid tool invocation"}
	failureNotAuthorized     = gatewayFailure{code: "tool_not_authorized", message: "tool is not authorized"}
	failurePrecondition      = gatewayFailure{code: "tool_precondition_failed", message: "tool precondition failed"}
	failureDependency        = gatewayFailure{code: "tool_dependency_failed", message: "tool dependency failed"}
	failureInvalidResult     = gatewayFailure{code: "backend_result_invalid", message: "mutation returned an invalid result"}
	failureUnclassified      = gatewayFailure{code: "backend_failure_unclassified", message: "mutation failed"}
)

// replayableGatewayFailures are the generic records an identical retry renders.
var replayableGatewayFailures = []gatewayFailure{
	failureInvalidInvocation, failureNotAuthorized, failurePrecondition, failureDependency, failureInvalidResult,
}

func safeMutationFailure(err error) MutationFailure {
	var classified MutationFailure
	if errors.As(err, &classified) {
		return classified
	}
	switch {
	case errors.Is(err, ErrInvalidInvocation):
		return failureInvalidInvocation
	case errors.Is(err, ErrToolNotAuthorized):
		return failureNotAuthorized
	case errors.Is(err, ErrToolPrecondition):
		return failurePrecondition
	case errors.Is(err, ErrToolDependency):
		return failureDependency
	default:
		return failureUnclassified
	}
}

// A cached failure may predate safe diagnostics or contain data from an old
// implementation. Only replay canonical, known records: the generic gateway
// vocabulary or a record that the capability itself recognizes exactly.
func cachedFailureMessage(capability Capability, record string) string {
	for _, failure := range replayableGatewayFailures {
		if record == failure.code {
			return failure.message
		}
	}
	if renderer, ok := capability.(FailureRecordRenderer); ok {
		if message, ok := renderer.FailureRecordMessage(record); ok {
			return message
		}
	}
	return "mutation previously failed"
}

// readFailure is the log classification of a failed call. A classified
// failure is authored by a capability; any other is gateway-authored and
// restricted to the gateway vocabulary below.
type readFailure struct {
	code, stage, reason string
	details             []any
	classified          bool
}

func safeReadFailure(err error) readFailure {
	var classified ClassifiedReadFailure
	if errors.As(err, &classified) {
		failure := classified.ReadFailure()
		return readFailure{code: failure.Code, stage: failure.Stage, reason: failure.Reason, details: failure.Details, classified: true}
	}
	if reason := contextReason(err); reason != "" {
		return readFailure{code: reason, stage: "backend_execution", reason: reason}
	}
	if errors.Is(err, ErrToolDependency) {
		return readFailure{code: "tool_dependency_failed", stage: "backend_execution", reason: "dependency_failed"}
	}
	if errors.Is(err, ErrToolPrecondition) {
		return readFailure{code: "read_precondition_failed", stage: "scoped_identity_validation", reason: "precondition_failed"}
	}
	return readFailure{code: "backend_read_failed", stage: "backend_execution", reason: "unclassified"}
}

// readFailureMessage is the agent-visible message of a failed read.
func readFailureMessage(err error) string {
	var classified ClassifiedReadFailure
	if errors.As(err, &classified) {
		if message := classified.ToolMessage(); message != "" {
			return message
		}
	}
	return "tool call failed"
}

// contextReason must be called before discarding a dependency's error chain.
func contextReason(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	default:
		return ""
	}
}

// sanitizeReadFailure restricts a gateway-authored failure to the gateway
// vocabulary. A capability-classified failure was allowlisted by its
// capability; only its shape is checked here.
func sanitizeReadFailure(failure readFailure) readFailure {
	if failure.classified {
		failure.code, failure.stage, failure.reason = diagnosticToken(failure.code), diagnosticToken(failure.stage), diagnosticToken(failure.reason)
		return failure
	}
	if !slices.Contains(gatewayFailureStages, failure.stage) {
		failure.stage = "unclassified"
	}
	if !slices.Contains(gatewayFailureReasons, failure.reason) {
		failure.reason = "unclassified"
	}
	if !slices.Contains(gatewayFailureCodes, failure.code) {
		failure.code = "unclassified"
	}
	failure.details = nil
	return failure
}

func diagnosticToken(value string) string {
	if value == "" || len(value) > 64 || strings.Trim(value, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
		return "unclassified"
	}
	return value
}

var gatewayFailureStages = strings.Fields(`request_validation initialization tool_authorization argument_validation turn_fence admission
	backend_execution scoped_identity_validation backend_result_validation read_recording`)

var gatewayFailureReasons = strings.Fields(`dependency_failed precondition_failed invalid_protocol_version not_initialized
	invalid_accept unsupported_method invalid_content_type invalid_path request_too_large invalid_json trailing_json
	invalid_jsonrpc_version missing_method invalid_request_id unknown_method missing_request_id invalid_call_parameters
	invalid_metadata disallowed_tool unknown_tool invalid_arguments missing_turn_context stale_authorization invalid_result
	recording_failed unexpected_request_id invalid_parameters not_initializing invalid_list_parameters missing_capabilities
	missing_client_name missing_client_version canceled deadline_exceeded unclassified`)

var gatewayFailureCodes = strings.Fields(`request_rejected canceled deadline_exceeded tool_dependency_failed read_precondition_failed
	backend_read_failed backend_result_invalid read_recording_failed unclassified`)
