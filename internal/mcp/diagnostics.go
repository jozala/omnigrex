package mcp

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

type diagnosticContextKey struct{}

type callDiagnostic struct {
	id, workflowID, turnID string
	epoch                  int64
	started                time.Time
}

var diagnosticSequence atomic.Uint64
var diagnosticPrefix = newDiagnosticPrefix(rand.Reader)

func newDiagnosticPrefix(entropy io.Reader) string {
	var value [16]byte
	if _, err := io.ReadFull(entropy, value[:]); err == nil {
		return fmt.Sprintf("%x", value)
	}
	return fmt.Sprintf("%x-%x", time.Now().UnixNano(), os.Getpid())
}

func withCallDiagnostic(request *http.Request, scope ToolScope) *http.Request {
	diagnostic := callDiagnostic{
		id: fmt.Sprintf("%s-%x", diagnosticPrefix, diagnosticSequence.Add(1)), started: time.Now(),
		workflowID: scope.WorkflowID, turnID: scope.AgentTurnID, epoch: scope.ExecutionEpoch,
	}
	return request.WithContext(context.WithValue(request.Context(), diagnosticContextKey{}, diagnostic))
}

func (gateway *Gateway) logRequestRejected(request *http.Request, tool, stage, reason string) {
	gateway.logCallFailure(request.Context(), "MCP request rejected", tool,
		readFailure{code: "request_rejected", stage: stage, reason: reason})
}

func (gateway *Gateway) logCallFailure(ctx context.Context, message, tool string, failure readFailure) {
	if gateway.logger == nil {
		return
	}
	diagnostic, ok := ctx.Value(diagnosticContextKey{}).(callDiagnostic)
	if !ok {
		return
	}
	failure = sanitizeReadFailure(failure)
	fields := []any{
		"workflow_id", diagnostic.workflowID, "agent_turn_id", diagnostic.turnID, "execution_epoch", diagnostic.epoch,
		"diagnostic_call_id", diagnostic.id, "duration_ms", time.Since(diagnostic.started).Milliseconds(),
		"failure_code", failure.code, "failure_stage", failure.stage, "failure_reason", failure.reason,
	}
	if _, found := gateway.capabilities[tool]; found {
		fields = append(fields, "tool_name", tool)
	}
	fields = append(fields, failure.details...)
	gateway.logger.WarnContext(ctx, message, fields...)
}

func fenceFailureReason(err error) string {
	if reason := contextReason(err); reason != "" {
		return reason
	}
	if errors.Is(err, execution.ErrAuthorityLost) {
		return "stale_authorization"
	}
	return "dependency_failed"
}

func readinessFailure(request *http.Request, registration *grant) string {
	if request.Header.Get("MCP-Protocol-Version") != ProtocolVersion {
		return "invalid_protocol_version"
	}
	registration.mutex.Lock()
	defer registration.mutex.Unlock()
	if !registration.initialized {
		return "not_initialized"
	}
	return ""
}
