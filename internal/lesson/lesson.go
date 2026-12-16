// Package lesson loads the course: short texts, demo programs and exercises.
//
// Each lesson is one YAML file in content/, named with a number that sets its
// place in the course. Exercises made with AI use the same format and are kept
// in the learner's own folder.
package lesson

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/gitbaloo/Leetal/internal/runner"
)

//go:embed content
var content embed.FS

// Code is a program in each language.
type Code struct {
	Python string `json:"python" yaml:"python"`
	CSharp string `json:"csharp" yaml:"csharp"`
}

// In returns the version for a language.
func (c Code) In(l runner.Language) string {
	if l == runner.CSharp {
		return c.CSharp
	}
	return c.Python
}

// Lesson is one topic.
type Lesson struct {
	ID        string     `yaml:"id"`
	Title     string     `yaml:"title"`
	Summary   string     `yaml:"summary"`
	Body      string     `yaml:"body"` // Markdown
	Demo      Code       `yaml:"demo"`
	Exercises []Exercise `yaml:"exercises"`
}

// Exercise is a function for the learner to write.
type Exercise struct {
	ID     string  `json:"id" yaml:"id"`
	Title  string  `json:"title" yaml:"title"`
	Prompt string  `json:"prompt" yaml:"prompt"` // Markdown
	Python Variant `json:"python" yaml:"python"`
	CSharp Variant `json:"csharp" yaml:"csharp"`
	// Generated marks exercises made with AI.
	Generated bool `json:"-" yaml:"generated,omitempty"`
}

// Variant is the part of an Exercise that depends on the language.
type Variant struct {
	Starter  string        `json:"starter" yaml:"starter"`
	Solution string        `json:"solution" yaml:"solution"`
	Tests    []runner.Case `json:"tests" yaml:"tests"`
}

// In returns the version for a language.
func (e *Exercise) In(l runner.Language) Variant {
	if l == runner.CSharp {
		return e.CSharp
	}
	return e.Python
}

var validID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Validate reports the first thing that is missing.
func (e *Exercise) Validate() error {
	switch {
	case !validID.MatchString(e.ID):
		return fmt.Errorf("the id %q must be lower-case words joined by dashes", e.ID)
	case strings.TrimSpace(e.Title) == "":
		return errors.New("there is no title")
	case strings.TrimSpace(e.Prompt) == "":
		return errors.New("there is no prompt")
	}
	for _, l := range runner.Languages {
		v := e.In(l)
		switch {
		case strings.TrimSpace(v.Starter) == "":
			return fmt.Errorf("the %s version has no starter code", l.Name())
		case strings.TrimSpace(v.Solution) == "":
			return fmt.Errorf("the %s version has no solution", l.Name())
		case len(v.Tests) == 0:
			return fmt.Errorf("the %s version has no tests", l.Name())
		}
		for _, t := range v.Tests {
			if strings.TrimSpace(t.Call) == "" || strings.TrimSpace(t.Want) == "" {
				return fmt.Errorf("the %s version has an incomplete test", l.Name())
			}
		}
	}
	return nil
}

// Validate reports the first thing that is missing.
func (l *Lesson) Validate() error {
	if !validID.MatchString(l.ID) || l.Title == "" || l.Summary == "" || l.Body == "" || l.Demo.Python == "" || l.Demo.CSharp == "" {
		return errors.New("id, title, summary, body and both demos are required")
	}
	seen := map[string]bool{}
	for i := range l.Exercises {
		e := &l.Exercises[i]
		if err := e.Validate(); err != nil {
			return fmt.Errorf("exercise %q: %w", e.ID, err)
		}
		if seen[e.ID] {
			return fmt.Errorf("two exercises are called %q", e.ID)
		}
		seen[e.ID] = true
	}
	return nil
}

// Example is a program offered in the sandbox.
type Example struct {
	Title string `yaml:"title"`
	Code  `yaml:",inline"`
}

func decode(b []byte, into any) error {
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true) // catches misspelled keys
	return d.Decode(into)
}

// All returns the built-in lessons in course order.
func All() ([]*Lesson, error) {
	files, err := fs.Glob(content, "content/[0-9]*.yaml") // sorted by name
	if err != nil {
		return nil, err
	}
	var out []*Lesson
	for _, f := range files {
		b, err := content.ReadFile(f)
		if err != nil {
			return nil, err
		}
		l := &Lesson{}
		if err := decode(b, l); err != nil {
			return nil, fmt.Errorf("%s: %w", path.Base(f), err)
		}
		if err := l.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", path.Base(f), err)
		}
		out = append(out, l)
	}
	return out, nil
}

// Examples returns the sandbox programs.
func Examples() ([]Example, error) {
	b, err := content.ReadFile("content/examples.yaml")
	if err != nil {
		return nil, err
	}
	var out []Example
	return out, decode(b, &out)
}

// Encode writes an exercise in the format that Decode reads.
func Encode(e *Exercise) ([]byte, error) { return yaml.Marshal(e) }

// Decode reads and checks an exercise.
func Decode(b []byte) (*Exercise, error) {
	e := &Exercise{}
	if err := decode(b, e); err != nil {
		return nil, err
	}
	return e, e.Validate()
}
