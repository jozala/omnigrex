package configurabletarget_test

// Phase-two slice V11, runtime bindings (plan sections 3.12 and 3.15, LL1
// and LL7; decisions 0012 and 0082). The scenarios run on every readable
// target and observe the Runtime Profile contract that each Turn's Runtime
// Process was built from (scriptedagent.Turn.Runtime) and the Profile
// content hash that each Turn request records (scenario.Admission).
//
// Expected behaviour of the targets:
//
//   - When the coordinator creates a Participant, it reads
//     .omnigrex/environment.yaml at the Attempt's commit and passes it with
//     the Session request; the platform folds the image, the platform, and
//     the requirements into the Participant's immutable Runtime Profile, so
//     the Participant's Turns run on the repository image (LL1, decision
//     0012). A Participant keeps that binding while its Attempt runs, even
//     after the file changes on the default branch; a Participant created
//     later in the same Attempt reads the file at the Attempt's commit too.
//     An invalid environment runs no Turn on any image.
//   - A runtime-binding change, a change of the Agent Profile's model or of
//     the repository environment at the commit a new Attempt loads, runs the
//     Profile as a new Participant in that Attempt, whose first Turn
//     receives the Human Handoff record of the interrupted Attempt; any
//     other change of the Profile keeps the Participant and its Agent
//     Session (Q22, decision 0082).
//   - Every Turn request records the content hash of its Agent Profile, the
//     SHA-256 of the Profile file's bytes at the Attempt's commit (LL7).

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// environmentPath is the repository environment of decision 0012.
	environmentPath = ".omnigrex/environment.yaml"
	// repositoryImage and changedImage are repository images; the scripted
	// runtime's default image is neither.
	repositoryImage = "registry.example/widgets-environment@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	changedImage    = "registry.example/widgets-environment@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// v11Chain runs development, polish, and review in one Attempt: the
