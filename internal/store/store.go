// Package store remembers the learner's progress, drafts and settings.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/gitbaloo/Leetal/internal/ai"
	"github.com/gitbaloo/Leetal/internal/lesson"
	"github.com/gitbaloo/Leetal/internal/runner"
	"github.com/gitbaloo/Leetal/internal/style"
)

// State is everything that is remembered, apart from API keys; see ai.Keys.
type State struct {
	Language runner.Language    `json:"language"`
	Theme    style.Mode         `json:"theme"`
	Solved   map[string]bool    `json:"solved"` // by DraftKey
	Drafts   map[string]string  `json:"drafts"` // by DraftKey
	Provider ai.Kind            `json:"provider"`
	Models   map[ai.Kind]string `json:"models"`
	BaseURL  string             `json:"baseURL"` // for ai.Custom
}

// DraftKey identifies a piece of the learner's own code.
func DraftKey(id string, l runner.Language) string { return id + "/" + string(l) }

// Store keeps the State in a folder. It is safe for concurrent use.
type Store struct {
	dir   string
	mu    sync.Mutex
	state State
}

// Open reads the state in dir. A damaged file is set aside rather than
// overwritten, and reported together with a usable Store.
func Open(dir string) (*Store, error) {
	s := &Store{dir: dir}
	b, err := os.ReadFile(s.file())
	switch {
	case err == nil:
		if err = json.Unmarshal(b, &s.state); err != nil {
			s.state = State{}
			aside := s.file() + ".damaged"
			if e := os.Rename(s.file(), aside); e != nil {
				aside = s.file()
			}
			err = fmt.Errorf("your saved progress could not be read, so Leetal starts fresh. The old file is %s", aside)
		}
	case errors.Is(err, fs.ErrNotExist):
		err = nil
	}
	d := &s.state
	if d.Language != runner.CSharp {
		d.Language = runner.Python
	}
	if d.Theme == "" {
		d.Theme = style.ModeSystem
	}
	if d.Provider == "" {
		d.Provider = ai.Claude
	}
	if d.Solved == nil {
		d.Solved = map[string]bool{}
	}
	if d.Drafts == nil {
		d.Drafts = map[string]string{}
	}
	if d.Models == nil {
		d.Models = map[ai.Kind]string{}
	}
	return s, err
}

func (s *Store) file() string { return filepath.Join(s.dir, "state.json") }

// Read calls fn with the state, which must not be changed or kept.
func (s *Store) Read(fn func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.state)
}

// Update lets fn change the state and then saves it.
func (s *Store) Update(fn func(*State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.state)
	b, err := json.MarshalIndent(&s.state, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(s.file(), b)
}

// writeFile replaces a file in one go, so that a crash cannot leave half of it.
func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s *Store) exerciseDir(lessonID string) string {
	return filepath.Join(s.dir, "exercises", lessonID)
}

// Exercises returns the exercises the learner has added to a lesson. Files that
// cannot be read are skipped and reported.
func (s *Store) Exercises(lessonID string) ([]lesson.Exercise, error) {
	files, err := filepath.Glob(filepath.Join(s.exerciseDir(lessonID), "*.yaml"))
	if err != nil {
		return nil, err
	}
	var out []lesson.Exercise
	var problems []error
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err == nil {
			var e *lesson.Exercise
			if e, err = lesson.Decode(b); err == nil {
				out = append(out, *e)
				continue
			}
		}
		problems = append(problems, fmt.Errorf("%s: %w", f, err))
	}
	return out, errors.Join(problems...)
}

// AddExercise saves an exercise for a lesson.
func (s *Store) AddExercise(lessonID string, e *lesson.Exercise) error {
	if err := e.Validate(); err != nil { // also ensures that the id is a safe file name
		return err
	}
	b, err := lesson.Encode(e)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(s.exerciseDir(lessonID), e.ID+".yaml"), b)
}

// RemoveExercise deletes an exercise the learner added.
func (s *Store) RemoveExercise(lessonID, id string) error {
	return os.Remove(filepath.Join(s.exerciseDir(lessonID), id+".yaml"))
}
