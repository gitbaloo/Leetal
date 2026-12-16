package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/gitbaloo/Leetal/internal/runner"
)

// sandboxPage is a workspace for the learner's own programs.
type sandboxPage struct {
	app    *App
	object fyne.CanvasObject
	work   *workspace
}

func blank(l runner.Language) string {
	if l == runner.CSharp {
		return `// Write anything here and press Run (Ctrl+Enter).
int[] numbers = { 4, 8, 15, 16, 23, 42 };
Console.WriteLine(Sum(numbers));

static int Sum(int[] items)
{
    int total = 0;
    for (int i = 0; i < items.Length; i++)
        total += items[i];
    return total;
}
`
	}
	return `# Write anything here and press Run (Ctrl+Enter).
def total_of(items):
    total = 0
    for i in range(len(items)):
        total += items[i]
    return total

numbers = [4, 8, 15, 16, 23, 42]
print(total_of(numbers))
`
}

func newSandboxPage(a *App) *sandboxPage {
	p := &sandboxPage{app: a}
	var titles []string
	for _, e := range a.examples {
		titles = append(titles, e.Title)
	}
	var pick *widget.Select
	pick = widget.NewSelect(titles, func(string) {
		i := pick.SelectedIndex()
		if i < 0 {
			return
		}
		pick.ClearSelected() // it works like a menu, not like a setting
		p.example(i)
	})
	pick.PlaceHolder = "Open an example"
	p.work = newWorkspace(a, pick)
	p.work.sandbox = true
	p.work.load(task{id: "sandbox", lesson: "Sandbox: the learner is trying out code of their own", starter: blank})
	p.object = p.work.object
	return p
}

func (p *sandboxPage) example(i int) {
	lang := p.app.language()
	use := func() { p.work.setCode(p.app.examples[i].In(lang)) }
	now := p.work.editor.Text()
	if now == blank(lang) {
		use()
		return
	}
	for _, e := range p.app.examples {
		if now == e.In(lang) {
			use()
			return
		}
	}
	dialog.ShowConfirm("Replace your code?", "Opening an example replaces what is in the editor.", func(yes bool) {
		if yes {
			use()
		}
	}, p.app.win)
}
