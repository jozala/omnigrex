package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// secretPorts stands in for a registration-bound application adapter that
// holds Turn authority, such as the legacy lease binding.
type secretPorts struct{ OwnerToken string }

func (secretPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func TestInvocationFormattingDoesNotExposeTurnFence(t *testing.T) {
	const secret = "private-turn-owner-token"
	invocation := Invocation{Ports: secretPorts{OwnerToken: secret}}
	encoded, err := json.Marshal(invocation)
	if err != nil {
		t.Fatal(err)
	}
	for _, rendered := range []string{fmt.Sprint(invocation), fmt.Sprintf("%#v", invocation), string(encoded)} {
		if strings.Contains(rendered, secret) {
			t.Fatal("formatted MCP invocation exposed its Turn fence")
		}
	}
}
