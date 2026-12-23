package definition

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	"github.com/jozala/omnigrex/internal/role"
)

// The registries hold every Stage kind, trigger kind, outcome kind, action
// kind, and indicator kind of the core and of the registered integration
// providers (plan sections 3.14 and 6.5). Each kind registers itself from a file of its own,
// named after the kind, so parallel slices add files instead of editing
// shared switches. The core registers the agent Stage kind, the
// omnigrex_event trigger and action, and the outcome kinds; a provider
// registers its own provider-prefixed kinds, such as github_label, when its
// package is imported (Q29, Q30). The JSON Schema and the validator are both
// derived from these registries; a construct no registry holds is rejected,
// never ignored.
var (
	stageKinds   = map[string]stageKind{}
	triggerKinds = map[string]triggerKind{}
	outcomeKinds = map[string]outcomeKind{}
	actionKinds  = map[string]actionKind{}
	// indicatorKinds are the kinds of the indicators that present states
	// (Q31); only providers register them.
	indicatorKinds = map[string]indicatorKind{}
	// rules are the providers' own semantic rules of a Definition.
	rules []func(Definition) error
	// sealed records that the schema was generated from the registries,
	// after which no kind may register, since the schema would not hold it.
	sealed atomic.Bool
)

// Provider is an integration provider as the Definition loader sees it
// (Q33): its name and the outcome kinds whose evidence contract it can
// verify. A Definition with an outcome of a kind whose evidence the Work
// Item's provider cannot verify fails validation.
type Provider struct {
	Name     string
	Evidence []string
}

// StageKind is a Stage kind that a provider registers (RegisterStageKind).
// Properties are the JSON Schemas of the kind's own Stage members, beside
// kind, triggers, and outcomes, and Required the members it needs. Outcomes
// is the JSON Schema of the kind's outcomes member, or nil for named
// outcomes that each map to a registered outcome kind, which a Turn of the
// Stage declares (Q5). OutcomesVerifyHead, if set, reports a Stage of the
// kind whose outcomes always verify the Change Proposal head they decided
// on, so the events their actions emit provide the change_proposal input
// (Q17); for an evaluated kind it also means that the Stage evaluates the
// Work Item's Change Proposal at a head, which its activation needs.
// Budgeted marks a kind whose activations an activation budget bounds
// (Q11), and TriggerInputs, if set, returns the input sources that every
// trigger of the Stage must provide (Q17). AgentEventsOnly, if set, reports
// an unbudgeted Stage that only the events of budgeted Stages activate,
// never a built-in event such as workflow.started or a human trigger, even
// though its triggers need provide no input that would rule those out (plan
// section 3.14). All three take the Stage, since its own members may decide
// them, such as a github_checks Stage on the default branch, which
// evaluates no Change Proposal (M7-Q66). Configure reads the kind's own
// members of a structurally valid Stage into the kind's settings of the
// Stage, Validate applies the kind's semantic rules to a decoded Stage, and
// Canonical returns the kind's own members of a Stage in canonical form
// (Q8). Evaluated marks
// a kind that its provider evaluates instead of a Turn (Stage.Evaluated,
// plan section 3.14), and Deadline, which such a kind must set and no other
// kind may, returns the deadline of an activation of a Stage of the kind
// from its start. ClosingOutcomes are the kind's outcomes that may close the
// Work Item's subject, such as the merge of a Change Proposal that
// references the Issue it closes (Stage.Closes). UsesApprovedHead marks an
// evaluated kind whose evaluation needs the Work Item's approved head
// (Stage.UsesApprovedHead). Publishes, if set, returns the Omnigrex-held
// plan that an evaluated Stage of the kind publishes, DocumentPlan or
// DocumentPinnedPlan, which its evaluation needs
// (integration.EvaluationRequest.Publication), or "" for a Stage that
// publishes none (Stage.Publishes, M7-Q43).
type StageKind struct {
	Name               string
	Properties         func() map[string]any
	Required           []string
	Outcomes           func() map[string]any
	OutcomesVerifyHead func(stage Stage) bool
	Budgeted           bool
	TriggerInputs      func(stage Stage) []string
	AgentEventsOnly    func(stage Stage) bool
	Configure          func(members map[string]any) (any, error)
	Validate           func(stage Stage) error
	Canonical          func(stage Stage) map[string]any
	Evaluated          bool
	Deadline           func(stage Stage) time.Duration
	ClosingOutcomes    []string
	UsesApprovedHead   bool
	Publishes          func(stage Stage) string
}

