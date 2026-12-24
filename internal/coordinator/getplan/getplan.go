// Package getplan is the get_plan MCP capability of the configurable
// coordinator (M7 plan section 3.8, M7-Q34, Q42, decision 0100): every
// Role's Turn reads the plan revisions of its own Work Item and the
// Pinned plans it was started under, nearest source first, through the
// registration-bound Ports of the Turn. Without arguments it returns an
// index of both, each plan with its Work Item, revision, and commit, and the
// text of the Work Item's current plan; with a level or a revision it
// returns that one plan's text. The plans stay in the coordinator's
// records, so the tool copies nothing.
package getplan

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/mcp"
)

// ToolName is the tool's name in Role Policies and grants.
const ToolName = "get_plan"

// Plan is one plan of a Work Item as get_plan reports it: the name of the Work
// Item that declared it, such as W-12, its revision number, counted from 1 as
// P1, P2, and so on (M6-Q6), the default-branch commit its Turn investigated,
// and its text. Current marks the Work Item's current plan among its own
// revisions, and Published an own revision that a repository_publish Stage
// published (M7-Q68).
type Plan struct {
	WorkItem  string
	Revision  int
	Commit    string
	Text      string
	Current   bool
	Published bool
}

// Plans are the plans a Turn reads: Own, its Work Item's plan revisions,
// newest first, and Pinned, the Pinned plans its Work Item references from
// its creation, nearest source first (M7-Q42).
type Plans struct {
	Own, Pinned []Plan
}

// Ports are the coordinator's registration-bound ports of one Turn.
type Ports interface {
	// Plans returns the plans of the Turn's Work Item.
	Plans(ctx context.Context) (Plans, error)
}

// Provider is what get_plan reads through the integration provider whose
// MCP group serves the Turn's scope.
type Provider interface {
	// ValidateInvocation validates an invocation of the tool against its
	// definition, as the provider's group validates its own tools'.
	ValidateInvocation(invocation mcp.Invocation, tool mcp.ToolDefinition) error
}

// New returns the get_plan capability.
func New(provider Provider) (mcp.Capability, error) {
	if provider == nil {
		return nil, fmt.Errorf("%w: get_plan needs the integration provider of its scope", mcp.ErrInvalidConfiguration)
	}
	return tool{provider: provider}, nil
}

type tool struct {
	provider Provider
}

// revisionPattern is the pattern of an own revision's name, such as P2.
const revisionPattern = `^P[1-9][0-9]{0,8}$`

func (tool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: ToolName,
		Description: "Read the plans of the current Work Item: its own plan revisions and the Pinned plans it was started under. " +
			"Without arguments it returns an index, the current Work Item's own revisions, newest first, and its pinned chain, nearest source first, " +
			"each with its Work Item, such as W-12, revision, and commit, and the text of the current Work Item's current plan. " +
			"Each own revision is marked published or not: the current plan is the latest revision a repository_publish Stage published, or the latest revision when none was published. " +
			"A pinned plan is the revision its source held when this Work Item was started; later revisions of a source never change it. " +
			"Pass level to read the text of one pinned plan, 1 for the nearest pinned plan, since a source without a plan of its own is skipped, or revision, such as P1, to read one of the current Work Item's own revisions; one plan per call.",
		InputSchema: mcp.ObjectSchema(map[string]any{
			"level": map[string]any{
				"type": "integer", "minimum": 1, "maximum": math.MaxInt32,
				"description": "The pinned plan to read, counted from the nearest pinned plan, 1, as the index lists them; a source without a plan of its own has no level.",
			},
			"revision": map[string]any{
				"type": "string", "minLength": 2, "maxLength": 10, "pattern": revisionPattern,
				"description": "The current Work Item's own revision to read, such as P1, as the index lists it.",
			},
		}),
		Class: mcp.ReadTool,
	}
}

func (tool tool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	if err := tool.provider.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return nil, err
	}
	ports, ok := invocation.Ports.(Ports)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	selector, err := decode(invocation.Arguments)
	if err != nil {
		return nil, err
	}
	plans, err := ports.Plans(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: read the plans: %w", mcp.ErrToolDependency, err)
	}
	switch {
	case selector.level != 0:
		if selector.level > len(plans.Pinned) {
			return nil, unknown{reason: fmt.Sprintf("this Work Item pins %s, so there is no level %d; call get_plan without arguments for the index", count(len(plans.Pinned), "plan"), selector.level)}
		}
		return encode(pinnedText{Level: selector.level, planText: textOf(plans.Pinned[selector.level-1])})
	case selector.revision != 0:
		for _, plan := range plans.Own {
			if plan.Revision == selector.revision {
				return encode(ownText{planText: textOf(plan), Published: plan.Published, Current: plan.Current})
			}
		}
		return nil, unknown{reason: fmt.Sprintf("this Work Item has %s of its own, so there is no revision P%d; call get_plan without arguments for the index", count(len(plans.Own), "plan revision"), selector.revision)}
	}
	return encode(indexOf(plans))
}

