// Package definition holds the repository-owned Workflow Definitions of the
// configurable coordinator (phase-two plan sections 3.1 and 3.3-3.7): strict
// version 1 YAML files .omnigrex/workflows/<name>.yaml (Q3), their loader
// (Q7), their per-Attempt snapshot (Q8), and the registries of Stage,
// trigger, action, and outcome kinds from which both the validator and the
// published JSON Schema derive (section 6.5). The core registers its own
// kinds, and an integration provider registers its provider-prefixed kinds
// and rules against the same registries (section 3.14, Q29, Q30).
//
// Validation is structural, by the generated JSON Schema, and then semantic,
// by the registered kinds. A construct that no registry holds is rejected,
// never ignored, so a partial feature cannot silently change behavior.
package definition

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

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
	// MaxSummaryLength bounds the summary of an outcome, in characters,
	// whether a Turn declares it or a provider decides it: reported text,
	// never parsed as a command or trigger (Q18).
	MaxSummaryLength = 4000
	// MaxOutcomeDescriptionLength bounds the description of an outcome, in
	// characters (Q5, Q18).
	MaxOutcomeDescriptionLength = 1000
	fileExtension               = ".yaml"
)

var (
	// ErrInvalidDefinition reports a Definition, or a Definition load, that
	// fails validation. Retrying the same commit cannot fix it.
	ErrInvalidDefinition = errors.New("invalid Workflow Definition")
	// ErrInvalidCommitSHA reports a default-branch commit that is not an
	// exact lowercase commit SHA.
	ErrInvalidCommitSHA = errors.New("invalid Workflow Definition commit SHA")
	// ErrMissingSource reports a load without the repository's content.
	ErrMissingSource = errors.New("the repository content of the Workflow Definitions is required")
	// ErrUnknownOutcome reports a declared outcome that the Stage does not
	// define.
	ErrUnknownOutcome = errors.New("the Stage defines no such outcome")
	// ErrOutcomeNotAuthorized reports an outcome whose kind the Turn's Role
	// may not declare (Q18).
	ErrOutcomeNotAuthorized = errors.New("the Turn's Role may not declare the outcome kind")
	// ErrOutcomeEvidence reports an outcome whose kind's evidence contract
	// does not hold (Q5).
	ErrOutcomeEvidence = errors.New("the outcome's evidence contract does not hold")
	// ErrHumanInputUnassessed refuses a declaration of any outcome while a
	// human input delivered to the declaring Participant is unassessed
	// (decision 0062).
	ErrHumanInputUnassessed = errors.New("a delivered human input is unassessed")
	// ErrHumanInputPending refuses a declaration of an outcome that does not
	// wait while human input accepted for the declaring Participant is not
	// delivered to it (decision 0055: input accepted after a Turn's
	// preparation fences successful handoff until another safe Turn
	// boundary).
	ErrHumanInputPending = errors.New("accepted human input is not delivered")
	// ErrHumanInputUncertain refuses a declaration of an outcome that does
	// not wait while an assessment of the declaring Participant is uncertain
	// (decision 0062: material uncertainty remains blocking).
	ErrHumanInputUncertain = errors.New("an assessment of human input is uncertain")
)

var (
	workflowName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	memberName   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	profileName  = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	kindName     = memberName
)

// maxMemberNameLength bounds Stage, outcome, and Agent Profile names.
const maxMemberNameLength = 64

// memberCloseOnMerge says whether Omnigrex closes the Work Item after its
// Change Proposal was merged (UI-Q30).
const memberCloseOnMerge = "close_on_merge"

const (
	// defaultMaxActivations is the activation budget of a Stage without
	// max_activations_per_attempt.
	defaultMaxActivations = 1
	// MaxActivationBudget bounds max_activations_per_attempt.
	MaxActivationBudget = 1000
)

// ValidWorkflowName reports whether name is a Workflow name: lowercase words
// joined by hyphens, at most MaxWorkflowNameLength characters.
func ValidWorkflowName(name string) bool {
	return len(name) <= MaxWorkflowNameLength && workflowName.MatchString(name)
}

// Definition is one validated Workflow Definition.
type Definition struct {
	name   string
	stages map[string]Stage
	// onHandoff is the Workflow's hook run once whenever an Attempt moves
	// to Human Handoff, whatever its cause (Q12, Q19).
	onHandoff []Action
	// onCancel is the Workflow's hook run once when the Issue's closure
	// cancels an ACTIVE Attempt (Q12, Q19).
	onCancel []Action
	// states are the indicators that present the Workflow's states, by
	// state (Q31); a state without one shows nothing (Q32).
	states map[string]Indicator
	// startedBy is what may start the Workflow (M7-Q23).
	startedBy startedBy
	// keepOpenOnMerge says that the Work Item stays open after its Change
	// Proposal was merged: close_on_merge is false (UI-Q30).
	keepOpenOnMerge bool
}

// ClosesOnMerge reports whether Omnigrex closes the Work Item after its
// Change Proposal was merged (UI-Q30).
func (definition Definition) ClosesOnMerge() bool { return !definition.keepOpenOnMerge }