// TriggerKind is a trigger kind that a provider registers
// (RegisterTriggerKind): an object with one member named after the kind,
// whose string value Value describes as a JSON Schema. Human marks a kind
// that a human's action fires (V5): it takes the actor policy and the
// reactivates states, and it never provides the event input.
// ProvidesChangeProposal marks a human kind whose occurrence carries the
// Change Proposal revision it was made on, so it provides the
// change_proposal input at that revision (Q17). Validate applies the kind's
// semantic rules to a structurally valid value, or is nil; Key identifies the
// occurrences the trigger subscribes to, so that two Stages never subscribe
// to the same one, or is nil to key by the value. Target, if set, marks a
// human kind whose occurrences happen on the Work Item's subject or on its
// Change Proposal, so that a trigger of it takes the member on, which it
// describes, to fire on the one or the other (Q16); every kind that takes
// the member describes it alike, since the trigger object shares it. Consume, if set, is the
// action kind that consumes an occurrence of a human kind once the
// activation it requested starts or is dropped, with the trigger's value as
// the action's value, so that the occurrence fires again when it recurs,
// such as the removal of a label whose addition fired (Q4). Noun names one
// occurrence of the kind in what the coordinator reports, such as review.
// Inputs are the provider's input sources that an occurrence of the kind
// supplies to the Stage it activates, such as the text of a command (Q17):
// a source that some registered trigger kind supplies is one a Stage may
// take, and only the triggers of the kinds that supply it provide it.
type TriggerKind struct {
	Name                   string
	Value                  func() map[string]any
	Human                  bool
	ProvidesChangeProposal bool
	Inputs                 []string
	Validate               func(value string) error
	Key                    func(value string) string
	Consume                string
	Noun                   string
	Target                 string
}

// ActionKind is an action kind that a provider registers
// (RegisterActionKind): a one-member object whose member name is the kind
// and whose string value Value describes as a JSON Schema, run as an ordered
// effect of an outcome or a hook (Q14). Ignorable marks a kind whose effect
// may fail, so that an action of it may set ignore_failure. Context, if set,
// gives the kind the context form, whose action may append agent text of
// its action context to its value. Target, if set, marks a kind whose
// action acts on the Work Item's subject or, with on: change_proposal, on
// its current Change Proposal (plan section 3.8), and describes the member
// on.
type ActionKind struct {
	Name      string
	Value     func() map[string]any
	Ignorable bool
	Context   *ContextForm
	Target    string
	// WritesDescription marks a kind whose action replaces the description
	// of the Work Item's subject, which the core then records as a revision
	// of the Work Item's (UI-Q5).
	WritesDescription bool
}

// ContextForm is the object form of an action kind whose action appends
// what of its action context it includes to its value (Q14, LL3): the
// object holds the value as text, and the options include_agent_output,
// include_handoff_cause, and redact. The value alone stays the action
// without options. Description describes the kind's member in either form,
// and Object the object form.
//
// TextOptional lets the object form leave out its text, so the action writes
// only what it appends, such as a Stage output that replaces a whole
// description; it must then append something. Members are the JSON Schemas
// of the kind's own members of the object form, such as the labels of a new
// Issue, which the action records as its Options for its provider; the core
// never reads them.
type ContextForm struct {
	Description, Object string
	TextOptional        bool
	Members             map[string]func() map[string]any
}

// RegisterStageKind registers a provider's Stage kind. A Stage of it holds
// the settings its Configure returns.
func RegisterStageKind(kind StageKind) {
	registerStageKind(stageKind{
		name: kind.Name, properties: kind.Properties, required: kind.Required, outcomes: kind.Outcomes,
		outcomesVerifyHead: kind.OutcomesVerifyHead, budgeted: kind.Budgeted, triggerInputs: kind.TriggerInputs, agentEventsOnly: kind.AgentEventsOnly, evaluated: kind.Evaluated, deadline: kind.Deadline,
		closingOutcomes: slices.Clone(kind.ClosingOutcomes), usesApprovedHead: kind.UsesApprovedHead, publishes: kind.Publishes,
		configure: func(stage *Stage, members map[string]any) error {
			settings, err := kind.Configure(members)
			stage.settings = settings
			return err
		},
		validate: kind.Validate, canonical: kind.Canonical,
	})
}

