package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gitbaloo/Leetal/internal/ai"
	"github.com/gitbaloo/Leetal/internal/lesson"
	"github.com/gitbaloo/Leetal/internal/runner"
)

func TestStateIsRemembered(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Read(func(d *State) {
		if d.Language != runner.Python || d.Provider != ai.Claude {
			t.Errorf("defaults %+v", d)
		}
	})
	key := DraftKey("x", runner.CSharp)
	if err := s.Update(func(d *State) { d.Drafts[key] = "code"; d.Language = runner.CSharp }); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Read(func(d *State) {
		if d.Drafts[key] != "code" || d.Language != runner.CSharp {
			t.Errorf("state %+v", d)
		}
	})
}

func TestDamagedFileIsKept(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err == nil || s == nil {
		t.Fatalf("store %v, error %v", s, err)
	}
	if err := s.Update(func(d *State) { d.Solved["a"] = true }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "state.json.damaged")); string(b) != "{oops" {
		t.Errorf("the damaged file now holds %q", b)
	}
}

func TestExercises(t *testing.T) {
	s, _ := Open(t.TempDir())
	lessons, err := lesson.All()
	if err != nil {
		t.Fatal(err)
	}
	e := lessons[0].Exercises[0]
	e.Generated = true
	if err := s.AddExercise("arrays", &e); err != nil {
		t.Fatal(err)
	}
	got, err := s.Exercises("arrays")
	if err != nil || len(got) != 1 || got[0].ID != e.ID || !got[0].Generated {
		t.Fatalf("got %+v, %v", got, err)
	}
	e.ID = "../../escape"
	if s.AddExercise("arrays", &e) == nil {
		t.Error("an id that leaves the folder was accepted")
	}
	if err := s.RemoveExercise("arrays", got[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Exercises("arrays"); len(got) != 0 {
		t.Errorf("%d exercises left", len(got))
	}
}