// Stage is one validated Stage of a Definition.
type Stage struct {
	name     string
	kind     string
	triggers []stageTrigger
	outcomes map[string]Outcome
	// actions are the outcome actions by outcome name (Q14).
	actions map[string][]Action
	// onStart is the hook run when the Stage's activation starts (Q19), and
	// status the indicator shown while its activation is active, or none
	// (Q19, Q31).
	onStart []Action
	status  Indicator
	// maxActivations is the Stage's activation budget per Attempt (Q11),
	// and onLimitExhausted the hook run once when an activation of the
	// Stage is refused because the budget is used up (Q19), which may route
	// the exhaustion to a handling Stage with an event (M7-Q39).
	maxActivations   int
	onLimitExhausted []Action
	// The members of the agent Stage kind.
	profile      string
	instructions string
	inputs       []Input
	// settings are the settings that a provider's Stage kind configures
	// (StageKind.Configure), nil for the agent kind.
	settings any
}

// Outcome is one named outcome of a Stage and the outcome kind it maps to
// (Q5). Kind is "" for an outcome that the coordinator decides itself, such
// as one of a github_checks Stage, which no Turn declares. Description,
// repository-authored like the Stage instructions, says when a Turn
// declares the outcome; the Turn's prompt lists it with the outcome (Q5,
// Q18). It is "" for an outcome without one, and for every outcome that
// the coordinator decides.
type Outcome struct {
	Name        string
	Kind        string
	EndsAttempt bool
	Description string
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
		stage, err := decodeStage(stageName, value.(map[string]any))
		if err != nil {
			return Definition{}, fmt.Errorf("Stage %s: %w", stageName, err)
		}
		definition.stages[stageName] = stage
	}
	if actions, present := members["on_handoff"]; present {
		definition.onHandoff = decodeActions(actions)
	}
	if actions, present := members["on_cancel"]; present {
		definition.onCancel = decodeActions(actions)
	}
	if states, present := members[memberStates]; present {
		definition.states = decodeStates(states)
	}
	if entries, present := members[memberStartedBy]; present {
		admission, err := decodeStartedBy(entries)
		if err != nil {
			return Definition{}, err
		}
		definition.startedBy = admission
	}
	if closes, present := members[memberCloseOnMerge]; present {
		definition.keepOpenOnMerge = !closes.(bool)
	}
	return definition, nil
}

func decodeStage(name string, members map[string]any) (Stage, error) {
	stage := Stage{name: name, outcomes: map[string]Outcome{}, actions: map[string][]Action{}}
	stage.kind = implicitStageKind()
	if kind, present := members["kind"]; present {
		stage.kind = kind.(string)
	}
	for _, value := range members["triggers"].([]any) {
		stage.triggers = append(stage.triggers, decodeTrigger(value.(map[string]any)))
	}
	for outcomeName, value := range members["outcomes"].(map[string]any) {
		outcome := value.(map[string]any)
		ends, _ := outcome["ends_attempt"].(bool)
		kind, _ := outcome["kind"].(string)
		description, _ := outcome["description"].(string)
		stage.outcomes[outcomeName] = Outcome{Name: outcomeName, Kind: kind, EndsAttempt: ends, Description: description}
		if actions, present := outcome["actions"]; present {
			stage.actions[outcomeName] = decodeActions(actions)
		}
	}
	if actions, present := members["on_start"]; present {
		stage.onStart = decodeActions(actions)
	}
	if status, present := members[memberStatus]; present {
		stage.status = decodeIndicator(status)
	}
	if stageKinds[stage.kind].budgeted {
		stage.maxActivations = defaultMaxActivations
	}
	if budget, present := members["max_activations_per_attempt"]; present {
		// The schema admits only an integer of at least 1 and at most
		// MaxActivationBudget.
		value, _ := strconv.Atoi(budget.(json.Number).String())
		stage.maxActivations = value
	}
	if actions, present := members["on_limit_exhausted"]; present {
		stage.onLimitExhausted = decodeActions(actions)
	}
	if err := stageKinds[stage.kind].configure(&stage, members); err != nil {
		return Stage{}, err
	}
	return stage, nil
}

func implicitStageKind() string {
	for name, kind := range stageKinds {
		if kind.implicit {
			return name
		}
	}
	return ""
}

// validate applies the semantic rules that the schema does not express:
// the rules the providers registered (RegisterRule), then the core's.
func (definition Definition) validate() error {
	for _, rule := range rules {
		if err := rule(definition); err != nil {
			return err
		}
	}
	if err := definition.validateActionPlaces(); err != nil {
		return err
	}
	if err := definition.validateEmittedEvents(); err != nil {
		return err
	}
	if err := definition.validateTriggers(); err != nil {
		return err
	}
	emitters := definition.emitters()
	subscribers := map[string][]string{}
	for _, stageName := range definition.StageNames() {
		stage := definition.stages[stageName]
		for _, trigger := range stage.triggers {
			if !trigger.ownEvent() {
				continue
			}
			subscribers[trigger.value] = append(subscribers[trigger.value], stageName)
			if builtinStartedEvents[trigger.value] {
				return fmt.Errorf("Stage %s: Omnigrex sends the event %s only to the Source Work Item of a Started Work Item; subscribe to it with %s: %s", stageName, trigger.value, memberFrom, FromStarted)
			}
			if !builtinEvents[trigger.value] && len(emitters[trigger.value]) == 0 {
				return fmt.Errorf("Stage %s: no Stage or built-in emits the event %s", stageName, trigger.value)
			}
		}
		if err := definition.validateInputs(stage, emitters); err != nil {
			return fmt.Errorf("Stage %s: %w", stageName, err)
		}
		if err := validateUnbudgetedTriggers(stage, emitters); err != nil {
			return fmt.Errorf("Stage %s: %w", stageName, err)
		}
		if err := stage.validateOutcomes(); err != nil {
			return fmt.Errorf("Stage %s: %w", stageName, err)
		}
		if err := definition.validateEndingEvents(stage); err != nil {
			return fmt.Errorf("Stage %s: %w", stageName, err)
		}
		if err := stageKinds[stage.kind].validate(stage); err != nil {
			return err
		}
	}
	// At most one Stage subscribes to an event: one event starting several
	// Stages one after another is out of scope for phase two (plan section
	// 10), and chained events express the same order.
	for event, stages := range subscribers {
		if len(stages) > 1 {
			return fmt.Errorf("the Stages %s all subscribe to the event %s; at most one Stage may", strings.Join(stages, ", "), event)
		}
	}
	return nil
}