// RegisterTriggerKind registers a provider's trigger kind.
func RegisterTriggerKind(kind TriggerKind) {
	registerTriggerKind(triggerKind{
		name: kind.Name, value: kind.Value, human: kind.Human, providesChangeProposal: kind.ProvidesChangeProposal,
		inputs: slices.Clone(kind.Inputs), validate: kind.Validate, key: kind.Key, consume: kind.Consume, noun: kind.Noun, target: kind.Target,
	})
}

// TriggerConsumption returns the action kind that consumes an occurrence of
// the trigger kind (TriggerKind.Consume), or "" for a kind whose
// occurrences need no consumption.
func TriggerConsumption(kind string) string { return triggerKinds[kind].consume }

// TriggerNoun names one occurrence of the trigger kind in what the
// coordinator reports (TriggerKind.Noun).
func TriggerNoun(kind string) string { return triggerKinds[kind].noun }

// TriggerTakesTarget reports whether a trigger of the kind may fire on the
// Work Item's Change Proposal (TriggerKind.Target).
func TriggerTakesTarget(kind string) bool { return triggerKinds[kind].target != "" }

// TriggerProvidesChangeProposal reports whether an occurrence of the trigger
// kind carries the Change Proposal revision it was made on
// (TriggerKind.ProvidesChangeProposal).
func TriggerProvidesChangeProposal(kind string) bool {
	return triggerKinds[kind].providesChangeProposal
}

// RegisterActionKind registers a provider's action kind. A member of its
// context form is none of the core's members of an action.
func RegisterActionKind(kind ActionKind) {
	if kind.Context != nil {
		for name := range kind.Context.Members {
			if slices.Contains([]string{memberText, memberAgentOutput, memberHandoffCause, memberRedact, ignoreFailure, memberOn, memberTo}, name) {
				panic(fmt.Sprintf("definition: action kind %s declares the core's member %s", kind.Name, name))
			}
		}
	}
	registerActionKind(actionKind{name: kind.Name, value: kind.Value, ignorable: kind.Ignorable, context: kind.Context, target: kind.Target, writesDescription: kind.WritesDescription})
}

// ActionWritesDescription reports whether an action of the kind replaces the
// description of the Work Item's subject (ActionKind.WritesDescription).
func ActionWritesDescription(kind string) bool { return actionKinds[kind].writesDescription }

// RegisterRule registers a provider's semantic rule of a Definition, such as
// the rules of the labels it names and of its indicators. Parse applies it before the core's own
// semantic rules, and its error names what violates it; Restore applies no
// semantic rule, as for the core's.
func RegisterRule(rule func(Definition) error) {
	if sealed.Load() {
		panic("definition: a rule registered after the schema was generated")
	}
	rules = append(rules, rule)
}

// Registries lists the sorted kind names of each registry.
type Registries struct {
	StageKinds, Triggers, OutcomeKinds, Actions, Indicators []string
}

// Registered returns the kinds of every registry, each sorted by name.
func Registered() Registries {
	return Registries{
		StageKinds:   sortedNames(stageKinds),
		Triggers:     sortedNames(triggerKinds),
		OutcomeKinds: sortedNames(outcomeKinds),
		Actions:      sortedNames(actionKinds),
		Indicators:   sortedNames(indicatorKinds),
	}
}

func sortedNames[T any](registry map[string]T) []string {
	if len(registry) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(registry))
}

