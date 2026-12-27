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
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

// DiagnosticGateway registers and initializes one Developer Turn on a gateway that logs JSON diagnostics to logs.
// The Turn of a production backend has a Pull Request, whose reads reach GitHub.
func DiagnosticGateway(t *testing.T, backend any, durable *Store, ledger *RecordingLedger, logs io.Writer) (*Gateway, mcp.Registration) {
	t.Helper()
	now := time.Now()
	gateway, err := NewGateway(Config{
		EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend, Ledger: ledger,
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := ValidScope(now)
	scope.HeadSHA = HeadSHA
	if _, production := backend.(*mcpgithub.Provider); production {
		scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
	}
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
	for _, secret := range []string{"private-sentinel", "credential-sentinel"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("logs disclosed %s", secret)
		}
	}
	return entries
}

// The diagnostic calls are tools/call requests carrying a sentinel request
// ID: DiagnosticCall of a tool that every Turn may call, and
// DiagnosticPullRequestCall of one that reads GitHub.
const (
	DiagnosticCall            = `{"jsonrpc":"2.0","id":"private-sentinel","method":"tools/call","params":{"name":"get_work_item","arguments":{}}}`
	DiagnosticPullRequestCall = `{"jsonrpc":"2.0","id":"private-sentinel","method":"tools/call","params":{"name":"get_pull_request","arguments":{}}}`
)
