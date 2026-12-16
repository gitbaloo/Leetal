package viz

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"

	"github.com/gitbaloo/Leetal/internal/runner"
	"github.com/gitbaloo/Leetal/internal/style"
	"github.com/gitbaloo/Leetal/internal/trace"
)

var programs = map[string]string{
	"sort": `def sort(a):
    for i in range(len(a)):
        for j in range(len(a) - 1 - i):
            if a[j] > a[j + 1]:
                a[j], a[j + 1] = a[j + 1], a[j]
data = [5, 2, 9, 1]
sort(data)`,
	"list": `class Node:
    def __init__(self, val, next=None):
        self.val = val
        self.next = next
def reverse(head):
    prev = None
    while head:
        head.next, prev, head = prev, head, head.next
    return prev
items = Node(1, Node(2, Node(3)))
items = reverse(items)`,
	"circle": `class Node:
    def __init__(self, val, next=None):
        self.val = val
        self.next = next
c = Node(3)
a = Node(1, Node(2, c))
c.next = a`,
	"double": `class Node:
    def __init__(self, val):
        self.val = val
        self.next = None
        self.prev = None
class Deque:
    def __init__(self):
        self.head = None
        self.size = 0
d = Deque()
for v in [1, 2, 3]:
    n = Node(v)
    if d.head:
        n.next = d.head
        d.head.prev = n
    d.head = n
    d.size += 1`,
	"tree": `class Tree:
    def __init__(self, key):
        self.key = key
        self.left = None
        self.right = None
def insert(node, key):
    if node is None:
        return Tree(key)
    if key < node.key:
        node.left = insert(node.left, key)
    else:
        node.right = insert(node.right, key)
    return node
root = None
for k in [5, 3, 8, 4, 9]:
    root = insert(root, k)`,
	"trie": `class Trie:
    def __init__(self):
        self.children = {}
        self.end = False
root = Trie()
for word in ["to", "tea", "in"]:
    node = root
    for ch in word:
        if ch not in node.children:
            node.children[ch] = Trie()
        node = node.children[ch]
    node.end = True`,
	"graph": `from collections import deque
graph = {"A": ["B", "C"], "B": ["A", "D"], "C": ["A", "D"], "D": ["B", "C", "E"], "E": ["D"]}
visited = {"A"}
queue = deque(["A"])
order = []
while queue:
    node = queue.popleft()
    order.append(node)
    for nb in graph[node]:
        if nb not in visited:
            visited.add(nb)
            queue.append(nb)`,
	"fib": `def fib(n):
    if n < 2:
        return n
    return fib(n - 1) + fib(n - 2)
print(fib(4))`,
	"grid": `grid = [[0] * 4 for _ in range(3)]
for r in range(3):
    for c in range(4):
        grid[r][c] = r * c`,
	"mixed": `counts = {}
for ch in "hello":
    counts[ch] = counts.get(ch, 0) + 1
words = ["a", "longer word here"]
empty = []
nested = {"k": [1, 2]}
loop = []
loop.append(loop)`,
}

func model(t *testing.T, source string) (*Model, *trace.Trace) {
	t.Helper()
	r := runner.New(t.TempDir())
	if s := r.Status(context.Background(), runner.Python); !s.Ready {
		t.Skip(s.Problem)
	}
	tr, err := r.Trace(context.Background(), runner.Python, source, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Problems) > 0 {
		t.Fatal(tr.Problems)
	}
	return NewModel(tr, source), tr
}

func overlaps(a, b Shape) bool {
	const slack = 1
	return a.X+slack < b.X+b.W && b.X+slack < a.X+a.W && a.Y+slack < b.Y+b.H && b.Y+slack < a.Y+a.H
}

// Every step of every program must produce a sane picture.
func TestScenesAreWellFormed(t *testing.T) {
	for name, source := range programs {
		t.Run(name, func(t *testing.T) {
			m, tr := model(t, source)
			for i := range tr.Steps {
				s := m.Scene(i, Options{Bars: true})
				keys := map[string]bool{}
				var boxes []Shape
				for _, sh := range s.Shapes {
					if keys[sh.Key] {
						t.Fatalf("step %d: key %q used twice", i, sh.Key)
					}
					keys[sh.Key] = true
					if sh.X != sh.X || sh.Y != sh.Y {
						t.Fatalf("step %d: %q is at NaN", i, sh.Key)
					}
					if sh.Kind == Box && !strings.Contains(sh.Key, "active") {
						for _, b := range boxes {
							if overlaps(b, sh) {
								t.Fatalf("step %d: %q overlaps %q", i, sh.Key, b.Key)
							}
						}
						boxes = append(boxes, sh)
						if sh.X < 0 || sh.Y < 0 || sh.X+sh.W > s.W || sh.Y+sh.H > s.H {
							t.Fatalf("step %d: %q is outside the scene", i, sh.Key)
						}
					}
				}
				if m.Narrate(i) == "" {
					t.Errorf("step %d has no description", i)
				}
			}
		})
	}
}