// stageKind is one registered Stage kind.
type stageKind struct {
	name string
	// implicit marks the kind of a Stage without a kind member. At most one
	// kind is implicit.
	implicit bool
	// properties are the JSON Schemas of the kind's own Stage members, beside
	// kind, triggers, and outcomes, and required the members it needs.
	properties func() map[string]any
	required   []string
	// outcomes is the JSON Schema of the kind's outcomes member, or nil for
	// named outcomes that each map to a registered outcome kind, which a
	// Turn of the Stage declares (Q5).
	outcomes func() map[string]any
	// outcomesVerifyHead reports a Stage whose outcomes always verify the
	// Change Proposal head they decided on, so the events their actions emit
	// provide the change_proposal input (Q17), whatever their outcome kind;
	// nil for a kind whose outcomes never do.
	outcomesVerifyHead func(stage Stage) bool
	// budgeted marks a kind whose activations an activation budget bounds,
	// with the members max_activations_per_attempt and on_limit_exhausted
	// (Q11). A Stage of an unbudgeted kind is activated only by events that
	// Stages of budgeted kinds emit, so their budgets bound its loop.
	budgeted bool
	// triggerInputs returns the input sources that every trigger of a Stage
	// must provide, beside the Stage's own inputs (Q17); nil for a kind
	// that needs none.
	triggerInputs func(stage Stage) []string
	// agentEventsOnly reports an unbudgeted Stage that only the events of
	// budgeted Stages activate, never a built-in event or a human trigger;
	// nil for a kind whose trigger inputs alone decide its triggers.
	agentEventsOnly func(stage Stage) bool
	// closingOutcomes are the outcomes of an evaluated kind that may close
	// the Work Item's subject (Stage.Closes).
	closingOutcomes []string
	// usesApprovedHead marks an evaluated kind whose evaluation needs the
	// Work Item's approved head (Stage.UsesApprovedHead).
	usesApprovedHead bool
	// publishes returns the Omnigrex-held plan that a Stage publishes
	// (Stage.Publishes), or is nil for a kind that publishes none.
	publishes func(stage Stage) string
	// configure reads the kind's own members of a structurally valid Stage
	// into stage.
	configure func(stage *Stage, members map[string]any) error
	// validate applies the kind's semantic rules to a decoded Stage.
	validate func(stage Stage) error
	// canonical returns the kind's own members of stage in canonical form.
	canonical func(stage Stage) map[string]any
	// evaluated marks a kind that its provider evaluates instead of a
	// Turn, and deadline is the deadline of an activation of a Stage of
	// it, from its start; nil for a kind whose Stages run Turns.
	evaluated bool
	deadline  func(stage Stage) time.Duration
}

// triggerKind is one registered trigger kind: an object with one member
// named after the kind and, for a human trigger, the optional modifiers
// actor and reactivates.
type triggerKind struct {
	name string
	// value is the JSON Schema of the member's value, a string.
	value func() map[string]any
	// human marks a kind that a human's action on GitHub fires (V5): it
	// takes the actor policy and the reactivates states, and it never
	// provides the event input, which only an emitted event is (Q17).
	human bool
	// providesChangeProposal marks a human kind whose occurrence carries
	// the Change Proposal revision it was made on, so it provides the
	// change_proposal input at that revision (Q17).
	providesChangeProposal bool
	// inputs are the provider's input sources that an occurrence of the
	// kind supplies (TriggerKind.Inputs).
	inputs []string
	// validate applies the kind's semantic rules to a structurally valid
	// value, or is nil.
	validate func(value string) error
	// key identifies the occurrences the trigger subscribes to, so that two
	// Stages never subscribe to the same one; nil keys by the value.
	key func(value string) string
	// consume is the action kind that consumes an occurrence, or "".
	consume string
	// noun names one occurrence of the kind in the coordinator's reports.
	noun string
	// target describes the member on of a kind whose occurrences happen
	// on the Work Item's subject or on its Change Proposal, or is "" for a
	// kind that takes no target.
	target string
}

