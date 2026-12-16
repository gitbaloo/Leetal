// Package editor provides a small code editor for Fyne.
//
// Fyne has no text input that can colour individual words. This one stacks a
// real widget.Entry, whose own text is transparent, on top of a layer of
// coloured text drawn at the same positions. Cursor, selection, undo, clipboard
// and input methods therefore all come from Entry.
package editor

import (
	"image/color"
	"strconv"
	"strings"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/gitbaloo/Leetal/internal/style"
)

const indent = "    "

// bleed pushes the edges of the entry out of view. Entry always outlines itself
// when focused, in the same colour as its cursor, so it cannot be themed away.
const bleed = 3

var mono = fyne.TextStyle{Monospace: true}

// Editor is a multi-line code editor with syntax colours, line numbers, and
// markers for the line being executed and the line with an error.
type Editor struct {
	widget.BaseWidget

	// OnChanged is called after every edit, including SetText.
	OnChanged func(string)

	entry   *codeEntry
	scroll  *container.Scroll
	bars    *fyne.Container // line backgrounds
	code    *fyne.Container // coloured text
	numbers *fyne.Container // gutter

	lang   string
	active int // 1-based, 0 for none
	failed int
}

// New returns an empty editor for the given chroma language name.
func New(lang string) *Editor {
	e := &Editor{
		lang:    lang,
		bars:    container.NewWithoutLayout(),
		code:    container.NewWithoutLayout(),
		numbers: container.NewWithoutLayout(),
	}
	e.entry = newCodeEntry()
	e.entry.OnChanged = func(s string) {
		// Tabs have no fixed width in Entry, which would break alignment.
		if strings.ContainsAny(s, "\t\r") {
			s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\t", indent)
			e.entry.SetText(s)
			return
		}
		e.failed = 0
		e.paint()
		if e.OnChanged != nil {
			e.OnChanged(s)
		}
	}

	body := container.New(&stack{}, e.bars, e.code, container.NewThemeOverride(e.entry, &ghostTheme{}))
	e.scroll = container.NewScroll(body)
	e.scroll.OnScrolled = func(p fyne.Position) { e.syncGutter(p.Y) }
	// Hooked up last: Entry moves its cursor while the layers are being built.
	e.entry.OnCursorChanged = e.followCursor
	e.ExtendBaseWidget(e)
	return e
}

// Text returns the source being edited.
func (e *Editor) Text() string { return e.entry.Text }

// SetText replaces the source and moves to the top.
func (e *Editor) SetText(s string) {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\t", indent)
	e.active, e.failed = 0, 0
	e.entry.CursorRow, e.entry.CursorColumn = 0, 0
	e.entry.SetText(s)
	e.paint()
	e.scroll.ScrollToTop()
	e.syncGutter(0)
}

// SetLanguage changes the syntax colouring.
func (e *Editor) SetLanguage(lang string) {
	e.lang = lang
	e.paint()
}

// SetActiveLine marks the 1-based line about to run and scrolls to it. Zero
// removes the mark.
func (e *Editor) SetActiveLine(line int) {
	if e.active == line {
		return
	}
	e.active = line
	e.paint()
	e.reveal(line - 1)
}

// SetErrorLine marks the 1-based line with a problem. Zero removes the mark.
func (e *Editor) SetErrorLine(line int) {
	e.failed = line
	e.paint()
	e.reveal(line - 1)
}

// Focus gives the editor keyboard focus.
func (e *Editor) Focus() {
	if c := fyne.CurrentApp().Driver().CanvasForObject(e.entry); c != nil {
		c.Focus(e.entry)
	}
}

// AddShortcut runs fn when the shortcut is typed inside the editor. A focused
// Entry otherwise swallows shortcuts registered on the window.
func (e *Editor) AddShortcut(s fyne.Shortcut, fn func()) {
	e.entry.extra[s.ShortcutName()] = fn
}

// CreateRenderer implements fyne.Widget.
func (e *Editor) CreateRenderer() fyne.WidgetRenderer {
	bg := canvas.NewRectangle(color.Transparent)
	bg.CornerRadius = theme.InputRadiusSize()
	r := &renderer{e: e, bg: bg, gutter: container.NewClip(e.numbers)}
	r.Refresh()
	return r
}

func (e *Editor) lineHeight() float32 {
	return fyne.MeasureText("M", theme.TextSize(), mono).Height
}

func (e *Editor) reveal(row int) {
	if row < 0 || e.scroll.Size().Height == 0 {
		return
	}
	lh := e.lineHeight()
	top := theme.InnerPadding() + float32(row)*lh
	off := e.scroll.Offset
	view := e.scroll.Size().Height
	switch {
	case top-lh < off.Y:
		off.Y = fyne.Max(0, top-lh)
	case top+2*lh > off.Y+view:
		limit := fyne.Max(0, e.scroll.Content.MinSize().Height-view)
		off.Y = fyne.Min(limit, top+2*lh-view)
	default:
		return
	}
	e.scroll.ScrollToOffset(off)
	e.syncGutter(off.Y)
}

func (e *Editor) syncGutter(offset float32) { e.numbers.Move(fyne.NewPos(0, -offset-bleed)) }

func (e *Editor) followCursor() {
	e.reveal(e.entry.CursorRow)
	// Keep the cursor visible sideways too.
	x := e.entry.CursorPosition().X
	off, view := e.scroll.Offset, e.scroll.Size().Width
	if view == 0 {
		return
	}
	const margin = 24
	switch {
	case x-margin < off.X:
		off.X = fyne.Max(0, x-margin)
	case x+margin > off.X+view:
		off.X = x + margin - view
	default:
		return
	}
	e.scroll.ScrollToOffset(off)
}