func TestEvaluate(t *testing.T) {
	f := &trace.Frame{Vars: []trace.Field{{Name: "i", Value: trace.Value{Text: "4"}}, {Name: "k", Value: trace.Value{Text: "2"}}}}
	for expr, want := range map[string]int{"i": 4, "i + 1": 5, "i-k-1": 1, "-1": -1, "3": 3} {
		if got, ok := evaluate(expr, f); !ok || got != want {
			t.Errorf("%q = %d, %v; want %d", expr, got, ok, want)
		}
	}
	for _, expr := range []string{"", "x", "i*2", "i+", "len(a)", "a[i]"} {
		if got, ok := evaluate(expr, f); ok {
			t.Errorf("%q gave %d, want no answer", expr, got)
		}
	}
}

func TestSwapAnimatesFromTheOtherCell(t *testing.T) {
	m, tr := model(t, programs["sort"])
	for i := range tr.Steps {
		if !strings.Contains(m.Narrate(i), "swapped") {
			continue
		}
		s := m.Scene(i, Options{})
		moved := 0
		for _, sh := range s.Shapes {
			if sh.From != nil {
				moved++
				if sh.From.X == sh.X {
					t.Errorf("%q starts where it ends", sh.Key)
				}
			}
		}
		if moved != 2 {
			t.Errorf("%d values move, want 2", moved)
		}
		return
	}
	t.Error("no swap found")
}

func TestPointersAndReads(t *testing.T) {
	m, tr := model(t, programs["sort"])
	for i := range tr.Steps {
		s := &tr.Steps[i]
		if s.Line != 4 || s.Event != trace.Line {
			continue
		}
		scene := m.Scene(i, Options{})
		active := 0
		for _, sh := range scene.Shapes {
			if sh.Stroke == Active {
				active++
			}
		}
		if active != 2 {
			t.Errorf("%d cells are marked as read by a[j] > a[j + 1], want 2", active)
		}
		id := tr.Steps[i].Top().Vars[0].Value.Ref
		if sh := scene.find(fmt.Sprintf("o%d/ptrName0", id)); sh == nil || sh.Text != "j" { // i never indexes a
			t.Errorf("pointers under cell 0: %+v", sh)
		}
		return
	}
	t.Error("line 4 never ran")
}

func TestBinarySearchShowsItsBounds(t *testing.T) {
	m, _ := model(t, "items = [1, 3, 5]\nlow, high = 0, 2\nmid = (low + high) // 2\nprint(items[mid])")
	for _, name := range []string{"low", "high", "mid"} {
		if !m.indexes["items"][name] {
			t.Errorf("%s is not seen as a position in items", name)
		}
	}
}

func TestShapesAreRecognised(t *testing.T) {
	for program, key := range map[string]string{"tree": "tTree/", "list": "tNode/", "trie": "tTrie/", "graph": "/e0-1", "fib": "calls/", "grid": "/2.3"} {
		m, tr := model(t, programs[program])
		s := m.Scene(len(tr.Steps)-1, Options{})
		found := false
		for _, sh := range s.Shapes {
			found = found || strings.Contains(sh.Key, key)
		}
		if !found {
			t.Errorf("%s: no shape with %q", program, key)
		}
	}
}

// Set LEETAL_SHOTS to a directory to write pictures of every program.
func TestScreenshots(t *testing.T) {
	dir := os.Getenv("LEETAL_SHOTS")
	if dir == "" {
		t.Skip("LEETAL_SHOTS not set")
	}
	app := test.NewTempApp(t)
	for _, mode := range []style.Mode{style.ModeDark, style.ModeLight} {
		app.Settings().SetTheme(&style.Theme{Mode: mode})
		for name, source := range programs {
			m, tr := model(t, source)
			for _, part := range []int{1, 2} {
				i := (len(tr.Steps) - 1) * part / 2
				v := NewView()
				v.Duration = 0
				if i > 0 {
					v.SetScene(m.Scene(i-1, Options{Bars: true}))
				}
				v.SetScene(m.Scene(i, Options{Bars: true}))
				w := test.NewTempWindow(t, container.NewStack(v))
				size := v.MinSize()
				w.Resize(fyne.NewSize(max(size.Width, 300), size.Height))
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("viz-%s-%s-%d.png", mode, name, part)))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, w.Canvas().Capture()); err != nil {
					t.Fatal(err)
				}
				f.Close()
			}
		}
	}
}
