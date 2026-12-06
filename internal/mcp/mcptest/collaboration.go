package mcptest

import (
	"context"

	"github.com/jozala/omnigrex/internal/collaboration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// Authority binds the fake to its test Turn as registration-bound ports.
func (*ClarificationLedger) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (f *ClarificationLedger) HasPendingHumanInput(context.Context, string, string) (bool, error) {
	return false, nil
}

// ClarificationLedger is an in-memory clarification and collaboration ledger for one Agent Turn.
type ClarificationLedger struct {
	ResolutionOperation string
	Round               collaboration.Round
	Limit               int
	Published           bool
	Source              collaboration.Source
}

func (f *ClarificationLedger) RequestClarification(_ context.Context, id string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	if f.Limit > 0 && len(questions) > f.Limit {
		return collaboration.Round{}, &collaboration.RequestValidationError{Code: "question_limit_exceeded"}
	}
	round := collaboration.Round{Reference: "R1", ParticipantID: ReconciliationContext().Turn.AgentParticipantID, TurnID: ReconciliationContext().Turn.ID, ID: "R" + id, Questions: questions}
	if preflight != nil {
		if err := preflight(round); err != nil {
			return collaboration.Round{}, err
		}
	}
	f.Round = round
	return f.Round, nil
}

func (f *ClarificationLedger) ConfirmClarificationPublication(_ context.Context, _, id string, source collaboration.Source) error {
	if id != f.Round.ID || source.ID == "" {
		panic("incorrect publication correlation")
	}
	f.Published = true
	f.Source = source
	return nil
}

func (f *ClarificationLedger) GetClarificationRound(context.Context, string, string) (collaboration.Round, error) {
	return f.Round, nil
}

func (f *ClarificationLedger) ResolveClarification(_ context.Context, operation, _ string, _ []collaboration.Resolution) error {
	f.ResolutionOperation = operation
	return nil
}

// ClarificationLostGitHub loses the response of each issue comment it accepts
// and lists the comment back, optionally tampered.
type ClarificationLostGitHub struct {
	*GitHub
	Posted githubapi.IssueComment
	Posts  int
	Tamper bool
}

func (f *ClarificationLostGitHub) CreateIssueComment(_ context.Context, _ string, _, _ string, _ int, request githubapi.CommentRequest) (githubapi.IssueComment, error) {
	f.Posts++
	f.Posted = githubapi.IssueComment{ID: 701, NodeID: "IC_701", HTMLURL: "https://github.test/acme/widgets/issues/12#issuecomment-701", Body: githubapi.JoinBodyParts(request.Body, request.Marker)}
	return githubapi.IssueComment{}, context.DeadlineExceeded
}

func (f *ClarificationLostGitHub) ListIssueComments(context.Context, string, string, string, int) ([]githubapi.IssueComment, error) {
	comment := f.Posted
	if f.Tamper {
		comment.Body += " changed"
	}
	return []githubapi.IssueComment{comment}, nil
}

func (f *ClarificationLedger) GetCollaborationRecord(_ context.Context, _, _, _, collection string, index, offset int) (collaboration.RecordPage, error) {
	if collection != "human_input" || index != 1 || offset != 4096 {
		return collaboration.RecordPage{}, collaboration.ErrInvalid
	}
	return collaboration.RecordPage{Content: "second record, second chunk", Index: index, Total: 2}, nil
}

func (f *ClarificationLedger) SaveCollaborationArtifact(_ context.Context, id string, artifact collaboration.RenderedPublication) error {
	f.Round.Artifact = &artifact
	return nil
}
