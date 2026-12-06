package turnexecution_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestCanonicalCapabilityGrantIsAnOrderInsensitiveSet(t *testing.T) {
	request := turnexecution.TurnRequest{
		ID: "request-1", SessionID: "session-1", Intent: json.RawMessage(`{"b":1,"a":2}`),
		Capabilities: []string{"counter_read", "counter_increment"}, Route: "route",
	}
	first, err := turnexecution.Canonicalize(request)
	if err != nil {
		t.Fatalf("Canonicalize() error = %v", err)
	}
	request.Capabilities = []string{"counter_increment", "counter_read"}
	request.Intent = json.RawMessage(`{"a":2,"b":1}`)
	second, err := turnexecution.Canonicalize(request)
	if err != nil {
		t.Fatalf("Canonicalize() of the reordered request error = %v", err)
	}
	if first.Digest != second.Digest || !slices.Equal(first.Capabilities, []string{"counter_increment", "counter_read"}) {
		t.Fatalf("canonical requests = %#v and %#v, want one sorted grant and digest", first, second)
	}
	request.Capabilities = []string{"counter_read", "counter_read"}
	if _, err := turnexecution.Canonicalize(request); !errors.Is(err, turnexecution.ErrTurnRequestInvalid) {
		t.Fatalf("Canonicalize() with a duplicate capability error = %v, want ErrTurnRequestInvalid", err)
	}
}
