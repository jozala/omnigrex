// Package scriptedagent is the scripted agent of the phase-two scenario
// driver. It is test support and never imported by production code.
//
// Scenarios script what an agent does in one Turn with the portable intent
// vocabulary (Comment, OpenChangeProposal, Finish). A target binds the
// vocabulary to MCP tool calls of its own coordinator (Binding). The Runtime
// replaces Pi as the Runtime Process backend below the real Launcher: when a
// Turn is prompted, its connection takes the next script queued for the
// Turn's Agent Profile, issues each bound tool call through the real MCP
// gateway with the Turn's own registered credential, records each call's
// outcome, and completes the prompt.
package scriptedagent

import (
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Kind is the kind of one intent.
type Kind string

const (
	KindComment            Kind = "comment"
	KindOpenChangeProposal Kind = "open_change_proposal"
	KindFinish             Kind = "finish"
)

// Intent is one portable step of a scripted Turn.
type Intent struct {
	Kind                          Kind
	Body, Title, Outcome, Summary string
}

// Comment comments body on the Turn's Work Item.
func Comment(body string) Intent { return Intent{Kind: KindComment, Body: body} }

// OpenChangeProposal opens a Change Proposal with title and body.
func OpenChangeProposal(title, body string) Intent {
	return Intent{Kind: KindOpenChangeProposal, Title: title, Body: body}
}

// Finish ends the Turn with outcome and summary. It is the last intent of
// every script.
func Finish(outcome, summary string) Intent {
	return Intent{Kind: KindFinish, Outcome: outcome, Summary: summary}
}

// ToolCall is one MCP tool call that an intent binds to.
type ToolCall struct {
	Name      string
	Arguments map[string]any
}

// Binding binds one intent to the tool calls of a target's coordinator. An
// intent may bind to no call.
type Binding func(Intent) ([]ToolCall, error)

// Status is the gateway's answer to one tool call.
type Status string

const (
	// Succeeded is a tool result.
	Succeeded Status = "succeeded"
	// ToolError is a tool result that reports a tool failure.
	ToolError Status = "tool_error"
	// Rejected is a call the gateway refused, such as a tool outside the
	// Turn's grant.
	Rejected Status = "rejected"
)

// Call is one tool call the agent issued and the gateway's answer.
type Call struct {
	Profile, Tool string
	Status        Status
}

// Agent holds the queued scripts and records every call. Its methods are
// safe for concurrent use.
type Agent struct {
	mutex    sync.Mutex
	scripts  map[string][][]Intent
	calls    []Call
	failures []error
}

// New returns an agent without scripts.
func New() *Agent { return &Agent{scripts: map[string][][]Intent{}} }

// Queue appends the script of one Turn of profile. A script is a sequence of
// known intents that ends with its only Finish.
func (agent *Agent) Queue(profile string, intents []Intent) error {
	if profile == "" || len(intents) == 0 {
		return errors.New("scriptedagent: a script needs a profile and intents")
	}
	for index, intent := range intents {
		switch intent.Kind {
		case KindComment, KindOpenChangeProposal, KindFinish:
		default:
			return fmt.Errorf("scriptedagent: unknown intent kind %q", intent.Kind)
		}
		if last := index == len(intents)-1; (intent.Kind == KindFinish) != last {
			return errors.New("scriptedagent: a script ends with its only Finish")
		}
	}
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.scripts[profile] = append(agent.scripts[profile], slices.Clone(intents))
	return nil
}

// Calls returns every call the agent issued, in order.
func (agent *Agent) Calls() []Call {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return slices.Clone(agent.calls)
}

// Err reports every prompt the agent could not perform as scripted, such as
// a Turn without a queued script or an intent its target cannot bind.
func (agent *Agent) Err() error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return errors.Join(agent.failures...)
}

// next takes the next script queued for profile.
func (agent *Agent) next(profile string) ([]Intent, bool) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	queued := agent.scripts[profile]
	if len(queued) == 0 {
		return nil, false
	}
	agent.scripts[profile] = queued[1:]
	return queued[0], true
}

func (agent *Agent) record(call Call) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.calls = append(agent.calls, call)
}

// fail records and returns a failure to perform a prompt as scripted.
func (agent *Agent) fail(err error) error {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.failures = append(agent.failures, err)
	return err
}