// validateEmittedEvents checks the events the Definition's actions emit.
// No action emits or sends a built-in event, which only the coordinator
// emits (Q11, M7-Q78), and the Workflow's on_handoff emits no event within
// its Work Item: an Attempt in Human Handoff activates no Stage, so the
// event could only be lost; nor does the on_cancel hook of a cancelled
// Attempt, which activates no Stage either. Both may send an event to the
// Source Work Item with to: source (M7-Q37, Q39). A Stage's
// on_limit_exhausted may emit the event that routes its exhausted budget
// (validateExhaustionRoute).
func (definition Definition) validateEmittedEvents() error {
	if events := emittedEvents(definition.onHandoff); len(events) != 0 {
		return fmt.Errorf("on_handoff emits the event %s, but an Attempt in Human Handoff activates no Stage; it may send the event to the Source Work Item with %s: %s", events[0], memberTo, ToSource)
	}
	if events := emittedEvents(definition.onCancel); len(events) != 0 {
		return fmt.Errorf("on_cancel emits the event %s, but a cancelled Attempt activates no Stage; it may send the event to the Source Work Item with %s: %s", events[0], memberTo, ToSource)
	}
	for _, actions := range [][]Action{definition.onHandoff, definition.onCancel} {
		if err := validateBuiltinEmission("", actions); err != nil {
			return err
		}
	}
	for _, stageName := range definition.StageNames() {
		stage := definition.stages[stageName]
		for _, actions := range stage.actionLists() {
			if err := validateBuiltinEmission("Stage "+stageName+": ", actions); err != nil {
				return err
			}
		}
		if err := definition.validateExhaustionRoute(stage); err != nil {
			return fmt.Errorf("Stage %s: %w", stageName, err)
		}
	}
	return nil
}

// validateBuiltinEmission checks that no action of a list emits or sends a
// built-in event, which only Omnigrex emits (Q11, M7-Q78); prefix names the
// list's Stage in what validation reports.
func validateBuiltinEmission(prefix string, actions []Action) error {
	for _, event := range append(emittedEvents(actions), sentEvents(actions)...) {
		if builtinEvents[event] || builtinStartedEvents[event] {
			return fmt.Errorf("%san action emits the built-in event %s, which only Omnigrex emits", prefix, event)
		}
	}
	return nil
}

// validateExhaustionRoute checks the event that a Stage's on_limit_exhausted
// emits to route its exhausted budget within the Work Item instead of
// handing it off (M7-Q39): at most one, which a Stage of the Definition
// subscribes to, the handling Stage. The handling Stage's own exhaustion
// hands off as today, so its own on_limit_exhausted emits no event; the
// routing of a budget therefore never chains into another.
func (definition Definition) validateExhaustionRoute(stage Stage) error {
	events := emittedEvents(stage.onLimitExhausted)
	if len(events) == 0 {
		return nil
	}
	if len(events) > 1 {
		return fmt.Errorf("on_limit_exhausted emits the events %s; it may emit at most one, which starts the Stage that handles the exhausted budget", strings.Join(events, ", "))
	}
	handler, subscribed := definition.Activated(events[0])
	if !subscribed {
		return fmt.Errorf("on_limit_exhausted emits the event %s, which no Stage subscribes to; the event replaces the Human Handoff, so a Stage must handle it", events[0])
	}
	if routed := emittedEvents(handler.onLimitExhausted); len(routed) != 0 {
		return fmt.Errorf("on_limit_exhausted emits the event %s, whose Stage %s itself routes its exhausted budget with the event %s; the exhaustion of a Stage that handles an exhausted budget hands off, so its on_limit_exhausted emits no event", events[0], handler.name, routed[0])
	}
	return nil
}

