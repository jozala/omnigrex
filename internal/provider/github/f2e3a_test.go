package github_test

// Phase-two slice F2e-3a (approved F2e-3 split and its decisions): the Work
// Item reads, the github_checks evaluation, and the review evidence move
// into the GitHub provider.
//
//   - Interim(), which F2e-3b deletes (see the test below), offers the core only what the Turn
//     launch still reads itself until then: the Developer App's credential
//     of the repository it clones, and its default branch. Every other read
//     is the provider's, behind the neutral contracts: the Definitions' and
//     Agent Profiles' content, the Issue state, the Change Proposal and
//     branch reads, the checks, and the review evidence with the Reviewer
//     App's credential and the Apps' logins.
//   - The Change Proposal reference is the provider's: its codec moves here
//     unchanged from completestage, in the same bytes, so every stored
//     reference reads back.
//   - What the provider records of a checks evaluation and of the review
//     evidence is its opaque state; tests read it through the provider's
//     decode helpers.
//
// Expected API of this package, written before it exists:
//
//	// PullRequest is the GitHub reference of a Work Item's Change
//	// Proposal, completestage.PullRequest before F2e-3a.
//	type PullRequest struct {
//		ID               int64  `json:"pull_request_id"`
//		Number           int64  `json:"number"`
//		HeadRef          string `json:"head_ref,omitempty"`
//		BaseRef          string `json:"base_ref,omitempty"`
//		BaseRepositoryID int64  `json:"base_repository_id,omitempty"`
//	}
//	func EncodePullRequest(pullRequest PullRequest) ([]byte, error)
//	func DecodePullRequest(reference []byte) (PullRequest, error)
//
//	// ChecksState is the provider's state of a github_checks evaluation
//	// (repository.ChecksEvaluation.State): the base and test merge commits
//	// of the head's last verified mapping, and the required checks the
//	// evaluation froze at its first fully available read.
//	type ChecksState struct {
//		BaseSHA, TestMerge string
//		RequiredFrozen     bool
//		Required           []RequiredCheck
//	}
//	type RequiredCheck struct {
//		Context, Source, SourceType string
//		AppID, RulesetID            int64
//	}
//	// DecodeChecksState decodes an evaluation's state; no state is the
//	// zero ChecksState.
//	func DecodeChecksState(state json.RawMessage) (ChecksState, error)
//
//	// ReviewWatermark is the provider's evidence state of an activation
//	// (repository.Activation.EvidenceState): the Pull Request ID of the
//	// Change Proposal the watermark was captured from, and the greatest
//	// native review ID of it then.
//	type ReviewWatermark struct{ ChangeProposal, Review int64 }
//	// DecodeReviewWatermark decodes an activation's evidence state; no
//	// state is the zero ReviewWatermark.
//	func DecodeReviewWatermark(state json.RawMessage) (ReviewWatermark, error)

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// moved are the reads that leave Interim in F2e-3a, by method name.
var moved = []string{
	// The checks (github_checks evaluation).
	"DiscoverRequiredCI", "ObserveCI", "VerifyCITarget",
	// The Issue state.
	"GetIssue",
	// The Change Proposal and branch reads, and the review evidence.
	"ListPullRequests", "GetPullRequest", "ListPullRequestReviews", "ResolveBranchHead",
	// The Definitions' and Agent Profiles' content.
	"ResolveDefaultBranchCommit", "ListRepositoryDirectoryFiles", "FetchRepositoryFile",
	// The credentials and logins of the delivery, the Reviewer, and the
	// Developer App's comments and Pull Requests.
	"DeliveryCredential", "ReviewerCredential", "ReviewerLogin", "DeveloperLogin",
}

