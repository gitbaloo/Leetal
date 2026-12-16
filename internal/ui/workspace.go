package ui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/gitbaloo/Leetal/internal/editor"
	"github.com/gitbaloo/Leetal/internal/lesson"
	"github.com/gitbaloo/Leetal/internal/runner"
	"github.com/gitbaloo/Leetal/internal/store"
	"github.com/gitbaloo/Leetal/internal/trace"
	"github.com/gitbaloo/Leetal/internal/tutor"
	"github.com/gitbaloo/Leetal/internal/viz"
)

// task is what a workspace is showing: a demo, an exercise, or free play.
type task struct {
	id       string // for drafts
	lesson   string
	exercise *lesson.Exercise
	starter  func(runner.Language) string
}

// workspace is an editor next to a picture of what its program does.
type workspace struct {
	app     *App
	sandbox bool
	object  fyne.CanvasObject

	task    task
	editor  *editor.Editor
	loading bool // the editor is being filled, not typed in

	language *widget.Select
	runBtn   *widget.Button
	checkBtn *widget.Button
	prompt   *widget.RichText
	left     *fyne.Container

	view      *viz.View
	scroll    *container.Scroll
	hint      *fyne.Container // shown instead of an empty picture
	narration *widget.Label
	banner    *fyne.Container
	bannerTxt *widget.Label
	bannerBtn *widget.Button

	player  []fyne.Disableable
	playBtn *widget.Button
	slider  *widget.Slider
	counter *widget.Label
	speed   *widget.Select
	bars    *widget.Check

	tabs    *container.AppTabs
	output  *widget.Label
	stack   *widget.Label
	tests   *fyne.Container
	testTab *container.TabItem

	trace   *trace.Trace
	model   *viz.Model
	report  *trace.Report
	step    int
	playing bool
	timer   *time.Timer
	cancel  context.CancelFunc // of the program being run, or nil
}

var speeds = map[string]time.Duration{"Slow": 1400 * time.Millisecond, "Normal": 700 * time.Millisecond, "Fast": 250 * time.Millisecond}

// newWorkspace builds an empty workspace. The toolbar also gets a menu, unless
// that is nil, and any extra buttons.
func newWorkspace(a *App, menu *widget.Select, extra ...fyne.CanvasObject) *workspace {
	w := &workspace{app: a, editor: editor.New("python"), view: viz.NewView()}
	a.workspaces = append(a.workspaces, w)
	w.editor.OnChanged = w.edited

	var names []string
	for _, l := range runner.Languages {
		names = append(names, l.Name())
	}
	w.language = widget.NewSelect(names, func(s string) { a.setLanguage(runner.ByName(s)) })
	w.runBtn = widget.NewButtonWithIcon("Run", theme.MediaPlayIcon(), w.toggleRun)
	w.runBtn.Importance = widget.HighImportance
	w.checkBtn = widget.NewButtonWithIcon("Check", theme.ConfirmIcon(), w.check)
	w.checkBtn.Importance = widget.SuccessImportance
	w.checkBtn.Hide()
	reset := widget.NewButtonWithIcon("Start over", theme.ViewRefreshIcon(), w.reset)
	tools := &toolbar{most: 300}
	bar := container.New(tools, w.runBtn, w.checkBtn, w.language)
	if menu != nil {
		tools.grow = menu
		bar.Add(menu)
	}
	for _, o := range append(extra, reset) {
		bar.Add(o)
	}

	w.prompt = widget.NewRichText()
	w.prompt.Wrapping = fyne.TextWrapWord
	w.left = container.NewStack()

	w.object = container.NewBorder(container.NewPadded(bar), nil, nil, nil, w.split())
	w.clearTrace()
	return w
}

func (w *workspace) split() fyne.CanvasObject {
	mono := func() *widget.Label {
		l := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
		l.Selectable = true
		return l
	}
	w.narration = widget.NewLabel("")
	w.narration.Wrapping = fyne.TextWrapWord

	hint := widget.NewLabel("Press Run to watch your program, one step at a time.")
	hint.Importance = widget.LowImportance
	hint.Alignment = fyne.TextAlignCenter
	w.hint = container.NewCenter(hint)
	w.scroll = container.NewScroll(w.view)

	w.bannerTxt = widget.NewLabel("")
	w.bannerTxt.Wrapping = fyne.TextWrapWord
	w.bannerTxt.Selectable = true
	w.bannerBtn = widget.NewButton("Show me", func() { w.pause(); w.goTo(len(w.trace.Steps) - 1) })
	w.banner = container.NewBorder(nil, nil, nil, container.NewCenter(w.bannerBtn), w.bannerTxt)
	w.banner.Hide()

	w.output, w.stack = mono(), mono()
	w.tests = container.NewVBox()
	w.testTab = container.NewTabItem("Tests", container.NewVScroll(w.tests))
	w.tabs = container.NewAppTabs(
		container.NewTabItem("Output", container.NewScroll(w.output)),
		container.NewTabItem("Call stack", container.NewScroll(w.stack)),
	)

	top := container.NewBorder(w.banner, container.NewVBox(w.narration, w.controls()), nil, nil, container.NewStack(w.hint, w.scroll))
	right := container.NewVSplit(top, w.tabs)
	right.Offset = 0.74
	all := container.NewHSplit(w.left, right)
	all.Offset = 0.42
	return all
}

