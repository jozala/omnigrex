package main

import (
	"fmt"
	"io"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	// The GitHub provider registers its kinds on import, so the schema is
	// generated from the core and the provider Omnigrex composes (Q30).
	_ "github.com/jozala/omnigrex/internal/provider/github"
)

// runWorkflowSchema writes the published JSON Schema of the Workflow
// Definition format (Q7), generated from the same registries the
// coordinator validates every Definition with, the core's and the GitHub
// provider's, so repository owners can check their .omnigrex/workflows files
// against it. It takes no arguments.
func runWorkflowSchema(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		_, _ = fmt.Fprintln(stderr, "workflow-schema takes no arguments")
		return 2
	}
	schema, err := definition.Schema()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "workflow-schema: %v\n", err)
		return 1
	}
	if _, err := stdout.Write(schema); err != nil {
		_, _ = fmt.Fprintf(stderr, "workflow-schema: %v\n", err)
		return 1
	}
	return 0
}
