package definition_test

// Phase-two plan sections 3.1, 3.3, 3.5-3.7, 6.5, and 6.6, slice V1 (memory
// part): repository-owned Workflow Definitions (Q3, Q7), their per-Attempt
// snapshot (Q8), agent Stages bound to a named Agent Profile (Q19), Stage
// inputs (Q17), and the change_proposal_published outcome kind with its Role
// authority and evidence contract (Q5, Q18, Q28). The tests are written from
// the plan before the package exists.
//
// Assumed API of package internal/coordinator/definition:
//
//	const Directory = ".omnigrex/workflows" // one <name>.yaml per Workflow (Q3)
//	const MaxFileSize                        // byte limit of one Definition file (Q7)
//	var ErrInvalidDefinition, ErrInvalidCommitSHA, ErrMissingSource error
//	var ErrUnknownOutcome, ErrOutcomeNotAuthorized, ErrOutcomeEvidence error
//
//	// Parse strictly decodes and validates the Definition file at path, a
//	// direct child of Directory named <name>.yaml; the file name is the
//	// Workflow name. Every failure wraps ErrInvalidDefinition.
//	func Parse(path string, content []byte) (Definition, error)
//	func (Definition) Name() string
//	func (Definition) Stage(name string) (Stage, bool)
//	// Snapshot is the Definition as canonical JSON with its content hash,
//	// the lowercase hex SHA-256 of Canonical, and the commit it was loaded
//	// from, which is not part of the hashed content (Q8).
//	func (Definition) Snapshot(sourceCommit string) (Snapshot, error)
//	type Snapshot struct { SourceCommit string; Canonical []byte; Hash string }
//	// Restore returns the Definition of stored snapshot content: it
//	// verifies that hash is the content's and decodes it structurally, so
//	// an in-flight Attempt keeps running when semantic rules tighten later
//	// (review fix C10); semantic validation stays at load time.
//	func Restore(hash string, canonical []byte) (Definition, error)
//
//	func (Stage) Name() string
//	func (Stage) Profile() string
//	// Declare resolves the outcome a Turn of Role actor declares through
//	// complete_stage: the named outcome must exist, the actor's Role must be
//	// allowed to declare the outcome's kind (checked before any evidence is
//	// read), and the kind's evidence contract must hold.
//	func (Stage) Declare(ctx context.Context, actor role.ID, outcome string, evidence Evidence) (Declaration, error)
//	// Head is the verified Change Proposal head of the evidence, for a
//	// kind whose contract names one (review fix C3).
//	type Declaration struct { Outcome, Kind, Head string; EndsAttempt bool }
//	type Evidence interface {
//		ChangeProposal(context.Context) (ChangeProposalEvidence, error)
//	}
//	// ChangeProposalEvidence is what the coordinator observed for one
//	// declaration: whether the Work Item has an associated Change Proposal
//	// (Q20), whether it is open, its current head, and the head Omnigrex
//	// published to it for the declaring Turn ("" when it published none).
//	type ChangeProposalEvidence struct {
//		Associated, Open    bool
//		Head, PublishedHead string
//	}
//
//	// Content is one repository's content as its provider serves it
//	// (F2e-3a, approved F2e-3 split decision 4): the provider holds the
//	// credential and the repository; a missing directory is an empty
//	// listing. It is agentprofile.Content.
//	type Content interface {
//		DefaultBranchCommit(ctx context.Context) (string, error)
//		ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error)
//		FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error)
//	}
//	func NewLoader(policies role.PolicyCatalog, provider Provider) *Loader // F2e, provider_evidence_test.go
//	// Load resolves the default branch once and reads every Definition and
//	// every Agent Profile at that exact commit; any invalid file fails the
//	// whole load (Q7), and an agent Stage must name an Agent Profile of the
//	// same commit (Q19) whose Role may declare every outcome kind of the
//	// Stage (review fix C4).
//	func (*Loader) Load(ctx context.Context, content Content) (Set, error) // ErrMissingSource without content
//	func (Set) CommitSHA() string
//	func (Set) Names() []string // sorted
//	func (Set) Definition(name string) (Definition, bool)
//
//	// Registered lists the sorted kind names of each registry (section 6.5).
//	type Registries struct { StageKinds, Triggers, OutcomeKinds []string }
//	// V1 registers no action kind and keeps no action registry; the slice
//	// that implements the first action adds it (review fix C8).
//	func Registered() Registries
//	// Schema generates the JSON Schema of version 1 from the registries.
//	func Schema() ([]byte, error)
//
// The YAML vocabulary of version 1 follows the illustrative Definition of
// plan section 4: version, stages, and per Stage profile, instructions,
// inputs, triggers (one-key objects, such as omnigrex_event), and outcomes
// (kind and ends_attempt). V1 implements the agent Stage kind, the
// omnigrex_event trigger subscribed to the built-in workflow.started event,
// the change_proposal_published outcome kind, Stage instructions, and the
// input source issue; it implements no action. The change_proposal input
// source arrives with the first trigger that provides it (review fix C8).
// Anything else is rejected, never ignored.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

