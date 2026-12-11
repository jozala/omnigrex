// Package githubsettings holds the repository's GitHub settings file of the
// configurable coordinator (phase-two plan section 3.11, Q19):
// .omnigrex/github.yaml, a strict version 1 YAML file that may rename the
// labels Omnigrex projects on GitHub: labels.completed, the label that
// projects a COMPLETED Attempt (Q28), and labels.human_handoff, the label
// that projects an Attempt in Human Handoff (Q12). The file is optional; an
// invalid one fails like an invalid Workflow Definition (Q7).
package githubsettings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

const (
	// Path is the settings file of a repository.
	Path = ".omnigrex/github.yaml"
	// Version is the only settings format version.
	Version = 1
	// MaxFileSize is the byte limit of the settings file.
	MaxFileSize = 16 << 10
	// DefaultCompletedLabel projects a COMPLETED Attempt on the Issue
	// unless the settings file renames it (Q28).
	DefaultCompletedLabel = "omnigrex:completed"
	// WaitingLabel projects an activation that waits for a human answer on
	// the Issue (decision 0069), outside the Stage status labels.
	WaitingLabel = "omnigrex:waiting-for-input"
	// DefaultHumanHandoffLabel projects an Attempt in Human Handoff on the
	// Issue unless the settings file renames it (Q12).
	DefaultHumanHandoffLabel = "omnigrex:human-handoff"
	// maxLabelLength is GitHub's limit of a label name, in characters.
	maxLabelLength = 50
)

// ResumeLabel is the label whose addition resumes a Work Item in Human
// Handoff in a new Attempt (Q12), as the legacy coordinator's run label did.
const ResumeLabel = "omnigrex:run"

// legacyLabels are the labels of the legacy coordinator that the webhook
// intake still recognizes.
var legacyLabels = []string{ResumeLabel, "omnigrex:plan"}

// SameLabel reports whether two label names name one GitHub label: GitHub
// compares label names without regard to case.
func SameLabel(left, right string) bool { return strings.EqualFold(left, right) }

// Builtin reports whether label names a label that Omnigrex itself owns in
// every repository: a binding label omnigrex:workflow:<name> (Q9), the
// default COMPLETED label (Q28), the default Human Handoff label (Q12), the
// waiting label (decision 0069), or a legacy label omnigrex:run or
// omnigrex:plan. A repository never configures one of them for another
// purpose. The COMPLETED and Human Handoff labels a settings file names
// instead are Omnigrex's own labels of that repository only.
func Builtin(label string) bool {
	return bindingLabel(label) || SameLabel(label, DefaultCompletedLabel) || SameLabel(label, DefaultHumanHandoffLabel) || SameLabel(label, WaitingLabel) || legacyLabel(label)
}

func bindingLabel(label string) bool {
	prefix := webhook.WorkflowBindingLabelPrefix
	return len(label) >= len(prefix) && SameLabel(label[:len(prefix)], prefix)
}

func legacyLabel(label string) bool {
	for _, legacy := range legacyLabels {
		if SameLabel(label, legacy) {
			return true
		}
	}
	return false
}

// ErrInvalid reports a settings file that fails validation. Retrying the
// same commit cannot fix it.
var ErrInvalid = errors.New("invalid GitHub settings file")

// Settings are the validated GitHub settings of a repository commit.
type Settings struct {
	// CompletedLabel projects a COMPLETED Attempt on the Issue.
	CompletedLabel string
	// HumanHandoffLabel projects an Attempt in Human Handoff on the Issue.
	HumanHandoffLabel string
}

// Default returns the settings of a repository without a settings file.
func Default() Settings {
	return Settings{CompletedLabel: DefaultCompletedLabel, HumanHandoffLabel: DefaultHumanHandoffLabel}
}

// Labels returns the labels the settings project: the COMPLETED label and
// the Human Handoff label.
func (settings Settings) Labels() []string {
	return []string{settings.CompletedLabel, settings.HumanHandoffLabel}
}

type document struct {
	Version *int `yaml:"version"`
	Labels  *struct {
		Completed    *string `yaml:"completed"`
		HumanHandoff *string `yaml:"human_handoff"`
	} `yaml:"labels"`
}

// Parse strictly decodes and validates the content of the settings file:
// exactly one YAML document with version 1 and only known members. Every
// failure wraps ErrInvalid.
func Parse(content []byte) (Settings, error) {
	settings, err := parse(content)
	if err != nil {
		return Settings{}, fmt.Errorf("%w %s: %w", ErrInvalid, Path, err)
	}
	return settings, nil
}

func parse(content []byte) (Settings, error) {
	if len(content) > MaxFileSize {
		return Settings{}, fmt.Errorf("the file exceeds %d bytes", MaxFileSize)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	var decoded document
	if err := decoder.Decode(&decoded); err != nil {
		if errors.Is(err, io.EOF) {
			return Settings{}, errors.New("the file holds no YAML document")
		}
		return Settings{}, fmt.Errorf("decode YAML: %w", err)
	}
	var next yaml.Node
	if err := decoder.Decode(&next); !errors.Is(err, io.EOF) {
		return Settings{}, errors.New("the file holds more than one YAML document")
	}
	if decoded.Version == nil || *decoded.Version != Version {
		return Settings{}, fmt.Errorf("version must be %d", Version)
	}
	settings := Default()
	if decoded.Labels == nil {
		return settings, nil
	}
	// Each projected label is a label name that no other label Omnigrex
	// owns has, and the two never name one label, since a Work Item is
	// never COMPLETED and in Human Handoff at once.
	if completed := decoded.Labels.Completed; completed != nil {
		if err := validLabel("labels.completed", *completed, DefaultHumanHandoffLabel); err != nil {
			return Settings{}, err
		}
		settings.CompletedLabel = *completed
	}
	if handoff := decoded.Labels.HumanHandoff; handoff != nil {
		if err := validLabel("labels.human_handoff", *handoff, DefaultCompletedLabel, settings.CompletedLabel); err != nil {
			return Settings{}, err
		}
		settings.HumanHandoffLabel = *handoff
	}
	return settings, nil
}

// validLabel checks the label that member names: a label name of 1 to
// maxLabelLength characters that is no binding label, no legacy label, not
// the waiting label, and none of the other labels Omnigrex projects, in any
// case.
func validLabel(member, label string, others ...string) error {
	if label == "" || !utf8.ValidString(label) || utf8.RuneCountInString(label) > maxLabelLength {
		return fmt.Errorf("%s must be a label name of 1 to %d characters", member, maxLabelLength)
	}
	if bindingLabel(label) || legacyLabel(label) || SameLabel(label, WaitingLabel) || slices.ContainsFunc(others, func(other string) bool { return SameLabel(label, other) }) {
		return fmt.Errorf("%s %q is another label that Omnigrex owns", member, label)
	}
	return nil
}
