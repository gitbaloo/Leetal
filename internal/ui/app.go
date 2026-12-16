// Package ui is Leetal's window: its pages, and the workspace they share.
package ui

import (
	"context"
	"slices"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/gitbaloo/Leetal/assets"
	"github.com/gitbaloo/Leetal/internal/ai"
	"github.com/gitbaloo/Leetal/internal/lesson"
	"github.com/gitbaloo/Leetal/internal/runner"
	"github.com/gitbaloo/Leetal/internal/store"
	"github.com/gitbaloo/Leetal/internal/style"
)

// App is the running program. Its methods must be called on the UI goroutine.
type App struct {
	fyne     fyne.App
	win      fyne.Window
	store    *store.Store
	keys     *ai.Keys
	runner   *runner.Runner
	lessons  []*lesson.Lesson
	examples []lesson.Example

	// ctx ends when the window closes, which stops programs and AI requests.
	ctx  context.Context
	stop context.CancelFunc

	drafts     *drafts
	workspaces []*workspace
	active     *workspace // the one that shortcuts and the tutor act on
	tutor      *tutorPanel

	pages   map[string]fyne.CanvasObject
	buttons map[string]*widget.Button
	stage   *fyne.Container // holds the current page
	body    *fyne.Container // holds the stage, with or without the tutor
	learn   *learnPage
}

// New builds the app. Its state is kept in dataDir, and files that can be made
// again in cacheDir.
func New(f fyne.App, dataDir, cacheDir string) (*App, error) {
	a := &App{fyne: f, keys: ai.NewKeys(), runner: runner.New(cacheDir), buttons: map[string]*widget.Button{}}
	var err error
	if a.lessons, err = lesson.All(); err != nil {
		return nil, err
	}
	if a.examples, err = lesson.Examples(); err != nil {
		return nil, err
	}
	var damaged error
	a.store, damaged = store.Open(dataDir)
	a.ctx, a.stop = context.WithCancel(context.Background())
	a.drafts = &drafts{store: a.store, pending: map[string]string{}}

	a.applyTheme()
	f.SetIcon(assets.Icon)
	a.win = f.NewWindow("Leetal")
	a.win.Resize(fyne.NewSize(1360, 860))
	a.win.SetMaster()
	a.win.SetOnClosed(func() {
		a.stop()
		a.drafts.flush()
	})

	a.tutor = newTutorPanel(a)
	a.learn = newLearnPage(a)
	sandbox := newSandboxPage(a)
	a.pages = map[string]fyne.CanvasObject{
		"Learn": a.learn.object, "Sandbox": sandbox.object, "Settings": newSettingsPage(a),
	}
	a.stage = container.NewStack()
	a.body = container.NewStack(a.stage)
	a.win.SetContent(container.NewBorder(nil, nil, a.navigation(sandbox), nil, a.body))
	a.shortcuts()
	a.open("Learn")
	f.Settings().AddListener(func(fyne.Settings) {
		fyne.Do(func() {
			for _, w := range a.workspaces {
				w.showReport(w.report) // its icons are made once, in the colours of the theme
			}
		})
	})
	if damaged != nil {
		dialog.ShowError(damaged, a.win)
	}
	return a, nil
}

// Run shows the window and returns when it is closed.
func (a *App) Run() { a.win.ShowAndRun() }

func (a *App) applyTheme() {
	var mode style.Mode
	a.store.Read(func(s *store.State) { mode = s.Theme })
	a.fyne.Settings().SetTheme(&style.Theme{Mode: mode})
}

func (a *App) navigation(sandbox *sandboxPage) fyne.CanvasObject {
	logo := canvas.NewImageFromResource(assets.Icon)
	logo.FillMode = canvas.ImageFillContain
	logo.SetMinSize(fyne.NewSquareSize(56))
	button := func(name string, icon fyne.Resource, fn func()) *widget.Button {
		b := widget.NewButtonWithIcon(name, icon, fn)
		b.Alignment = widget.ButtonAlignLeading
		b.Importance = widget.LowImportance
		return b
	}
	for name, icon := range map[string]fyne.Resource{
		"Learn": theme.DocumentIcon(), "Sandbox": theme.ComputerIcon(), "Settings": theme.SettingsIcon(),
	} {
		a.buttons[name] = button(name, icon, func() { a.open(name) })
	}
	a.buttons["Tutor"] = button("AI tutor", theme.QuestionIcon(), func() { a.showTutor(!a.tutor.shown) })
	rail := container.NewVBox(
		container.NewPadded(logo), a.buttons["Learn"], a.buttons["Sandbox"], widget.NewSeparator(), a.buttons["Tutor"],
	)
	return container.NewHBox(container.NewPadded(container.NewBorder(rail, a.buttons["Settings"], nil, nil)), widget.NewSeparator())
}

