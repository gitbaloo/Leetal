package lesson

import (
	"context"
	"reflect"
	"testing"

	"github.com/gitbaloo/Leetal/internal/runner"
)

// Every program that ships with the app is run, so that a lesson cannot be
// added with a broken demo, a wrong solution or a test that always passes.
func TestContent(t *testing.T) {
	lessons, err := All()
	if err != nil {
		t.Fatal(err)
	}
	examples, err := Examples()
	if err != nil {
		t.Fatal(err)
	}
	if len(lessons) == 0 || len(examples) == 0 {
		t.Fatal("no content")
	}
	r := runner.New(t.TempDir())
	ctx := context.Background()
	for _, lang := range runner.Languages {
		if s := r.Status(ctx, lang); !s.Ready {
			t.Logf("skipping %s: %s", lang.Name(), s.Problem)
			continue
		}
		runs := func(name, code string) {
			t.Run(string(lang)+"/"+name, func(t *testing.T) {
				tr, err := r.Trace(ctx, lang, code, "")
				if err != nil {
					t.Fatal(err)
				}
				if len(tr.Problems) > 0 || tr.Notice != "" || len(tr.Steps) < 5 {
					t.Errorf("%d steps, problems %v, notice %q", len(tr.Steps), tr.Problems, tr.Notice)
				}
			})
		}
		for _, e := range examples {
			runs(e.Title, e.In(lang))
		}
		for _, l := range lessons {
			runs(l.ID, l.Demo.In(lang))
			for _, e := range l.Exercises {
				t.Run(string(lang)+"/"+e.ID, func(t *testing.T) {
					v := e.In(lang)
					good, err := r.Check(ctx, lang, v.Solution, v.Tests)
					if err != nil {
						t.Fatal(err)
					}
					if !good.Passed(len(v.Tests)) {
						t.Errorf("the solution fails: %+v", good)
					}
					bad, err := r.Check(ctx, lang, v.Starter, v.Tests)
					if err != nil {
						t.Fatal(err)
					}
					if len(bad.Problems) > 0 {
						t.Errorf("the starter code does not run: %v", bad.Problems)
					}
					if bad.Passed(len(v.Tests)) {
						t.Error("the starter code already passes")
					}
					tr, err := r.Trace(ctx, lang, v.Solution, v.Tests[0].Call)
					if err != nil || len(tr.Problems) > 0 || len(tr.Steps) < 3 {
						t.Errorf("the first test cannot be stepped through: %v %+v", err, tr.Problems)
					}
				})
			}
		}
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	lessons, err := All()
	if err != nil {
		t.Fatal(err)
	}
	e := lessons[0].Exercises[0]
	b, err := Encode(&e)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(&e, back) {
		t.Errorf("got %+v, want %+v", back, &e)
	}
}

func TestValidateFindsGaps(t *testing.T) {
	lessons, _ := All()
	for name, spoil := range map[string]func(*Exercise){
		"id":       func(e *Exercise) { e.ID = "../evil" },
		"title":    func(e *Exercise) { e.Title = " " },
		"solution": func(e *Exercise) { e.CSharp.Solution = "" },
		"tests":    func(e *Exercise) { e.Python.Tests = nil },
		"want":     func(e *Exercise) { e.Python.Tests = []runner.Case{{Call: "f()"}} },
	} {
		e := lessons[0].Exercises[0]
		spoil(&e)
		if e.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
