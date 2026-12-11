// Package integration holds the neutral contracts between the coordinator
// core and an integration provider, such as the GitHub provider of
// internal/provider/github (plan section 3.14, Q29). The provider delivers
// the occurrences of its integration to the core as triggers (Core), and
// the core asks its provider to run actions and to present the Work Items'
// states (Provider). No contract carries a type of a provider.
//
// The contracts live in this core package, which both the core and a
// provider import, so that a provider never imports the core's root
// package.
package integration

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// Identities is the namespace of the coordinator's name-based identities,
// so that a retried occurrence derives the same ones.
var Identities = uuid.MustParse("4f6d6e69-6772-4578-8000-636f6f726469")

// WorkItemID is the neutral identity of the Work Item of a provider's
// subject, by the subject's stable key, which names the provider and the
// subject, such as github:<repository>:issue:<Issue>.
func WorkItemID(subjectKey string) string {
	return uuid.NewSHA1(Identities, []byte(subjectKey)).String()
}

// WorkItemReference is a Work Item as its provider references it: the
// core's neutral identity and the provider's opaque subject (Q21).
type WorkItemReference struct {
	ID      string
	Subject json.RawMessage
}

// The trigger kinds of the occurrences that are no Definition trigger. Every
// other trigger kind is one a Definition subscribes to, such as
// github_label.
const (
	// TriggerBinding binds the Work Item to the Workflow its Value names
	// (Q9), or restarts the dormant Work Item bound to it (Q12).
	TriggerBinding = "binding"
	// TriggerResume resumes the Work Item from Human Handoff in a new
	// Attempt, or restarts the one whose Attempt the closure of its subject
	// cancelled (Q12).
	TriggerResume = "resume"
	// TriggerLifecycle reports that the Work Item's subject was closed or
	// reopened; the core reads its current state, since the state is
	// level-based (Q12).
	TriggerLifecycle = "lifecycle"
)

// Trigger is one occurrence that a provider delivers to the core. The
// provider filters out its own events (Q16); the actor policy is the core's.
// A provider asks the core whether a human trigger concerns a Work Item
// (Core.Concerns) before it reads anything more for it, and the core
// resolves the actor's permission only once the trigger matched.
type Trigger struct {
	// Delivery is the identity of the delivery that brought the
	// occurrence, which deduplicates it.
	Delivery string
	// Kind is a Definition trigger kind, such as github_label, or one of
	// TriggerBinding, TriggerResume, and TriggerLifecycle; Value is the
	// value a Definition subscribes to, such as the label work:notes, or
	// the Workflow of a binding.
	Kind, Value string
	// Revision is the revision the occurrence is bound to, such as a
	// reviewed commit or a pushed head (Q15), or "".
	Revision string
	// Permission is the actor's permission, which the core resolves only
	// after a subscription matched the trigger, or for a resume or a
	// binding, so that an occurrence that matches nothing reads none.
	Permission Permission
	// WorkItem is the Work Item the occurrence concerns. A provider that
	// knows only the Work Item's identity, such as the one a Change
	// Proposal claims, leaves its Subject empty.
	WorkItem WorkItemReference
	// ChangeProposal is the provider's opaque reference of the Change
	// Proposal the occurrence concerns, if any, such as the one a review is
	// on or the branch a push updated.
	ChangeProposal json.RawMessage
	// Label is the label the occurrence added, which a firing consumes so
	// that adding it again fires again (Q4): a trigger label, the resume
	// label, or the binding label; "" for any other occurrence.
	Label string
}

// Permission resolves an actor's permission level in today's
// repository-role vocabulary, from "none" and "read" to "admin", when the
// core asks for it.
type Permission interface {
	Resolve(ctx context.Context) (string, error)
}

// FixedPermission is the permission of a level that is known up front.
func FixedPermission(level string) Permission { return fixedPermission(level) }

type fixedPermission string

func (level fixedPermission) Resolve(context.Context) (string, error) { return string(level), nil }

// ErrInvalidTrigger reports a trigger that the core can never apply, such
// as one without the Work Item it concerns; its delivery fails for good.
var ErrInvalidTrigger = errors.New("invalid trigger")

// ActionRequest is one action that the core asks its provider to run,
// idempotently under Key, the core's deterministic key, which every retry
// of the same action keeps (Q14).
type ActionRequest struct {
	Key      string
	WorkItem WorkItemReference
	// Kind is a provider action kind, such as github_label_add, and Value
	// its value.
	Kind, Value string
	// Delivery is the delivery of the trigger that the core answers with
	// the action while it applies the trigger, or "" for any other action,
	// such as an effect: a provider may reuse what it resolved for that
	// delivery, such as a credential.
	Delivery string
}

// Presentation is the current states of a Work Item, which its provider
// presents level-based (plan section 3.11, decision 0069): every
// presentation shows the states as they are when the core reads them, so
// the latest one covers every earlier change.
type Presentation struct {
	WorkItem WorkItemReference
	// Attempts are the Work Item's Attempts in order, the latest last.
	Attempts []PresentedAttempt
}

// PresentedAttempt is one Attempt of a Presentation.
type PresentedAttempt struct {
	// Definition is the Attempt's restored Definition snapshot; Restored is
	// false for an earlier Attempt whose snapshot could not be restored,
	// which never blocks the presentation of the latest one.
	Definition definition.Definition
	Restored   bool
	// Active are the Stages active in the Attempt, in activation order,
	// and Waiting reports that an active activation of the ACTIVE Attempt
	// waits for a human answer (decision 0069).
	Active  []string
	Waiting bool
	// Completed and HumanHandoff report the Attempt's ending state.
	Completed, HumanHandoff bool
	// CompletedLabel and HandoffLabel are the presentation labels the
	// Attempt recorded when it started, until V12 replaces them with the
	// Definition's indicators.
	CompletedLabel, HandoffLabel string
}

// Provider is the integration provider of the core's Work Items.
type Provider interface {
	// DefinitionProvider is the provider as the Definition loader
	// validates Definitions for it (Q29, Q33).
	DefinitionProvider() definition.Provider
	// Act runs one action request idempotently under its key (Q14).
	Act(ctx context.Context, request ActionRequest) error
	// Present presents a Work Item's current states.
	Present(ctx context.Context, presentation Presentation) error
	// Interim is what the core still reads from its provider itself until
	// phase-two slice F2e-3 moves those reads behind these contracts: the
	// Definitions' content, the checks, the review evidence, and the Turn
	// preparation's Change Proposal and branch reads. Its type is the
	// provider's own.
	Interim() any
}

// Core is the coordinator core as a provider delivers its triggers to it.
type Core interface {
	// Receive applies one trigger. An error the core can never get past
	// wraps ErrInvalidTrigger; any other error is retried with the
	// delivery.
	Receive(ctx context.Context, trigger Trigger) error
	// Concerns is the cheap Work Item gate: whether a human trigger
	// concerns one of the core's Work Items, which the core decides from
	// its own records alone. A provider reads nothing more for a trigger
	// that concerns none, and never delivers it. Whether the trigger
	// matches, the core evaluates once, in Receive.
	Concerns(ctx context.Context, trigger Trigger) (bool, error)
	// Subscribes reports whether the Work Item's Workflow subscribes a
	// human trigger of kind with value on the Definition that an occurrence
	// would be matched on now, such as a trigger command a provider's
	// collaboration intake must tell apart from an invalid one.
	Subscribes(ctx context.Context, workItem, kind, value string) (bool, error)
}
