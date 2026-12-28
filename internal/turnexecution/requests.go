package turnexecution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// ResultRoute is a trusted result consumer registered by composition and
// bound to an admitted Turn request. It is never an Agent argument.
type ResultRoute string

// TurnRequest is the durable intent of one Turn, submitted by a coordinator
// under its own stable request identity.
type TurnRequest struct {
	// ID is the stable request identity chosen by the coordinator.
	ID string
	// SessionID is the Agent Session the Turn runs in.
	SessionID string
	// Intent is the canonical logical intent: opaque application input
	// references and provenance, as a JSON object.
	Intent json.RawMessage
	// Capabilities is the explicit requested capability grant. A grant is a
	// set: its order is not significant, so canonicalization sorts it and a
	// request repeated with the same names in another order is the same
	// request. Names must be unique.
	Capabilities []string
	// Route is the registered result route, bound at admission.
	Route ResultRoute
	// RetryOf is the identity of the request this one retries, or "" for a
	// request that retries nothing. A retry names an ended request of the
	// same Session; its Turn continues the retried Turn's operation lineage,
	// so a mutation the retried Turn settled replays instead of executing
	// again. Only a coordinator's infrastructure retry sets it.
	RetryOf string
}

// TurnAcceptance is the durable acceptance of one Turn request. Existing
// reports that the request identity had already been accepted.
type TurnAcceptance struct {
	RequestID   string
	AgentTurnID string
	Existing    bool
}

// TurnCancellation is the durable acceptance of a cancellation request. It
// is not proof that the Turn's execution has stopped.
type TurnCancellation struct {
	RequestID   string
	AgentTurnID string
}

// TurnRequests is the durable, idempotent submission port of Turn requests.
//
// Submit resolves the same identity with the same canonical request to the
// existing acceptance, and rejects the same identity with any other Session,
// intent, capability list, or route with ErrTurnRequestConflict. Validation,
// route registration, and identity replay or conflict are decided before
// Session availability. Phase one keeps one unfinished Turn per Session: a
// new identity for a Session whose Turn is accepted and not yet claimed,
// executing, recovering, or has a result pending consumption is
// ErrSessionBusy, records nothing, and may be retried. Queueing is the
// coordinator's job. A rejected request records nothing.
//
// Cancel records a cancellation request of an accepted request; it is
// idempotent per request identity and returns the same acceptance every
// time. An unknown identity is ErrTurnRequestInvalid. A request cancelled
// before its execution is claimed is never launched: its cancelled technical
// result is published at once. An executing Turn keeps its authority: its
// worker learns of the request through Turn.Refresh, ends its prompt, drains
// every admitted mutation, and publishes its cancelled result. A cancellation
// after publication leaves the published result unchanged.
//
// Queued returns those of the given request identities whose Turns wait to be
// claimed: they are accepted, and neither claimed nor cancelled yet. An unknown
// identity is not queued.
type TurnRequests interface {
	Submit(context.Context, TurnRequest) (TurnAcceptance, error)
	Cancel(ctx context.Context, requestID string) (TurnCancellation, error)
	Queued(ctx context.Context, requestIDs []string) (map[string]bool, error)
}

var (
	// ErrTurnRequestInvalid reports a request that cannot be admitted as
	// submitted, or an unknown request identity.
	ErrTurnRequestInvalid = errors.New("invalid Turn request")
	// ErrTurnRequestConflict reports a request identity already bound to a
	// different request.
	ErrTurnRequestConflict = errors.New("Turn request identity conflicts with the accepted request")
	// ErrSessionBusy reports that the request's Session has an unfinished
	// Turn. Nothing was recorded; the coordinator may retry later.
	ErrSessionBusy = errors.New("Agent Session has an unfinished Turn")
	// ErrResultRouteUnregistered reports a result route without a consumer
	// registered by composition.
	ErrResultRouteUnregistered = errors.New("result route has no registered consumer")
	// ErrResultConflict reports a replayed publication or consumption
	// acknowledgment that differs from the recorded one.
	ErrResultConflict = errors.New("result conflicts with the recorded result")
	// ErrResultInvalid reports a technical result that cannot represent one
	// safe execution ending.
	ErrResultInvalid = errors.New("invalid technical result")
	// ErrCancellationRequested reports that the coordinator requested
	// cancellation of an executing Turn. Turn.Refresh reports it after it
	// extended the lease: the execution keeps its authority to drain its
	// admitted mutations and publish its cancelled result.
	ErrCancellationRequested = errors.New("Turn cancellation requested")
)

