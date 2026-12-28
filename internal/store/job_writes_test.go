package store

import (
	"encoding/json"
	"testing"
)

func TestValidateJobInsertPreservesJSONIntegers(t *testing.T) {
	t.Parallel()
	payload := json.RawMessage(`{"revision":9007199254740993}`)
	validated, err := validateJobInsert(jobInsert{
		queue:          "test",
		kind:           "TEST",
		payload:        payload,
		maxAttempts:    1,
		idempotencyKey: "large-json-integer",
		scope:          jobInsertScope{agentParticipantID: "10000000-0000-4000-8000-000000000001"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(validated.payload) != string(payload) {
		t.Fatalf("validated payload = %s, want %s", validated.payload, payload)
	}
}
