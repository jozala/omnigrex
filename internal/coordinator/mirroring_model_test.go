package coordinator

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Whatever people and Workflows do on both sides, in whatever order the
// webhooks come, the mirroring comes to rest, both sides say the same then, and
// every text that anybody wrote is a revision (UI-Q5). A text that was edited on
// one side alone is the last one written there, and a state that was changed on
// one side alone the last one there. A failure prints the seed of its run and
// what happened in it.
func TestNoTextIsLostWhateverCrosses(t *testing.T) {
	const runs = 10000
	for seed := range int64(runs) {
		model := newMirroringModel(t, seed)
		if problem := model.play(); problem != "" {
			t.Fatalf("seed %d: %s\n%s", seed, problem, strings.Join(model.log, "\n"))
		}
	}
}

// mirroringModel is one random run. Every text in it is written once, and some
// hold a secret of the deployment.
type mirroringModel struct {
	*mirroringRun
	random *rand.Rand
	log    []string
	second int
	// ahead is how far Omnigrex's clock is ahead of the Code Host's.
	ahead time.Duration
	// waiting are the webhooks that did not come yet, and came those that did.
	waiting, came []modelEvent
	// closures counts the closings and reopenings on the Issue by alice and in
	// Omnigrex, and events the webhooks of all.
	closures struct{ there, here int }
	events   int
	// there and here are the titles and the descriptions that were written on
	// the Issue and in Omnigrex, in their order.
	there, here [2][]string
	texts       int
	// edited is the second of the last edit of each on the Issue, and tied tells
	// that two were in one second, whose order no time tells.
	edited [2]int
	tied   [2]bool
}

// modelEvent is a webhook: an edit of the Issue, or the action that closed or
// reopened it.
type modelEvent struct {
	texts  integration.IssueTexts
	action integration.Trigger
}

func newMirroringModel(t *testing.T, seed int64) *mirroringModel {
	model := &mirroringModel{mirroringRun: mirroringOf(t, true), random: rand.New(rand.NewSource(seed)), second: 3600}
	model.ahead = time.Duration(model.random.Intn(10_000)-5000) * time.Millisecond
	model.provider.now = func() time.Time { return conversationStart.Add(time.Duration(model.second) * time.Second) }
	model.provider.stated = func() { model.stated(repository.OmnigrexPerson) }
	model.pass(0)
	return model
}

func (model *mirroringModel) note(format string, arguments ...any) {
	model.log = append(model.log, fmt.Sprintf("%d ", model.second)+fmt.Sprintf(format, arguments...))
}

func (model *mirroringModel) pass(seconds int) {
	model.second += seconds
	model.now = conversationStart.Add(time.Duration(model.second)*time.Second + model.ahead)
}

// text is a new title (0) or description (1).
func (model *mirroringModel) text(side string) (int, string) {
	model.texts++
	text := fmt.Sprintf("%s %d", side, model.texts)
	if model.random.Intn(4) == 0 {
		text += " " + mirroredSecret
	}
	return model.random.Intn(2), text
}

// editThere edits the Issue as alice.
func (model *mirroringModel) editThere() {
	field, text := model.text("there")
	model.note("on the Issue: %d is %q", field, text)
	model.waiting = append(model.waiting, modelEvent{texts: model.onIssue(field, text)})
}

// saveThere saves the description of the Issue as alice as it is, which GitHub
// tells as an edit, in a second of its own, since no time tells whether a save
// or a write of the same second came first.
func (model *mirroringModel) saveThere() {
	model.pass(1)
	description := strings.TrimSpace(model.provider.issue.description) + "\n"
	model.note("on the Issue: 1 is saved as %q", description)
	model.waiting = append(model.waiting, modelEvent{texts: model.mirroringRun.onIssue("", description, model.second)})
	model.pass(1)
}

// onIssue is an edit of the Issue in this second.
func (model *mirroringModel) onIssue(field int, text string) integration.IssueTexts {
	model.there[field] = append(model.there[field], text)
	model.tied[field] = model.tied[field] || model.edited[field] == model.second
	model.edited[field] = model.second
	texts := [2]string{}
	texts[field] = text
	return model.mirroringRun.onIssue(texts[0], texts[1], model.second)
}

// describe replaces the description as an action of a Workflow does, whatever it
// was, and sometimes tries it again later.
func (model *mirroringModel) describe() {
	_, text := model.text("Workflow of @alice")
	model.note("a Workflow describes the Work Item: %q", text)
	model.here[1] = append(model.here[1], text)
	model.must(model.Coordinator.describe(model.t.Context(), model.reference.ID, text, text))
	if model.random.Intn(2) == 0 {
		model.happens()
		model.must(model.Coordinator.describe(model.t.Context(), model.reference.ID, text, text))
	}
}

func (model *mirroringModel) editHere() {
	field, text := model.text("here")
	model.here[field] = append(model.here[field], text)
	model.note("in Omnigrex: %d is %q", field, text)
	item := model.item()
	latest := item.Texts[len(item.Texts)-1]
	texts := [2]string{latest.Title, latest.Description}
	texts[field] = text
	model.did(model.ReplaceTexts(model.t.Context(), model.reference.ID, new(texts[0]), new(texts[1]), model.anew()))
}

// changeThere closes or reopens the Issue as alice.
func (model *mirroringModel) changeThere() {
	model.closures.there++
	model.provider.closed = !model.provider.closed
	model.note("on the Issue: closed %t", model.provider.closed)
	model.stated(conversationAuthor)
}

