package editor

import (
	"image/color"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// codeEntry is a widget.Entry with the typing habits of a code editor.
type codeEntry struct {
	widget.Entry
	extra map[string]func()
}

func newCodeEntry() *codeEntry {
	e := &codeEntry{extra: map[string]func(){}}
	e.MultiLine = true
	e.Wrapping = fyne.TextWrapOff
	e.Scroll = fyne.ScrollNone
	e.TextStyle = mono
	e.ExtendBaseWidget(e)
	return e
}

func (e *codeEntry) line() string {
	lines := strings.Split(e.Text, "\n")
	if e.CursorRow < 0 || e.CursorRow >= len(lines) {
		return ""
	}
	return lines[e.CursorRow]
}

func (e *codeEntry) typeAll(s string) {
	for _, r := range s {
		e.Entry.TypedRune(r)
	}
}

// TypedKey adds soft tabs and automatic indentation.
func (e *codeEntry) TypedKey(k *fyne.KeyEvent) {
	switch k.Name {
	case fyne.KeyTab:
		n := len(indent) - e.CursorColumn%len(indent)
		e.typeAll(indent[:n])
	case fyne.KeyReturn, fyne.KeyEnter:
		before := []rune(e.line())
		if e.CursorColumn < len(before) {
			before = before[:e.CursorColumn]
		}
		text := string(before)
		lead := text[:len(text)-len(strings.TrimLeft(text, " "))]
		if t := strings.TrimSpace(text); strings.HasSuffix(t, ":") || strings.HasSuffix(t, "{") {
			lead += indent
		}
		e.Entry.TypedKey(k)
		e.typeAll(lead)
	case fyne.KeyBackspace:
		before := []rune(e.line())
		col := e.CursorColumn
		soft := e.SelectedText() == "" && col > 0 && col <= len(before) &&
			col%len(indent) == 0 && strings.TrimSpace(string(before[:col])) == ""
		e.Entry.TypedKey(k)
		if soft {
			for i := 1; i < len(indent); i++ {
				e.Entry.TypedKey(k)
			}
		}
	default:
		e.Entry.TypedKey(k)
	}
}

// TypedRune steps a closing brace back one level when it starts a line.
func (e *codeEntry) TypedRune(r rune) {
	if r == '}' && e.SelectedText() == "" && e.CursorColumn >= len(indent) &&
		strings.TrimSpace(e.line()) == "" {
		for range indent {
			e.Entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyBackspace})
		}
	}
	e.Entry.TypedRune(r)
}

// TypedShortcut lets the app handle its own shortcuts while the editor has focus.
func (e *codeEntry) TypedShortcut(s fyne.Shortcut) {
	if fn, ok := e.extra[s.ShortcutName()]; ok {
		fn()
		return
	}
	e.Entry.TypedShortcut(s)
}

// ghostTheme hides everything Entry paints except its cursor and selection.
type ghostTheme struct{}

func (ghostTheme) current() fyne.Theme { return fyne.CurrentApp().Settings().Theme() }

func (g ghostTheme) Color(n fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	switch n {
	case theme.ColorNameForeground, theme.ColorNameInputBackground, theme.ColorNameInputBorder,
		theme.ColorNameDisabled, theme.ColorNameFocus, theme.ColorNameHover:
		return color.Transparent
	}
	return g.current().Color(n, v)
}

func (g ghostTheme) Font(s fyne.TextStyle) fyne.Resource     { return g.current().Font(s) }
func (g ghostTheme) Icon(n fyne.ThemeIconName) fyne.Resource { return g.current().Icon(n) }
func (g ghostTheme) Size(n fyne.ThemeSizeName) float32       { return g.current().Size(n) }
