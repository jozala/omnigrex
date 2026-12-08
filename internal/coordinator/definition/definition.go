// Package definition holds the repository-owned Workflow Definitions of the
// configurable coordinator (phase-two plan sections 3.1 and 3.3-3.7): strict
// version 1 YAML files .omnigrex/workflows/<name>.yaml (Q3), their loader
// (Q7), their per-Attempt snapshot (Q8), and the registries of Stage,
// trigger, action, and outcome kinds from which both the validator and the
// published JSON Schema derive (section 6.5).
//
// Validation is structural, by the generated JSON Schema, and then semantic,
// by the registered kinds. A construct that no registry holds is rejected,
// never ignored, so a partial feature cannot silently change behavior.
package definition

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/role"
)

const (
	// Directory holds one Definition file <name>.yaml per Workflow (Q3).
	Directory = ".omnigrex/workflows"
	// Version is the only Definition format version.
	Version = 1
	// MaxFileSize is the byte limit of one Definition file (Q7).
	MaxFileSize = 64 << 10
	// MaxWorkflowNameLength keeps the binding label omnigrex:workflow:<name>
	// within GitHub's 50-character label limit.
	MaxWorkflowNameLength = 32
	fileExtension         = ".yaml"
)

var (
	// ErrInvalidDefinition reports a Definition, or a Definition load, that
	// fails validation. Retrying the same commit cannot fix it.
	ErrInvalidDefinition = errors.New("invalid Workflow Definition")
	// ErrInvalidCommitSHA reports a default-branch commit that is not an
	// exact lowercase commit SHA.
	ErrInvalidCommitSHA = errors.New("invalid Workflow Definition commit SHA")
	// ErrMissingSource reports a loader without a repository source.
	ErrMissingSource = errors.New("Workflow Definition source is required")
	// ErrUnknownOutcome reports a declared outcome that the Stage does not
	// define.
	ErrUnknownOutcome = errors.New("the Stage defines no such outcome")
	// ErrOutcomeNotAuthorized reports an outcome whose kind the Turn's Role
	// may not declare (Q18).
	ErrOutcomeNotAuthorized = errors.New("the Turn's Role may not declare the outcome kind")
	// ErrOutcomeEvidence reports an outcome whose kind's evidence contract
	// does not hold (Q5).
	ErrOutcomeEvidence = errors.New("the outcome's evidence contract does not hold")
)

var (
	workflowName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	memberName   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	profileName  = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	kindName     = memberName
)

// maxMemberNameLength bounds Stage, outcome, and Agent Profile names.
const maxMemberNameLength = 64

// ValidWorkflowName reports whether name is a Workflow name: lowercase words
// joined by hyphens, at most MaxWorkflowNameLength characters.
func ValidWorkflowName(name string) bool {
	return len(name) <= MaxWorkflowNameLength && workflowName.MatchString(name)
}

// Definition is one validated Workflow Definition.
type Definition struct {
	name   string
	stages map[string]Stage
}

// Stage is one validated Stage of a Definition.
type Stage struct {
	name     string
	kind     string
	triggers []stageTrigger
	outcomes map[string]Outcome
	// The members of the agent Stage kind.
	profile      string
	instructions string
	inputs       []string
}

// stageTrigger is one trigger of a Stage: its kind and, for omnigrex_event, the
// event it subscribes to.
type stageTrigger struct {
	kind  string
	event string
}

// Outcome is one named outcome of a Stage and the outcome kind it maps to
// (Q5).
type Outcome struct {
	Name        string
	Kind        string
	EndsAttempt bool
}

// Parse strictly decodes and validates the Definition file at filePath, a
// direct child of Directory named <name>.yaml; the file name is the Workflow
// name. Every failure wraps ErrInvalidDefinition and names filePath.
func Parse(filePath string, content []byte) (Definition, error) {
	definition, err := parse(filePath, content)
	if err != nil {
		return Definition{}, fmt.Errorf("%w %s: %w", ErrInvalidDefinition, filePath, err)
	}
	return definition, nil
}

