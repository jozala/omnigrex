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
// members are the bound Profile, optional Stage instructions, and the input
// sources rendered into the Turn's prompt (Q17).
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
					"description": "The input sources rendered into the Turn's prompt.",
					"type":        "array", "uniqueItems": true,
					"items": map[string]any{"type": "string", "enum": stringsAsAny(inputSourceNames())},
				},
			}
		},
		required: []string{"profile"},
		configure: func(stage *Stage, members map[string]any) {
			stage.profile = members["profile"].(string)
			if instructions, present := members["instructions"]; present {
				stage.instructions = instructions.(string)
			}
			stage.inputs = []string{}
			if inputs, present := members["inputs"]; present {
				for _, input := range inputs.([]any) {
					stage.inputs = append(stage.inputs, input.(string))
				}
			}
		},
		validate: func(stage Stage) error {
			if !utf8.ValidString(stage.instructions) {
				return fmt.Errorf("Stage %s: instructions are not UTF-8", stage.name)
			}
			for _, input := range stage.inputs {
				if !inputSources[input].providedBy(stage.triggers) {
					return fmt.Errorf("Stage %s: no trigger of the Stage provides its input %s", stage.name, input)
				}
			}
			return nil
		},
		canonical: func(stage Stage) map[string]any {
			members := map[string]any{"profile": stage.profile, "inputs": stringsAsAny(stage.inputs)}
			if stage.instructions != "" {
				members["instructions"] = stage.instructions
			}
			return members
		},
	})
}