// validateActionPlaces checks that every action list of the Definition
// appends and redacts only what the action context of its place holds (Q14,
// LL3, actionPlace.validate): only an agent Stage's outcome actions hold the
// declared outcome's summary, and only on_handoff the Human Handoff's cause
// and the summary of the blocked declaration that caused it.
func (definition Definition) validateActionPlaces() error {
	if err := (actionPlace{name: "on_handoff", handoff: true, sends: true}).validate(definition.onHandoff); err != nil {
		return err
	}
	if err := (actionPlace{name: "on_cancel", sends: true}).validate(definition.onCancel); err != nil {
		return err
	}
	for _, stageName := range definition.StageNames() {
		stage := definition.stages[stageName]
		places := map[string][]Action{"on_start": stage.onStart, "on_limit_exhausted": stage.onLimitExhausted}
		for _, place := range slices.Sorted(maps.Keys(places)) {
			if err := (actionPlace{name: "Stage " + stageName + ": " + place}).validate(places[place]); err != nil {
				return err
			}
		}
		for _, outcome := range stage.Outcomes() {
			// An outcome without a kind is the coordinator's decision, such as
			// one of a github_checks Stage: no agent declared it.
			place := actionPlace{name: "Stage " + stageName + ": outcome " + outcome.Name, outcome: outcome.Kind != "", sends: true}
			if err := place.validate(stage.actions[outcome.Name]); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateOutcomes checks that no outcome whose kind keeps its activation
// waiting in the Stage (decision 0055) ends the Attempt or emits an event
// within its Work Item: waiting is a Turn settlement inside the activation,
// not an end of the Stage, so it activates no other Stage; its label,
// comment, and to: source actions run when the activation starts waiting
// (Q13, M7-Q63). An outcome whose kind hands the Work Item to a human (Q12)
// neither ends the Attempt nor emits an event within its Work Item, because
// an Attempt in Human Handoff activates no Stage. Each may send its event
// to the Source Work Item with to: source.
func (stage Stage) validateOutcomes() error {
	for _, name := range slices.Sorted(maps.Keys(stage.outcomes)) {
		outcome := stage.outcomes[name]
		kind := outcomeKinds[outcome.Kind]
		events := emittedEvents(stage.actions[name])
		switch {
		case kind.waits && outcome.EndsAttempt:
			return fmt.Errorf("the %s outcome %s keeps the activation waiting and cannot end the Attempt", outcome.Kind, name)
		case kind.waits && len(events) > 0:
			return fmt.Errorf("the %s outcome %s keeps the activation waiting, so its %s action %s cannot activate a Stage; only its label, comment, and %s: %s actions run, once the activation starts waiting",
				outcome.Kind, name, ActionEvent, events[0], memberTo, ToSource)
		case kind.handsOff && outcome.EndsAttempt:
			return fmt.Errorf("the %s outcome %s hands the Work Item to a human and cannot end the Attempt", outcome.Kind, name)
		case kind.handsOff && len(events) > 0:
			return fmt.Errorf("the %s outcome %s emits the event %s, but an Attempt in Human Handoff activates no Stage; it may send the event to the Source Work Item with %s: %s", outcome.Kind, name, events[0], memberTo, ToSource)
		}
	}
	return nil
}

// validateEndingEvents checks that no outcome of stage that ends the
// Attempt emits an event within its Work Item that a Stage subscribes to:
// an ending outcome starts no Stage of its own Work Item (M7-Q38), so the
// Stage that the event names should run before the Attempt ends, and carry
// ends_attempt itself. The outcome may send the event to the Source Work
// Item with to: source instead.
func (definition Definition) validateEndingEvents(stage Stage) error {
	for _, outcome := range stage.Outcomes() {
		if !outcome.EndsAttempt {
			continue
		}
		for _, event := range emittedEvents(stage.actions[outcome.Name]) {
			if subscriber, subscribed := definition.Activated(event); subscribed {
				return fmt.Errorf("the outcome %s sets ends_attempt, so its event %s starts no Stage of this Work Item, not Stage %s; move ends_attempt to the last Stage, or send the event to the Source Work Item with %s: %s",
					outcome.Name, event, subscriber.name, memberTo, ToSource)
			}
		}
	}
	return nil
}

// actionLists returns the Stage's action lists: its on_start hook, its
// outcomes' actions, and its on_limit_exhausted hook.
func (stage Stage) actionLists() [][]Action {
	lists := [][]Action{stage.onStart}
	for _, name := range slices.Sorted(maps.Keys(stage.actions)) {
		lists = append(lists, stage.actions[name])
	}
	return append(lists, stage.onLimitExhausted)
}

// emitter is one action list that emits an event within its Work Item: an
// outcome's actions, or the on_start or on_limit_exhausted hook when
// outcome is empty.
type emitter struct {
	stage, outcome string
	// budgeted marks an action list of a Stage whose kind is budgeted.
	budgeted bool
	// verifiesHead marks an outcome whose kind verifies a Change Proposal
	// head, which the event then carries.
	verifiesHead bool
}

// emitters returns the action lists that emit each event within the Work
// Item.
func (definition Definition) emitters() map[string][]emitter {
	emitters := map[string][]emitter{}
	for _, stageName := range definition.StageNames() {
		stage := definition.stages[stageName]
		kind := stageKinds[stage.kind]
		for _, event := range append(emittedEvents(stage.onStart), emittedEvents(stage.onLimitExhausted)...) {
			emitters[event] = append(emitters[event], emitter{stage: stageName, budgeted: kind.budgeted})
		}
		for _, outcome := range stage.Outcomes() {
			verifiesHead := stage.OutcomesVerifyHead() || outcomeKinds[outcome.Kind].verifiesHead
			for _, event := range emittedEvents(stage.actions[outcome.Name]) {
				emitters[event] = append(emitters[event], emitter{stage: stageName, outcome: outcome.Name, budgeted: kind.budgeted, verifiesHead: verifiesHead})
			}
		}
	}
	return emitters
}

// validateInputs checks that every trigger of stage supplies each of its
// required inputs and those its kind needs (Q17): the Issue and a literal
// every activation has; the Change Proposal only an event whose every
// emitter is an outcome that verified its head, a human trigger that
// carries a revision, one that fires on the Work Item's current Change
// Proposal (on: change_proposal), or an action, which is only admissible with
// a current Change Proposal then; the triggering event only an event that a Stage
// emits, which no human trigger is; and any other source only a trigger
// of a kind that supplies it (TriggerKind.Inputs), such as the text of an
// action, unless the action takes none.
// A trigger with from: started provides the event input and no other: its
// event carries no Change Proposal of the Work Item (M7 plan section 3.5).
// An optional input needs no trigger to supply it: a trigger that cannot
// activates the Stage without it (decided 2026-12-10).
func (definition Definition) validateInputs(stage Stage, emitters map[string][]emitter) error {
	inputs := slices.Clone(stage.inputs)
	var triggerInputs []string
	if kind := stageKinds[stage.kind]; kind.triggerInputs != nil {
		triggerInputs = kind.triggerInputs(stage)
	}
	for _, source := range triggerInputs {
		if !slices.ContainsFunc(inputs, func(input Input) bool { return input.Source == source }) {
			inputs = append(inputs, Input{Source: source})
		}
	}
	for _, input := range inputs {
		if input.Optional || input.Source == InputWorkItem || input.Source == InputLiteral {
			continue
		}
		for _, trigger := range stage.triggers {
			kind := triggerKinds[trigger.kind]
			switch {
			case trigger.fromStarted && input.Source == InputEvent:
			case trigger.fromStarted:
				return fmt.Errorf("the trigger %s with %s: %s cannot provide the %s input: an event from a Started Work Item provides only the event input; mark the input optional to activate the Stage without it", trigger.value, memberFrom, FromStarted, input.Source)
			case trigger.kind == TriggerAction && input.Source == InputChangeProposal:
			case trigger.kind == TriggerAction && input.Source == InputComment && trigger.input == ActionInputNone:
				return fmt.Errorf("the action %s has %s: %s, so it cannot supply the %s input; mark the input optional to activate the Stage without it", trigger.value, memberInput, ActionInputNone, input.Source)
			case kind.human && input.Source == InputChangeProposal && !kind.providesChangeProposal && !trigger.onChangeProposal:
				return fmt.Errorf("the %s trigger %s cannot provide the %s input: only a trigger that carries a Change Proposal revision, or one that fires on the Change Proposal, provides it; mark the input optional to activate the Stage without it", trigger.kind, trigger.value, input.Source)
			case kind.human && input.Source == InputEvent:
				return fmt.Errorf("the %s trigger %s cannot provide the %s input, which only an emitted event provides; mark the input optional to activate the Stage without it", trigger.kind, trigger.value, input.Source)
			case input.Source == InputChangeProposal:
				if !kind.human && (builtinEvents[trigger.value] || slices.ContainsFunc(emitters[trigger.value], func(source emitter) bool { return !source.verifiesHead })) {
					return fmt.Errorf("the trigger %s cannot provide the %s input: only an event that outcomes verifying a Change Proposal head emit provides it; mark the input optional to activate the Stage without it", trigger.value, input.Source)
				}
			case input.Source == InputEvent:
				if builtinEvents[trigger.value] {
					return fmt.Errorf("the built-in trigger %s cannot provide the %s input; mark the input optional to activate the Stage without it", trigger.value, input.Source)
				}
			case !slices.Contains(kind.inputs, input.Source):
				return fmt.Errorf("the %s trigger %s cannot supply the %s input; mark the input optional to activate the Stage without it", trigger.kind, trigger.value, input.Source)
			}
		}
	}
	return nil
}

// validateUnbudgetedTriggers checks that only events of budgeted Stages
// activate a Stage of an unbudgeted kind, so the budgets of the Stages that
// re-trigger it bound its loop (Q11): a github_checks Stage runs at most once
// plus once per activation that those budgets admit. A Stage whose kind
// reports agent events only, such as a github_checks Stage on the default
// branch, also takes no built-in event and no human trigger (plan section
// 3.14), which its trigger inputs no longer rule out.
func validateUnbudgetedTriggers(stage Stage, emitters map[string][]emitter) error {
	kind := stageKinds[stage.kind]
	if kind.budgeted {
		return nil
	}
	agentEventsOnly := kind.agentEventsOnly != nil && kind.agentEventsOnly(stage)
	for _, trigger := range stage.triggers {
		if trigger.fromStarted {
			// validateTriggers refused it on an unbudgeted Stage.
			continue
		}
		switch {
		case !agentEventsOnly:
		case trigger.kind != ActionEvent:
			return fmt.Errorf("the %s trigger %s is a human trigger; only a budgeted Stage's event may activate this %s Stage", trigger.kind, trigger.value, stage.kind)
		case builtinEvents[trigger.value]:
			return fmt.Errorf("the built-in trigger %s is no Stage's event; only a budgeted Stage's event may activate this %s Stage", trigger.value, stage.kind)
		}
		for _, source := range emitters[trigger.value] {
			if !source.budgeted {
				return fmt.Errorf("the trigger %s is emitted by Stage %s, which has no activation budget to bound the loop; only a budgeted Stage's event may activate a %s Stage", trigger.value, source.stage, stage.kind)
			}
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

// StageNames returns the Stage names, sorted.
func (definition Definition) StageNames() []string {
	return slices.Sorted(maps.Keys(definition.stages))
}

// Activated returns the Stage that an event emitted within the Work Item
// activates, if any.
func (definition Definition) Activated(event string) (Stage, bool) {
	return definition.subscribed(func(trigger stageTrigger) bool { return trigger.ownEvent() && trigger.value == event })
}

// ActivatedFromStarted returns the Stage that an event a Started Work Item
// sent to this Work Item activates through its from: started trigger, if
// any (M7-Q24, Q67).
func (definition Definition) ActivatedFromStarted(event string) (Stage, bool) {
	return definition.subscribed(func(trigger stageTrigger) bool { return trigger.startedEvent() && trigger.value == event })
}

// subscribed returns the first Stage, by name, of which a trigger matches.
func (definition Definition) subscribed(matches func(stageTrigger) bool) (Stage, bool) {
	for _, name := range definition.StageNames() {
		stage := definition.stages[name]
		if slices.ContainsFunc(stage.triggers, matches) {
			return stage.clone(), true
		}
	}
	return Stage{}, false
}

// sends reports whether an omnigrex_event action of the Definition sends
// event to the Source Work Item (M7-Q24): an outcome's actions, its
// on_handoff, or its on_cancel.
func (definition Definition) sends(event string) bool {
	lists := [][]Action{definition.onHandoff, definition.onCancel}
	for _, stage := range definition.stages {
		for _, actions := range stage.actions {
			lists = append(lists, actions)
		}
	}
	return slices.ContainsFunc(lists, func(actions []Action) bool { return slices.Contains(sentEvents(actions), event) })
}

func (stage Stage) clone() Stage {
	stage.triggers = slices.Clone(stage.triggers)
	stage.outcomes = maps.Clone(stage.outcomes)
	stage.actions = maps.Clone(stage.actions)
	for name, actions := range stage.actions {
		stage.actions[name] = slices.Clone(actions)
	}
	stage.onStart = slices.Clone(stage.onStart)
	stage.onLimitExhausted = slices.Clone(stage.onLimitExhausted)
	stage.inputs = slices.Clone(stage.inputs)
	return stage
}

// OnHandoff returns the actions run, in order, once whenever an Attempt of
// the Workflow moves to Human Handoff (Q12, Q19), or nil.
func (definition Definition) OnHandoff() []Action { return slices.Clone(definition.onHandoff) }

// OnCancel returns the actions run, in order, once when the closure of the
// Work Item's Issue cancels an ACTIVE Attempt of the Workflow (Q12, Q19), or
// nil.
func (definition Definition) OnCancel() []Action { return slices.Clone(definition.onCancel) }

// Name is the Stage name.
func (stage Stage) Name() string { return stage.name }

// Kind is the Stage kind (section 6.5): agent, or a provider's kind such as
// github_checks.
func (stage Stage) Kind() string { return stage.kind }

// Evaluated reports a Stage of a kind that its provider evaluates instead
// of a Turn, such as github_checks (plan section 3.14): its activation runs
// no Turn and holds no Participant, and the provider decides its outcome
// (integration.Provider.Evaluate).
func (stage Stage) Evaluated() bool { return stageKinds[stage.kind].evaluated }

// Closes reports whether outcome is one of the Stage's outcomes that may
// close the Work Item's subject, such as the merged outcome of a
// github_merge Stage, whose Change Proposal closes the Issue it references
// when it merges (M7-Q25): the subject's closure that follows such an
// outcome does not cancel the Attempt.
func (stage Stage) Closes(outcome string) bool {
	return slices.Contains(stageKinds[stage.kind].closingOutcomes, outcome)
}

// OutcomesVerifyHead reports a Stage whose outcomes always verify the
// Change Proposal head they decided on, whatever their outcome kind, so the
// events their actions emit provide the change_proposal input (Q17). An
// evaluated Stage that reports it evaluates the Work Item's Change Proposal
// at a head, such as a github_checks Stage without on (Q10); one that does
// not evaluates no Change Proposal, such as a github_checks Stage with on:
// default_branch, which a trigger without a Change Proposal head may start
// (M7-Q66).
func (stage Stage) OutcomesVerifyHead() bool {
	kind := stageKinds[stage.kind]
	return kind.outcomesVerifyHead != nil && kind.outcomesVerifyHead(stage)
}

// UsesApprovedHead reports an evaluated Stage whose evaluation needs the
// Change Proposal head that the Work Item's latest review_approved
// declaration verified (integration.EvaluationRequest.Approved), such as a
// github_merge Stage (M7-Q26).
func (stage Stage) UsesApprovedHead() bool { return stageKinds[stage.kind].usesApprovedHead }

// WaitsForChecks reports an evaluated Stage that waits for checks of the Code
// Host, such as a github_checks Stage, or a repository_publish Stage that
// merges its Side Pull Request once the required checks passed. It speaks of
// the whole Stage, also of the time before and after the checks, such as while
// the plan is written. A github_merge Stage waits for none.
func (stage Stage) WaitsForChecks() bool {
	kind := stageKinds[stage.kind]
	return kind.waitsForChecks != nil && kind.waitsForChecks(stage)
}

// The Omnigrex-held plans that a Stage may publish (M7-Q43, Q54).
const (
	// DocumentPlan is the Work Item's own latest plan revision.
	DocumentPlan = "plan"
	// DocumentPinnedPlan is the Work Item's nearest Pinned plan.
	DocumentPinnedPlan = "pinned_plan"
)

// Publishes returns the Omnigrex-held plan that an evaluated Stage writes
// into the repository, DocumentPlan or DocumentPinnedPlan, such as a
// repository_publish Stage's document (M7-Q43), or "" for a Stage that
// publishes none.
func (stage Stage) Publishes() string {
	if kind := stageKinds[stage.kind]; kind.publishes != nil {
		return kind.publishes(stage)
	}
	return ""
}

// Deadline is the deadline of an evaluated Stage's activation from its
// start, and 0 for an agent Stage.
func (stage Stage) Deadline() time.Duration {
	if kind := stageKinds[stage.kind]; kind.evaluated {
		return kind.deadline(stage)
	}
	return 0
}

// Settings are the settings that the Stage's kind configured from its own
// members (StageKind.Configure), which the kind reads back in its Validate
// and Canonical and its provider in its own accessors; nil for the agent
// kind. A snapshot restores them, since Canonical encodes them and Restore
// configures them again. They are shared, so a reader never changes them.
func (stage Stage) Settings() any { return stage.settings }

// Profile is the Agent Profile an agent Stage binds (Q19).
func (stage Stage) Profile() string { return stage.profile }

// Instructions are the Stage instructions rendered on top of the Role and
// Agent Profile instructions (Q17).
func (stage Stage) Instructions() string { return stage.instructions }

// Inputs are the sources of the inputs rendered into the Turn's prompt, in
// their Definition order, with InputLiteral for each literal.
func (stage Stage) Inputs() []string {
	sources := make([]string, 0, len(stage.inputs))
	for _, input := range stage.inputs {
		sources = append(sources, input.Source)
	}
	return sources
}

// InputItems are the inputs rendered into the Turn's prompt, with their
// options, in their Definition order (Q17).
func (stage Stage) InputItems() []Input { return slices.Clone(stage.inputs) }

// RequiresInput reports whether the Stage takes the input source and does
// not mark it optional, so its activation needs it.
func (stage Stage) RequiresInput(source string) bool {
	return slices.ContainsFunc(stage.inputs, func(input Input) bool { return input.Source == source && !input.Optional })
}

// OnStart returns the actions run, in order, when the Stage's activation
// starts (Q19).
func (stage Stage) OnStart() []Action { return slices.Clone(stage.onStart) }

// MaxActivationsPerAttempt is the Stage's activation budget per Attempt
// (Q11): how many of its activations in one Attempt may be pending,
// active, or ended with an agent-declared outcome.
// max_activations_per_attempt sets it; without it the budget is 1, so an
// event loop is always bounded (plan section 3.4). It is 0 for a Stage of
// an unbudgeted kind, such as github_checks, which has no budget: the
// budgets of the Stages whose events activate it bound it.
func (stage Stage) MaxActivationsPerAttempt() int { return stage.maxActivations }

// OnLimitExhausted returns the actions run, in order, once when an
// activation of the Stage is refused because its budget is used up, before
// the Workflow's on_handoff (Q11, Q19), or nil. When it emits an event, the
// first exhaustion of the Stage in an Attempt runs it without a Human
// Handoff, and the event starts the handling Stage (M7-Q39).
func (stage Stage) OnLimitExhausted() []Action { return slices.Clone(stage.onLimitExhausted) }

// OutcomeActions returns the actions run, in order, after a declaration of
// the named outcome is consumed (Q14); for an outcome that waits, once its
// activation starts waiting (Q13).
func (stage Stage) OutcomeActions(outcome string) []Action {
	return slices.Clone(stage.actions[outcome])
}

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

// Waits reports whether the declaration ends the Turn but keeps its
// activation, which then waits in its Stage for a human answer (decision
// 0055).
func (declaration Declaration) Waits() bool { return KindWaits(declaration.Kind) }

// HandsOff reports whether the declaration ends its activation and moves the
// Attempt to Human Handoff (Q12), after its outcome's actions.
func (declaration Declaration) HandsOff() bool { return outcomeKinds[declaration.Kind].handsOff }

// RequiresOutput reports whether the declaration must carry a non-empty
// Stage output (M6-Q5), which the coordinator checks before it records it.
func (declaration Declaration) RequiresOutput() bool {
	return outcomeKinds[declaration.Kind].requiresOutput
}

// Revisioned reports whether the coordinator numbers the declaration as the
// Work Item's next plan revision and records with it the default-branch
// commit its Turn investigated (M6-Q6).
func (declaration Declaration) Revisioned() bool { return outcomeKinds[declaration.Kind].revisioned }

// KindWaits reports whether a declaration of the outcome kind keeps its
// activation waiting in its Stage (decision 0055).
func KindWaits(kind string) bool { return outcomeKinds[kind].waits }

// Evidence is what the coordinator observes, never what the agent claims,
// for the evidence contract of one declaration.
type Evidence interface {
	ChangeProposal(context.Context) (ChangeProposalEvidence, error)
	Review(context.Context) (ReviewEvidence, error)
	// Clarification is read once for every declaration: it holds the
	// unassessed human inputs that refuse any declaration (decision 0062)
	// and the requests of a needs_human_input declaration (Q18).
	Clarification(context.Context) (ClarificationEvidence, error)
}

// ClarificationEvidence is what the coordinator observed in the durable
// clarification state for one declaration, never what the agent claims.
// Requests are the clarification requests that the declaring activation made
// through the clarification group (Q18), in request order. Unassessed are
// the references (decision 0062, such as A1) of the accepted human inputs
// delivered to the declaring Participant that it has not assessed, in
// delivery order. Pending are the references of the human inputs accepted
// for the declaring Participant and not yet delivered to it, in acceptance
// order. Uncertain are the references of the human inputs delivered to the
// declaring Participant whose latest assessment is uncertain, in delivery
// order.
type ClarificationEvidence struct {
	Requests   []ClarificationRequest
	Unassessed []string
	Pending    []string
	Uncertain  []string
}

// FenceVerdict refuses a verdict on the Work Item's Change Proposal, such as
// a native review, as Declare refuses an outcome that does not wait for
// human input, with the same errors in the same order (decision 0076): a
// delivered input is unassessed, then human input is pending, then an
// assessment is uncertain. An open or unresolved round alone fences
// nothing.
func (evidence ClarificationEvidence) FenceVerdict(verdict string) error {
	return evidence.fence(false, verdict)
}

// fence refuses action while a delivered human input is unassessed and,
// unless the action waits for human input, while human input is pending or
// an assessment is uncertain, naming only the first refusal's references.
func (evidence ClarificationEvidence) fence(waits bool, action string) error {
	if len(evidence.Unassessed) > 0 {
		return fmt.Errorf("%w: assess %s before %s", ErrHumanInputUnassessed, strings.Join(evidence.Unassessed, ", "), action)
	}
	if waits {
		return nil
	}
	if len(evidence.Pending) > 0 {
		return fmt.Errorf("%w: %s arrived for the Participant before %s", ErrHumanInputPending, strings.Join(evidence.Pending, ", "), action)
	}
	if len(evidence.Uncertain) > 0 {
		return fmt.Errorf("%w: resolve %s before %s", ErrHumanInputUncertain, strings.Join(evidence.Uncertain, ", "), action)
	}
	return nil
}

// ClarificationRequest is one durable clarification request: its short
// reference (decision 0062, such as R1), whether its publication on the Issue
// was verified (decision 0055: only a verified publication supports waiting),
// and whether an accepted answer already ended its wait.
type ClarificationRequest struct {
	Reference           string
	Published, Answered bool
}

// ChangeProposalEvidence is what the coordinator observed for one
// declaration: whether the Work Item has an associated Change Proposal (Q20),
// whether it is open, its current head, and the head Omnigrex published to
// it for the declaring Turn ("" when it published none). PublishedEarlier
// says that Omnigrex published Head for an earlier Turn of the Work Item, and
// Reported that an accepted outcome of KindChangeProposalPublished already
// verified it; both are observed only of a Head that is not PublishedHead.
// Reference is the integration's reference to the associated Change Proposal,
// a JSON object that the Work Item records as its association once the
// declaration holds.
type ChangeProposalEvidence struct {
	Associated, Open           bool
	Head, PublishedHead        string
	PublishedEarlier, Reported bool
	Reference                  []byte
}

// ReviewEvidence is what the coordinator observed for a review declaration:
// whether the Work Item has an associated Change Proposal (Q20), whether it
// is open, its current head, and the Reviews of it that the declaring
// activation submitted, as Omnigrex recorded them, in their order (UI-Q25).
// Nobody else's Review is ever among them, and what became of the native
// review on the Code Host since plays no part (UI-Q53).
type ReviewEvidence struct {
	Associated, Open bool
	Head             string
	Reviews          []Review
}

// Review is one recorded Review: its verdict, such as ReviewApproved, and the
// commit it judged.
type Review struct{ Verdict, Commit string }

// Declare resolves the outcome that a Turn of Role actor declares through
// complete_stage (Q5, Q18): the named outcome must exist, the actor's Role
// must be allowed to declare the outcome's kind, which is checked before any
// evidence is read, every human input delivered to the declaring Participant
// must be assessed (decision 0062), an outcome that does not wait is refused
// while human input for the Participant is pending (decision 0055) or an
// assessment is uncertain (decision 0062), and the kind's evidence contract
// must hold. The clarification evidence is read exactly once.
func (stage Stage) Declare(ctx context.Context, actor role.ID, outcome string, evidence Evidence) (Declaration, error) {
	declared, found := stage.outcomes[outcome]
	if !found {
		return Declaration{}, fmt.Errorf("%w: %q of Stage %s", ErrUnknownOutcome, outcome, stage.name)
	}
	kind := outcomeKinds[declared.Kind]
	if !kind.declarableBy(actor) {
		return Declaration{}, fmt.Errorf("%w: Role %q may not declare %s", ErrOutcomeNotAuthorized, actor, declared.Kind)
	}
	clarification, err := evidence.Clarification(ctx)
	if err != nil {
		return Declaration{}, fmt.Errorf("observe the clarification state: %w", err)
	}
	if err := clarification.fence(kind.waits, "declaring "+declared.Name); err != nil {
		return Declaration{}, err
	}
	head, err := kind.verify(ctx, evidence, clarification)
	if err != nil {
		return Declaration{}, err
	}
	return Declaration{Outcome: declared.Name, Kind: declared.Kind, Head: head, EndsAttempt: declared.EndsAttempt}, nil
}

// unverifiableKinds returns the outcome kinds of the Stage whose evidence
// provider cannot verify (Q33), sorted. An outcome that the coordinator
// decides itself has no kind and needs no evidence.
func (stage Stage) unverifiableKinds(provider Provider) []string {
	var kinds []string
	for _, outcome := range stage.outcomes {
		if outcome.Kind != "" && !slices.Contains(provider.Evidence, outcome.Kind) && !slices.Contains(kinds, outcome.Kind) {
			kinds = append(kinds, outcome.Kind)
		}
	}
	slices.Sort(kinds)
	return kinds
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
