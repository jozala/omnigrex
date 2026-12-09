package collaboration

import (
	"slices"
	"strings"
)

// Assessment is an explicit agent interpretation, never a semantic inference by
// admission. Evidence and corrections refer to immutable accepted input.
type Assessment struct {
	OriginOperationID string   `json:"origin_operation_id,omitempty"`
	InputID           string   `json:"input_id"`
	EvidenceIDs       []string `json:"evidence_ids"`
	Disposition       string   `json:"disposition"`
	Explanation       string   `json:"explanation"`
	Corrects          []string `json:"corrects,omitempty"`
}

// Equal compares persisted meaning: optional empty lists and omitted lists are
// identical, while operation identity, evidence order and all scalar fields remain exact.
func (a Assessment) Equal(b Assessment) bool {
	return a.OriginOperationID == b.OriginOperationID && a.InputID == b.InputID &&
		slices.Equal(a.EvidenceIDs, b.EvidenceIDs) && a.Disposition == b.Disposition &&
		a.Explanation == b.Explanation && slices.Equal(a.Corrects, b.Corrects)
}

func (s *State) latestAssessment(id string) *Assessment {
	for i := len(s.Assessments) - 1; i >= 0; i-- {
		if s.Assessments[i].InputID == id {
			return &s.Assessments[i]
		}
	}
	return nil
}

// LatestAssessment returns the latest assessment of the input, which governs
// it, if the input was assessed.
func (s *State) LatestAssessment(input string) (Assessment, bool) {
	if latest := s.latestAssessment(input); latest != nil {
		return *latest, true
	}
	return Assessment{}, false
}

func (s *State) HasAssessmentEffect(operation string, wanted []Assessment) bool {
	if operation == "" || len(wanted) == 0 {
		return false
	}
	for _, a := range wanted {
		a.OriginOperationID = operation
		if !slices.ContainsFunc(s.Assessments, func(actual Assessment) bool { return actual.Equal(a) }) {
			return false
		}
	}
	return true
}

// Assess is atomic: an invalid batch cannot leave partial corrections or clear
// an earlier material conflict. The caller binds operation to its reservation.
func (s *State) Assess(operation, participant, turn string, batch []Assessment) error {
	if operation == "" || len(batch) == 0 || !slices.ContainsFunc(s.Preparations, func(p Preparation) bool { return p.ParticipantID == participant && p.TurnID == turn }) {
		return ErrInvalid
	}
	delivered := func(id string) bool {
		return slices.ContainsFunc(s.Inputs, func(in Input) bool {
			return in.ID == id && in.ParticipantID == participant && in.DeliveredTo != "" && !in.DeliveryPending
		})
	}
	seen := map[string]bool{}
	for _, a := range batch {
		if seen[a.InputID] || !delivered(a.InputID) || strings.TrimSpace(a.Explanation) == "" || len(a.EvidenceIDs) == 0 || !slices.Contains(a.EvidenceIDs, a.InputID) {
			return ErrInvalid
		}
		seen[a.InputID] = true
		if a.Disposition != "changed" && a.Disposition != "unchanged" && a.Disposition != "uncertain" {
			return ErrInvalid
		}
		for _, id := range a.EvidenceIDs {
			if !delivered(id) {
				return ErrInvalid
			}
		}
		for _, id := range a.Corrects {
			if id == a.InputID || !delivered(id) {
				return ErrInvalid
			}
		}
	}
	for _, a := range batch {
		a.OriginOperationID = operation
		a.EvidenceIDs = slices.Clone(a.EvidenceIDs)
		a.Corrects = slices.Clone(a.Corrects)
		s.Assessments = append(s.Assessments, a)
	}
	return nil
}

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

func (s *State) explicitlyCorrects(id, prior string) bool {
	return slices.ContainsFunc(s.Assessments, func(a Assessment) bool {
		return a.InputID == id && a.Disposition == "changed" && slices.Contains(a.Corrects, prior)
	})
}
