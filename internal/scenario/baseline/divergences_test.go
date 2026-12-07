package baseline_test

// The divergence map as code (F0b review). baseline.Divergences() mirrors
// testdata/baseline/DIVERGENCES.md of package scenario entry for entry, and
// the normalizers of its mechanical waivers rewrite raw transcripts, so F2
// applies the reviewed waivers to the goldens and to replayed transcripts
// alike instead of comparing by hand. A normalizer keeps the transcript
// shape: it drops or rewrites lines and numbers the remaining mutations
// consecutively from 1.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
)

var (
	divergenceMap     = filepath.Join("..", "testdata", "baseline", "DIVERGENCES.md")
	goldenDirectory   = filepath.Join("..", "testdata", "baseline")
	entryHeading      = regexp.MustCompile(`(?m)^## (\d+)\. (.+)$`)
	numberedMutation  = regexp.MustCompile(`^  (\d+)\. `)
	waiversNormalized = []string{
		"Wait labels and edited progress comments",
		"Repository label provisioning",
		"Repeated PR-ready label reapplication",
	}
)

func TestDivergencesMirrorTheDivergenceMap(t *testing.T) {
	content, err := os.ReadFile(divergenceMap)
	if err != nil {
		t.Fatal(err)
	}
	var entries []string
	for index, match := range entryHeading.FindAllStringSubmatch(string(content), -1) {
		if want := fmt.Sprint(index + 1); match[1] != want {
			t.Errorf("DIVERGENCES.md entry %q is numbered %s, want %s", match[2], match[1], want)
		}
		entries = append(entries, match[2])
	}
	var ids []string
	for _, divergence := range baseline.Divergences() {
		ids = append(ids, divergence.ID)
		if strings.TrimSpace(divergence.Description) == "" {
			t.Errorf("Divergence %q has no description", divergence.ID)
		}
	}
	for _, id := range ids {
		if !slices.Contains(entries, id) {
			t.Errorf("Divergence %q has no DIVERGENCES.md entry", id)
		}
	}
	for _, entry := range entries {
		if !slices.Contains(ids, entry) {
			t.Errorf("DIVERGENCES.md entry %q has no Divergence", entry)
		}
	}
	if !slices.Equal(ids, entries) {
		t.Errorf("Divergences IDs = %q, want the DIVERGENCES.md entries in order %q", ids, entries)
	}
	if len(slices.Compact(slices.Sorted(slices.Values(ids)))) != len(ids) {
		t.Errorf("Divergences IDs %q are not unique", ids)
	}
}

func TestMechanicalWaiversHaveNormalizers(t *testing.T) {
	for _, id := range waiversNormalized {
		if divergence(t, id).Normalize == nil {
			t.Errorf("Divergence %q has no normalizer", id)
		}
	}
}

func TestRepositoryLabelProvisioningNormalizerDropsLabelCreation(t *testing.T) {
	normalize := normalizer(t, "Repository label provisioning")
	got := normalize(transcriptOf(
		`alice POST /repos/acme/widgets/issues`,
		`omnigrex-developer[bot] POST /repos/acme/widgets/labels labels="omnigrex:developing"`,
		`omnigrex-developer[bot] POST /repos/acme/widgets/labels labels="omnigrex:reviewing"`,
		`omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"`,
	))
	want := transcriptOf(
		`alice POST /repos/acme/widgets/issues`,
		`omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"`,
	)
	if !bytes.Equal(got, want) {
		t.Fatalf("normalized transcript:\n%s\nwant:\n%s", got, want)
	}
}

func TestWaitPresentationNormalizerDropsCommentEdits(t *testing.T) {
	normalize := normalizer(t, "Wait labels and edited progress comments")
	got := normalize(transcriptOf(
		`alice POST /repos/acme/widgets/issues`,
		`omnigrex-developer[bot] PATCH /repos/acme/widgets/issues/comments class="omnigrex" number="1"`,
		`omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"`,
		`omnigrex-developer[bot] PATCH /repos/acme/widgets/issues/comments class="omnigrex" number="2"`,
	))
	want := transcriptOf(
		`alice POST /repos/acme/widgets/issues`,
		`omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"`,
	)
	if !bytes.Equal(got, want) {
		t.Fatalf("normalized transcript:\n%s\nwant:\n%s", got, want)
	}
}

