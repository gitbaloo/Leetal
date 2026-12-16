package tutor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/gitbaloo/Leetal/internal/ai"
	"github.com/gitbaloo/Leetal/internal/lesson"
	"github.com/gitbaloo/Leetal/internal/runner"
	"github.com/gitbaloo/Leetal/internal/trace"
)

// script replies with prepared texts and remembers what it was asked.
type script struct {
	replies []string
	asked   []ai.Request
	err     error
}

func (s *script) Models(context.Context) ([]string, error) { return nil, nil }

func (s *script) Stream(_ context.Context, r ai.Request, onText func(string)) (string, error) {
	s.asked = append(s.asked, r)
	if s.err != nil {
		return "", s.err
	}
	reply := s.replies[0]
	s.replies = s.replies[1:]
	onText(reply)
	return reply, nil
}

func builtIn(t *testing.T) (*lesson.Lesson, lesson.Exercise) {
	t.Helper()
	all, err := lesson.All()
	if err != nil {
		t.Fatal(err)
	}
	return all[0], all[0].Exercises[0]
}

func TestAskSendsTheScreenOnce(t *testing.T) {
	_, e := builtIn(t)
	s := &script{replies: []string{"What does left start at?", "Right."}}
	screen := Screen{
		Exercise: &e, Language: runner.Python, Code: "def reverse(items):\n    return items\n",
		Report: &trace.Report{Cases: []trace.CaseResult{{Index: 0, Got: "[1]", Want: "[2]"}}},
	}
	var c Chat
	for _, q := range []string{"first?", "second?"} {
		if _, err := c.Ask(context.Background(), s, screen, q, func(string) {}); err != nil {
			t.Fatal(err)
		}
	}
	last := s.asked[1].Messages
	if len(last) != 3 || last[0].Text != "first?" {
		t.Fatalf("messages %+v", last)
	}
	for _, want := range []string{"  2      return items", "reverse([1, 2, 3, 4]) gave [1] but should give [2]", "Reverse in place", "second?"} {
		if !strings.Contains(last[2].Text, want) {
			t.Errorf("the question lacks %q:\n%s", want, last[2].Text)
		}
	}
}

func TestFailedQuestionIsForgotten(t *testing.T) {
	s := &script{err: errors.New("offline")}
	var c Chat
	if _, err := c.Ask(context.Background(), s, Screen{}, "hi", func(string) {}); err == nil {
		t.Fatal("no error")
	}
	if len(c.history) != 0 {
		t.Errorf("history %+v", c.history)
	}
}

func maker(t *testing.T, replies ...string) (*Maker, *script) {
	t.Helper()
	s := &script{replies: replies}
	r := runner.New(t.TempDir())
	if st := r.Status(context.Background(), runner.Python); !st.Ready {
		t.Skip(st.Problem)
	}
	return &Maker{Provider: s, Runner: r}, s
}

func TestMakeRepairsABrokenExercise(t *testing.T) {
	l, good := builtIn(t)
	broken := good
	broken.Python.Solution = "def reverse(items):\n    return [0]"
	b, _ := json.Marshal(broken)
	g, _ := json.Marshal(good)
	m, s := maker(t, "Sorry, no JSON.", string(b), "Here you go:\n```json\n"+string(g)+"\n```")
	e, err := m.Make(context.Background(), l, l.Exercises, "something with {braces}")
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != good.ID+"-2" || !e.Generated {
		t.Errorf("id %q, generated %v", e.ID, e.Generated)
	}
	if len(s.asked) != 3 {
		t.Fatalf("asked %d times", len(s.asked))
	}
	if text := s.asked[2].Messages[4].Text; !strings.Contains(text, "Python solution does not pass") || !strings.Contains(text, "gave [0]") {
		t.Errorf("the model was told: %s", text)
	}
}

func TestMakeGivesUp(t *testing.T) {
	l, _ := builtIn(t)
	m, _ := maker(t, "no", "no", "no")
	if _, err := m.Make(context.Background(), l, nil, ""); err == nil || !strings.Contains(err.Error(), "no JSON object") {
		t.Errorf("error %v", err)
	}
}

func TestMakeRunsNothingWithoutPermission(t *testing.T) {
	l, good := builtIn(t)
	g, _ := json.Marshal(good)
	m, _ := maker(t, string(g))
	shown := ""
	m.Allow = func(code string) bool { shown = code; return false }
	if _, err := m.Make(context.Background(), l, nil, ""); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("error %v", err)
	}
	for _, want := range []string{good.Python.Solution, good.CSharp.Starter, good.Python.Tests[0].Call} {
		if !strings.Contains(shown, want) {
			t.Errorf("the learner was not shown %q", want)
		}
	}
}