// F2e-3b deletes Interim: the core reads every Work Item read, the
// checks, the evidence, and the Turn launch's repository through the
// neutral contracts, so the provider offers it nothing beside them. What
// Interim offered until then is reachable through no exported method or
// field of the composed provider.
func TestInterimOffersOnlyTheTurnLaunchReads(t *testing.T) {
	provider, err := githubprovider.New(completeConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, found := reflect.TypeOf(provider).MethodByName("Interim"); found {
		t.Error("the composed GitHub provider still offers Interim; F2e-3b deletes it")
	}
	offered := map[string]string{}
	exported(reflect.TypeOf(provider), "the provider", offered, map[reflect.Type]bool{})
	for _, name := range append(slices.Clone(moved), "Credential", "ResolveDefaultBranch") {
		if path, found := offered[name]; found {
			t.Errorf("%s.%s is offered to the core; the provider keeps its GitHub reads behind the neutral contracts", path, name)
		}
	}
}

// exported records every exported method name reachable from typ through
// its method set and its exported fields, with the path that reaches it.
func exported(typ reflect.Type, path string, offered map[string]string, seen map[reflect.Type]bool) {
	if typ == nil || seen[typ] {
		return
	}
	seen[typ] = true
	for index := range typ.NumMethod() {
		offered[typ.Method(index).Name] = path
	}
	element := typ
	for element.Kind() == reflect.Pointer {
		element = element.Elem()
		for index := range element.NumMethod() {
			offered[element.Method(index).Name] = path
		}
	}
	if element.Kind() != reflect.Struct {
		return
	}
	for index := range element.NumField() {
		field := element.Field(index)
		if field.IsExported() {
			exported(field.Type, path+"."+field.Name, offered, seen)
		}
	}
}

func TestTheChangeProposalReferenceIsTheProvidersInTheSameBytes(t *testing.T) {
	reference := githubprovider.PullRequest{ID: 9001, Number: 2, HeadRef: "omnigrex/issue-1", BaseRef: "main", BaseRepositoryID: 42}
	encoded, err := githubprovider.EncodePullRequest(reference)
	if err != nil {
		t.Fatal(err)
	}
	// The bytes completestage.EncodePullRequest wrote before F2e-3a.
	const stored = `{"integration":"github","pull_request_id":9001,"number":2,"head_ref":"omnigrex/issue-1","base_ref":"main","base_repository_id":42}`
	if string(encoded) != stored {
		t.Errorf("EncodePullRequest() = %s, want the stored form %s", encoded, stored)
	}
	decoded, err := githubprovider.DecodePullRequest([]byte(stored))
	if err != nil || decoded != reference {
		t.Errorf("DecodePullRequest(%s) = %+v, %v, want %+v", stored, decoded, err, reference)
	}
	bare, err := githubprovider.DecodePullRequest([]byte(`{"integration":"github","pull_request_id":9001,"number":2}`))
	if err != nil || bare != (githubprovider.PullRequest{ID: 9001, Number: 2}) {
		t.Errorf("DecodePullRequest() of a reference without refs = %+v, %v, want the bare Pull Request", bare, err)
	}
	for _, invalid := range []string{
		`{"integration":"gitlab","pull_request_id":9001,"number":2}`,
		`{"integration":"github","pull_request_id":0,"number":2}`,
		`{"integration":"github","pull_request_id":9001,"number":0}`,
		`{"integration":"github"`,
	} {
		if _, err := githubprovider.DecodePullRequest([]byte(invalid)); err == nil {
			t.Errorf("DecodePullRequest(%s) error = nil, want it rejected as no GitHub Pull Request", invalid)
		}
	}
}

func TestNoProviderStateDecodesToTheZeroState(t *testing.T) {
	for _, none := range []json.RawMessage{nil, {}} {
		checks, err := githubprovider.DecodeChecksState(none)
		if err != nil || checks.RequiredFrozen || len(checks.Required) != 0 || checks.BaseSHA != "" || checks.TestMerge != "" {
			t.Errorf("DecodeChecksState(%q) = %+v, %v, want the zero state", none, checks, err)
		}
		watermark, err := githubprovider.DecodeReviewWatermark(none)
		if err != nil || watermark != (githubprovider.ReviewWatermark{}) {
			t.Errorf("DecodeReviewWatermark(%q) = %+v, %v, want the zero watermark", none, watermark, err)
		}
	}
	if _, err := githubprovider.DecodeChecksState(json.RawMessage(`{"required":`)); err == nil {
		t.Error("DecodeChecksState() of a broken state error = nil")
	}
	if _, err := githubprovider.DecodeReviewWatermark(json.RawMessage(`{"review":`)); err == nil {
		t.Error("DecodeReviewWatermark() of a broken state error = nil")
	}
	_ = githubprovider.RequiredCheck{Context: "ci", Source: "classic", SourceType: "", AppID: 7, RulesetID: 0}
}