const (
	maximumTurnRequestIDBytes = 256
	maximumTurnIntentBytes    = 1 << 20
	maximumCapabilityBytes    = 128
)

// CanonicalTurnRequest is a validated Turn request with its canonical intent
// and the digest that identifies the logical request for replay equality.
type CanonicalTurnRequest struct {
	TurnRequest
	Digest string
}

// Canonicalize validates request and returns its canonical form. Invalid
// requests are ErrTurnRequestInvalid; route registration is the binding's
// decision. Bindings compare Digest for replay equality, so equal intent with
// other JSON formatting resolves to the same request.
func Canonicalize(request TurnRequest) (CanonicalTurnRequest, error) {
	if request.ID == "" || strings.TrimSpace(request.ID) != request.ID || len(request.ID) > maximumTurnRequestIDBytes || !utf8.ValidString(request.ID) {
		return CanonicalTurnRequest{}, fmt.Errorf("%w: request identity", ErrTurnRequestInvalid)
	}
	if request.SessionID == "" || strings.TrimSpace(request.SessionID) != request.SessionID {
		return CanonicalTurnRequest{}, fmt.Errorf("%w: Session", ErrTurnRequestInvalid)
	}
	if request.Route == "" || strings.TrimSpace(string(request.Route)) != string(request.Route) {
		return CanonicalTurnRequest{}, fmt.Errorf("%w: result route", ErrTurnRequestInvalid)
	}
	if len(request.Intent) > maximumTurnIntentBytes {
		return CanonicalTurnRequest{}, fmt.Errorf("%w: intent is too large", ErrTurnRequestInvalid)
	}
	intent, err := canonicalObject(request.Intent)
	if err != nil {
		return CanonicalTurnRequest{}, fmt.Errorf("%w: intent must be a JSON object", ErrTurnRequestInvalid)
	}
	capabilities := make([]string, 0, len(request.Capabilities))
	seen := make(map[string]bool, len(request.Capabilities))
	for _, capability := range request.Capabilities {
		if capability == "" || strings.TrimSpace(capability) != capability || len(capability) > maximumCapabilityBytes || seen[capability] {
			return CanonicalTurnRequest{}, fmt.Errorf("%w: capability grant", ErrTurnRequestInvalid)
		}
		seen[capability] = true
		capabilities = append(capabilities, capability)
	}
	slices.Sort(capabilities)
	if request.RetryOf != "" && (strings.TrimSpace(request.RetryOf) != request.RetryOf || len(request.RetryOf) > maximumTurnRequestIDBytes ||
		!utf8.ValidString(request.RetryOf) || request.RetryOf == request.ID) {
		return CanonicalTurnRequest{}, fmt.Errorf("%w: retried request identity", ErrTurnRequestInvalid)
	}
	canonical := TurnRequest{
		ID: request.ID, SessionID: request.SessionID, Intent: intent, Capabilities: capabilities, Route: request.Route, RetryOf: request.RetryOf,
	}
	// The retried request is part of the logical request: a retry and a
	// request of the same identity that retries nothing conflict.
	encoded, err := json.Marshal(struct {
		SessionID    string          `json:"session_id"`
		Intent       json.RawMessage `json:"intent"`
		Capabilities []string        `json:"capabilities"`
		Route        ResultRoute     `json:"route"`
		RetryOf      string          `json:"retry_of,omitempty"`
	}{canonical.SessionID, canonical.Intent, canonical.Capabilities, canonical.Route, canonical.RetryOf})
	if err != nil {
		return CanonicalTurnRequest{}, fmt.Errorf("%w: %v", ErrTurnRequestInvalid, err)
	}
	digest := sha256.Sum256(encoded)
	return CanonicalTurnRequest{TurnRequest: canonical, Digest: hex.EncodeToString(digest[:])}, nil
}

// Clone returns a copy of the request that shares no mutable memory.
func (request TurnRequest) Clone() TurnRequest {
	request.Intent = bytes.Clone(request.Intent)
	request.Capabilities = append([]string(nil), request.Capabilities...)
	return request
}

// canonicalObject returns the canonical encoding of one JSON object: object
// keys sorted, insignificant whitespace removed, and numbers kept exact.
func canonicalObject(raw json.RawMessage) (json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("trailing data after JSON value")
	}
	if _, object := value.(map[string]any); !object {
		return nil, errors.New("not a JSON object")
	}
	return json.Marshal(value)
}
