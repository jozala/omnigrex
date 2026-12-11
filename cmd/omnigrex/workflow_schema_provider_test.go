package main

import (
	"bytes"
	"os"
	"testing"
)

// Phase-two slice F2e (plan section 3.14, Q30): cmd/omnigrex composes the
// coordinator with the GitHub provider, so the schema it publishes is
// generated from the core and the GitHub provider and stays the schema
// repository owners validate against today.
func TestWorkflowSchemaIsGeneratedWithTheGitHubProvider(t *testing.T) {
	want, err := os.ReadFile("../../internal/provider/github/testdata/workflow-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runWorkflowSchema(nil, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("workflow-schema = %d, stderr %q; want 0 without diagnostics", code, stderr.String())
	}
	if !bytes.Equal(stdout.Bytes(), want) {
		t.Errorf("workflow-schema wrote a schema that differs from the GitHub provider's published schema:\n%s", stdout.String())
	}
}