func parse(filePath string, content []byte) (Definition, error) {
	directory, file := path.Split(filePath)
	name, isYAML := strings.CutSuffix(file, fileExtension)
	if directory != Directory+"/" || !isYAML || !ValidWorkflowName(name) {
		return Definition{}, fmt.Errorf("a Definition is a file %s/<name>%s whose name is lowercase words joined by hyphens, at most %d characters", Directory, fileExtension, MaxWorkflowNameLength)
	}
	if len(content) > MaxFileSize {
		return Definition{}, fmt.Errorf("the file exceeds %d bytes", MaxFileSize)
	}
	document, err := decodeYAML(content)
	if err != nil {
		return Definition{}, err
	}
	return fromDocument(name, document)
}

// fromDocument decodes a document structurally and applies the semantic
// rules of the registered kinds.
func fromDocument(name string, document any) (Definition, error) {
	definition, err := decode(name, document)
	if err != nil {
		return Definition{}, err
	}
	if err := definition.validate(); err != nil {
		return Definition{}, err
	}
	return definition, nil
}

// decode validates a decoded document against the generated schema and
// decodes it into the Definition model, without the semantic rules.
func decode(name string, document any) (Definition, error) {
	schema := generatedSchema()
	if err := evaluate(schema, schema, document, ""); err != nil {
		return Definition{}, err
	}
	members := document.(map[string]any)
	definition := Definition{name: name, stages: map[string]Stage{}}
	for stageName, value := range members["stages"].(map[string]any) {
		definition.stages[stageName] = decodeStage(stageName, value.(map[string]any))
	}
	return definition, nil
}

func decodeStage(name string, members map[string]any) Stage {
	stage := Stage{name: name, outcomes: map[string]Outcome{}}
	stage.kind = implicitStageKind()
	if kind, present := members["kind"]; present {
		stage.kind = kind.(string)
	}
	for _, value := range members["triggers"].([]any) {
		for kind, member := range value.(map[string]any) {
			stage.triggers = append(stage.triggers, triggerKinds[kind].decode(member))
		}
	}
	for outcomeName, value := range members["outcomes"].(map[string]any) {
		outcome := value.(map[string]any)
		ends, _ := outcome["ends_attempt"].(bool)
		stage.outcomes[outcomeName] = Outcome{Name: outcomeName, Kind: outcome["kind"].(string), EndsAttempt: ends}
	}
	stageKinds[stage.kind].configure(&stage, members)
	return stage
}

func implicitStageKind() string {
	for name, kind := range stageKinds {
		if kind.implicit {
			return name
		}
	}
	return ""
}

// validate applies the semantic rules that the schema does not express.
func (definition Definition) validate() error {
	subscribers := map[string][]string{}
	for _, stageName := range definition.stageNames() {
		stage := definition.stages[stageName]
		for _, trigger := range stage.triggers {
			if err := triggerKinds[trigger.kind].validate(trigger); err != nil {
				return fmt.Errorf("Stage %s: %w", stageName, err)
			}
			if trigger.kind == "omnigrex_event" {
				subscribers[trigger.event] = append(subscribers[trigger.event], stageName)
			}
		}
		if err := stageKinds[stage.kind].validate(stage); err != nil {
			return err
		}
	}
	// Two Stages activated by one event need the activation queue (Q15),
	// which no merged slice implements yet.
	for event, stages := range subscribers {
		if len(stages) > 1 {
			return fmt.Errorf("the Stages %s all subscribe to the event %s; at most one Stage may", strings.Join(stages, ", "), event)
		}
	}
	return nil
}

// Name is the Workflow name.
func (definition Definition) Name() string { return definition.name }

// Stage returns the named Stage.
func (definition Definition) Stage(name string) (Stage, bool) {
	stage, found := definition.stages[name]
	return stage.clone(), found
}

// stageNames returns the Stage names, sorted.
func (definition Definition) stageNames() []string {
	return slices.Sorted(maps.Keys(definition.stages))
}