func (w *workspace) controls() fyne.CanvasObject {
	button := func(icon fyne.Resource, to func() int) *widget.Button {
		b := widget.NewButtonWithIcon("", icon, func() { w.pause(); w.goTo(to()) })
		w.player = append(w.player, b)
		return b
	}
	first := button(theme.MediaSkipPreviousIcon(), func() int { return 0 })
	back := button(theme.NavigateBackIcon(), func() int { return w.step - 1 })
	w.playBtn = widget.NewButtonWithIcon("", theme.MediaPlayIcon(), w.togglePlay)
	next := button(theme.NavigateNextIcon(), func() int { return w.step + 1 })
	last := button(theme.MediaSkipNextIcon(), func() int { return len(w.trace.Steps) - 1 })

	w.slider = widget.NewSlider(0, 1)
	w.slider.OnChanged = func(v float64) {
		if int(v) != w.step {
			w.pause()
			w.goTo(int(v))
		}
	}
	w.player = append(w.player, w.playBtn, w.slider)
	w.counter = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
	w.speed = widget.NewSelect([]string{"Slow", "Normal", "Fast"}, nil)
	w.speed.SetSelected("Normal")
	w.bars = widget.NewCheck("Bars", func(bool) { w.draw() })
	w.bars.SetChecked(true)
	return container.NewBorder(nil, nil,
		container.NewHBox(first, back, w.playBtn, next, last),
		container.NewHBox(w.counter, w.speed, w.bars),
		w.slider)
}

// ---- what is being worked on

// load switches to another task.
func (w *workspace) load(t task) {
	w.task = t
	w.reload()
}

func (w *workspace) draftKey() string { return store.DraftKey(w.task.id, w.app.language()) }

// reload fills the editor for the current task and language.
func (w *workspace) reload() {
	lang := w.app.language()
	w.halt()
	w.loading = true
	w.language.SetSelected(lang.Name())
	w.editor.SetLanguage(string(lang))
	if w.task.starter != nil {
		code := w.app.drafts.get(w.draftKey())
		if code == "" {
			code = w.task.starter(lang)
		}
		w.editor.SetText(code)
	}
	w.loading = false
	w.clearTrace()
	w.showReport(nil)

	w.left.Objects = []fyne.CanvasObject{w.editor}
	w.checkBtn.Hide()
	w.tabs.Items = w.tabs.Items[:2]
	if e := w.task.exercise; e != nil {
		w.prompt.ParseMarkdown("### " + e.Title + "\n\n" + e.Prompt)
		split := container.NewVSplit(container.NewVScroll(w.prompt), w.editor)
		split.Offset = 0.28
		w.left.Objects = []fyne.CanvasObject{split}
		w.checkBtn.Show()
		w.tabs.Items = append(w.tabs.Items, w.testTab)
	}
	w.tabs.SelectIndex(0)
	w.tabs.Refresh()
	w.left.Refresh()
	w.app.tutor.refresh()
}

func (w *workspace) edited(code string) {
	if w.loading {
		return
	}
	if code == w.task.starter(w.app.language()) {
		code = "" // nothing worth remembering
	}
	w.app.drafts.set(w.draftKey(), code)
	if w.trace != nil {
		w.pause()
		w.editor.SetActiveLine(0)
		w.banner.Hide()
		w.enable(false)
		w.narration.SetText("The code has changed. Run it again to update the picture.")
	}
}

func (w *workspace) reset() {
	dialog.ShowConfirm("Start over?", "This replaces your code with the original.", func(yes bool) {
		if yes {
			w.app.drafts.set(w.draftKey(), "")
			w.reload()
		}
	}, w.app.win)
}

// setCode replaces the program, as when an example is chosen.
func (w *workspace) setCode(code string) {
	w.halt()
	w.editor.SetText(code)
	w.clearTrace()
}

// ---- running

