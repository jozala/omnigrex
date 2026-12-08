package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func TestWorkflowSchemaWritesThePublishedDefinitionSchema(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runWorkflowSchema(nil, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("workflow-schema = %d, stderr %q; want 0 without diagnostics", code, stderr.String())
	}
	want, err := definition.Schema()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stdout.Bytes(), want) || !json.Valid(stdout.Bytes()) {
		t.Fatalf("workflow-schema wrote %q, want the published schema", stdout.String())
	}
	stdout.Reset()
	if code := runWorkflowSchema([]string{"extra"}, &stdout, &stderr); code != 2 || stdout.Len() != 0 {
		t.Fatalf("workflow-schema extra = %d with output %q, want 2 and no schema", code, stdout.String())
	}
}