const (
	definitionX = ".omnigrex/workflows/x.yaml"
	definitionY = ".omnigrex/workflows/y.yaml"
)

// walkingSkeleton is the V1 Definition: one development Stage bound to the
// developer Agent Profile, started by workflow.started, whose published
// outcome ends the Attempt.
const walkingSkeleton = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

func mustParse(t *testing.T, path, content string) definition.Definition {
	t.Helper()
	parsed, err := definition.Parse(path, []byte(content))
	if err != nil {
		t.Fatalf("Parse(%s) error = %v\n%s", path, err, content)
	}
	return parsed
}

func wantInvalid(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, definition.ErrInvalidDefinition) {
		t.Errorf("%s: error = %v, want ErrInvalidDefinition", what, err)
	}
}

func TestParseReadsTheWalkingSkeleton(t *testing.T) {
	parsed := mustParse(t, definitionX, walkingSkeleton)
	if parsed.Name() != "x" {
		t.Errorf("Name() = %q, want the file name x", parsed.Name())
	}
	stage, found := parsed.Stage("development")
	if !found {
		t.Fatal("Stage(development) not found")
	}
	if stage.Name() != "development" || stage.Profile() != "developer" {
		t.Errorf("Stage = (%q, profile %q), want (development, profile developer)", stage.Name(), stage.Profile())
	}
	if _, found := parsed.Stage("review"); found {
		t.Error("Stage(review) found in a Definition without it")
	}
}

func TestParseTakesTheWorkflowNameFromTheFileName(t *testing.T) {
	long := strings.Repeat("a", 32) // omnigrex:workflow:<name> must fit GitHub's 50-character label limit
	for _, path := range []string{definitionX, ".omnigrex/workflows/legacy-equivalent.yaml", ".omnigrex/workflows/" + long + ".yaml"} {
		if parsed := mustParse(t, path, walkingSkeleton); parsed.Name() != strings.TrimSuffix(strings.TrimPrefix(path, definition.Directory+"/"), ".yaml") {
			t.Errorf("Parse(%s).Name() = %q", path, parsed.Name())
		}
	}
	for _, path := range []string{
		".omnigrex/workflows/X.yaml",
		".omnigrex/workflows/a b.yaml",
		".omnigrex/workflows/x.yml",
		".omnigrex/workflows/nested/x.yaml",
		".omnigrex/team/x.yaml",
		".omnigrex/workflows/.yaml",
		".omnigrex/workflows/" + long + "a.yaml",
	} {
		_, err := definition.Parse(path, []byte(walkingSkeleton))
		wantInvalid(t, "Parse("+path+")", err)
	}
}