// Activated returns the Stage that an emitted event activates, if any.
func (definition Definition) Activated(event string) (Stage, bool) {
	for _, name := range definition.stageNames() {
		stage := definition.stages[name]
		if slices.ContainsFunc(stage.triggers, func(trigger stageTrigger) bool {
			return trigger.kind == "omnigrex_event" && trigger.event == event
		}) {
			return stage.clone(), true
		}
	}
	return Stage{}, false
}

func (stage Stage) clone() Stage {
	stage.triggers = slices.Clone(stage.triggers)
	stage.outcomes = maps.Clone(stage.outcomes)
	stage.inputs = slices.Clone(stage.inputs)
	return stage
}

// Name is the Stage name.
func (stage Stage) Name() string { return stage.name }

// Profile is the Agent Profile an agent Stage binds (Q19).
func (stage Stage) Profile() string { return stage.profile }

// Instructions are the Stage instructions rendered on top of the Role and
// Agent Profile instructions (Q17).
func (stage Stage) Instructions() string { return stage.instructions }

// Inputs are the input sources rendered into the Turn's prompt, in their
// Definition order.
func (stage Stage) Inputs() []string { return slices.Clone(stage.inputs) }

// Outcomes returns the Stage's outcomes sorted by name.
func (stage Stage) Outcomes() []Outcome {
	outcomes := make([]Outcome, 0, len(stage.outcomes))
	for _, name := range slices.Sorted(maps.Keys(stage.outcomes)) {
		outcomes = append(outcomes, stage.outcomes[name])
	}
	return outcomes
}

// Declaration is a declared outcome that the Stage accepted. Head is the
// Change Proposal head its evidence verified, for a kind whose contract names
// one, so the declaration points at a verified revision.
type Declaration struct {
	Outcome, Kind, Head string
	EndsAttempt         bool
}

// Evidence is what the coordinator observes, never what the agent claims,
// for the evidence contract of one declaration.
type Evidence interface {
	ChangeProposal(context.Context) (ChangeProposalEvidence, error)
}

// ChangeProposalEvidence is what the coordinator observed for one
// declaration: whether the Work Item has an associated Change Proposal (Q20),
// whether it is open, its current head, and the head Omnigrex published to
// it for the declaring Turn ("" when it published none).
type ChangeProposalEvidence struct {
	Associated, Open    bool
	Head, PublishedHead string
}

// Declare resolves the outcome that a Turn of Role actor declares through
// complete_stage (Q5, Q18): the named outcome must exist, the actor's Role
// must be allowed to declare the outcome's kind, which is checked before any
// evidence is read, and the kind's evidence contract must hold.
func (stage Stage) Declare(ctx context.Context, actor role.ID, outcome string, evidence Evidence) (Declaration, error) {
	declared, found := stage.outcomes[outcome]
	if !found {
		return Declaration{}, fmt.Errorf("%w: %q of Stage %s", ErrUnknownOutcome, outcome, stage.name)
	}
	kind := outcomeKinds[declared.Kind]
	if !kind.declarableBy(actor) {
		return Declaration{}, fmt.Errorf("%w: Role %q may not declare %s", ErrOutcomeNotAuthorized, actor, declared.Kind)
	}
	head, err := kind.verify(ctx, evidence)
	if err != nil {
		return Declaration{}, err
	}
	return Declaration{Outcome: declared.Name, Kind: declared.Kind, Head: head, EndsAttempt: declared.EndsAttempt}, nil
}

// undeclarableKinds returns the sorted outcome kinds of the Stage that a Turn
// of Role actor may not declare (Q18).
func (stage Stage) undeclarableKinds(actor role.ID) []string {
	var kinds []string
	for _, outcome := range stage.outcomes {
		if !outcomeKinds[outcome.Kind].declarableBy(actor) && !slices.Contains(kinds, outcome.Kind) {
			kinds = append(kinds, outcome.Kind)
		}
	}
	slices.Sort(kinds)
	return kinds
}
