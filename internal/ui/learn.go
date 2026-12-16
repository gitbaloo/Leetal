package ui

import (
	"context"
	"errors"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/gitbaloo/Leetal/internal/ai"
	"github.com/gitbaloo/Leetal/internal/lesson"
	"github.com/gitbaloo/Leetal/internal/runner"
	"github.com/gitbaloo/Leetal/internal/store"
	"github.com/gitbaloo/Leetal/internal/tutor"
)

// learnPage lists the lessons. Each has something to read, a demo to watch, and
// exercises to solve.
type learnPage struct {
	app    *App
	object fyne.CanvasObject

	list     *widget.List
	current  *lesson.Lesson
	title    *widget.Label
	summary  *widget.Label
	body     *widget.RichText
	reading  *container.Scroll
	tabs     *container.AppTabs
	demo     *workspace
	practice *workspace

	exercises []lesson.Exercise
	picker    *widget.Select
	remove    *widget.Button
}

func newLearnPage(a *App) *learnPage {
	p := &learnPage{app: a}

	p.title = widget.NewLabel("")
	p.title.SizeName = theme.SizeNameHeadingText
	p.title.TextStyle.Bold = true
	p.summary = widget.NewLabel("")
	p.summary.Importance = widget.LowImportance
	p.body = widget.NewRichText()
	p.body.Wrapping = fyne.TextWrapWord
	p.reading = container.NewVScroll(container.New(&column{width: 760}, p.body))

	p.demo = newWorkspace(a, nil)
	p.picker = widget.NewSelect(nil, func(string) { p.openExercise(p.picker.SelectedIndex()) })
	generate := widget.NewButtonWithIcon("New with AI", theme.ContentAddIcon(), p.generate)
	p.remove = widget.NewButtonWithIcon("", theme.DeleteIcon(), p.removeExercise)
	p.practice = newWorkspace(a, p.picker, p.remove, generate)

	p.tabs = container.NewAppTabs(
		container.NewTabItemWithIcon("Read", theme.DocumentIcon(), p.reading),
		container.NewTabItemWithIcon("Watch", theme.VisibilityIcon(), p.demo.object),
		container.NewTabItemWithIcon("Practice", theme.DocumentCreateIcon(), p.practice.object),
	)
	p.tabs.OnSelected = func(*container.TabItem) {
		p.demo.pause()
		p.practice.pause()
		a.active = p.visible()
		a.tutor.refresh()
	}

	p.list = widget.NewList(
		func() int { return len(a.lessons) },
		func() fyne.CanvasObject {
			return container.NewBorder(nil, nil, nil, widget.NewIcon(nil), widget.NewLabel(""))
		},
		func(i widget.ListItemID, o fyne.CanvasObject) {
			row := o.(*fyne.Container)
			row.Objects[0].(*widget.Label).SetText(a.lessons[i].Title)
			icon := theme.RadioButtonIcon()
			if p.solved(a.lessons[i]) {
				icon = theme.NewSuccessThemedResource(theme.RadioButtonCheckedIcon())
			}
			row.Objects[1].(*widget.Icon).SetResource(icon)
		},
	)
	p.list.OnSelected = func(i widget.ListItemID) { p.openLesson(a.lessons[i]) }

	head := container.NewVBox(p.title, p.summary)
	side := container.New(&fixedWidth{width: 220}, p.list)
	p.object = container.NewBorder(nil, nil, container.NewHBox(side, widget.NewSeparator()), nil,
		container.NewBorder(head, nil, nil, nil, p.tabs))
	// The tutor panel reads the active workspace, so a lesson is opened only now.
	p.list.Select(0)
	return p
}

// visible returns the workspace on the open tab; the text has none.
func (p *learnPage) visible() *workspace {
	switch p.tabs.SelectedIndex() {
	case 1:
		return p.demo
	case 2:
		return p.practice
	}
	return nil
}

// solved reports whether every built-in exercise is solved in any language.
func (p *learnPage) solved(l *lesson.Lesson) bool {
	all := len(l.Exercises) > 0
	p.app.store.Read(func(s *store.State) {
		for _, e := range l.Exercises {
			one := false
			for _, lang := range runner.Languages {
				one = one || s.Solved[store.DraftKey(l.ID+"/"+e.ID, lang)]
			}
			all = all && one
		}
	})
	return all
}

