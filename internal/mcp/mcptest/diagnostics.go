package mcptest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
)

// DiagnosticGateway registers and initializes one Developer Turn on a gateway that logs JSON diagnostics to logs.
func DiagnosticGateway(t *testing.T, backend any, durable *LegacyStore, ledger *RecordingLedger, logs io.Writer) (*LegacyGateway, mcp.Registration) {
	t.Helper()
	now := time.Now()
	gateway, err := NewLegacyGateway(LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend, Ledger: ledger,
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := ValidScope(now)
	scope.HeadSHA = HeadSHA
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatal(err)
	}
	Initialize(t, gateway, registration)
	return gateway, registration
}

// DiagnosticEntries decodes the JSON diagnostics and fails the test if they disclose a sentinel secret.
func DiagnosticEntries(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var entries []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for {
		var entry map[string]any
		if err := decoder.Decode(&entry); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
	}
	for _, secret := range []string{"private-sentinel", "credential-sentinel", "lease-secret"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("logs disclosed %s", secret)
		}
	}
	return entries
}

// DiagnosticCall is a get_issue tools/call request carrying a sentinel request ID.
const DiagnosticCall = `{"jsonrpc":"2.0","id":"private-sentinel","method":"tools/call","params":{"name":"get_issue","arguments":{}}}`
