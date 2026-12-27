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
	if !validCommitSHA(sourceCommit) {
		return Snapshot{}, ErrInvalidCommitSHA
	}
	canonical, err := definition.canonical()
	if err != nil {
		return Snapshot{}, err
	}
	digest := sha256.Sum256(canonical)
	return Snapshot{SourceCommit: sourceCommit, Canonical: canonical, Hash: hex.EncodeToString(digest[:])}, nil
}

// canonical is the compact JSON of the Definition with sorted members and
// every default of a Stage made explicit; a Workflow member that the
// Definition leaves at its default is absent.
func (definition Definition) canonical() ([]byte, error) {
	stages := map[string]any{}
	for name, stage := range definition.stages {
		members := stageKinds[stage.kind].canonical(stage)
		members["kind"] = stage.kind
		triggers := make([]any, 0, len(stage.triggers))
		for _, trigger := range stage.triggers {
			triggers = append(triggers, trigger.encode())
		}
		members["triggers"] = triggers
		outcomes := map[string]any{}
		for _, outcome := range stage.outcomes {
			encoded := map[string]any{"ends_attempt": outcome.EndsAttempt}
			if outcome.Kind != "" {
				encoded["kind"] = outcome.Kind
			}
			if outcome.Description != "" {
				encoded["description"] = outcome.Description
			}
			if actions := stage.actions[outcome.Name]; len(actions) != 0 {
				encoded["actions"] = encodeActions(actions)
			}
			outcomes[outcome.Name] = encoded
		}
		members["outcomes"] = outcomes
		if len(stage.onStart) != 0 {
			members["on_start"] = encodeActions(stage.onStart)
		}
		if stage.status.declared() {
			members[memberStatus] = stage.status.encode()
		}
		if stageKinds[stage.kind].budgeted {
			members["max_activations_per_attempt"] = stage.maxActivations
			if len(stage.onLimitExhausted) != 0 {
				members["on_limit_exhausted"] = encodeActions(stage.onLimitExhausted)
			}
		}
		stages[name] = members
	}
	document := map[string]any{"name": definition.name, "version": Version, "stages": stages}
	if len(definition.onHandoff) != 0 {
		document["on_handoff"] = encodeActions(definition.onHandoff)
	}
	if len(definition.onCancel) != 0 {
		document["on_cancel"] = encodeActions(definition.onCancel)
	}
	if definition.startedBy.declared {
		document[memberStartedBy] = definition.startedBy.encode()
	}
	if definition.keepOpenOnMerge {
		document[memberCloseOnMerge] = false
	}
	if len(definition.states) != 0 {
		states := map[string]any{}
		for state, indicator := range definition.states {
			states[state] = indicator.encode()
		}
		document[memberStates] = states
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode the Workflow Definition snapshot: %w", err)
	}
	return encoded, nil
}

// Restore returns the Definition of stored snapshot content whose content hash
// is hash: the snapshot an Attempt stored is the Definition it runs, whatever
// the default branch holds now (Q8). It verifies the hash and decodes the
// content structurally, against the schema of the registered kinds, but
// applies no semantic rule: those run when a Definition is loaded, so an
// in-flight Attempt keeps running when a rule tightens later. Every failure
// wraps ErrInvalidDefinition.
func Restore(hash string, canonical []byte) (Definition, error) {
	definition, err := restore(hash, canonical)
	if err != nil {
		return Definition{}, fmt.Errorf("%w snapshot: %w", ErrInvalidDefinition, err)
	}
	return definition, nil
}

func restore(hash string, canonical []byte) (Definition, error) {
	digest := sha256.Sum256(canonical)
	if hash != hex.EncodeToString(digest[:]) {
		return Definition{}, errors.New("the content is not the content of the snapshot hash")
	}
	document, err := decodeJSONObject(canonical)
	if err != nil {
		return Definition{}, err
	}
	name, ok := document["name"].(string)
	if !ok || !ValidWorkflowName(name) {
		return Definition{}, errors.New("the snapshot has no valid Workflow name")
	}
	delete(document, "name")
	return decode(name, document)
}

// validCommitSHA reports whether value is an exact lowercase 40-character
// hex commit SHA.
func validCommitSHA(value string) bool {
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
