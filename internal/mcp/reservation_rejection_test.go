package mcp_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
)

func TestDefiniteReservationRejectionAllowsYieldWithoutErasingAmbiguity(t *testing.T) {
	for _, ambiguous := range []bool{false, true} {
		t.Run(map[bool]string{false: "definite-only", true: "earlier-ambiguous"}[ambiguous], func(t *testing.T) {
			now := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
			durable := &rejectionStore{Store: &mcptest.Store{}, ambiguous: ambiguous}
			backend := &mcptest.RecordingBackend{Result: []byte(`{"outcome":"CLARIFICATION_WAIT","round_id":""}`)}
			gateway, err := mcptest.NewGateway(mcptest.Config{EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend, Now: func() time.Time { return now }})
			if err != nil {
				t.Fatal(err)
			}
			registration, err := gateway.Register(mcptest.ValidScope(now))
			if err != nil {
				t.Fatal(err)
			}
			mcptest.Initialize(t, gateway, registration)
			for range 2 {
				response := httptest.NewRecorder()
				gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"request_review","arguments":{"operation_id":"blocked","summary":"Ready"}}}`))
				if !strings.Contains(response.Body.String(), `"isError":true`) {
					t.Fatal(response.Body.String())
				}
			}
			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"request_clarification","arguments":{"operation_id":"yield","questions":[]}}}`))
			if strings.Contains(response.Body.String(), `"isError":true`) || !strings.Contains(response.Body.String(), "CLARIFICATION_WAIT") {
				t.Fatal(response.Body.String())
			}
			if len(durable.Mutations) != 1 || backend.Count() != 1 {
				t.Fatalf("ledger=%+v calls=%d", durable.Mutations, backend.Count())
			}
			err = gateway.CloseAndDrain(t.Context(), registration)
			if ambiguous && !errors.Is(err, mcp.ErrMutationDrainUnresolved) || !ambiguous && err != nil {
				t.Fatalf("drain=%v", err)
			}
		})
	}
}

type rejectionStore struct {
	*mcptest.Store
	ambiguous bool
	calls     int
}

func (s *rejectionStore) ReserveMutation(ctx context.Context, turn mcptest.Turn, request mcp.MutationRequest) (mcpgithub.PublicationRecord, error) {
	if request.ToolName == mcp.ToolRequestReview {
		s.calls++
		if s.ambiguous && s.calls == 1 {
			return mcpgithub.PublicationRecord{}, errors.New("lost commit acknowledgment")
		}
		return mcpgithub.PublicationRecord{}, &mcp.MutationRejection{Cause: errPendingHumanInput, Message: errPendingHumanInput.Error()}
	}
	return s.Store.ReserveMutation(ctx, turn, request)
}

var errPendingHumanInput = errors.New("pending human input must be handled first")