// stated has the webhook of the state that person just gave the Issue wait.
func (model *mirroringModel) stated(person repository.Person) {
	action := "reopened"
	if model.provider.closed {
		action = "closed"
	}
	model.events++
	model.waiting = append(model.waiting, modelEvent{action: integration.Trigger{Value: action, Actor: person, Delivery: fmt.Sprintf("delivery-%d", model.events)}})
}

// changeHere closes or reopens the Work Item as Ann.
func (model *mirroringModel) changeHere() {
	model.closures.here++
	change, closed := model.Close, model.item().Closed
	if closed {
		change = model.Reopen
	}
	model.note("in Omnigrex: closed %t", !closed)
	model.did(change(model.t.Context(), model.reference.ID, model.anew()))
}

// hear delivers one of the webhooks that wait, or one again that came already.
func (model *mirroringModel) hear() {
	if again := len(model.came) != 0 && model.random.Intn(4) == 0; again {
		model.tell(model.came[model.random.Intn(len(model.came))])
	} else if len(model.waiting) != 0 {
		index := model.random.Intn(len(model.waiting))
		event := model.waiting[index]
		model.waiting = slices.Delete(model.waiting, index, index+1)
		model.came = append(model.came, event)
		model.tell(event)
	}
}

func (model *mirroringModel) tell(heard modelEvent) {
	if heard.action.Value != "" {
		model.note("the webhook %s", heard.action.Value)
		_, err := model.recordIssueState(model.t.Context(), model.reference, heard.action)
		model.must(err)
		return
	}
	event := heard.texts
	var texts []string
	for _, text := range []*string{event.Title, event.Description} {
		if text != nil {
			texts = append(texts, *text)
		}
	}
	model.note("the webhook of %q at %d", texts, int(event.Updated.Sub(conversationStart).Seconds()))
	model.deliver(event)
}

// happens is something that crosses a write.
func (model *mirroringModel) happens() {
	switch model.random.Intn(7) {
	case 0:
		model.editThere()
	case 1:
		model.editThere()
		model.hear()
	case 2:
		model.editHere()
	case 3:
		model.hear()
	case 4:
		model.changeThere()
	case 5:
		model.changeThere()
		model.hear()
		model.hear()
	case 6:
		model.changeHere()
	}
}

// mirror tries what is due, while something may happen between its requests or
// before their response, which may get lost.
func (model *mirroringModel) mirror() {
	model.note("the Issue is mirrored")
	if model.random.Intn(3) == 0 {
		model.provider.between = model.happens
	}
	if model.random.Intn(3) == 0 {
		model.provider.answered = model.happens
	}
	if model.random.Intn(5) == 0 {
		model.note("its response gets lost")
		model.provider.fail = func(what string) error {
			if what == "written" {
				return errOutage
			}
			return nil
		}
	}
	_, err := model.Mirror(model.t.Context())
	model.must(err)
	model.provider.between, model.provider.answered, model.provider.fail = nil, nil, nil
}

// play plays the run and returns what is wrong at its end, or "".
func (model *mirroringModel) play() string {
	for range 3 + model.random.Intn(10) {
		model.pass(model.random.Intn(3) * model.random.Intn(3))
		[]func(){model.editThere, model.editThere, model.saveThere, model.editHere, model.editHere, model.describe, model.hear, model.hear, model.mirror, model.mirror, model.mirror, model.changeThere, model.changeHere}[model.random.Intn(13)]()
	}
	for len(model.waiting) != 0 || model.random.Intn(2) == 0 {
		if model.hear(); model.random.Intn(3) == 0 {
			model.pass(7200)
			model.mirror()
		}
	}
	for tries := 0; ; tries++ {
		model.pass(7200)
		handled, err := model.Mirror(model.t.Context())
		model.must(err)
		if !handled {
			break
		} else if tries == 10 {
			return "the mirroring does not come to rest"
		}
	}
	item := model.item()
	var titles, descriptions []string
	for _, revision := range item.Texts {
		titles, descriptions = append(titles, revision.Title), append(descriptions, strings.TrimSpace(revision.Description))
	}
	issue := [2]string{model.provider.issue.title, model.provider.issue.description}
	model.note("the Issue shows %q; the titles %q; the descriptions %q", issue, titles, descriptions)
	for index, texts := range [2][]string{titles, descriptions} {
		latest := texts[len(texts)-1]
		if !issueTexts[index].is(model.provider, model.mirroredText(item, issueTexts[index], len(item.Texts)), issue[index]) || issueTexts[index].waits(item) {
			return "the two sides differ"
		}
		for _, text := range slices.Concat(model.there[index], model.here[index]) {
			if !slices.Contains(texts, text) {
				return fmt.Sprintf("%q is lost", text)
			}
		}
		for _, sides := range [2][2][]string{{model.there[index], model.here[index]}, {model.here[index], model.there[index]}} {
			if written, other := sides[0], sides[1]; len(other) == 0 && len(written) != 0 && !model.tied[index] && latest != written[len(written)-1] {
				return fmt.Sprintf("%q does not stand, and nobody edited the other side", written[len(written)-1])
			}
		}
	}
	if item.Closed != model.provider.closed || item.Mirror.StateWaits {
		return fmt.Sprintf("the Issue is closed: %t, and the Work Item: %t", model.provider.closed, item.Closed)
	}
	// The state starts open and changes with every act.
	if acts := model.closures; (acts.there == 0 || acts.here == 0) && item.Closed != ((acts.there+acts.here)%2 == 1) {
		return fmt.Sprintf("the Work Item is closed: %t after %+v, and nobody changed the other side", item.Closed, acts)
	}
	if len(model.failures()) != 0 {
		return "a failure shows"
	}
	return ""
}
