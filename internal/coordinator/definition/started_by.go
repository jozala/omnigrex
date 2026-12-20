package definition

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
)

const (
	// memberStartedBy lists what may start a Workflow (M7-Q23).
	memberStartedBy = "started_by"
	// StartedByHumanLabel is the started_by entry that admits a human's
	// binding label (M7-Q23).
	StartedByHumanLabel = "github_label"
	// MaxPerSource bounds the max_per_source of a started_by entry.
	MaxPerSource = 1000
)

// startedBy is a Definition's started_by (M7-Q23): whether it declares one,
// whether it admits a human's binding label, and the Workflows whose
// Dispatchers may start it, each with how many Work Items one Source Work
// Item may start into it.
type startedBy struct {
	declared  bool
	human     bool
	workflows map[string]int
}

// startedBySchema is the schema of the started_by member.
func startedBySchema() map[string]any {
	return map[string]any{
		"description": "What may start the Workflow (M7-Q23): github_label admits a human's binding label, and a workflow entry admits the Work Items " +
			"that a Dispatcher of that Workflow starts through create_work_item, at most max_per_source from one Source Work Item. " +
			"Without started_by, only a human's binding label starts the Workflow.",
		"type": "array", "minItems": 1, "uniqueItems": true,
		"items": map[string]any{"oneOf": []any{
			map[string]any{"description": "A human's binding label starts the Workflow.", "type": "string", "enum": []any{StartedByHumanLabel}},
			ClosedObject(map[string]any{
				"workflow": map[string]any{
					"description": "The Workflow, on the default branch, whose Dispatchers may start this Workflow.",
					"type":        "string", "pattern": workflowName.String(), "maxLength": MaxWorkflowNameLength,
				},
				"max_per_source": map[string]any{
					"description": "How many Work Items one Source Work Item may start into this Workflow, across all its Attempts.",
					"type":        "integer", "minimum": 1, "maximum": MaxPerSource,
				},
			}, "workflow", "max_per_source"),
		}},
	}
}

// decodeStartedBy decodes a started_by member that the schema validated.
func decodeStartedBy(value any) (startedBy, error) {
	decoded := startedBy{declared: true, workflows: map[string]int{}}
	for _, entry := range value.([]any) {
		object, isObject := entry.(map[string]any)
		if !isObject {
			decoded.human = true
			continue
		}
		name := object["workflow"].(string)
		if _, duplicate := decoded.workflows[name]; duplicate {
			return startedBy{}, fmt.Errorf("started_by names the Workflow %s more than once", name)
		}
		// The schema admits only an integer from 1 to MaxPerSource.
		limit, _ := strconv.Atoi(object["max_per_source"].(json.Number).String())
		decoded.workflows[name] = limit
	}
	return decoded, nil
}

// encode is the canonical form of a declared started_by: the human entry
// first, then the workflow entries by name.
func (admission startedBy) encode() []any {
	var entries []any
	if admission.human {
		entries = append(entries, StartedByHumanLabel)
	}
	for _, name := range slices.Sorted(maps.Keys(admission.workflows)) {
		entries = append(entries, map[string]any{"workflow": name, "max_per_source": admission.workflows[name]})
	}
	return entries
}

// AdmitsHumanBinding reports whether a human's binding label starts the
// Workflow: it has no started_by, or its started_by lists github_label
// (M7-Q23).
func (definition Definition) AdmitsHumanBinding() bool {
	return !definition.startedBy.declared || definition.startedBy.human
}

// MaxPerSource reports whether a Dispatcher of the Workflow source may
// start this Workflow, and how many Work Items one Source Work Item may
// start into it (M7-Q23).
func (definition Definition) MaxPerSource(source string) (int, bool) {
	limit, admitted := definition.startedBy.workflows[source]
	return limit, admitted
}

// StartedBy returns the Workflows that the Definition's started_by names,
// sorted.
func (definition Definition) StartedBy() []string {
	return slices.Sorted(maps.Keys(definition.startedBy.workflows))
}
