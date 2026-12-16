package ui

import (
	"context"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/gitbaloo/Leetal/internal/ai"
	"github.com/gitbaloo/Leetal/internal/tutor"
)

// tutorPanel is a conversation with the AI about what is on screen.
type tutorPanel struct {
	app    *App
	object fyne.CanvasObject
	shown  bool

	chat    *tutor.Chat
	model   *widget.Label
	log     *fyne.Container
	scroll  *container.Scroll
	setup   *fyne.Container // shown instead when there is no key
	talk    *fyne.Container
	entry   *chatEntry
	send    *widget.Button
	prompts []*widget.Button
	cancel  context.CancelFunc
}

func newTutorPanel(a *App) *tutorPanel {
	t := &tutorPanel{app: a, chat: &tutor.Chat{}}
	heading := widget.NewLabel("AI tutor")
	heading.TextStyle.Bold = true
	t.model = widget.NewLabel("")
	t.model.Importance = widget.LowImportance
	t.model.Truncation = fyne.TextTruncateEllipsis
	restart := widget.NewButtonWithIcon("", theme.DeleteIcon(), t.restart)
	restart.Importance = widget.LowImportance
	closeBtn := widget.NewButtonWithIcon("", theme.CancelIcon(), func() { a.showTutor(false) })
	closeBtn.Importance = widget.LowImportance

	t.log = container.NewVBox()
	t.scroll = container.NewVScroll(t.log)
	t.entry = newChatEntry(func() { t.ask(t.entry.Text) })
	t.entry.SetPlaceHolder("Ask about your code (Enter to send)")
	t.send = widget.NewButtonWithIcon("", theme.MailSendIcon(), t.toggle)
	t.send.Importance = widget.HighImportance
	quick := container.NewVBox()
	for _, q := range []struct{ name, question string }{
		{"Give me a hint", "Give me a hint for the next step, without giving away the solution."},
		{"Explain this step", "Explain what is happening in the step that the visualiser is showing, and why."},
		{"Review my code", "Review my code. What works, what does not, and what could be simpler?"},
	} {
		b := widget.NewButton(q.name, func() { t.ask(q.question) })
		b.Alignment = widget.ButtonAlignLeading
		t.prompts = append(t.prompts, b)
		quick.Add(b)
	}
	t.talk = container.NewBorder(nil, container.NewVBox(quick, container.NewBorder(nil, nil, nil, t.send, t.entry)), nil, nil, t.scroll)

	about := widget.NewLabel("The tutor gives hints, explains steps and writes new exercises. It uses your own account with Claude, ChatGPT, Gemini, Mistral or a compatible server.\n\nWhen you ask something, your code and the open exercise are sent to that service.")
	about.Wrapping = fyne.TextWrapWord
	settings := widget.NewButton("Add an API key", func() { a.open("Settings") })
	settings.Importance = widget.HighImportance
	t.setup = container.NewVBox(about, settings)

	head := container.NewBorder(nil, nil, heading, container.NewHBox(restart, closeBtn), t.model)
	t.object = container.NewPadded(container.NewBorder(head, nil, nil, nil, container.NewStack(t.setup, t.talk)))
	return t
}

// refresh adapts the panel to changed settings or another page.
func (t *tutorPanel) refresh() {
	if t == nil || !t.shown {
		return
	}
	c := t.app.aiConfig()
	_, err := ai.New(c)
	t.setup.Hidden, t.talk.Hidden = err == nil, err != nil
	model := c.Model
	if model == "" {
		model = ai.VendorOf(c.Kind).Suggested
	}
	t.model.SetText(model)
	for _, b := range t.prompts {
		if t.app.active == nil || t.cancel != nil {
			b.Disable() // there is no code on this page, or a reply is on its way
		} else {
			b.Enable()
		}
	}
	t.object.Refresh()
}

func (t *tutorPanel) restart() {
	t.halt()
	t.chat = &tutor.Chat{}
	t.log.RemoveAll()
}

func (t *tutorPanel) halt() {
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
	t.send.SetIcon(theme.MailSendIcon())
	t.refresh()
}

