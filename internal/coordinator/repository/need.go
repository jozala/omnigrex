package repository

import "github.com/jozala/omnigrex/internal/collaboration"

// Need is an entry of a Work Item's conversation that tells what the Work Item
// may need of a person now (UI-Q22), with the record that it references: a
// question round that waits for its answer, the Human Handoff of the latest
// Attempt, or an outcome that an activation of it declared.
type Need struct {
	Entry Entry
	Round collaboration.Round
	// Attempt is the latest Attempt, or for a question round the zero one. Of
	// its Handoff it has only the Cause, the Activation, and the Detail, and of
	// its activations only the one of Entry, with its Stage and declaration.
	Attempt Attempt
}

// OpenRound returns the question round that entry references if it waits for its
// answer: the activation that asked it waits, and state, the collaboration of
// the Work Item, has it open.
func (item WorkItem) OpenRound(entry Entry, state collaboration.State) (collaboration.Round, bool) {
	if _, waits := item.Waiting(entry.Activation); !waits || entry.Kind != EntryQuestions {
		return collaboration.Round{}, false
	}
	return state.OpenRound(entry.Round)
}

// Needs are the needs of item, whose conversation has entries and whose
// collaboration is state.
func (item WorkItem) Needs(entries []Entry, state collaboration.State) []Need {
	if len(item.Attempts) == 0 {
		return nil
	}
	latest := item.Attempts[len(item.Attempts)-1]
	var needs []Need
	for _, entry := range entries {
		if entry.Kind == EntryQuestions {
			if round, open := item.OpenRound(entry, state); open {
				needs = append(needs, Need{Entry: entry, Round: round})
			}
			continue
		}
		need := Need{Entry: entry, Attempt: Attempt{Number: latest.Number}}
		declared := ""
		for _, activation := range latest.Activations {
			if activation.ID == entry.Activation {
				declared = activation.OutcomeOperation
				need.Attempt.Activations = []Activation{{
					ID: activation.ID, Stage: activation.Stage, Outcome: activation.Outcome, OutcomeOperation: declared,
					OutcomeSummary: activation.OutcomeSummary, RedactedOutcomeSummary: activation.RedactedOutcomeSummary,
				}}
			}
		}
		handoff := latest.Handoff
		if handoff != nil {
			need.Attempt.Handoff = &Handoff{Cause: handoff.Cause, Activation: handoff.Activation, Detail: handoff.Detail}
		}
		if entry.Kind == EntryHandoff && entry.Attempt == latest.Number && handoff != nil || entry.Kind == EntryOutcome && declared == entry.Operation {
			needs = append(needs, need)
		}
	}
	return needs
}