func TestPRReadyReapplicationNormalizerKeepsNetLabelChanges(t *testing.T) {
	normalize := normalizer(t, "Repeated PR-ready label reapplication")
	// One reconcile run of the Developer App: the Issue ends with pr-ready
	// added and reviewing removed, and the Pull Request's pr-ready is removed
	// and re-added, which changes nothing.
	got := normalize(transcriptOf(
		`alice POST /repos/acme/widgets/issues`,
		`omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"`,
		`omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"`,
		`omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"`,
		`omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:pr-ready labels="omnigrex:pr-ready"`,
		`omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/2/labels/omnigrex:pr-ready labels="omnigrex:pr-ready"`,
		`omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"`,
		`omnigrex-developer[bot] POST /repos/acme/widgets/issues/2/labels labels="omnigrex:pr-ready"`,
		`alice PATCH /repos/acme/widgets/issues/1 state="closed"`,
	))
	want := transcriptOf(
		`alice POST /repos/acme/widgets/issues`,
		`omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"`,
		`omnigrex-developer[bot] DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"`,
		`omnigrex-developer[bot] POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"`,
		`alice PATCH /repos/acme/widgets/issues/1 state="closed"`,
	)
	if !bytes.Equal(got, want) {
		t.Fatalf("normalized transcript:\n%s\nwant:\n%s", got, want)
	}
}

func TestNormalizersAreDeterministicAndIdempotentOnEveryGolden(t *testing.T) {
	goldens := goldenTranscripts(t)
	normalizers := map[string]func([]byte) []byte{"Normalize": baseline.Normalize}
	for _, divergence := range baseline.Divergences() {
		if divergence.Normalize != nil {
			normalizers[divergence.ID] = divergence.Normalize
		}
	}
	for name, golden := range goldens {
		for id, normalize := range normalizers {
			raw := bytes.Clone(golden)
			once := normalize(raw)
			if !bytes.Equal(raw, golden) {
				t.Errorf("%s changed its input %s.golden", id, name)
			}
			if again := normalize(bytes.Clone(golden)); !bytes.Equal(once, again) {
				t.Errorf("%s is not deterministic on %s.golden:\n%s\nthen:\n%s", id, name, once, again)
			}
			if twice := normalize(bytes.Clone(once)); !bytes.Equal(twice, once) {
				t.Errorf("%s is not idempotent on %s.golden:\nonce:\n%s\ntwice:\n%s", id, name, once, twice)
			}
			wantTranscriptShape(t, fmt.Sprintf("%s of %s.golden", id, name), once)
		}
	}
}

func divergence(t *testing.T, id string) baseline.Divergence {
	t.Helper()
	for _, divergence := range baseline.Divergences() {
		if divergence.ID == id {
			return divergence
		}
	}
	t.Fatalf("no Divergence %q", id)
	return baseline.Divergence{}
}

func normalizer(t *testing.T, id string) func([]byte) []byte {
	t.Helper()
	normalize := divergence(t, id).Normalize
	if normalize == nil {
		t.Fatalf("Divergence %q has no normalizer", id)
	}
	return normalize
}

// transcriptOf renders a transcript with mutations and no other effects.
func transcriptOf(mutations ...string) []byte {
	var out strings.Builder
	out.WriteString("mutations:\n")
	if len(mutations) == 0 {
		out.WriteString("  (none)\n")
	}
	for index, mutation := range mutations {
		fmt.Fprintf(&out, "  %d. %s\n", index+1, mutation)
	}
	out.WriteString("admissions:\n  (none)\nissues:\n  (none)\npull requests:\n  (none)\ncheck runs:\n  (none)\n")
	return []byte(out.String())
}

// goldenTranscripts returns every baseline golden by scenario name, failing
// unless each baseline scenario has one.
func goldenTranscripts(t *testing.T) map[string][]byte {
	t.Helper()
	goldens := map[string][]byte{}
	for _, name := range baseline.Names {
		content, err := os.ReadFile(filepath.Join(goldenDirectory, name+".golden"))
		if err != nil {
			t.Fatalf("golden of baseline scenario %s: %v", name, err)
		}
		goldens[name] = content
	}
	return goldens
}

