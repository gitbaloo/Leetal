package editor

import (
	"image/png"
	"os"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/gitbaloo/Leetal/internal/style"
)

const sample = `def bubble_sort(items):
    """Sort in place."""
    n = len(items)
    for i in range(n):
        for j in range(n - 1 - i):  # shrink each pass
            if items[j] > items[j + 1]:
                items[j], items[j + 1] = items[j + 1], items[j]
    return items

print(bubble_sort([5, 2, 9, 1]))`

func open(t *testing.T, e *Editor) fyne.Window {
	t.Helper()
	app := test.NewTempApp(t)
	app.Settings().SetTheme(&style.Theme{Mode: style.ModeDark})
	w := test.NewTempWindow(t, e)
	w.Resize(fyne.NewSize(640, 300))
	return w
}

func typeText(e *Editor, s string) {
	for _, r := range s {
		if r == '\n' {
			e.entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})
			continue
		}
		e.entry.TypedRune(r)
	}
}

func TestHighlightCoversSource(t *testing.T) {
	rows := strings.Split(sample, "\n")
	for _, s := range highlight(sample, "python") {
		line := []rune(rows[s.row])
		if got := string(line[s.col : s.col+len([]rune(s.text))]); got != s.text {
			t.Errorf("row %d col %d: span %q but source has %q", s.row, s.col, s.text, got)
		}
	}
}

func TestAutoIndent(t *testing.T) {
	test.NewTempApp(t)
	e := New("python")
	open(t, e)
	typeText(e, "def f(x):\nif x:\nreturn 1")
	if want := "def f(x):\n    if x:\n        return 1"; e.Text() != want {
		t.Fatalf("got %q, want %q", e.Text(), want)
	}
}

func TestBackspaceRemovesOneIndentLevel(t *testing.T) {
	test.NewTempApp(t)
	e := New("python")
	open(t, e)
	typeText(e, "if a:\nif b:\n")
	e.entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyBackspace})
	if want := "if a:\n    if b:\n    "; e.Text() != want {
		t.Fatalf("got %q, want %q", e.Text(), want)
	}
}

func TestClosingBraceStepsBack(t *testing.T) {
	test.NewTempApp(t)
	e := New("csharp")
	open(t, e)
	typeText(e, "if (a) {\nb();\n}")
	if want := "if (a) {\n    b();\n}"; e.Text() != want {
		t.Fatalf("got %q, want %q", e.Text(), want)
	}
}

func TestTabsBecomeSpaces(t *testing.T) {
	test.NewTempApp(t)
	e := New("python")
	open(t, e)
	e.SetText("if a:\r\n\tb")
	if want := "if a:\n    b"; e.Text() != want {
		t.Fatalf("got %q, want %q", e.Text(), want)
	}
}

// The coloured layer must sit exactly where Entry believes its text is, or the
// cursor drifts away from the characters.
func TestTextLayerMatchesCursor(t *testing.T) {
	test.NewTempApp(t)
	e := New("python")
	open(t, e)
	e.SetText(sample)
	for i, s := range highlight(sample, "python") {
		e.entry.CursorRow, e.entry.CursorColumn = s.row, s.col
		cursor, drawn := e.entry.CursorPosition(), e.code.Objects[i].Position()
		if dx := cursor.X - drawn.X; dx > 1.5 || dx < -1.5 {
			t.Errorf("row %d col %d: cursor x %.2f, text x %.2f", s.row, s.col, cursor.X, drawn.X)
		}
		if dy := cursor.Y - drawn.Y; dy > 1.5 || dy < -1.5 {
			t.Errorf("row %d: cursor y %.2f, text y %.2f", s.row, cursor.Y, drawn.Y)
		}
	}
}

// Set LEETAL_SHOTS to a directory to write a picture of the editor.
func TestScreenshot(t *testing.T) {
	dir := os.Getenv("LEETAL_SHOTS")
	if dir == "" {
		t.Skip("LEETAL_SHOTS not set")
	}
	test.NewTempApp(t)
	e := New("python")
	w := open(t, e)
	e.SetText(sample)
	e.Focus()
	e.entry.CursorRow, e.entry.CursorColumn = 6, 16
	e.SetActiveLine(7)
	e.entry.TypedShortcut(&fyne.ShortcutSelectAll{})
	f, err := os.Create(dir + "/editor.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, w.Canvas().Capture()); err != nil {
		t.Fatal(err)
	}
}

// What is drawn has to be what is in the editor, to the character.
func TestHighlightKeepsSpacing(t *testing.T) {
	for lang, src := range map[string]string{
		"python": "if x is not None and y not in seen:\n    yield from  walk(x)\n\n  # é ü\treturn",
		"csharp": "static void Main(string[] args)\n{\n    public static  readonly int x = new();\n}",
	} {
		lines := strings.Split(src, "\n")
		drawn := make([][]rune, len(lines))
		for i, l := range lines {
			drawn[i] = []rune(strings.Repeat(" ", len([]rune(l))))
		}
		for _, s := range highlight(src, lang) {
			copy(drawn[s.row][s.col:], []rune(s.text))
		}
		for i, l := range lines {
			if got := string(drawn[i]); got != strings.ReplaceAll(l, "\t", " ") && got != l {
				t.Errorf("%s: drawn %q, want %q", lang, got, l)
			}
		}
	}
}