func (t *tutorPanel) toggle() {
	if t.cancel != nil {
		t.halt()
		return
	}
	t.ask(t.entry.Text)
}

func (t *tutorPanel) add(o fyne.CanvasObject) {
	t.log.Add(o)
	t.scroll.ScrollToBottom()
}

func (t *tutorPanel) ask(question string) {
	question = strings.TrimSpace(question)
	if question == "" || t.cancel != nil {
		return
	}
	provider, err := ai.New(t.app.aiConfig())
	if err != nil {
		t.app.explainAI(err)
		return
	}
	var screen tutor.Screen
	if w := t.app.active; w != nil {
		screen = w.screen()
	} else if l := t.app.learn.current; l != nil {
		screen = tutor.Screen{Lesson: l.Title + "\n" + l.Body, Language: t.app.language()}
	}
	t.entry.SetText("")

	mine := widget.NewLabel(question)
	mine.Wrapping = fyne.TextWrapWord
	card := canvas.NewRectangle(theme.Color(theme.ColorNameButton))
	card.CornerRadius = theme.InputRadiusSize()
	t.add(container.NewStack(card, mine))
	reply := widget.NewRichTextFromMarkdown("*Thinking…*")
	reply.Wrapping = fyne.TextWrapWord
	t.add(reply)

	ctx, cancel := context.WithCancel(t.app.ctx)
	t.cancel = cancel
	t.send.SetIcon(theme.MediaStopIcon())
	t.refresh()
	chat := t.chat
	go func() {
		var text strings.Builder
		shown := time.Now()
		full, err := chat.Ask(ctx, provider, screen, question, func(s string) {
			text.WriteString(s)
			// Laying out Markdown for every word would slow the window down.
			if time.Since(shown) < 120*time.Millisecond {
				return
			}
			shown = time.Now()
			now := text.String()
			fyne.Do(func() {
				reply.ParseMarkdown(now)
				t.scroll.ScrollToBottom()
			})
		})
		fyne.Do(func() {
			stopped := ctx.Err() != nil
			if full != "" {
				reply.ParseMarkdown(full)
			} else {
				t.log.Remove(reply)
			}
			switch {
			case stopped || quiet(err):
				t.note("Stopped.", widget.LowImportance)
			case err != nil:
				t.note(sentence(err.Error()), widget.DangerImportance)
			}
			if !stopped {
				t.halt()
			}
			t.scroll.ScrollToBottom()
		})
	}()
}

func (t *tutorPanel) note(text string, importance widget.Importance) {
	l := widget.NewLabel(text)
	l.Wrapping = fyne.TextWrapWord
	l.Importance = importance
	t.add(l)
}

// sentence makes an error presentable.
func sentence(s string) string {
	if s == "" {
		return s
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.ContainsAny(s[len(s)-1:], ".!?…") {
		s += "."
	}
	return s
}

// chatEntry sends on Enter and starts a new line on Shift+Enter.
type chatEntry struct {
	widget.Entry
	onSend func()
	shift  bool
}

func newChatEntry(onSend func()) *chatEntry {
	e := &chatEntry{onSend: onSend}
	e.MultiLine = true
	e.Wrapping = fyne.TextWrapWord
	e.SetMinRowsVisible(2)
	e.ExtendBaseWidget(e)
	return e
}

func (e *chatEntry) KeyDown(k *fyne.KeyEvent) {
	if k.Name == "LeftShift" || k.Name == "RightShift" {
		e.shift = true
	}
	e.Entry.KeyDown(k)
}

func (e *chatEntry) KeyUp(k *fyne.KeyEvent) {
	if k.Name == "LeftShift" || k.Name == "RightShift" {
		e.shift = false
	}
	e.Entry.KeyUp(k)
}

func (e *chatEntry) FocusLost() {
	e.shift = false
	e.Entry.FocusLost()
}

func (e *chatEntry) TypedKey(k *fyne.KeyEvent) {
	if k.Name == fyne.KeyReturn || k.Name == fyne.KeyEnter {
		if e.shift {
			e.TypedRune('\n')
		} else {
			e.onSend()
		}
		return
	}
	e.Entry.TypedKey(k)
}
