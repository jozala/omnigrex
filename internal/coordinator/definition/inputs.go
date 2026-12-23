package definition

import (
	"fmt"
	"slices"
	"unicode/utf8"
)

// Input sources are the fixed, code-defined set of sources a Stage may
// render into its Turn's prompt (Q17): those that every activation can have,
// and those that a trigger kind supplies (TriggerKind.Inputs), such as the
// text of an action or a Review. A Stage's inputs member lists them in prompt order, each a
// source by name, a source with its options, or a literal value. Anything
// larger or more dynamic is retrieved by the agent through MCP tools. Every
// trigger of a Stage must supply each of its required inputs, which the
// Definition's validation checks.
const (
	// InputWorkItem is the Work Item with its title, its description, and
	// its conversation, which every activation has.
	InputWorkItem = "work_item"
	// InputChangeProposal is the Work Item's Change Proposal at the head
	// that the triggering event carries: only an event whose every emitter
	// is an outcome that verified a Change Proposal head provides it.
	InputChangeProposal = "change_proposal"
	// InputEvent is the triggering event with its payload and provenance:
	// only an event that a Stage emits provides it.
	InputEvent = "event"
	// InputLiteral is a value written in the Definition, which every
	// activation supplies.
	InputLiteral = "literal"
)

// MaxInputText bounds a literal value and the prefix of an input, in
// characters (decided 2026-12-10).
const MaxInputText = 4000

// The members of an input source's options.
const (
	inputPrefix   = "prefix"
	inputOptional = "optional"
)

// coreInputSources are the input sources of the core.
var coreInputSources = []string{InputChangeProposal, InputEvent, InputWorkItem}

// Input is one input of an agent Stage's Turn prompt (Q17), in its
// Definition order: a source, with the Prefix text that introduces it in
// the prompt, or "" for none, and Optional when a trigger that cannot
// supply it activates the Stage without it instead of failing validation
// (decided 2026-12-10); or a literal, whose Source is InputLiteral and whose
// Literal is its value, which every activation supplies, so it is never
// optional.
type Input struct {
	Source   string
	Prefix   string
	Optional bool
	Literal  string
}

// inputSourceNames returns the input source names, the core's and those
// that the registered trigger kinds supply, sorted.
func inputSourceNames() []string {
	names := slices.Clone(coreInputSources)
	for _, kind := range triggerKinds {
		names = append(names, kind.inputs...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// inputDefinitions are the JSON Schemas of one input and of a source's
// options, the $defs input and input_options.
func inputDefinitions() map[string]any {
	sources := inputSourceNames()
	prefix := map[string]any{
		"description": "The text that introduces the input in the Turn's prompt.",
		"type":        "string", "minLength": 1, "maxLength": MaxInputText,
	}
	properties := map[string]any{}
	var alternatives []any
	for _, source := range sources {
		properties[source] = map[string]any{"$ref": "#/$defs/input_options"}
		alternatives = append(alternatives, map[string]any{"required": []any{source}})
	}
	withOptions := ClosedObject(properties)
	withOptions["description"] = "An input source with its options."
	withOptions["oneOf"] = alternatives
	literal := ClosedObject(map[string]any{
		InputLiteral: map[string]any{
			"description": "The literal value rendered into the Turn's prompt.",
			"type":        "string", "minLength": 1, "maxLength": MaxInputText,
		},
		inputPrefix: prefix,
	}, InputLiteral)
	literal["description"] = "A literal value written in the Definition, which every activation supplies."
	options := ClosedObject(map[string]any{
		inputOptional: map[string]any{
			"description": "Whether a trigger that cannot supply the input activates the Stage without it, instead of failing validation (decided 2026-12-10); false without it.",
			"type":        "boolean",
		},
		inputPrefix: prefix,
	})
	options["description"] = "The options of an input source."
	return map[string]any{
		"input": map[string]any{
			"description": "One input of the Turn's prompt (Q17): an input source by name, a single member named after its input source with the source's options, or a literal value written in the Definition.",
			"oneOf": []any{
				map[string]any{
					"description": "An input source by name, required and without a prefix.",
					"type":        "string", "enum": stringsAsAny(sources),
				},
				withOptions,
				literal,
			},
		},
		"input_options": options,
	}
}

// decodeInputs decodes the items of a structurally valid inputs member.
func decodeInputs(items []any) []Input {
	inputs := make([]Input, 0, len(items))
	for _, item := range items {
		switch value := item.(type) {
		case string:
			inputs = append(inputs, Input{Source: value})
		case map[string]any:
			if literal, isLiteral := value[InputLiteral].(string); isLiteral {
				prefix, _ := value[inputPrefix].(string)
				inputs = append(inputs, Input{Source: InputLiteral, Literal: literal, Prefix: prefix})
				continue
			}
			// The schema admits exactly one source member.
			for source, options := range value {
				members := options.(map[string]any)
				prefix, _ := members[inputPrefix].(string)
				optional, _ := members[inputOptional].(bool)
				inputs = append(inputs, Input{Source: source, Prefix: prefix, Optional: optional})
			}
		}
	}
	return inputs
}

// canonicalInputs returns inputs in canonical form (Q8): a source as its
// object with optional explicit, and a literal as its object, so that a
// source by name and its object with the default options are the same
// Definition.
func canonicalInputs(inputs []Input) []any {
	canonical := make([]any, 0, len(inputs))
	for _, input := range inputs {
		if input.Source == InputLiteral {
			literal := map[string]any{InputLiteral: input.Literal}
			if input.Prefix != "" {
				literal[inputPrefix] = input.Prefix
			}
			canonical = append(canonical, literal)
			continue
		}
		options := map[string]any{inputOptional: input.Optional}
		if input.Prefix != "" {
			options[inputPrefix] = input.Prefix
		}
		canonical = append(canonical, map[string]any{input.Source: options})
	}
	return canonical
}

// validateInputItems checks what the schema does not express of a Stage's
// inputs: each source appears at most once, whatever its form, and every
// text is UTF-8.
func validateInputItems(inputs []Input) error {
	var sources []string
	for _, input := range inputs {
		if !utf8.ValidString(input.Prefix) || !utf8.ValidString(input.Literal) {
			return fmt.Errorf("the text of the %s input is not UTF-8", input.Source)
		}
		if input.Source == InputLiteral {
			continue
		}
		if slices.Contains(sources, input.Source) {
			return fmt.Errorf("the input source %s appears more than once in inputs", input.Source)
		}
		sources = append(sources, input.Source)
	}
	return nil
}