// wantTranscriptShape checks that transcript keeps the five sections in
// order and numbers its mutations consecutively from 1.
func wantTranscriptShape(t *testing.T, what string, transcript []byte) {
	t.Helper()
	lines := strings.Split(string(transcript), "\n")
	var sections []string
	next := 1
	inMutations := false
	for _, line := range lines {
		if !strings.HasPrefix(line, " ") && strings.HasSuffix(line, ":") {
			sections = append(sections, line)
			inMutations = line == "mutations:"
			continue
		}
		if !inMutations || line == "  (none)" {
			continue
		}
		match := numberedMutation.FindStringSubmatch(line)
		if match == nil || match[1] != fmt.Sprint(next) {
			t.Errorf("%s: mutation line %q, want number %d", what, line, next)
			return
		}
		next++
	}
	if want := []string{"mutations:", "admissions:", "issues:", "pull requests:", "check runs:"}; !slices.Equal(sections, want) {
		t.Errorf("%s: sections %q, want %q", what, sections, want)
	}
}

func TestDivergencesCannotBeChangedByCallers(t *testing.T) {
	divergences := baseline.Divergences()
	divergences[0].ID = "changed"
	divergences[0].Normalize = func([]byte) []byte { return nil }
	if again := baseline.Divergences(); again[0].ID == "changed" || again[0].Normalize != nil {
		t.Fatal("changing the returned Divergences changed the divergence map")
	}
}

// Each normalizer drops only the lines of its own class from every golden
// and keeps every other mutation, in order.
func TestNormalizersDropOnlyTheirOwnClassFromEveryGolden(t *testing.T) {
	commentEdit := regexp.MustCompile(`^\S+ PATCH /repos/acme/widgets/issues/comments( |$)`)
	labelCreation := regexp.MustCompile(`^\S+ POST /repos/acme/widgets/labels( |$)`)
	droppable := map[string]func(string) bool{
		"Wait labels and edited progress comments": commentEdit.MatchString,
		"Repository label provisioning":            labelCreation.MatchString,
		"Repeated PR-ready label reapplication":    prReadyChange,
	}
	for name, golden := range goldenTranscripts(t) {
		before := mutationsOf(golden)
		for id, allowed := range droppable {
			after := mutationsOf(normalizer(t, id)(bytes.Clone(golden)))
			dropped, ok := subsequenceRemainder(before, after)
			if !ok {
				t.Errorf("%s reorders, adds, or rewrites mutations of %s.golden:\nbefore %q\nafter %q", id, name, before, after)
				continue
			}
			for _, line := range dropped {
				if !allowed(line) {
					t.Errorf("%s dropped %q from %s.golden, which is outside its class", id, line, name)
				}
			}
			if id == "Repeated PR-ready label reapplication" {
				wantBalancedPRReadyDrops(t, name, dropped)
			}
		}
	}
}

// The keep set of the whole normalization: every needs-human label change,
// every label change other than omnigrex:pr-ready, and every comment post
// of every golden survives baseline.Normalize.
func TestNormalizeKeepsHandoffsLabelChangesAndCommentsOfEveryGolden(t *testing.T) {
	issueLabel := regexp.MustCompile(`^\S+ (POST|DELETE) /repos/acme/widgets/issues/\d+/labels(/\S+)? `)
	commentPost := regexp.MustCompile(`^\S+ POST /repos/acme/widgets/issues/\d+/comments( |$)`)
	labelCreation := regexp.MustCompile(`^\S+ POST /repos/acme/widgets/labels( |$)`)
	for name, golden := range goldenTranscripts(t) {
		kept := map[string]int{}
		for _, line := range mutationsOf(baseline.Normalize(bytes.Clone(golden))) {
			kept[line]++
		}
		want := map[string]int{}
		for _, line := range mutationsOf(golden) {
			switch {
			case strings.Contains(line, "omnigrex:needs-human") && !labelCreation.MatchString(line),
				issueLabel.MatchString(line) && !prReadyChange(line),
				commentPost.MatchString(line):
				want[line]++
			}
		}
		for line, count := range want {
			if kept[line] < count {
				t.Errorf("Normalize kept %d of %d %q in %s.golden", kept[line], count, line, name)
			}
		}
	}
}