// start runs work in the background and hands its result to done, unless the
// run was stopped in the meantime.
func (w *workspace) start(work func(context.Context) (func(), error)) {
	w.halt()
	ctx, cancel := context.WithCancel(w.app.ctx)
	w.cancel = cancel
	w.runBtn.SetText("Stop")
	w.runBtn.SetIcon(theme.MediaStopIcon())
	w.checkBtn.Disable()
	w.editor.SetErrorLine(0)
	go func() {
		done, err := work(ctx)
		fyne.Do(func() {
			if ctx.Err() != nil {
				return // halt has already tidied up
			}
			w.halt()
			if err != nil {
				w.showBanner(err.Error(), false)
				return
			}
			done()
		})
	}()
}

// halt stops whatever is running.
func (w *workspace) halt() {
	w.pause()
	if w.cancel != nil {
		w.cancel()
		w.cancel = nil
	}
	w.runBtn.SetText("Run")
	w.runBtn.SetIcon(theme.MediaPlayIcon())
	w.checkBtn.Enable()
}

func (w *workspace) toggleRun() {
	if w.cancel != nil {
		w.halt()
		return
	}
	call := ""
	if w.task.exercise != nil {
		// On its own an exercise only defines a function, so show its first test.
		call = w.task.exercise.In(w.app.language()).Tests[0].Call
	}
	w.run(call)
}

// run records the program and shows its first step.
func (w *workspace) run(call string) {
	code, lang := w.editor.Text(), w.app.language()
	w.start(func(ctx context.Context) (func(), error) {
		tr, err := w.app.runner.Trace(ctx, lang, code, call)
		if err != nil {
			return nil, err
		}
		model := viz.NewModel(tr, code)
		return func() { w.showTrace(tr, model) }, nil
	})
}

// check runs the exercise's tests.
func (w *workspace) check() {
	e := w.task.exercise
	if e == nil {
		return
	}
	code, lang, key := w.editor.Text(), w.app.language(), w.draftKey()
	cases := e.In(lang).Tests
	w.start(func(ctx context.Context) (func(), error) {
		report, err := w.app.runner.Check(ctx, lang, code, cases)
		if err != nil {
			return nil, err
		}
		return func() {
			w.clearTrace()
			w.showReport(report)
			w.tabs.Select(w.testTab)
			if len(report.Problems) > 0 {
				w.showProblems(report.Problems)
			}
			if report.Passed(len(cases)) {
				w.app.save(func(s *store.State) { s.Solved[key] = true })
				w.app.learn.refreshList()
			}
		}, nil
	})
}

// ---- showing a run

func (w *workspace) clearTrace() {
	w.pause()
	w.trace, w.model, w.step = nil, nil, 0
	w.view.SetScene(viz.Scene{})
	w.hint.Show()
	w.narration.SetText("")
	w.banner.Hide()
	w.output.SetText("")
	w.stack.SetText("")
	w.counter.SetText("")
	w.enable(false)
}

func (w *workspace) enable(on bool) {
	for _, o := range w.player {
		if on {
			o.Enable()
		} else {
			o.Disable()
		}
	}
}

func (w *workspace) showTrace(tr *trace.Trace, model *viz.Model) {
	w.clearTrace()
	w.trace, w.model = tr, model
	w.output.SetText(tr.Output)
	switch {
	case len(tr.Problems) > 0:
		w.showProblems(tr.Problems)
	case tr.Notice != "":
		w.showBanner(tr.Notice, false)
	}
	if len(tr.Steps) == 0 {
		return
	}
	w.hint.Hide()
	w.enable(true)
	w.slider.Max = float64(max(1, len(tr.Steps)-1))
	w.scroll.ScrollToTop()
	w.step = -1
	w.goTo(0)
}

func (w *workspace) showProblems(ps []trace.Problem) {
	var lines []string
	first := 0
	for _, p := range ps {
		if p.Line > 0 {
			if first == 0 {
				first = p.Line
			}
			lines = append(lines, fmt.Sprintf("Line %d: %s", p.Line, p.Message))
		} else {
			lines = append(lines, p.Message)
		}
	}
	if len(lines) > 4 {
		lines = append(lines[:4], fmt.Sprintf("… and %d more", len(lines)-4))
	}
	w.showBanner(strings.Join(lines, "\n"), w.trace != nil && len(w.trace.Steps) > 1)
	w.editor.SetErrorLine(first)
}

func (w *workspace) showBanner(text string, jump bool) {
	w.bannerTxt.Importance = widget.DangerImportance
	if w.trace != nil && len(w.trace.Problems) == 0 {
		w.bannerTxt.Importance = widget.WarningImportance
	}
	w.bannerTxt.SetText(text)
	w.bannerBtn.Hidden = !jump
	w.banner.Show()
	w.banner.Refresh()
}

