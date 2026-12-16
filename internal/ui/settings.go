package ui

import (
	"context"
	"net/url"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/gitbaloo/Leetal/internal/ai"
	"github.com/gitbaloo/Leetal/internal/runner"
	"github.com/gitbaloo/Leetal/internal/store"
	"github.com/gitbaloo/Leetal/internal/style"
)

func newSettingsPage(a *App) fyne.CanvasObject {
	return container.NewVScroll(container.NewPadded(container.New(&column{width: 720}, container.NewVBox(
		heading("AI"), newAISettings(a).object,
		heading("Languages"), languageSettings(a),
		heading("Appearance"), appearanceSettings(a),
	))))
}

func heading(text string) fyne.CanvasObject {
	l := widget.NewLabel(text)
	l.SizeName = theme.SizeNameSubHeadingText
	l.TextStyle.Bold = true
	return l
}

func wrapped(text string, importance widget.Importance) *widget.Label {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord
	l.Importance = importance
	return l
}

// aiSettings chooses a vendor, a key and a model.
type aiSettings struct {
	app    *App
	object fyne.CanvasObject

	kind        ai.Kind
	address     *widget.Entry
	addressName *widget.Label
	key         *widget.Entry
	link        *widget.Hyperlink
	model       *widget.SelectEntry
	status      *widget.Label
	request     int // counts requests, so that a late answer is ignored
}

func newAISettings(a *App) *aiSettings {
	s := &aiSettings{app: a}
	var names []string
	for _, v := range ai.Vendors {
		names = append(names, v.Name)
	}
	s.address = widget.NewEntry()
	s.address.SetPlaceHolder("http://localhost:11434/v1")
	s.key = widget.NewPasswordEntry()
	s.key.OnSubmitted = func(string) { s.save() }
	s.link = widget.NewHyperlink("Get a key", nil)
	s.model = widget.NewSelectEntry(nil)
	s.model.OnChanged = func(m string) {
		a.save(func(d *store.State) { d.Models[s.kind] = strings.TrimSpace(m) })
		a.tutor.refresh()
	}
	s.status = wrapped("", widget.LowImportance)
	vendor := widget.NewSelect(names, nil)
	save := widget.NewButtonWithIcon("Save and connect", theme.ConfirmIcon(), s.save)
	save.Importance = widget.HighImportance
	forget := widget.NewButtonWithIcon("Remove key", theme.DeleteIcon(), s.forget)

	name := func(text string) *widget.Label {
		return widget.NewLabelWithStyle(text, fyne.TextAlignTrailing, fyne.TextStyle{Bold: true})
	}
	s.addressName = name("Address")
	form := container.New(layout.NewFormLayout(),
		name("Service"), vendor,
		s.addressName, s.address,
		name("API key"), container.NewBorder(nil, nil, nil, s.link, s.key),
		name("Model"), s.model,
	)
	s.object = container.NewVBox(
		wrapped("Used by the tutor and to make new exercises. You pay the service you choose directly. Your key is kept in your system’s keychain.", widget.LowImportance),
		form, container.NewHBox(save, forget), s.status,
	)
	vendor.OnChanged = func(string) { s.choose(ai.Vendors[vendor.SelectedIndex()]) }
	var now ai.Kind
	a.store.Read(func(d *store.State) { now = d.Provider })
	vendor.SetSelected(ai.VendorOf(now).Name)
	return s
}

func (s *aiSettings) say(text string, importance widget.Importance) {
	s.status.Importance = importance
	s.status.SetText(text)
}

func (s *aiSettings) choose(v ai.Vendor) {
	s.request++
	s.kind = v.Kind
	model, address := "", ""
	s.app.save(func(d *store.State) {
		d.Provider = v.Kind
		model, address = d.Models[v.Kind], d.BaseURL
	})
	if model == "" {
		model = v.Suggested
	}
	s.model.SetOptions(nil)
	s.model.SetText(model)
	s.address.SetText(address)
	s.address.Hide()
	s.addressName.Hide()
	s.link.Hide()
	if v.Kind == ai.Custom {
		s.address.Show()
		s.addressName.Show()
	} else if u, err := url.Parse(v.KeysURL); err == nil {
		s.link.SetURL(u)
		s.link.Show()
	}
	s.key.SetText("")
	s.describeKey()
	s.app.tutor.refresh()
}

