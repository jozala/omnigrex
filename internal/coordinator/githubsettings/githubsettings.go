// Package githubsettings holds the repository's GitHub settings file of the
// configurable coordinator (phase-two plan section 3.11, Q19):
// .omnigrex/github.yaml, a strict version 1 YAML file that may rename the
// labels Omnigrex projects on GitHub. V2 offers labels.completed, the label
// that projects a COMPLETED Attempt. The file is optional; an invalid one
// fails like an invalid Workflow Definition (Q7).
package githubsettings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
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
	// maxLabelLength is GitHub's limit of a label name, in characters.
	maxLabelLength = 50
)

// legacyLabels are the labels of the legacy coordinator that the webhook
// intake still recognizes.
var legacyLabels = []string{"omnigrex:run", "omnigrex:plan"}

// SameLabel reports whether two label names name one GitHub label: GitHub
// compares label names without regard to case.
func SameLabel(left, right string) bool { return strings.EqualFold(left, right) }

// Builtin reports whether label names a label that Omnigrex itself owns in
// every repository: a binding label omnigrex:workflow:<name> (Q9), the
// default COMPLETED label (Q28), the waiting label (decision 0069), or a
// legacy label omnigrex:run or omnigrex:plan. A repository never configures one of them for another
// purpose. The COMPLETED label a settings file names instead is Omnigrex's
// own label of that repository only.
func Builtin(label string) bool {
	return bindingLabel(label) || SameLabel(label, DefaultCompletedLabel) || SameLabel(label, WaitingLabel) || legacyLabel(label)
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
}

// Default returns the settings of a repository without a settings file.
func Default() Settings { return Settings{CompletedLabel: DefaultCompletedLabel} }

type document struct {
	Version *int `yaml:"version"`
	Labels  *struct {
		Completed *string `yaml:"completed"`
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
	if decoded.Labels != nil && decoded.Labels.Completed != nil {
		label := *decoded.Labels.Completed
		if label == "" || !utf8.ValidString(label) || utf8.RuneCountInString(label) > maxLabelLength {
			return Settings{}, fmt.Errorf("labels.completed must be a label name of 1 to %d characters", maxLabelLength)
		}
		if bindingLabel(label) || legacyLabel(label) {
			return Settings{}, fmt.Errorf("labels.completed %q is another label that Omnigrex owns", label)
		}
		settings.CompletedLabel = label
	}
	return settings, nil
}