// goTo shows a step.
func (w *workspace) goTo(i int) {
	if w.trace == nil || len(w.trace.Steps) == 0 || w.slider.Disabled() {
		return
	}
	i = min(max(i, 0), len(w.trace.Steps)-1)
	if i == w.step {
		return
	}
	w.step = i
	s := &w.trace.Steps[i]
	w.slider.Value = float64(i) // without calling OnChanged
	w.slider.Refresh()
	total := strconv.Itoa(len(w.trace.Steps))
	w.counter.SetText(fmt.Sprintf("%*d/%s", len(total), i+1, total)) // always equally wide
	w.narration.SetText(w.model.Narrate(i))
	w.output.SetText(s.Output)
	if i == len(w.trace.Steps)-1 {
		w.output.SetText(w.trace.Output)
	}
	w.stack.SetText(w.model.Stack(i))
	w.editor.SetActiveLine(s.Line)
	w.draw()
}

func (w *workspace) draw() {
	if w.model != nil {
		w.view.SetScene(w.model.Scene(w.step, viz.Options{Bars: w.bars.Checked}))
		w.scroll.Refresh()
	}
}

func (w *workspace) togglePlay() {
	if w.playing {
		w.pause()
		return
	}
	if w.trace == nil {
		return
	}
	if w.step >= len(w.trace.Steps)-1 {
		w.goTo(0)
	}
	w.playing = true
	w.playBtn.SetIcon(theme.MediaPauseIcon())
	w.tick()
}

func (w *workspace) tick() {
	w.timer = time.AfterFunc(speeds[w.speed.Selected], func() {
		fyne.Do(func() {
			if !w.playing {
				return
			}
			w.goTo(w.step + 1)
			if w.step >= len(w.trace.Steps)-1 {
				w.pause()
				return
			}
			w.tick()
		})
	})
}

func (w *workspace) pause() {
	if !w.playing {
		return
	}
	w.playing = false
	w.timer.Stop()
	w.playBtn.SetIcon(theme.MediaPlayIcon())
}

// showReport lists the test results; nil shows the tests before they have run.
func (w *workspace) showReport(r *trace.Report) {
	w.report = r
	w.tests.RemoveAll()
	e := w.task.exercise
	if e == nil {
		return
	}
	cases := e.In(w.app.language()).Tests
	if r.Passed(len(cases)) {
		done := widget.NewLabel("All tests pass. Well done!")
		done.Importance = widget.SuccessImportance
		done.TextStyle.Bold = true
		w.tests.Add(done)
	}
	results := map[int]trace.CaseResult{}
	if r != nil {
		for _, c := range r.Cases {
			results[c.Index] = c
		}
	}
	for i, c := range cases {
		var icon fyne.Resource = theme.RadioButtonIcon()
		importance, detail := widget.MediumImportance, "should give "+c.Want
		if got, ran := results[i]; ran {
			switch {
			case got.Pass:
				icon, importance, detail = theme.NewSuccessThemedResource(theme.ConfirmIcon()), widget.SuccessImportance, "gave "+c.Want
			case got.Error != "":
				icon, importance, detail = theme.NewErrorThemedResource(theme.CancelIcon()), widget.DangerImportance, got.Error
			default:
				icon, importance, detail = theme.NewErrorThemedResource(theme.CancelIcon()), widget.DangerImportance, "gave "+got.Got+", should give "+got.Want
			}
		}
		call := widget.NewLabelWithStyle(c.Call, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
		call.Truncation = fyne.TextTruncateEllipsis
		note := widget.NewLabel(detail)
		note.Importance = importance
		note.Wrapping = fyne.TextWrapWord
		watch := widget.NewButtonWithIcon("Watch", theme.VisibilityIcon(), func() { w.run(c.Call) })
		w.tests.Add(container.NewBorder(nil, nil, widget.NewIcon(icon), container.NewCenter(watch), container.NewVBox(call, note)))
		w.tests.Add(canvas.NewLine(theme.Color(theme.ColorNameSeparator)))
	}
	w.tests.Refresh()
}

// screen describes the workspace to the tutor.
func (w *workspace) screen() tutor.Screen {
	s := tutor.Screen{
		Lesson: w.task.lesson, Exercise: w.task.exercise, Language: w.app.language(),
		Code: w.editor.Text(), Report: w.report,
	}
	if w.trace != nil {
		s.Problems, s.Output = w.trace.Problems, w.trace.Output
		if len(w.trace.Steps) > 0 {
			s.Step = fmt.Sprintf("Step %d of %d. %s\n%s", w.step+1, len(w.trace.Steps), w.model.Narrate(w.step), w.model.Stack(w.step))
		}
	}
	return s
}

// quiet reports whether an error only means that something was stopped.
func quiet(err error) bool { return errors.Is(err, context.Canceled) }
