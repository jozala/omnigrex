package collaboration

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The bounds of a question's options, in characters where they bound a text.
// The bound of an option's ID is that of a question's.
const (
	MaxOptions           = 20
	MaxOptionIDLength    = 128
	MaxOptionLabelLength = 200
)

// Option is an answer that a question offers: people and agents see its
// Label, and an answer names its ID.
type Option struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// QuestionAnswer is a person's answer to one question of a round: the ID of
// the chosen Option, a free Text, or both.
type QuestionAnswer struct {
	QuestionID string `json:"question_id"`
	Option     string `json:"option,omitempty"`
	Text       string `json:"text,omitempty"`
}

// Equal reports whether q and other are the same question of a request.
func (q Question) Equal(other Question) bool {
	return q.ID == other.ID && q.Replaces == other.Replaces && q.asksTheSame(other)
}

// asksTheSame reports whether q and other have the same content. The
// recommendation belongs to it, since an answer may agree with it.
func (q Question) asksTheSame(other Question) bool {
	return q.Body == other.Body && q.Recommended == other.Recommended && slices.Equal(q.Options, other.Options)
}

// cloneQuestions returns a deep copy of questions.
func cloneQuestions(questions []Question) []Question {
	cloned := slices.Clone(questions)
	for index := range cloned {
		cloned[index].Options = slices.Clone(cloned[index].Options)
	}
	return cloned
}

// option returns the option of q with the ID id.
func (q Question) option(id string) (Option, bool) {
	index := slices.IndexFunc(q.Options, func(option Option) bool { return option.ID == id })
	if index < 0 {
		return Option{}, false
	}
	return q.Options[index], true
}

// invalidOptions is the code of the RequestValidationError for the options
// and the recommendation of q, or "" when they are valid. Two options with
// one label are duplicates as well, since a label is all that people and
// agents see of a chosen option.
func invalidOptions(q Question) string {
	if len(q.Options) > MaxOptions {
		return "option_limit_exceeded"
	}
	for index, option := range q.Options {
		switch {
		case option.ID == "" || utf8.RuneCountInString(option.ID) > MaxOptionIDLength:
			return "invalid_option_id"
		case !strings.ContainsFunc(option.Label, visible) || utf8.RuneCountInString(option.Label) > MaxOptionLabelLength || strings.ContainsFunc(option.Label, breaksLine):
			return "invalid_option_label"
		case slices.ContainsFunc(q.Options[:index], func(prior Option) bool {
			return prior.ID == option.ID || strings.TrimSpace(prior.Label) == strings.TrimSpace(option.Label)
		}):
			return "duplicate_option"
		}
	}
	if _, found := q.option(q.Recommended); q.Recommended != "" && !found {
		return "unknown_recommended_option"
	}
	return ""
}

// visible reports whether character leaves a mark of its own on the screen,
// unlike a space, a control or format character, or a filler.
func visible(character rune) bool {
	return unicode.In(character, unicode.L, unicode.N, unicode.P, unicode.S) && !unicode.Is(unicode.Other_Default_Ignorable_Code_Point, character)
}

// breaksLine reports whether character has no place in a text of one line.
func breaksLine(character rune) bool {
	return unicode.In(character, unicode.Cc, unicode.Zl, unicode.Zp)
}

// refuses is why r takes no answer with the Answers of c, or "" when it does
// or c has none.
func (r Round) refuses(c Command) string {
	if len(c.Answers) != 0 && strings.TrimSpace(c.Body) != "" {
		return "an answer holds either answers to single questions or one text for the whole round, not both."
	}
	for index, answer := range c.Answers {
		at := slices.IndexFunc(r.Questions, func(question Question) bool { return question.ID == answer.QuestionID })
		if at < 0 {
			return fmt.Sprintf("the round %s has no question %q.", r.Reference, answer.QuestionID)
		}
		if slices.ContainsFunc(c.Answers[:index], func(prior QuestionAnswer) bool { return prior.QuestionID == answer.QuestionID }) {
			return fmt.Sprintf("the question %q is answered twice.", answer.QuestionID)
		}
		if _, found := r.Questions[at].option(answer.Option); answer.Option != "" && !found {
			return fmt.Sprintf("the question %q has no option %q.", answer.QuestionID, answer.Option)
		}
		if answer.Option == "" && strings.TrimSpace(answer.Text) == "" {
			return fmt.Sprintf("the answer to the question %q is empty; leave the question out to leave it open.", answer.QuestionID)
		}
	}
	return ""
}

// InputText is the text of input as agents see it: what the person wrote, or,
// for answers to single questions, each answered question of its round with
// the label of the chosen option and what was written, and after them the
// questions that the answer leaves open.
func (s *State) InputText(input Input) string {
	return s.shown(input).Body
}

// answersText is the text of answers to single questions of r, and the IDs of
// the questions that they leave open. It quotes every ID, label, and text, so
// none of them reads as the answer to another question.
func (r Round) answersText(answers []QuestionAnswer) (text string, open []string) {
	var lines []string
	for _, question := range r.Questions {
		index := slices.IndexFunc(answers, func(answer QuestionAnswer) bool { return answer.QuestionID == question.ID })
		if index < 0 {
			open = append(open, question.ID)
			continue
		}
		var given []string
		if option, chosen := question.option(answers[index].Option); chosen {
			given = append(given, "chose the option "+strconv.Quote(option.Label))
		}
		if text := answers[index].Text; strings.TrimSpace(text) != "" {
			given = append(given, "wrote "+strconv.Quote(text))
		}
		lines = append(lines, fmt.Sprintf("Question %q: %s.", question.ID, strings.Join(given, " and ")))
	}
	if len(open) != 0 {
		quoted := make([]string, len(open))
		for index, id := range open {
			quoted[index] = strconv.Quote(id)
		}
		lines = append(lines, "Left open by this answer: "+strings.Join(quoted, ", ")+".")
	}
	return strings.Join(lines, "\n"), open
}

// shown is input as its record shows it to agents: Body holds its InputText,
// so every input reads alike, and OpenQuestions what its Answers leave open.
func (s *State) shown(input Input) Input {
	index := slices.IndexFunc(s.Rounds, func(round Round) bool { return round.ID == input.RoundID })
	if len(input.Answers) != 0 && index >= 0 {
		input.Body, input.OpenQuestions = s.Rounds[index].answersText(input.Answers)
		input.Answers = nil
	}
	return input
}

// ShownInput is the record of a stored input with answers to single questions
// of the stored round, as State.Records shows it.
func ShownInput(input, round json.RawMessage) (json.RawMessage, error) {
	state := State{Rounds: make([]Round, 1)}
	var answer Input
	if err := errors.Join(json.Unmarshal(input, &answer), json.Unmarshal(round, &state.Rounds[0])); err != nil {
		return nil, err
	}
	return json.Marshal(state.shown(answer))
}