func (p *learnPage) refreshList() { p.list.Refresh() }

func (p *learnPage) openLesson(l *lesson.Lesson) {
	p.current = l
	p.title.SetText(l.Title)
	p.summary.SetText(l.Summary)
	p.body.ParseMarkdown(l.Body)
	p.reading.ScrollToTop()
	p.demo.load(task{id: "demo/" + l.ID, lesson: l.Title, starter: l.Demo.In})
	p.loadExercises(0)
	p.tabs.SelectIndex(0)
}

// loadExercises fills the picker and opens one exercise.
func (p *learnPage) loadExercises(open int) {
	extra, err := p.app.store.Exercises(p.current.ID)
	if err != nil {
		fyne.LogError("some exercises could not be read", err)
	}
	p.exercises = append(append([]lesson.Exercise{}, p.current.Exercises...), extra...)
	var titles []string
	for _, e := range p.exercises {
		titles = append(titles, e.Title)
	}
	p.picker.ClearSelected()
	p.picker.SetOptions(titles)
	p.picker.SetSelectedIndex(min(open, len(titles)-1))
}

func (p *learnPage) openExercise(i int) {
	if i < 0 || i >= len(p.exercises) {
		return
	}
	e := &p.exercises[i]
	p.remove.Hidden = !e.Generated
	p.remove.Refresh()
	p.practice.load(task{
		id: p.current.ID + "/" + e.ID, lesson: p.current.Title, exercise: e,
		starter: func(l runner.Language) string { return e.In(l).Starter },
	})
}

func (p *learnPage) removeExercise() {
	i := p.picker.SelectedIndex()
	if i < 0 || !p.exercises[i].Generated {
		return
	}
	e, l := p.exercises[i], p.current
	dialog.ShowConfirm("Delete exercise?", "“"+e.Title+"” and your solution to it will be gone.", func(yes bool) {
		if !yes {
			return
		}
		if err := p.app.store.RemoveExercise(l.ID, e.ID); err != nil {
			dialog.ShowError(err, p.app.win)
			return
		}
		for _, lang := range runner.Languages {
			key := store.DraftKey(l.ID+"/"+e.ID, lang)
			p.app.drafts.set(key, "")
			p.app.save(func(s *store.State) { delete(s.Solved, key) })
		}
		p.loadExercises(0)
	}, p.app.win)
}

// generate asks the AI for another exercise.
func (p *learnPage) generate() {
	provider, err := ai.New(p.app.aiConfig())
	if err != nil {
		p.app.explainAI(err)
		return
	}
	wish := widget.NewMultiLineEntry()
	wish.SetPlaceHolder("For example: something a bit harder, or about sorting names")
	wish.Wrapping = fyne.TextWrapWord
	about := widget.NewLabel("The AI writes the exercise in Python and C#. Leetal then runs its solution against its own tests, and only adds it if everything works.")
	about.Wrapping = fyne.TextWrapWord
	ask := dialog.NewCustomConfirm("New exercise: "+p.current.Title, "Create", "Cancel",
		container.NewVBox(about, widget.NewLabel("What would you like to practise? (optional)"), wish),
		func(yes bool) {
			if yes {
				p.make(provider, wish.Text)
			}
		}, p.app.win)
	ask.Resize(fyne.NewSize(520, 300))
	ask.Show()
}