// developer Profile's development and polish publish and chain, and the
// reviewer Profile's review approves and completes the Attempt. development
// and polish may declare blocked, which hands the Attempt off.
const v11Chain = `version: 1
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
        actions:
          - omnigrex_event: proposal.published
      blocked:
        kind: blocked
  polish:
    profile: developer
    instructions: Polish the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.polished
      blocked:
        kind: blocked
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.polished
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// environment is a valid repository environment on image.
func environment(image string) string {
	return "version: 1\nimage: " + image + "\nplatform: linux/amd64\nrequirements: [tool-installation]\n"
}

// contentHash is the lowercase hex SHA-256 of content.
func contentHash(content string) string {
	digest := sha256.Sum256([]byte(content))
	return hex.EncodeToString(digest[:])
}

// chainFiles are the files of a v11Chain Run, with the repository
// environment on image unless image is "".
func chainFiles(image string) map[string]string {
	files := workflowFile(v11Chain)
	if image != "" {
		files[environmentPath] = environment(image)
	}
	return files
}

// scriptChain scripts development, polish, and the approval of one
// completed v11Chain Attempt; hooks run in development's Turn.
func scriptChain(run *scenario.Run, hooks ...scriptedagent.Intent) {
	scriptProposal(run, hooks...)
	scriptPublication(run, "Polished the greeting.")
	scriptApproval(run)
}

// wantRuntimeImages checks the image of the Runtime Profile that each
// scripted Turn ran on, in Turn order.
func wantRuntimeImages(t *testing.T, run *scenario.Run, want ...string) {
	t.Helper()
	turns := run.AgentTurns()
	var got []string
	for _, turn := range turns {
		if turn.Runtime == nil {
			got = append(got, "(no Runtime Process)")
			continue
		}
		got = append(got, turn.Runtime.Image)
	}
	if !slices.Equal(got, want) {
		t.Errorf("Runtime images of the Turns = %q, want %q", got, want)
	}
}

// repository-environment-applied-to-new-participant (LL1, decision 0012):
// every Participant the coordinator creates for the Attempt, the
// developer's and the reviewer's, runs its Turns on the repository
// environment: the declared image, platform, and requirements are the
// Runtime Profile contract its Runtime Processes are built from.
func TestRepositoryEnvironmentAppliedToNewParticipant(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, chainFiles(repositoryImage))
		scriptChain(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if item := mustRead(t, read); len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt", item.Attempts)
		}
		turns := run.AgentTurns()
		if len(turns) != 3 {
			t.Fatalf("scripted Turns = %d, want development, polish, and review", len(turns))
		}
		for _, turn := range turns {
			runtime := turn.Runtime
			if runtime == nil {
				t.Errorf("%s Turn ran without a Runtime Process", turn.Profile)
				continue
			}
			if runtime.Image != repositoryImage || runtime.Platform != (runtimeprofile.Platform{OS: "linux", Arch: "amd64"}) {
				t.Errorf("%s Turn ran on (%s, %+v), want the repository environment's (%s, linux/amd64)", turn.Profile, runtime.Image, runtime.Platform, repositoryImage)
			}
			if runtime.RepositoryEnvironment == nil || !slices.Equal(runtime.RepositoryEnvironment.Requirements, []string{"tool-installation"}) {
				t.Errorf("%s Turn ran with the repository environment %+v, want its requirements [tool-installation]", turn.Profile, runtime.RepositoryEnvironment)
			}
		}
	})
}

// retained-participant-keeps-environment-binding (decision 0012, LL1,
// plan section 3.12): the maintainer changes the repository environment on
// the default branch while development runs. The running Attempt never
// switches runtime: polish, which continues the developer Participant, runs
// on the image it was bound to, and so does review, whose Participant the
// coordinator creates after the change from the Attempt's commit.
func TestRetainedParticipantKeepsEnvironmentBinding(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, chainFiles(repositoryImage))
		scriptChain(run, meanwhile(run, func() {
			run.CommitDefaultBranch(maintainer, map[string]string{environmentPath: environment(changedImage)})
		}))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || len(item.Attempts[0].Activations) != 3 {
			t.Fatalf("Attempts = %+v, want one COMPLETED Attempt of development, polish, and review", item.Attempts)
		}
		if development, polish := item.Attempts[0].Activations[0], item.Attempts[0].Activations[1]; polish.Participant != development.Participant {
			t.Errorf("polish runs Participant %s, development %s; want the developer's one Participant", polish.Participant, development.Participant)
		}
		wantRuntimeImages(t, run, repositoryImage, repositoryImage, repositoryImage)
	})
}

// runtime-binding-change-new-participant (Q22, decision 0082, plan section
// 3.12): development declares blocked, so Attempt 1 is in Human Handoff;
// the maintainer changes the developer Profile on the default branch and
// resumes with omnigrex:run. A changed runtime binding, the Profile's model
// or the repository environment, runs development in Attempt 2 as a new
// developer Participant, whose first Turn receives Attempt 1's Human
// Handoff record, and which polish continues; a new environment's image is
// what Attempt 2's Turns run on. A change of the Profile's instructions
// alone is no runtime-binding change: Attempt 2 continues Attempt 1's
// Participant, whose Session needs no Handoff record. Neither is a change
// of environment.yaml to an equivalent file (fix round 1, correctness nit
// 5): omitted requirements and an empty list are equal, and the order of
// the keys, quoting, comments, and layout are irrelevant.
func TestRuntimeBindingChangeNewParticipant(t *testing.T) {
	t.Parallel()
	changedModel := strings.Replace(developerProfile, "model: scripted/agent\n", "model: scripted/other-agent\n", 1)
	changedInstructions := strings.Replace(developerProfile, "Act as the Developer of the scenario repository.\n", "Act as the careful Developer of the scenario repository.\n", 1)
	for name, tc := range map[string]struct {
		// initial is the environment.yaml of Attempt 1, if not the
		// repository image's with requirements [tool-installation].
		initial string
		change  map[string]string
		// newParticipant is whether Attempt 2 runs a new developer
		// Participant, and images the Runtime images of the Turns.
		newParticipant bool
		images         []string
	}{
		"model": {
			change:         map[string]string{".omnigrex/team/developer.md": changedModel},
			newParticipant: true,
			images:         []string{repositoryImage, repositoryImage, repositoryImage, repositoryImage},
		},
		"environment": {
			change:         map[string]string{environmentPath: environment(changedImage)},
			newParticipant: true,
			images:         []string{repositoryImage, changedImage, changedImage, changedImage},
		},
		"instructions only": {
			change: map[string]string{".omnigrex/team/developer.md": changedInstructions},
			images: []string{repositoryImage, repositoryImage, repositoryImage, repositoryImage},
		},
		"requirements omitted for an empty list": {
			initial: "version: 1\nimage: " + repositoryImage + "\nplatform: linux/amd64\nrequirements: []\n",
			change:  map[string]string{environmentPath: "version: 1\nimage: " + repositoryImage + "\nplatform: linux/amd64\n"},
			images:  []string{repositoryImage, repositoryImage, repositoryImage, repositoryImage},
		},
		"environment reformatted": {
			change: map[string]string{environmentPath: "# The image the widgets agents run on.\nplatform: \"linux/amd64\"\nrequirements:\n  - tool-installation\nimage: '" + repositoryImage + "'\nversion: 1\n"},
			images: []string{repositoryImage, repositoryImage, repositoryImage, repositoryImage},
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				files := chainFiles(repositoryImage)
				if tc.initial != "" {
					files[environmentPath] = tc.initial
				}
				run, maintainer, issue, read := readableRun(t, target, files)
				run.Script(baseline.Developer,
					scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting requested in the Issue."),
					scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantHandoff(t, mustRead(t, read), handoffBlocked)

				run.CommitDefaultBranch(maintainer, tc.change)
				scriptPublication(run, "Wrote the greeting in English.")
				scriptPublication(run, "Polished the greeting.")
				scriptApproval(run)
				run.AddLabel(maintainer, issue, legacyStartLabel)
				run.Step()
				settle(run)

				item := mustRead(t, read)
				if len(item.Attempts) != 2 || item.Attempts[1].State != repository.AttemptCompleted || len(item.Attempts[1].Activations) != 3 {
					t.Fatalf("Attempts = %+v, want Attempt 2 of development, polish, and review COMPLETED", item.Attempts)
				}
				interrupted := item.Attempts[0].Activations[0]
				resumed, polish := item.Attempts[1].Activations[0], item.Attempts[1].Activations[1]
				if resumed.Stage != "development" || polish.Participant != resumed.Participant {
					t.Errorf("Attempt 2 activations %+v and %+v, want development resumed and polish in its Participant", resumed, polish)
				}
				developers := 0
				for _, participant := range item.Participants {
					if participant.Profile == baseline.Developer {
						developers++
					}
				}
				admissions := run.Effects().Admissions
				if len(admissions) != 4 {
					t.Fatalf("admissions = %+v, want development, then development, polish, and review in Attempt 2", admissions)
				}
				handoff := slices.Contains(admissions[1].Inputs, scenario.HandoffInput(1))
				if tc.newParticipant {
					if resumed.Participant == interrupted.Participant || developers != 2 {
						t.Errorf("Attempt 2 runs Participant %s, Attempt 1 %s, with Participants %+v; want a new developer Participant", resumed.Participant, interrupted.Participant, item.Participants)
					}
					if !handoff {
						t.Errorf("Attempt 2's first developer Turn inputs = %+v, want Attempt 1's Human Handoff record", admissions[1].Inputs)
					}
				} else {
					if resumed.Participant != interrupted.Participant || developers != 1 {
						t.Errorf("Attempt 2 runs Participant %s, Attempt 1 %s, with Participants %+v; want Attempt 1's one developer Participant", resumed.Participant, interrupted.Participant, item.Participants)
					}
					if handoff {
						t.Errorf("Attempt 2's first developer Turn inputs = %+v, want no Human Handoff record for a continued Session", admissions[1].Inputs)
					}
				}
				wantRuntimeImages(t, run, tc.images...)
			})
		})
	}
}

// An invalid repository environment (decision 0012, as on main: the
// environment loads with the Agent Profiles, and an invalid one fails the
// load): binding the Issue runs no Turn on any image, and the failure is
// visible: the binding is rejected and reported, or the Attempt is in Human
// Handoff.
func TestAnInvalidRepositoryEnvironmentRunsNoTurn(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		files := workflowFile(walkingSkeleton)
		files[environmentPath] = "version: 1\nimage: widgets:latest\nplatform: linux/amd64\n"
		run, maintainer, issue, read := readableRun(t, target, files)
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if turns := run.AgentTurns(); len(turns) != 0 {
			t.Errorf("scripted Turns = %d, want none on an invalid repository environment", len(turns))
		}
		item, err := read(t.Context())
		rejected := err != nil && len(developerComments(t, run, "")) > 0
		handedOff := err == nil && len(item.Attempts) == 1 && item.Attempts[0].State == repository.AttemptHumanHandoff
		if !rejected && !handedOff {
			t.Errorf("Work Item = %+v (read error %v) with Developer App comments %q, want the binding rejected and reported, or the Attempt in Human Handoff", item, err, developerComments(t, run, ""))
		}
	})
}

// turn-records-profile-hash (LL7): every Turn request records the SHA-256
// of its Agent Profile file at the Attempt's commit. The maintainer changes
// the developer Profile's instructions while development runs; polish, in
// the same Attempt, still records the hash of the Attempt's commit, and
// declares blocked. Attempt 2, which omnigrex:run starts from the changed
// default branch, records the new hash for polish and the reviewer
// Profile's for review.
func TestTurnRecordsProfileHash(t *testing.T) {
	t.Parallel()
	changed := strings.Replace(developerProfile, "Act as the Developer of the scenario repository.\n", "Act as the careful Developer of the scenario repository.\n", 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, chainFiles(""))
		scriptProposal(run, meanwhile(run, func() {
			run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/team/developer.md": changed})
		}))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, blockedReason))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		wantHandoff(t, mustRead(t, read), handoffBlocked)

		scriptPublication(run, "Polished the greeting.")
		scriptApproval(run)
		run.AddLabel(maintainer, issue, legacyStartLabel)
		run.Step()
		settle(run)

		type provenance struct{ Stage, ProfileSHA256 string }
		var got []provenance
		for _, admission := range run.Effects().Admissions {
			got = append(got, provenance{admission.Stage, admission.ProfileSHA256})
		}
		want := []provenance{
			{"development", contentHash(developerProfile)},
			{"polish", contentHash(developerProfile)},
			{"polish", contentHash(changed)},
			{"review", contentHash(reviewerProfile)},
		}
		if !slices.Equal(got, want) {
			t.Errorf("Turn Profile provenance = %+v, want %+v", got, want)
		}
	})
}
