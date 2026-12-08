package definition

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// Snapshot is the Definition an Attempt runs (Q8): its canonical JSON
// content, the lowercase hex SHA-256 of that content, which addresses it in
// storage, and the default-branch commit it was loaded from. The content
// holds the Workflow name and every Stage member in canonical form, never
// the commit, so equal Definitions share one stored content.
type Snapshot struct {
	SourceCommit string
	Canonical    []byte
	Hash         string
}

// Snapshot returns the canonical snapshot of the Definition loaded from
// sourceCommit, an exact lowercase commit SHA.
func (definition Definition) Snapshot(sourceCommit string) (Snapshot, error) {
	if !ValidCommitSHA(sourceCommit) {
		return Snapshot{}, ErrInvalidCommitSHA
	}
	canonical, err := definition.canonical()
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{SourceCommit: sourceCommit, Canonical: canonical, Hash: ContentHash(canonical)}, nil
}

// ContentHash is the lowercase hex SHA-256 that addresses snapshot content.
func ContentHash(canonical []byte) string {
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:])
}

// canonical is the compact JSON of the Definition with sorted members and
// every default made explicit.
func (definition Definition) canonical() ([]byte, error) {
	stages := map[string]any{}
	for name, stage := range definition.stages {
		members := stageKinds[stage.kind].canonical(stage)
		members["kind"] = stage.kind
		triggers := make([]any, 0, len(stage.triggers))
		for _, trigger := range stage.triggers {
			triggers = append(triggers, map[string]any{trigger.Kind: triggerKinds[trigger.Kind].encode(trigger)})
		}
		members["triggers"] = triggers
		outcomes := map[string]any{}
		for _, outcome := range stage.outcomes {
			outcomes[outcome.Name] = map[string]any{"kind": outcome.Kind, "ends_attempt": outcome.EndsAttempt}
		}
		members["outcomes"] = outcomes
		stages[name] = members
	}
	encoded, err := json.Marshal(map[string]any{"name": definition.name, "version": Version, "stages": stages})
	if err != nil {
		return nil, fmt.Errorf("encode the Workflow Definition snapshot: %w", err)
	}
	return encoded, nil
}

// Restore decodes the canonical content of a snapshot and validates it as
// Parse validates a file: the snapshot an Attempt stored is the Definition
// it runs, whatever the default branch holds now. Every failure wraps
// ErrInvalidDefinition.
func Restore(canonical []byte) (Definition, error) {
	definition, err := restore(canonical)
	if err != nil {
		return Definition{}, fmt.Errorf("%w snapshot: %w", ErrInvalidDefinition, err)
	}
	return definition, nil
}

func restore(canonical []byte) (Definition, error) {
	document, err := decodeJSONObject(canonical)
	if err != nil {
		return Definition{}, err
	}
	name, ok := document["name"].(string)
	if !ok || !ValidWorkflowName(name) {
		return Definition{}, errors.New("the snapshot has no valid Workflow name")
	}
	delete(document, "name")
	return fromDocument(name, document)
}

// ValidCommitSHA reports whether value is an exact lowercase 40-character
// hex commit SHA.
func ValidCommitSHA(value string) bool {
	if len(value) != 40 {
		return false
	}
	for _, character := range value {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	return true
}
