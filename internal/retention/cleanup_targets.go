package retention

import (
	"fmt"
	"strings"

	"github.com/jozala/omnigrex/internal/uuidtext"
)

// ValidateCleanupTargets verifies that a complete immutable target set maps to canonical Assignment paths.
func ValidateCleanupTargets(targets []CleanupTarget) error {
	if len(targets) == 0 {
		return fmt.Errorf("%w: target set is empty", ErrInvalidCleanupTargets)
	}
	type assignmentIdentity struct {
		path, imageDigest string
		hasRoot           bool
	}
	assignments := make(map[string]assignmentIdentity)
	for _, target := range targets {
		if !uuidtext.ValidCanonicalNonNil(target.AssignmentID) ||
			target.SessionID != "" && !uuidtext.ValidCanonicalNonNil(target.SessionID) ||
			strings.TrimSpace(target.RuntimeImageDigest) == "" {
			return fmt.Errorf("%w: target identity is malformed", ErrInvalidCleanupTargets)
		}
		canonicalPath := "assignment-" + target.AssignmentID + "/runtime-state"
		if target.RuntimeStatePath != canonicalPath {
			return fmt.Errorf("%w: runtime-state path is not canonical for its Assignment", ErrInvalidCleanupTargets)
		}
		identity, exists := assignments[target.AssignmentID]
		if exists && (identity.path != target.RuntimeStatePath || identity.imageDigest != target.RuntimeImageDigest) {
			return fmt.Errorf("%w: Session target does not match its immutable Assignment", ErrInvalidCleanupTargets)
		}
		if !exists {
			identity = assignmentIdentity{path: target.RuntimeStatePath, imageDigest: target.RuntimeImageDigest}
		}
		if target.SessionID == "" {
			if identity.hasRoot {
				return fmt.Errorf("%w: Assignment target is duplicated", ErrInvalidCleanupTargets)
			}
			identity.hasRoot = true
		}
		assignments[target.AssignmentID] = identity
	}
	for _, identity := range assignments {
		if !identity.hasRoot {
			return fmt.Errorf("%w: Assignment-level target is missing", ErrInvalidCleanupTargets)
		}
	}
	return nil
}