func TestPRReadyNormalizerDropsOnlyOneActorsRemoveThenReaddPairs(t *testing.T) {
	normalize := normalizer(t, "Repeated PR-ready label reapplication")
	const (
		developer       = "omnigrex-developer[bot]"
		removeIssue     = developer + ` DELETE /repos/acme/widgets/issues/1/labels/omnigrex:pr-ready labels="omnigrex:pr-ready"`
		addIssue        = developer + ` POST /repos/acme/widgets/issues/1/labels labels="omnigrex:pr-ready"`
		removePull      = developer + ` DELETE /repos/acme/widgets/issues/2/labels/omnigrex:pr-ready labels="omnigrex:pr-ready"`
		addPull         = developer + ` POST /repos/acme/widgets/issues/2/labels labels="omnigrex:pr-ready"`
		removeReviewing = developer + ` DELETE /repos/acme/widgets/issues/1/labels/omnigrex:reviewing labels="omnigrex:reviewing"`
		addReviewing    = developer + ` POST /repos/acme/widgets/issues/1/labels labels="omnigrex:reviewing"`
		removeNeeds     = developer + ` DELETE /repos/acme/widgets/issues/1/labels/omnigrex:needs-human labels="omnigrex:needs-human"`
		addNeeds        = developer + ` POST /repos/acme/widgets/issues/1/labels labels="omnigrex:needs-human"`
		humanRemove     = `alice DELETE /repos/acme/widgets/issues/1/labels/omnigrex:pr-ready labels="omnigrex:pr-ready"`
		review          = `omnigrex-reviewer[bot] POST /repos/acme/widgets/pulls/2/reviews state="APPROVED"`
	)
	for name, tc := range map[string]struct{ in, want []string }{
		"interleaved reapplication on the Issue and the Pull Request": {
			[]string{removeIssue, removePull, addIssue, addPull}, nil,
		},
		"another label removed and re-added": {
			[]string{removeReviewing, addReviewing}, []string{removeReviewing, addReviewing},
		},
		"needs-human removed and re-added": {
			[]string{removeNeeds, addNeeds}, []string{removeNeeds, addNeeds},
		},
		"removal by a human, re-addition by the Developer App": {
			[]string{humanRemove, addIssue}, []string{humanRemove, addIssue},
		},
		"addition of a present label, then its removal": {
			[]string{addIssue, removeIssue}, []string{addIssue, removeIssue},
		},
		"another mutation between removal and re-addition": {
			[]string{removeIssue, review, addIssue}, []string{removeIssue, review, addIssue},
		},
		"removal without a re-addition": {
			[]string{removeIssue, removeReviewing}, []string{removeIssue, removeReviewing},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got, want := normalize(transcriptOf(tc.in...)), transcriptOf(tc.want...); !bytes.Equal(got, want) {
				t.Fatalf("normalized transcript:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

var prReadyLine = regexp.MustCompile(`^\S+ (POST /repos/acme/widgets/issues/\d+/labels|DELETE /repos/acme/widgets/issues/\d+/labels/omnigrex:pr-ready) labels="omnigrex:pr-ready"$`)

// prReadyChange reports whether line adds or removes omnigrex:pr-ready on
// an Issue or Pull Request.
func prReadyChange(line string) bool { return prReadyLine.MatchString(line) }

// wantBalancedPRReadyDrops checks that the dropped pr-ready changes pair
// up: as many removals as re-additions per actor and target.
func wantBalancedPRReadyDrops(t *testing.T, name string, dropped []string) {
	t.Helper()
	target := regexp.MustCompile(`^(\S+) (POST|DELETE) /repos/acme/widgets/issues/(\d+)/`)
	balance := map[string]int{}
	for _, line := range dropped {
		match := target.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		key := match[1] + " #" + match[3]
		if match[2] == "DELETE" {
			balance[key]++
		} else {
			balance[key]--
		}
	}
	for key, count := range balance {
		if count != 0 {
			t.Errorf("the PR-ready normalizer dropped unbalanced pr-ready changes of %s from %s.golden: %q", key, name, dropped)
		}
	}
}

// mutationsOf returns the mutation lines of transcript without numbers.
func mutationsOf(transcript []byte) []string {
	var mutations []string
	inMutations := false
	for _, line := range strings.Split(string(transcript), "\n") {
		if !strings.HasPrefix(line, " ") {
			inMutations = line == "mutations:"
			continue
		}
		if match := numberedMutation.FindStringIndex(line); inMutations && match != nil {
			mutations = append(mutations, line[match[1]:])
		}
	}
	return mutations
}

// subsequenceRemainder returns the lines of before that after omits, when
// after is a subsequence of before.
func subsequenceRemainder(before, after []string) ([]string, bool) {
	var dropped []string
	next := 0
	for _, line := range before {
		if next < len(after) && after[next] == line {
			next++
			continue
		}
		dropped = append(dropped, line)
	}
	return dropped, next == len(after)
}