// outcomeKind is one registered outcome kind: the Roles whose Turns may
// declare it (Q18) and its evidence contract (Q5).
type outcomeKind struct {
	name string
	// declarers are the Roles whose Turns may declare the kind.
	declarers []role.ID
	// verify checks the kind's evidence contract and returns the Change
	// Proposal head it verified, if the contract names one. clarification
	// is the clarification evidence that Declare already read once for the
	// declaration. A failed contract wraps ErrOutcomeEvidence; an evidence
	// read failure is returned as it is.
	verify func(ctx context.Context, evidence Evidence, clarification ClarificationEvidence) (head string, err error)
	// verifiesHead marks a kind whose contract always verifies a Change
	// Proposal head, so the events its outcome actions emit provide the
	// change_proposal input (Q17).
	verifiesHead bool
	// waits marks a kind whose declaration ends the Turn but keeps the
	// activation, which waits in its Stage (decision 0055). Its outcome
	// never ends the Attempt and emits no event; its other actions run once
	// the activation starts waiting (Q13).
	waits bool
	// handsOff marks a kind whose declaration ends its activation and moves
	// the Attempt to Human Handoff (Q12). Its outcome never ends the Attempt
	// and emits no event, since an Attempt in Human Handoff activates no
	// Stage.
	handsOff bool
	// requiresOutput marks a kind whose declaration must carry a non-empty
	// Stage output (M6-Q5); a declaration of any other kind may carry one.
	requiresOutput bool
	// revisioned marks a kind whose declarations the coordinator numbers
	// per Work Item as plan revisions, each recorded with the default-branch
	// commit its Turn investigated (M6-Q6).
	revisioned bool
}

// actionKind is one registered action kind: a one-member object whose
// member name is the kind, run as an ordered effect of an outcome or a hook
// (Q14).
type actionKind struct {
	name string
	// value is the JSON Schema of the member's value, a string.
	value func() map[string]any
	// ignorable marks a kind whose effect may fail, so that an action of
	// it may set ignore_failure (Q14). An action that cannot fail, such as
	// omnigrex_event, which commits with the change that emits it, may not.
	ignorable bool
	// writesDescription marks a kind whose action replaces the description
	// of the Work Item's subject (ActionKind.WritesDescription).
	writesDescription bool
	// context is the kind's context form, or nil for the value alone.
	context *ContextForm
	// redact describes the redact member of a kind whose action carries
	// its outcome's summary as it is, such as omnigrex_event, whose event
	// carries it to the next Stage's prompt (LL3); "" for a kind without
	// one.
	redact string
	// target describes the member on of a kind whose action may act on the
	// Work Item's current Change Proposal, or is "" for a kind that takes
	// no target.
	target string
	// to describes the member to of a kind whose action may send its event
	// to the Source Work Item, omnigrex_event (M7-Q16), or is "" for a kind
	// whose action stays within its Work Item.
	to string
}

func (kind outcomeKind) declarableBy(actor role.ID) bool {
	return slices.Contains(kind.declarers, actor)
}

func registerStageKind(kind stageKind) {
	if kind.evaluated != (kind.deadline != nil) {
		panic(fmt.Sprintf("definition: Stage kind %s must set a deadline exactly when its provider evaluates it", kind.name))
	}
	if kind.implicit {
		for _, registered := range stageKinds {
			if registered.implicit {
				panic(fmt.Sprintf("definition: Stage kinds %s and %s are both implicit", registered.name, kind.name))
			}
		}
	}
	register(stageKinds, kind.name, kind)
}

func registerTriggerKind(kind triggerKind) {
	if kind.target != "" && !kind.human {
		panic(fmt.Sprintf("definition: trigger kind %s takes a target, which only a human kind may", kind.name))
	}
	for _, source := range kind.inputs {
		if !kindName.MatchString(source) || slices.Contains(coreInputSources, source) || source == InputLiteral {
			panic(fmt.Sprintf("definition: trigger kind %s supplies the input source %q, which is no provider's source name", kind.name, source))
		}
	}
	register(triggerKinds, kind.name, kind)
}

func registerOutcomeKind(kind outcomeKind) { register(outcomeKinds, kind.name, kind) }

func registerActionKind(kind actionKind) { register(actionKinds, kind.name, kind) }

func register[T any](registry map[string]T, name string, kind T) {
	if sealed.Load() {
		panic(fmt.Sprintf("definition: kind %s registered after the schema was generated", name))
	}
	if !kindName.MatchString(name) {
		panic(fmt.Sprintf("definition: invalid kind name %q", name))
	}
	if _, duplicate := registry[name]; duplicate {
		panic(fmt.Sprintf("definition: kind %s is registered twice", name))
	}
	registry[name] = kind
}

// LoadFailure is the reason a load that failed with ErrInvalidDefinition or
// ErrInvalidCommitSHA reports for the default branch.
func LoadFailure(err error) string {
	return "the Workflow Definitions of the default branch do not load: " + err.Error()
}
