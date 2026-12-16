package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"github.com/zalando/go-keyring"

	"github.com/gitbaloo/Leetal/internal/ai"
	"github.com/gitbaloo/Leetal/internal/runner"
	"github.com/gitbaloo/Leetal/internal/store"
	"github.com/gitbaloo/Leetal/internal/style"
)

var cache string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "leetal-ui-")
	if err != nil {
		panic(err)
	}
	cache = dir
	keyring.MockInit() // never touch the real keychain
	for _, v := range ai.Vendors {
		os.Unsetenv(v.EnvKey)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func start(t *testing.T, dir string) *App {
	t.Helper()
	a, err := New(test.NewTempApp(t), dir, cache)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range a.workspaces {
		w.view.Duration = 0
	}
	a.win.Resize(fyne.NewSize(1360, 860))
	t.Cleanup(a.stop)
	if s := a.runner.Status(context.Background(), runner.Python); !s.Ready {
		t.Skip(s.Problem)
	}
	return a
}

// on runs fn on the UI goroutine and returns its result.
func on[T any](fn func() T) (out T) {
	fyne.DoAndWait(func() { out = fn() })
	return out
}

func wait(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(15 * time.Millisecond) {
		if on(done) {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}

func do(fn func()) { fyne.DoAndWait(fn) }

func shot(t *testing.T, a *App, name string) {
	t.Helper()
	dir := os.Getenv("LEETAL_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, "ui-"+name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	do(func() {
		// A real window does this before each frame; the test window does not.
		a.win.Resize(fyne.NewSize(1361, 861))
		a.win.Resize(fyne.NewSize(1360, 860))
		err = png.Encode(f, a.win.Canvas().Capture())
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWatchDemo(t *testing.T) {
	a := start(t, t.TempDir())
	shot(t, a, "read")
	do(func() { a.learn.tabs.SelectIndex(1) })
	w := a.active
	if w != a.learn.demo {
		t.Fatal("the demo is not the active workspace")
	}
	do(w.toggleRun)
	wait(t, "the demo has run", func() bool { return w.trace != nil })
	do(func() { w.goTo(12) })
	if w.counter.Text != fmt.Sprintf("13/%d", len(w.trace.Steps)) || w.narration.Text == "" {
		t.Errorf("counter %q, narration %q", w.counter.Text, w.narration.Text)
	}
	shot(t, a, "watch")
	do(func() { w.goTo(99999) })
	if w.step != len(w.trace.Steps)-1 || w.output.Text != "[1, 2, 4, 5, 8]\n" {
		t.Errorf("step %d, output %q", w.step, w.output.Text)
	}
	do(func() { w.editor.SetText("x = 1\n") })
	do(func() { w.goTo(0) })
	if w.step == 0 || !strings.Contains(w.narration.Text, "changed") {
		t.Error("an outdated picture can still be stepped through")
	}
}

func TestPlayRunsToTheEnd(t *testing.T) {
	a := start(t, t.TempDir())
	do(func() { a.open("Sandbox") })
	w := a.active
	do(func() { w.editor.SetText("a = 1\nb = 2\nc = a + b\n"); w.speed.SetSelected("Fast"); w.toggleRun() })
	wait(t, "the program has run", func() bool { return w.trace != nil })
	do(w.togglePlay)
	wait(t, "it has played to the end", func() bool { return w.step == len(w.trace.Steps)-1 && !w.playing })
}

func TestSolveExercise(t *testing.T) {
	dir := t.TempDir()
	a := start(t, dir)
	do(func() { a.learn.tabs.SelectIndex(2) })
	w := a.active
	shot(t, a, "practice")
	do(w.check)
	wait(t, "the starter was checked", func() bool { return w.report != nil })
	if w.report.Passed(4) || on(func() bool { return a.learn.solved(a.lessons[0]) }) {
		t.Error("the starter code counts as a solution")
	}
	shot(t, a, "failed")

	solution := a.lessons[0].Exercises[0].Python.Solution
	do(func() { w.editor.SetText(solution); w.report = nil; w.check() })
	wait(t, "the solution was checked", func() bool { return w.report != nil })
	if !on(func() bool { return a.learn.solved(a.lessons[0]) }) {
		t.Errorf("not solved: %+v", w.report)
	}
	shot(t, a, "passed")

	do(w.toggleRun)
	wait(t, "the first test was traced", func() bool { return w.trace != nil })
	if n := len(w.trace.Steps); n < 8 {
		t.Errorf("only %d steps", n)
	}

	// Code and progress survive a restart.
	a.drafts.flush()
	b := start(t, dir)
	if got := on(func() string { return b.learn.practice.editor.Text() }); got != solution {
		t.Errorf("the code came back as %q", got)
	}
	if !on(func() bool { return b.learn.solved(b.lessons[0]) }) {
		t.Error("progress was lost")
	}
}

func TestProblemsAreShown(t *testing.T) {
	a := start(t, t.TempDir())
	do(func() { a.open("Sandbox") })
	w := a.active
	do(func() {
		w.editor.SetText("items = [3, 1, 2]\nfor i in range(4):\n    print(items[i])\n")
		w.toggleRun()
	})
	wait(t, "the program has run", func() bool { return w.trace != nil })
	if !w.banner.Visible() || !strings.Contains(w.bannerTxt.Text, "Line 3: IndexError") || w.bannerBtn.Hidden {
		t.Errorf("banner %q", w.bannerTxt.Text)
	}
	do(func() { test.Tap(w.bannerBtn) })
	if w.step != len(w.trace.Steps)-1 {
		t.Error("the button does not lead to the problem")
	}
	shot(t, a, "problem")
}

func TestSwitchLanguage(t *testing.T) {
	a := start(t, t.TempDir())
	if s := a.runner.Status(context.Background(), runner.CSharp); !s.Ready {
		t.Skip(s.Problem)
	}
	do(func() { a.open("Sandbox") })
	w := a.active
	do(func() { w.editor.SetText("mine = 1\n") })
	do(func() { w.language.SetSelected("C#") })
	if got := w.editor.Text(); !strings.Contains(got, "static int Sum") {
		t.Fatalf("the C# editor holds %q", got)
	}
	for i := range a.examples {
		do(func() { w.setCode(a.examples[i].CSharp); w.toggleRun() })
		wait(t, "the example has run", func() bool { return w.trace != nil })
		do(func() { w.goTo(len(w.trace.Steps) * 3 / 5) })
		shot(t, a, fmt.Sprintf("example%d", i))
	}
	do(func() { w.language.SetSelected("Python") })
	if got := w.editor.Text(); got != "mine = 1\n" {
		t.Errorf("the Python code came back as %q", got)
	}
}

// model imitates an OpenAI-compatible server.
func model(t *testing.T, reply func(question string) string) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			_, _ = io.WriteString(w, `{"data":[{"id":"tiny"},{"id":"big"}]}`)
			return
		}
		var body struct{ Messages []struct{ Content string } }
		_ = json.NewDecoder(r.Body).Decode(&body)
		text := reply(body.Messages[len(body.Messages)-1].Content)
		for len(text) > 0 {
			n := min(40, len(text))
			b, _ := json.Marshal(text[:n])
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", b)
			text = text[n:]
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(s.Close)
	return s
}

func useModel(a *App, address string) {
	a.save(func(s *store.State) { s.Provider, s.BaseURL, s.Models[ai.Custom] = ai.Custom, address, "tiny" })
}

func TestTutor(t *testing.T) {
	a := start(t, t.TempDir())
	do(func() { a.showTutor(true) })
	if a.tutor.setup.Hidden || !a.tutor.talk.Hidden {
		t.Error("the tutor does not ask for a key first")
	}
	shot(t, a, "tutor-setup")
	asked := ""
	s := model(t, func(q string) string {
		asked = q
		return "Look at `left` and `right` on **lines 2 and 3**.\n\nWhat should happen to them after a swap?\n\n```python\nleft += 1\n```"
	})
	useModel(a, s.URL)
	do(func() { a.learn.tabs.SelectIndex(2); a.tutor.refresh() })
	if !a.tutor.setup.Hidden {
		t.Fatal("the tutor still asks for a key")
	}
	do(func() { test.Tap(a.tutor.prompts[0]) })
	wait(t, "the tutor has answered", func() bool { return a.tutor.cancel == nil })
	if !strings.Contains(asked, "left = 0") || !strings.Contains(asked, "Reverse in place") {
		t.Errorf("the model did not see the screen: %s", asked)
	}
	if n := len(a.tutor.log.Objects); n != 2 {
		t.Errorf("%d entries in the conversation, want 2", n)
	}
	shot(t, a, "tutor")
}

func TestGenerateExercise(t *testing.T) {
	a := start(t, t.TempDir())
	if !a.runner.Isolated() {
		t.Skip("would ask for permission")
	}
	e := a.lessons[0].Exercises[0]
	e.Title = "Made by a model"
	b, _ := json.Marshal(e)
	s := model(t, func(string) string { return string(b) })
	useModel(a, s.URL)
	do(func() {
		p, err := ai.New(a.aiConfig())
		if err != nil {
			t.Error(err)
			return
		}
		a.learn.make(p, "")
	})
	wait(t, "the exercise was added", func() bool { return len(a.learn.exercises) == 2 && a.learn.tabs.SelectedIndex() == 2 })
	if a.learn.picker.Selected != "Made by a model" || a.learn.practice.task.id != "arrays/reverse-in-place-2" {
		t.Errorf("picked %q, task %q", a.learn.picker.Selected, a.learn.practice.task.id)
	}
	if a.learn.remove.Hidden {
		t.Error("the exercise cannot be deleted")
	}
	shot(t, a, "generated")
}

func TestSettings(t *testing.T) {
	a := start(t, t.TempDir())
	do(func() { a.open("Settings") })
	time.Sleep(300 * time.Millisecond)
	shot(t, a, "settings")
	for _, m := range []style.Mode{style.ModeLight, style.ModeDark} {
		a.save(func(s *store.State) { s.Theme = m })
		do(a.applyTheme)
		do(func() { a.open("Learn"); a.learn.list.Select(1) })
		shot(t, a, "theme-"+string(m))
	}
}
