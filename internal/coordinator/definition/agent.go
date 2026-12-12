package definition

import (
	"fmt"
	"unicode/utf8"
)

// MaxInstructionsLength bounds the Stage instructions that render on top of
// the Role and Agent Profile instructions (Q17), in characters.
const MaxInstructionsLength = 16 << 10

// The agent Stage kind runs one Agent Turn of the Stage's Agent Profile
// (Q19). It is the implicit kind of a Stage without a kind member. Its
// members are the bound Profile, optional Stage instructions, and the inputs
// rendered into the Turn's prompt, in order (Q17).
func init() {
	registerStageKind(stageKind{
		name:     "agent",
		implicit: true,
		properties: func() map[string]any {
			return map[string]any{
				"profile": map[string]any{
					"description": "The Agent Profile of .omnigrex/team at the Definition's commit whose Turns run the Stage.",
					"type":        "string", "pattern": profileName.String(),
				},
				"instructions": map[string]any{
					"description": "Stage instructions, rendered on top of the Role and Agent Profile instructions.",
					"type":        "string", "maxLength": MaxInstructionsLength,
				},
				"inputs": map[string]any{
					"description": "The inputs rendered into the Turn's prompt, in order (Q17).",
					"type":        "array", "uniqueItems": true,
					"items": map[string]any{"$ref": "#/$defs/input"},
				},
			}
		},
		required: []string{"profile"},
		budgeted: true,
		configure: func(stage *Stage, members map[string]any) error {
			stage.profile = members["profile"].(string)
			if instructions, present := members["instructions"]; present {
				stage.instructions = instructions.(string)
			}
			stage.inputs = []Input{}
			if inputs, present := members["inputs"]; present {
				stage.inputs = decodeInputs(inputs.([]any))
			}
			return nil
		},
		validate: func(stage Stage) error {
			if !utf8.ValidString(stage.instructions) {
				return fmt.Errorf("Stage %s: instructions are not UTF-8", stage.name)
			}
			if err := validateInputItems(stage.inputs); err != nil {
				return fmt.Errorf("Stage %s: %w", stage.name, err)
			}
			return nil
		},
		canonical: func(stage Stage) map[string]any {
			members := map[string]any{"profile": stage.profile, "inputs": canonicalInputs(stage.inputs)}
			if stage.instructions != "" {
				members["instructions"] = stage.instructions
			}
			return members
		},
	})
}