// Strict decoding (Q7): unknown keys are rejected at every level, as the
// Agent Profile loader rejects them.
func TestParseRejectsUnknownKeys(t *testing.T) {
	for name, content := range map[string]string{
		"top level": walkingSkeleton + "name: x\n",
		"stage":     strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    profle: developer\n", 1),
		"trigger":   strings.Replace(walkingSkeleton, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        when: always\n", 1),
		"outcome":   strings.Replace(walkingSkeleton, "        ends_attempt: true\n", "        ends_attempt: true\n        label: done\n", 1),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

func TestParseRejectsMalformedDocuments(t *testing.T) {
	for name, content := range map[string]string{
		"empty":                  "",
		"no version":             strings.Replace(walkingSkeleton, "version: 1\n", "", 1),
		"version 2":              strings.Replace(walkingSkeleton, "version: 1\n", "version: 2\n", 1),
		"string version":         strings.Replace(walkingSkeleton, "version: 1\n", "version: \"1\"\n", 1),
		"no stages":              "version: 1\n",
		"empty stages":           "version: 1\nstages: {}\n",
		"two documents":          walkingSkeleton + "---\n" + walkingSkeleton,
		"alias":                  strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: &who developer\n    instructions: *who\n", 1),
		"invalid stage name":     strings.Replace(walkingSkeleton, "  development:\n", "  Development Stage:\n", 1),
		"no profile":             strings.Replace(walkingSkeleton, "    profile: developer\n", "", 1),
		"empty profile":          strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: \"\"\n", 1),
		"no triggers":            strings.Replace(walkingSkeleton, "    triggers:\n      - omnigrex_event: workflow.started\n", "", 1),
		"empty triggers":         strings.Replace(walkingSkeleton, "    triggers:\n      - omnigrex_event: workflow.started\n", "    triggers: []\n", 1),
		"trigger with two kinds": strings.Replace(walkingSkeleton, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        github_label: go\n", 1),
		"no outcomes":            strings.Replace(walkingSkeleton, "    outcomes:\n      published:\n        kind: change_proposal_published\n        ends_attempt: true\n", "", 1),
		"outcome without kind":   strings.Replace(walkingSkeleton, "        kind: change_proposal_published\n", "", 1),
		"invalid outcome name":   strings.Replace(walkingSkeleton, "      published:\n", "      Published Now:\n", 1),
		"non-boolean ends":       strings.Replace(walkingSkeleton, "ends_attempt: true", "ends_attempt: sometimes", 1),
		"unknown input":          strings.Replace(walkingSkeleton, "inputs: [work_item]", "inputs: [work_item, pull_request_diff]", 1),
		"duplicate input":        strings.Replace(walkingSkeleton, "inputs: [work_item]", "inputs: [work_item, work_item]", 1),
		"non-string text":        strings.Replace(walkingSkeleton, "instructions: Implement the Issue and open one Change Proposal.", "instructions: [Implement]", 1),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

func TestParseRejectsOversizeFiles(t *testing.T) {
	padding := "# " + strings.Repeat("x", definition.MaxFileSize) + "\n"
	_, err := definition.Parse(definitionX, []byte(walkingSkeleton+padding))
	wantInvalid(t, "oversize Definition", err)
	if fits := walkingSkeleton + "#" + strings.Repeat("x", definition.MaxFileSize-len(walkingSkeleton)-2) + "\n"; len(fits) != definition.MaxFileSize {
		t.Fatalf("test padding is %d bytes, want exactly MaxFileSize", len(fits))
	} else {
		mustParse(t, definitionX, fits)
	}
}

// The strict validator rejects every construct that no merged slice
// implements yet (plan section 3.1), so a partial feature is never silently
// ignored. Each document here is a well-formed use of a construct from the
// plan that V1, V2, and V3 do not implement; V2 implemented the constructs
// of v2_test.go (outcome actions, on_start, the Stage status, review_approved,
// and the change_proposal and event inputs), and V3 those of v3_test.go
// (max_activations_per_attempt, on_limit_exhausted, the Workflow's
// on_handoff, and review_changes_requested), V6 the needs_human_input
// outcome kind of v6_test.go, V5 the human triggers with their actor
// policy and reactivates flag of v5_test.go, and V7 the blocked and done
// outcome kinds, ignore_failure, and the Workflow's on_cancel of v7_test.go,
// so they left this list. A Stage on_cancel stays invalid (v7_test.go).
func TestParseRejectsConstructsNoMergedSliceImplements(t *testing.T) {
	stage := func(old, replacement string) string { return strings.Replace(walkingSkeleton, old, replacement, 1) }
	for name, content := range map[string]string{
		"github_checks Stage kind":             stage("    profile: developer\n", "    kind: github_checks\n    checks: required\n    deadline: 60m\n"),
		"event that nothing emits":             stage("omnigrex_event: workflow.started", "omnigrex_event: proposal.published"),
		"input that no trigger provides (Q17)": stage("inputs: [work_item]", "inputs: [work_item, change_proposal]"),
		"change_proposal input (C8)":           stage("inputs: [work_item]", "inputs: [change_proposal]"),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

func TestParseAcceptsOptionalStageFields(t *testing.T) {
	for name, content := range map[string]string{
		"no instructions":  strings.Replace(walkingSkeleton, "    instructions: Implement the Issue and open one Change Proposal.\n", "", 1),
		"no inputs":        strings.Replace(walkingSkeleton, "    inputs: [work_item]\n", "", 1),
		"no ends_attempt":  strings.Replace(walkingSkeleton, "        ends_attempt: true\n", "", 1),
		"ends_attempt off": strings.Replace(walkingSkeleton, "ends_attempt: true", "ends_attempt: false", 1),
	} {
		if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
			t.Errorf("%s: Parse() error = %v", name, err)
		}
	}
}

// V3 to V7 register only what V1 to V7 implement (plan section 6.5): the
// first actions, the review kinds review_approved and
// review_changes_requested, the Stage kind github_checks, V6's
// needs_human_input outcome kind (v6_test.go), V5's human triggers
// (v5_test.go), V7's blocked and done outcome kinds (v7_test.go), M6's
// plan_published outcome kind (M6 plan section 3.2),
// work_item_description_update action (M6 plan section 3.4),
// work_item_create action (M6-Q10), and M7's Stage kind github_merge
// (M7-Q25), and the repository_publish Stage kind (M7-Q43, Q54).
func TestRegistriesHoldOnlyWhatV4ToV7Implement(t *testing.T) {
	got := definition.Registered()
	want := definition.Registries{
		StageKinds:   []string{"agent", "github_checks", "github_merge", "repository_publish"},
		Triggers:     []string{"github_label", "github_push", "omnigrex_action", "omnigrex_event", "review"},
		OutcomeKinds: []string{"blocked", "change_proposal_published", "done", "needs_human_input", "plan_published", "review_approved", "review_changes_requested"},
		Actions:      []string{"github_comment", "github_label_add", "github_label_remove", "omnigrex_event", "work_item_create", "work_item_description_update"},
	}
	if !equalNames(got.StageKinds, want.StageKinds) || !equalNames(got.Triggers, want.Triggers) ||
		!equalNames(got.OutcomeKinds, want.OutcomeKinds) || !equalNames(got.Actions, want.Actions) {
		t.Fatalf("Registered() = %+v, want %+v", got, want)
	}
}

func equalNames(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

// The published outcome of the walking skeleton under each kind of
// evidence. Heads are commit SHAs.
const (
	publishedHead = "1111111111111111111111111111111111111111"
	otherHead     = "2222222222222222222222222222222222222222"
)

type evidence struct {
	proposal      definition.ChangeProposalEvidence
	review        definition.ReviewEvidence
	clarification definition.ClarificationEvidence
	err           error
	reads         int
	// clarificationReads counts the reads of clarification evidence (V6).
	clarificationReads int
}

func (source *evidence) ChangeProposal(context.Context) (definition.ChangeProposalEvidence, error) {
	source.reads++
	return source.proposal, source.err
}

// Review is the review evidence of a review declaration (V2).
func (source *evidence) Review(context.Context) (definition.ReviewEvidence, error) {
	source.reads++
	return source.review, source.err
}

// Clarification is the clarification evidence of a needs_human_input
// declaration (V6).
func (source *evidence) Clarification(context.Context) (definition.ClarificationEvidence, error) {
	source.reads++
	source.clarificationReads++
	return source.clarification, source.err
}

func developmentStage(t *testing.T) definition.Stage {
	t.Helper()
	stage, found := mustParse(t, definitionX, walkingSkeleton).Stage("development")
	if !found {
		t.Fatal("Stage(development) not found")
	}
	return stage
}

func TestDeclarePublishedWithEvidenceEndsTheAttempt(t *testing.T) {
	source := &evidence{proposal: definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}}
	declaration, err := developmentStage(t).Declare(t.Context(), role.Developer, "published", source)
	if err != nil {
		t.Fatalf("Declare() error = %v", err)
	}
	if want := (definition.Declaration{Outcome: "published", Kind: "change_proposal_published", Head: publishedHead, EndsAttempt: true}); declaration != want {
		t.Errorf("Declare() = %+v, want %+v", declaration, want)
	}
	if source.reads == 0 {
		t.Error("Declare() accepted change_proposal_published without reading its evidence")
	}
}

// A head that Omnigrex published for an earlier Turn holds until an outcome
// reported it; the Turn's own publication holds either way (decision 0080, amended
// 2026-12-27).
func TestDeclarePublishedAtAnEarlierOrTheOwnHead(t *testing.T) {
	t.Parallel()
	for name, proposal := range map[string]definition.ChangeProposalEvidence{
		"published earlier":                      {Associated: true, Open: true, Head: publishedHead, PublishedEarlier: true},
		"published earlier, own head was behind": {Associated: true, Open: true, Head: publishedHead, PublishedHead: otherHead, PublishedEarlier: true},
		"own publication":                        {Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead, PublishedEarlier: true, Reported: true},
	} {
		declaration, err := developmentStage(t).Declare(t.Context(), role.Developer, "published", &evidence{proposal: proposal})
		if err != nil || declaration.Head != publishedHead {
			t.Errorf("%s: Declare() = %+v, %v, want the head %s", name, declaration, err, publishedHead)
		}
	}
}

// complete_stage is refused for an outcome kind the Turn's Role may not
// declare (Q18), before any evidence is read.
func TestDeclareRefusesAnOutcomeKindTheRoleMayNotDeclare(t *testing.T) {
	for _, actor := range []role.ID{role.Reviewer, role.Planner, role.ID("")} {
		source := &evidence{proposal: definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}}
		_, err := developmentStage(t).Declare(t.Context(), actor, "published", source)
		if !errors.Is(err, definition.ErrOutcomeNotAuthorized) {
			t.Errorf("Declare(%q) error = %v, want ErrOutcomeNotAuthorized", actor, err)
		}
		if source.reads != 0 {
			t.Errorf("Declare(%q) read evidence before checking Role authority", actor)
		}
	}
}

func TestDeclareRefusesAnOutcomeTheStageDoesNotDefine(t *testing.T) {
	for _, outcome := range []string{"approved", "change_proposal_published", "", "Published"} {
		source := &evidence{proposal: definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}}
		_, err := developmentStage(t).Declare(t.Context(), role.Developer, outcome, source)
		if !errors.Is(err, definition.ErrUnknownOutcome) {
			t.Errorf("Declare(%q) error = %v, want ErrUnknownOutcome", outcome, err)
		}
		if source.reads != 0 {
			t.Errorf("Declare(%q) read evidence for an unknown outcome", outcome)
		}
	}
}

// change_proposal_published needs the associated Change Proposal at the
// published head (Q5): without it, complete_stage is refused.
func TestDeclareRefusesChangeProposalPublishedWithoutEvidence(t *testing.T) {
	for name, proposal := range map[string]definition.ChangeProposalEvidence{
		"no associated Change Proposal": {},
		"closed Change Proposal":        {Associated: true, Head: publishedHead, PublishedHead: publishedHead},
		"nothing published":             {Associated: true, Open: true, Head: publishedHead},
		"head moved after publishing":   {Associated: true, Open: true, Head: otherHead, PublishedHead: publishedHead},
		"unobserved head":               {Associated: true, Open: true, PublishedHead: publishedHead},
		"unobserved unpublished head":   {Associated: true, Open: true},
		"head reported before":          {Associated: true, Open: true, Head: publishedHead, PublishedEarlier: true, Reported: true},
		"closed with an earlier head":   {Associated: true, Head: publishedHead, PublishedEarlier: true},
	} {
		_, err := developmentStage(t).Declare(t.Context(), role.Developer, "published", &evidence{proposal: proposal})
		if !errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("%s: Declare() error = %v, want ErrOutcomeEvidence", name, err)
		}
	}
}

func TestDeclarePropagatesEvidenceReadFailures(t *testing.T) {
	unavailable := errors.New("GitHub is unavailable")
	_, err := developmentStage(t).Declare(t.Context(), role.Developer, "published", &evidence{err: unavailable})
	if !errors.Is(err, unavailable) {
		t.Fatalf("Declare() error = %v, want the evidence read failure", err)
	}
	if errors.Is(err, definition.ErrOutcomeEvidence) {
		t.Fatalf("Declare() error = %v reports an unavailable evidence source as missing evidence", err)
	}
}