// describeKey says whether there is a key, without ever showing it.
func (s *aiSettings) describeKey() {
	_, from := s.app.keys.Get(s.kind)
	hint, note := "Paste your key here", "No key yet."
	switch from {
	case ai.FromKeychain:
		hint, note = "A key is saved. Paste another to replace it", "Ready. The key is in your system’s keychain."
	case ai.FromMemory:
		hint, note = "A key is in use. Paste another to replace it", "No keychain was found, so the key is only remembered until you close Leetal."
	case ai.FromEnvironment:
		hint, note = "Paste a key to use instead", "Using the key from the environment variable "+ai.VendorOf(s.kind).EnvKey+"."
	default:
		if s.kind == ai.Custom {
			hint, note = "Only if the server needs one", "Enter the server’s address."
		}
	}
	s.key.SetPlaceHolder(hint)
	s.say(note, widget.LowImportance)
}

// save stores what was entered and lists the models, which also proves that
// the key works.
func (s *aiSettings) save() {
	if key := strings.TrimSpace(s.key.Text); key != "" {
		if _, err := s.app.keys.Set(s.kind, key); err != nil {
			s.say(sentence(err.Error()), widget.DangerImportance)
			return
		}
		s.key.SetText("")
	}
	if s.kind == ai.Custom {
		s.app.save(func(d *store.State) { d.BaseURL = strings.TrimSpace(s.address.Text) })
	}
	s.describeKey()
	s.app.tutor.refresh()
	provider, err := ai.New(s.app.aiConfig())
	if err != nil {
		s.say(sentence(err.Error()), widget.DangerImportance)
		return
	}
	ready := s.status.Text
	s.say("Connecting…", widget.LowImportance)
	s.request++
	request := s.request
	go func() {
		ctx, cancel := context.WithTimeout(s.app.ctx, 30*time.Second)
		defer cancel()
		models, err := provider.Models(ctx)
		fyne.Do(func() {
			if request != s.request {
				return
			}
			if err != nil {
				s.say(sentence(err.Error()), widget.DangerImportance)
				return
			}
			s.model.SetOptions(models)
			if s.model.Text == "" && len(models) > 0 {
				s.model.SetText(models[0])
			}
			s.say("Connected. Pick a model above if you want another one. "+ready, widget.SuccessImportance)
		})
	}()
}

func (s *aiSettings) forget() {
	dialog.ShowConfirm("Remove key?", "Leetal will forget your key for "+ai.VendorOf(s.kind).Name+".", func(yes bool) {
		if !yes {
			return
		}
		if _, err := s.app.keys.Set(s.kind, ""); err != nil {
			s.say(sentence(err.Error()), widget.DangerImportance)
			return
		}
		s.describeKey()
		s.app.tutor.refresh()
	}, s.app.win)
}

// languageSettings shows what is installed and how well programs are contained.
func languageSettings(a *App) fyne.CanvasObject {
	rows := container.NewVBox()
	var look func()
	look = func() {
		rows.RemoveAll()
		rows.Add(wrapped("Looking for Python and .NET…", widget.LowImportance))
		go func() {
			var found []*widget.Label
			for _, l := range runner.Languages {
				s := a.runner.Status(a.ctx, l)
				if s.Ready {
					found = append(found, wrapped(l.Name()+" is ready (version "+s.Version+").", widget.SuccessImportance))
				} else {
					found = append(found, wrapped(sentence(s.Problem), widget.WarningImportance))
				}
			}
			box := wrapped("Programs run in a sandbox: they cannot use the network, see your home folder or change files.", widget.LowImportance)
			if !a.runner.Isolated() {
				box = wrapped("Programs run without a sandbox, so only run code that you trust. On Linux, install bubblewrap to get one.", widget.WarningImportance)
			}
			fyne.Do(func() {
				rows.RemoveAll()
				for _, l := range append(found, box) {
					rows.Add(l)
				}
				rows.Add(container.NewHBox(widget.NewButtonWithIcon("Look again", theme.ViewRefreshIcon(), look)))
			})
		}()
	}
	look()
	return rows
}

func appearanceSettings(a *App) fyne.CanvasObject {
	modes := map[string]style.Mode{"Same as system": style.ModeSystem, "Light": style.ModeLight, "Dark": style.ModeDark}
	pick := widget.NewRadioGroup([]string{"Same as system", "Light", "Dark"}, nil)
	pick.Horizontal = true
	pick.Required = true
	a.store.Read(func(s *store.State) {
		for name, m := range modes {
			if m == s.Theme {
				pick.Selected = name
			}
		}
	})
	pick.OnChanged = func(name string) {
		a.save(func(s *store.State) { s.Theme = modes[name] })
		a.applyTheme()
	}
	return pick
}
