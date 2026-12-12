package collaboration

// The completion predicates below are test oracles of the collaboration
// domain: no production code fences on them since the coordinator observes
// the clarification evidence itself (decisions 0062 and 0076), so they live
// only in the package's tests.

// Unresolved reports whether the Participant's effective decisions or its
// current round's questions lack a current resolution, without interpreting
// natural-language answers.
func (s *State) Unresolved(participant string) bool {
	// Follow explicit interpretation order, not round recency: an agent may
	// reconcile a historical decision after it has left the current frontier.
	effective := s.effectiveResolutions(participant)
	for _, r := range effective {
		if !s.resolutionCurrent(r) {
			return true
		}
	}

	current := s.current(participant)
	for _, round := range s.Rounds {
		if round.ID == current {
			for _, question := range round.Questions {
				if resolution := latestResolution(round, question.ID); resolution == nil || !s.resolutionCurrent(*resolution) {
					return true
				}
			}
		}
	}
	return false
}

// AssessmentBlocked reports whether an input for the Participant is not
// delivered, not assessed, or assessed as uncertain.
func (s *State) AssessmentBlocked(participant string) bool {
	for _, in := range s.Inputs {
		if in.ParticipantID != participant {
			continue
		}
		a := s.latestAssessment(in.ID)
		if in.DeliveredTo == "" || in.DeliveryPending || a == nil || a.Disposition == "uncertain" {
			return true
		}
	}
	return false
}