func (a *App) open(name string) {
	for _, page := range []string{"Learn", "Sandbox", "Settings"} {
		b := a.buttons[page]
		b.Importance = widget.LowImportance
		if page == name {
			b.Importance = widget.HighImportance
		}
		b.Refresh()
	}
	for _, w := range a.workspaces {
		w.pause()
	}
	a.stage.Objects = []fyne.CanvasObject{a.pages[name]}
	a.stage.Refresh()
	switch name {
	case "Learn":
		a.active = a.learn.visible()
	case "Sandbox":
		a.active = a.workspaces[slices.IndexFunc(a.workspaces, func(w *workspace) bool { return w.sandbox })]
	}
	a.tutor.refresh()
}

func (a *App) showTutor(show bool) {
	a.tutor.shown = show
	a.buttons["Tutor"].Importance = widget.LowImportance
	if show {
		a.buttons["Tutor"].Importance = widget.MediumImportance
		split := container.NewHSplit(a.stage, a.tutor.object)
		split.Offset = 0.74
		a.body.Objects = []fyne.CanvasObject{split}
	} else {
		a.body.Objects = []fyne.CanvasObject{a.stage}
	}
	a.buttons["Tutor"].Refresh()
	a.body.Refresh()
	a.tutor.refresh()
}

// shortcuts work both in the window and in the editors, which would otherwise
// keep them to themselves.
func (a *App) shortcuts() {
	on := func(key fyne.KeyName, mod fyne.KeyModifier, fn func(*workspace)) {
		s := &desktop.CustomShortcut{KeyName: key, Modifier: mod}
		run := func() {
			if a.active != nil {
				fn(a.active)
			}
		}
		a.win.Canvas().AddShortcut(s, func(fyne.Shortcut) { run() })
		for _, w := range a.workspaces {
			w.editor.AddShortcut(s, run)
		}
	}
	on(fyne.KeyReturn, fyne.KeyModifierShortcutDefault, func(w *workspace) { w.toggleRun() })
	on(fyne.KeyRight, fyne.KeyModifierAlt, func(w *workspace) { w.pause(); w.goTo(w.step + 1) })
	on(fyne.KeyLeft, fyne.KeyModifierAlt, func(w *workspace) { w.pause(); w.goTo(w.step - 1) })
}

func (a *App) language() (l runner.Language) {
	a.store.Read(func(s *store.State) { l = s.Language })
	return l
}

// setLanguage switches every page at once.
func (a *App) setLanguage(l runner.Language) {
	if l == a.language() {
		return
	}
	a.save(func(s *store.State) { s.Language = l })
	for _, w := range a.workspaces {
		w.reload()
	}
}

func (a *App) save(fn func(*store.State)) {
	if err := a.store.Update(fn); err != nil {
		dialog.ShowError(err, a.win)
	}
}

// aiConfig returns the settings for the chosen vendor.
func (a *App) aiConfig() ai.Config {
	var c ai.Config
	a.store.Read(func(s *store.State) {
		c = ai.Config{Kind: s.Provider, Model: s.Models[s.Provider]}
		if s.Provider == ai.Custom {
			c.BaseURL = s.BaseURL
		}
	})
	c.Key, _ = a.keys.Get(c.Kind)
	return c
}

// drafts saves what the learner types, a moment after they stop typing.
type drafts struct {
	store   *store.Store
	mu      sync.Mutex
	pending map[string]string
	timer   *time.Timer
}

func (d *drafts) set(key, code string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pending[key] = code
	if d.timer != nil {
		d.timer.Stop()
	}
	d.timer = time.AfterFunc(700*time.Millisecond, d.flush)
}

// get returns a saved draft, or "" if there is none.
func (d *drafts) get(key string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if code, ok := d.pending[key]; ok {
		return code
	}
	code := ""
	d.store.Read(func(s *store.State) { code = s.Drafts[key] })
	return code
}

func (d *drafts) flush() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.pending) == 0 {
		return
	}
	err := d.store.Update(func(s *store.State) {
		for k, v := range d.pending {
			if v == "" {
				delete(s.Drafts, k)
			} else {
				s.Drafts[k] = v
			}
		}
	})
	if err != nil {
		fyne.LogError("could not save your code", err)
		return // keep it pending for the next attempt
	}
	clear(d.pending)
}