func (p *learnPage) make(provider ai.Provider, wish string) {
	ctx, cancel := context.WithCancel(p.app.ctx)
	status := widget.NewLabel("Writing an exercise…")
	wait := dialog.NewCustom("New exercise", "Cancel", container.NewVBox(status, widget.NewProgressBarInfinite()), p.app.win)
	wait.SetOnClosed(cancel)
	wait.Resize(fyne.NewSize(380, 160))
	wait.Show()

	l, taken := p.current, p.exercises
	m := &tutor.Maker{Provider: provider, Runner: p.app.runner, Progress: func(s string) {
		fyne.Do(func() { status.SetText(s) })
	}}
	go func() {
		if !p.app.runner.Isolated() {
			m.Allow = func(code string) bool { return p.app.allowCode(ctx, code) }
		}
		e, err := m.Make(ctx, l, taken, wish)
		if err == nil {
			err = p.app.store.AddExercise(l.ID, e)
		}
		fyne.Do(func() {
			cancelled := ctx.Err() != nil
			wait.Hide()
			if cancelled || quiet(err) || errors.Is(err, tutor.ErrNotAllowed) {
				return
			}
			if err != nil {
				dialog.ShowError(err, p.app.win)
				return
			}
			if p.current != l {
				return // it is there when the learner comes back to that lesson
			}
			p.loadExercises(0)
			for i := range p.exercises {
				if p.exercises[i].ID == e.ID {
					p.picker.SetSelectedIndex(i)
				}
			}
			p.tabs.SelectIndex(2)
		})
	}()
}

// allowCode shows code written by an AI and waits for permission to run it. It
// must not be called on the UI goroutine.
func (a *App) allowCode(ctx context.Context, code string) bool {
	answer := make(chan bool, 1)
	fyne.Do(func() {
		warning := widget.NewLabel("Leetal has no sandbox on this computer, so the code below can do anything that you can do. Only continue if it looks harmless.")
		warning.Wrapping = fyne.TextWrapWord
		warning.Importance = widget.WarningImportance
		text := widget.NewLabelWithStyle(strings.TrimSpace(code), fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
		d := dialog.NewCustomConfirm("Run this code from the AI?", "Run it", "Don’t run", container.NewBorder(warning, nil, nil, nil, container.NewScroll(text)),
			func(yes bool) { answer <- yes }, a.win)
		d.Resize(fyne.NewSize(720, 560))
		d.Show()
	})
	select {
	case yes := <-answer:
		return yes
	case <-ctx.Done():
		return false
	}
}

// explainAI tells the learner why the AI cannot be used and where to fix it.
func (a *App) explainAI(err error) {
	text := err.Error()
	if errors.Is(err, ai.ErrNoKey) {
		text = "Add an API key in Settings to use AI features. Everything else works without one."
	}
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustomConfirm("AI is not set up", "Open settings", "Not now", label, func(yes bool) {
		if yes {
			a.open("Settings")
		}
	}, a.win)
	d.Resize(fyne.NewSize(420, 180))
	d.Show()
}

// column keeps text from becoming too wide to read comfortably.
type column struct{ width float32 }

func (c *column) Layout(objs []fyne.CanvasObject, s fyne.Size) {
	for _, o := range objs {
		o.Move(fyne.NewPos(0, 0))
		o.Resize(fyne.NewSize(min(s.Width, c.width), s.Height))
	}
}

func (c *column) MinSize(objs []fyne.CanvasObject) fyne.Size {
	s := fyne.NewSize(0, 0)
	for _, o := range objs {
		s = s.Max(o.MinSize())
	}
	return s
}

// toolbar lays its items out from left to right. One of them, if it is there,
// grows to take some of the space that is left.
type toolbar struct {
	grow fyne.CanvasObject
	most float32
}

func (b *toolbar) Layout(objs []fyne.CanvasObject, s fyne.Size) {
	spare := max(0, s.Width-b.MinSize(objs).Width)
	x := float32(0)
	for _, o := range objs {
		if !o.Visible() {
			continue
		}
		w := o.MinSize().Width
		if o == b.grow {
			w = max(w, min(b.most, w+spare))
		}
		o.Move(fyne.NewPos(x, 0))
		o.Resize(fyne.NewSize(w, s.Height))
		x += w + theme.Padding()
	}
}

func (b *toolbar) MinSize(objs []fyne.CanvasObject) fyne.Size {
	return layout.NewHBoxLayout().MinSize(objs)
}

// fixedWidth gives a list, which has no natural width, a certain one.
type fixedWidth struct{ width float32 }

func (f *fixedWidth) Layout(objs []fyne.CanvasObject, s fyne.Size) {
	for _, o := range objs {
		o.Resize(s)
	}
}

func (f *fixedWidth) MinSize(objs []fyne.CanvasObject) fyne.Size {
	h := float32(0)
	for _, o := range objs {
		h = max(h, o.MinSize().Height)
	}
	return fyne.NewSize(f.width, h)
}