func (e *Editor) gutterWidth() float32 {
	digits := len(strconv.Itoa(strings.Count(e.entry.Text, "\n") + 1))
	if digits < 2 {
		digits = 2
	}
	return fyne.MeasureText(strings.Repeat("0", digits), theme.TextSize(), mono).Width + 2*theme.InnerPadding()
}

func (e *Editor) paint() {
	p := style.Current()
	size, pad, lh := theme.TextSize(), theme.InnerPadding(), e.lineHeight()
	charW := fyne.MeasureText(strings.Repeat("M", 100), size, mono).Width / 100

	colours := map[tokenClass]color.Color{
		classPlain: p.Text, classKeyword: p.Petal, classType: p.Sky, classFunction: p.Pollen,
		classString: p.Leaf, classNumber: p.Pollen, classComment: p.Muted,
	}
	if p.Background == style.For(theme.VariantLight).Background {
		// Pollen and Sky are fill colours in the light palette, too pale for text.
		colours[classType] = color.NRGBA{R: 0x1F, G: 0x5F, B: 0xA8, A: 0xff}
		colours[classFunction] = color.NRGBA{R: 0x8A, G: 0x5A, B: 0x00, A: 0xff}
		colours[classNumber] = colours[classFunction]
	}

	spans := highlight(e.entry.Text, e.lang)
	resizeTexts(e.code, len(spans))
	for i, s := range spans {
		t := e.code.Objects[i].(*canvas.Text)
		t.Text, t.Color, t.TextSize, t.TextStyle = s.text, colours[s.class], size, mono
		t.Move(fyne.NewPos(pad+float32(s.col)*charW, pad+float32(s.row)*lh))
		t.Resize(fyne.NewSize(float32(utf8.RuneCountInString(s.text))*charW, lh))
		t.Refresh()
	}
	e.code.Refresh()

	lines := strings.Count(e.entry.Text, "\n") + 1
	gw := e.gutterWidth()
	resizeTexts(e.numbers, lines)
	for i, o := range e.numbers.Objects {
		t := o.(*canvas.Text)
		t.Text, t.TextSize, t.TextStyle, t.Alignment = strconv.Itoa(i+1), size, mono, fyne.TextAlignTrailing
		t.Color = p.Muted
		switch i + 1 {
		case e.failed:
			t.Color = p.Danger
		case e.active:
			t.Color = p.Text
		}
		t.Move(fyne.NewPos(0, pad+float32(i)*lh))
		t.Resize(fyne.NewSize(gw-pad, lh))
		t.Refresh()
	}
	e.numbers.Refresh()

	e.bars.Objects = nil
	bar := func(line int, c color.NRGBA) {
		if line < 1 || line > lines {
			return
		}
		wide := canvas.NewRectangle(style.WithAlpha(c, 0x38))
		wide.Move(fyne.NewPos(0, pad+float32(line-1)*lh))
		wide.Resize(fyne.NewSize(10000, lh))
		edge := canvas.NewRectangle(c)
		edge.Move(wide.Position())
		edge.Resize(fyne.NewSize(3, lh))
		e.bars.Objects = append(e.bars.Objects, wide, edge)
	}
	bar(e.active, p.Pollen)
	bar(e.failed, p.Danger)
	e.bars.Refresh()
}

// resizeTexts makes c hold exactly n canvas.Text objects, reusing existing ones.
func resizeTexts(c *fyne.Container, n int) {
	for len(c.Objects) < n {
		c.Objects = append(c.Objects, canvas.NewText("", color.Transparent))
	}
	c.Objects = c.Objects[:n]
}

// stack gives every layer the full area but takes its minimum size from the
// entry alone, because the painted layers have no layout of their own.
type stack struct{}

func (*stack) Layout(objs []fyne.CanvasObject, s fyne.Size) {
	for _, o := range objs {
		o.Move(fyne.NewPos(-bleed, -bleed))
		o.Resize(s.AddWidthHeight(2*bleed, 2*bleed))
	}
}

func (*stack) MinSize(objs []fyne.CanvasObject) fyne.Size { return objs[len(objs)-1].MinSize() }

type renderer struct {
	e      *Editor
	bg     *canvas.Rectangle
	gutter *container.Clip
}

func (r *renderer) Layout(s fyne.Size) {
	r.bg.Resize(s)
	gw := r.e.gutterWidth()
	r.gutter.Resize(fyne.NewSize(gw, s.Height))
	r.e.scroll.Move(fyne.NewPos(gw, 0))
	r.e.scroll.Resize(fyne.NewSize(s.Width-gw, s.Height))
}

func (r *renderer) MinSize() fyne.Size {
	return fyne.NewSize(r.e.gutterWidth()+200, r.e.lineHeight()*5)
}

func (r *renderer) Refresh() {
	p := style.Current()
	r.bg.FillColor = p.Surface
	r.bg.StrokeColor = p.Border
	r.bg.StrokeWidth = 1
	r.bg.Refresh()
	r.e.paint()
	r.e.syncGutter(r.e.scroll.Offset.Y)
	r.Layout(r.e.Size())
}

func (r *renderer) Objects() []fyne.CanvasObject {
	return []fyne.CanvasObject{r.bg, r.gutter, r.e.scroll}
}

func (r *renderer) Destroy() {}