// selector is the plan a call names: a level of the pinned chain, a
// revision of the Work Item's own, or neither for the index.
type selector struct{ level, revision int }

// decode reads the selector of a validated invocation; a call that names
// both a level and a revision is refused.
func decode(arguments json.RawMessage) (selector, error) {
	var decoded struct {
		Level    *int    `json:"level"`
		Revision *string `json:"revision"`
	}
	if json.Unmarshal(arguments, &decoded) != nil {
		return selector{}, mcp.ErrInvalidInvocation
	}
	var selected selector
	if decoded.Level != nil {
		if *decoded.Level < 1 {
			return selector{}, mcp.ErrInvalidInvocation
		}
		selected.level = *decoded.Level
	}
	if decoded.Revision != nil {
		revision, valid := revisionNumber(*decoded.Revision)
		if !valid {
			return selector{}, unknown{reason: fmt.Sprintf("the revision %q is no revision name such as P1", *decoded.Revision)}
		}
		selected.revision = revision
	}
	if selected.level != 0 && selected.revision != 0 {
		return selector{}, unknown{reason: "pass level or revision, not both: get_plan returns one plan per call"}
	}
	return selected, nil
}

// revisionNumber is the number of a revision named as revisionPattern
// describes; the gateway's schema validation does not check patterns.
func revisionNumber(name string) (int, bool) {
	digits, named := strings.CutPrefix(name, "P")
	if !named || digits == "" || len(digits) > 9 || digits[0] == '0' || strings.Trim(digits, "0123456789") != "" {
		return 0, false
	}
	number, err := strconv.Atoi(digits)
	return number, err == nil
}

// entry is one plan of the index, without its text. Its Work Item and revision
// come before its commit, so each plan reads as one line of the index.
type entry struct {
	WorkItem string `json:"work_item"`
	Revision string `json:"revision"`
	Commit   string `json:"commit"`
}

type ownEntry struct {
	entry
	Current   bool `json:"current,omitempty"`
	Published bool `json:"published"`
}

type pinnedEntry struct {
	Level int `json:"level"`
	entry
}

// planText is one plan with its text.
type planText struct {
	entry
	Text string `json:"text"`
}

type ownText struct {
	planText
	Current   bool `json:"current,omitempty"`
	Published bool `json:"published"`
}

type pinnedText struct {
	Level int `json:"level"`
	planText
}

// index is the answer of a call without arguments: the own revisions and
// the pinned chain, and the current plan's text, or a note when the Work
// Item has no plan of its own.
type index struct {
	Own         []ownEntry    `json:"own_revisions"`
	Pinned      []pinnedEntry `json:"pinned_plans"`
	CurrentPlan *planText     `json:"current_plan"`
	Note        string        `json:"note,omitempty"`
}

func entryOf(plan Plan) entry {
	return entry{WorkItem: plan.WorkItem, Revision: fmt.Sprintf("P%d", plan.Revision), Commit: plan.Commit}
}

func textOf(plan Plan) planText {
	return planText{entry: entryOf(plan), Text: plan.Text}
}

func indexOf(plans Plans) index {
	answer := index{Own: []ownEntry{}, Pinned: []pinnedEntry{}}
	for _, plan := range plans.Own {
		answer.Own = append(answer.Own, ownEntry{entry: entryOf(plan), Published: plan.Published, Current: plan.Current})
		if plan.Current {
			current := textOf(plan)
			answer.CurrentPlan = &current
		}
	}
	for position, plan := range plans.Pinned {
		answer.Pinned = append(answer.Pinned, pinnedEntry{Level: position + 1, entry: entryOf(plan)})
	}
	if answer.CurrentPlan == nil {
		answer.Note = "This Work Item has no plan of its own."
		if len(plans.Pinned) != 0 {
			answer.Note += " Call get_plan with level 1 to read its nearest pinned plan."
		}
	}
	return answer
}

// encode is the tool result of value, with the plans' Markdown unescaped
// so that it reads as written.
func encode(value any) (json.RawMessage, error) {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(encoded.Bytes(), []byte("\n")), nil
}

// count names number things, as "1 plan" or "2 plans".
func count(number int, thing string) string {
	if number == 1 {
		return "1 " + thing
	}
	return strconv.Itoa(number) + " " + thing + "s"
}

// unknown is a call that names no plan the Work Item holds, or names one
// badly: reason, which the agent reads, says why and what to do.
type unknown struct{ reason string }

var _ mcp.ClassifiedReadFailure = unknown{}

func (failure unknown) Error() string { return "get_plan: " + failure.reason }
func (unknown) ReadFailure() mcp.ReadFailure {
	return mcp.ReadFailure{Code: "plan_not_found", Stage: "backend_execution", Reason: "unknown_plan"}
}
func (failure unknown) ToolMessage() string {
	return "Omnigrex returned no plan: " + failure.reason + "."
}
