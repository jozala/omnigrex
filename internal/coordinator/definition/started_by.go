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
	// MaxPerSourceLimit bounds the max_per_source of a started_by entry.
	MaxPerSourceLimit = 1000
)

// humanBindings are the started_by entries that integration providers
// register, each admitting a human's binding of the provider's subjects,
// such as the GitHub provider's github_label, a binding label (M7-Q23).
var humanBindings = map[string]struct{}{}

// RegisterHumanBinding registers a provider's started_by entry that admits
// a human's binding.
func RegisterHumanBinding(name string) { register(humanBindings, name, struct{}{}) }

// startedBy is a Definition's started_by (M7-Q23): whether it declares one,
// the entries that admit a human's binding it lists, and the Workflows
// whose Dispatchers may start it, each with how many Work Items one Source
// Work Item may start into it.
type startedBy struct {
	declared  bool
	human     []string
	workflows map[string]int
}

// startedBySchema is the schema of the started_by member: its entries are
// the registered human bindings and the workflow entries.
func startedBySchema() map[string]any {
	entries := []any{
		ClosedObject(map[string]any{
			"workflow": map[string]any{
				"description": "The Workflow, on the default branch, whose Dispatchers may start this Workflow.",
				"type":        "string", "pattern": workflowName.String(), "maxLength": MaxWorkflowNameLength,
			},
			"max_per_source": map[string]any{
				"description": "How many Work Items one Source Work Item may start into this Workflow, across all its Attempts.",
				"type":        "integer", "minimum": 1, "maximum": MaxPerSourceLimit,
			},
		}, "workflow", "max_per_source"),
	}
	if len(humanBindings) != 0 {
		entries = append(entries, map[string]any{
			"description": "A human's binding starts the Workflow, such as a binding label.", "type": "string", "enum": stringsAsAny(sortedNames(humanBindings)),
		})
	}
	return map[string]any{
		"description": "What may start the Workflow (M7-Q23): a human binding entry of the integration provider, such as its binding label, admits a human's binding, and a workflow entry admits the Work Items " +
			"that a Dispatcher of that Workflow starts through create_work_item, at most max_per_source from one Source Work Item. " +
			"Without started_by, only a human's binding starts the Workflow.",
		"type": "array", "minItems": 1, "uniqueItems": true,
		"items": map[string]any{"oneOf": entries},
	}
}

// decodeStartedBy decodes a started_by member that the schema validated.
func decodeStartedBy(value any) (startedBy, error) {
	decoded := startedBy{declared: true, workflows: map[string]int{}}
	for _, entry := range value.([]any) {
		object, isObject := entry.(map[string]any)
		if !isObject {
			decoded.human = append(decoded.human, entry.(string))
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

// encode is the canonical form of a declared started_by: the human
// bindings first, sorted, then the workflow entries by name.
func (admission startedBy) encode() []any {
	var entries []any
	for _, name := range slices.Sorted(slices.Values(admission.human)) {
		entries = append(entries, name)
	}
	for _, name := range slices.Sorted(maps.Keys(admission.workflows)) {
		entries = append(entries, map[string]any{"workflow": name, "max_per_source": admission.workflows[name]})
	}
	return entries
}

// AdmitsHumanBinding reports whether a human's binding starts the
// Workflow: it has no started_by, or its started_by lists a human binding,
// such as github_label (M7-Q23).
func (definition Definition) AdmitsHumanBinding() bool {
	return !definition.startedBy.declared || len(definition.startedBy.human) != 0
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
