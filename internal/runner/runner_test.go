package runner

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gitbaloo/Leetal/internal/trace"
)

var shared *Runner

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "leetal-test-")
	if err != nil {
		panic(err)
	}
	shared = New(dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func need(t *testing.T, lang Language) {
	t.Helper()
	if s := shared.Status(context.Background(), lang); !s.Ready {
		t.Skipf("%s: %s", lang.Name(), s.Problem)
	}
}

func run(t *testing.T, lang Language, code, call string) *trace.Trace {
	t.Helper()
	need(t, lang)
	tr, err := shared.Trace(context.Background(), lang, code, call)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func variable(f *trace.Frame, name string) *trace.Value {
	for i := range f.Vars {
		if f.Vars[i].Name == name {
			return &f.Vars[i].Value
		}
	}
	return nil
}

func texts(vs []trace.Value) string {
	var out []string
	for _, v := range vs {
		out = append(out, v.Text)
	}
	return strings.Join(out, " ")
}

func last(tr *trace.Trace) *trace.Step { return &tr.Steps[len(tr.Steps)-1] }

var sorts = map[Language]string{
	Python: `def sort(a):
    for i in range(len(a)):
        for j in range(len(a) - 1 - i):
            if a[j] > a[j + 1]:
                a[j], a[j + 1] = a[j + 1], a[j]

data = [3, 1, 2]
sort(data)
print(data[0])`,
	CSharp: `int[] data = { 3, 1, 2 };
Sort(data);
Console.WriteLine(data[0]);

static void Sort(int[] a)
{
    for (int i = 0; i < a.Length; i++)
        for (int j = 0; j < a.Length - 1 - i; j++)
            if (a[j] > a[j + 1])
                (a[j], a[j + 1]) = (a[j + 1], a[j]);
}`,
}

func TestTraceSort(t *testing.T) {
	for _, lang := range Languages {
		t.Run(string(lang), func(t *testing.T) {
			tr := run(t, lang, sorts[lang], "")
			if len(tr.Problems) > 0 || tr.Notice != "" {
				t.Fatalf("problems %v, notice %q", tr.Problems, tr.Notice)
			}
			if tr.Output != "1\n" {
				t.Errorf("output %q", tr.Output)
			}
			// The list must pass through every intermediate order under one id.
			seen := ""
			id := 0
			for i := range tr.Steps {
				s := &tr.Steps[i]
				v := variable(&s.Stack[0], "data")
				if v == nil {
					continue
				}
				if id == 0 {
					id = v.Ref
				}
				if v.Ref != id {
					t.Fatalf("id changed from %d to %d", id, v.Ref)
				}
				if now := texts(s.Object(id).Items); !strings.HasSuffix(seen, now+";") {
					seen += now + ";"
				}
			}
			if want := "3 1 2;1 3 2;1 2 3;"; seen != want {
				t.Errorf("orders %q, want %q", seen, want)
			}
			if last(tr).Event != trace.End {
				t.Errorf("last event %q", last(tr).Event)
			}
		})
	}
}

func TestRecursionHasOneFramePerCall(t *testing.T) {
	code := map[Language]string{
		Python: "def fact(n):\n    if n == 0:\n        return 1\n    return n * fact(n - 1)\nprint(fact(3))",
		CSharp: "Console.WriteLine(Fact(3));\nint Fact(int n) => n == 0 ? 1 : n * Fact(n - 1);",
	}
	for _, lang := range Languages {
		t.Run(string(lang), func(t *testing.T) {
			tr := run(t, lang, code[lang], "")
			depth, ids, returned := 0, map[int]bool{}, ""
			for i := range tr.Steps {
				s := &tr.Steps[i]
				depth = max(depth, len(s.Stack))
				ids[s.Top().ID] = true
				if s.Return != nil {
					returned += s.Return.Text + " "
				}
			}
			if depth != 5 || len(ids) != 5 {
				t.Errorf("depth %d and %d frames, want 5 and 5", depth, len(ids))
			}
			if returned != "1 1 2 6 " {
				t.Errorf("returned %q", returned)
			}
		})
	}
}

func TestObjectsKeepLinks(t *testing.T) {
	code := map[Language]string{
		Python: "class Node:\n    def __init__(self, v, n=None):\n        self.val = v\n        self.next = n\nhead = Node(1, Node(2))\nd = {'a': [1, 2]}\n",
		CSharp: "var head = new Node { Val = 1, Next = new Node { Val = 2 } };\nvar d = new Dictionary<string, int[]> { [\"a\"] = new[] { 1, 2 } };\nclass Node { public int Val; public Node Next { get; set; } }",
	}
	for _, lang := range Languages {
		t.Run(string(lang), func(t *testing.T) {
			tr := run(t, lang, code[lang], "")
			s := last(tr)
			head := s.Object(variable(s.Top(), "head").Ref)
			if head == nil || head.Type != "Node" || len(head.Fields) != 2 {
				t.Fatalf("head is %+v", head)
			}
			if !strings.EqualFold(head.Fields[1].Name, "next") {
				t.Errorf("field name %q", head.Fields[1].Name)
			}
			if next := s.Object(head.Fields[1].Value.Ref); next == nil || next.Fields[0].Value.Text != "2" {
				t.Errorf("next is %+v", next)
			}
			d := s.Object(variable(s.Top(), "d").Ref)
			if d.Kind != trace.Map || texts(s.Object(d.Pairs[0].Value.Ref).Items) != "1 2" {
				t.Errorf("map is %+v", d)
			}
		})
	}
}

func TestProblems(t *testing.T) {
	cases := []struct {
		name string
		lang Language
		code string
		line int
		want string
	}{
		{"syntax", Python, "x = 1\nif x\n", 2, "expected ':'"},
		{"exception", Python, "x = [1]\n\nx[3]", 3, "IndexError"},
		{"recursion", Python, "def f(n):\n    return f(n + 1)\nf(0)", 1, "base case"},
		{"input", Python, "x = input()", 1, "not available"},
		{"syntax", CSharp, "int x = 1;\nint y = x +;\n", 2, "CS1525"},
		{"exception", CSharp, "int[] x = { 1 };\n\nx[3] = 1;", 3, "IndexOutOfRange"},
		{"emit", CSharp, "int[] a = { 1 };\nref int r = ref a[0];\nawait Task.Delay(1);\nr = 2;", 4, "CS9217"},
		{"recursion", CSharp, "F(0);\nint F(int n) => F(n + 1);", 2, "base case"},
	}
	for _, c := range cases {
		t.Run(string(c.lang)+"/"+c.name, func(t *testing.T) {
			tr := run(t, c.lang, c.code, "")
			if len(tr.Problems) != 1 {
				t.Fatalf("problems %v", tr.Problems)
			}
			if p := tr.Problems[0]; p.Line != c.line || !strings.Contains(p.Message, c.want) {
				t.Errorf("got line %d %q, want line %d with %q", p.Line, p.Message, c.line, c.want)
			}
		})
	}
}

func TestUncaughtExceptionKeepsTheStack(t *testing.T) {
	code := map[Language]string{
		Python: "def f(a):\n    return a[5]\nf([1])",
		CSharp: "F(new[] { 1 });\nstatic int F(int[] a)\n{\n    return a[5];\n}",
	}
	for _, lang := range Languages {
		t.Run(string(lang), func(t *testing.T) {
			s := last(run(t, lang, code[lang], ""))
			if s.Event != trace.Raise || len(s.Stack) != 2 {
				t.Errorf("event %q with %d frames", s.Event, len(s.Stack))
			}
		})
	}
}

func TestStepLimit(t *testing.T) {
	for lang, code := range map[Language]string{
		Python: "i = 0\nwhile True:\n    i += 1",
		CSharp: "int i = 0;\nwhile (true) { i++; }",
	} {
		t.Run(string(lang), func(t *testing.T) {
			tr := run(t, lang, code, "")
			if len(tr.Steps) != MaxSteps || !strings.Contains(tr.Notice, "Stopped after") {
				t.Errorf("%d steps, notice %q", len(tr.Steps), tr.Notice)
			}
		})
	}
}

func TestTimeLimitKeepsSteps(t *testing.T) {
	need(t, Python)
	r := New(shared.cache)
	r.limit = time.Second
	tr, err := r.Trace(context.Background(), Python, "import itertools\nx = 1\nsum(itertools.count())", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Steps) != 2 || !strings.Contains(tr.Notice, "Stopped after 1 second") {
		t.Errorf("%d steps, notice %q", len(tr.Steps), tr.Notice)
	}
}

func TestCancel(t *testing.T) {
	need(t, Python)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	if _, err := shared.Trace(ctx, Python, "import itertools\nsum(itertools.count())", ""); err == nil {
		t.Error("no error after cancelling")
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %v to stop", d)
	}
}

func TestCheck(t *testing.T) {
	code := map[Language]string{
		Python: "def double(x):\n    if x == 3:\n        return 7\n    if x == 4:\n        raise ValueError('no')\n    return [x, x]",
		CSharp: "int[] Double(int x)\n{\n    if (x == 3) return new[] { 7 };\n    if (x == 4) throw new Exception(\"no\");\n    return new[] { x, x };\n}",
	}
	cases := map[Language][]Case{
		Python: {{"double(1)", "[1, 1]"}, {"double(3)", "[3, 3]"}, {"double(4)", "[4, 4]"}},
		CSharp: {{"Double(1)", "new[] {1, 1}"}, {"Double(3)", "new[] {3, 3}"}, {"Double(4)", "new[] {4, 4}"}},
	}
	for _, lang := range Languages {
		t.Run(string(lang), func(t *testing.T) {
			need(t, lang)
			rep, err := shared.Check(context.Background(), lang, code[lang], cases[lang])
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Cases) != 3 || len(rep.Problems) > 0 {
				t.Fatalf("report %+v", rep)
			}
			if !rep.Cases[0].Pass || rep.Cases[1].Pass || rep.Cases[2].Pass {
				t.Errorf("wrong verdicts: %+v", rep.Cases)
			}
			if c := rep.Cases[1]; c.Got != "[7]" && c.Got != "7" || c.Want != "[3, 3]" {
				t.Errorf("got %q want %q", c.Got, c.Want)
			}
			if e := rep.Cases[2].Error; !strings.Contains(e, "no") || !strings.Contains(e, "line ") {
				t.Errorf("error %q", e)
			}
			if rep.Passed(3) {
				t.Error("a failing report counts as passed")
			}
		})
	}
}

func TestCheckReportsMissingFunction(t *testing.T) {
	need(t, CSharp)
	rep, err := shared.Check(context.Background(), CSharp, "int Other(int x) => x;", []Case{{"Solve(1)", "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0].Message, "Solve(1)") {
		t.Errorf("problems %v", rep.Problems)
	}
}

func TestCheckBlamesTheTestThatHangsOrCrashes(t *testing.T) {
	need(t, CSharp)
	code := "int Deep(int x) => x == 0 ? 0 : 1 + Deep(x + 1);"
	rep, err := shared.Check(context.Background(), CSharp, code, []Case{{"Deep(0)", "0"}, {"Deep(1)", "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Cases) != 2 || !rep.Cases[0].Pass || !strings.Contains(rep.Cases[1].Error, "stack space") {
		t.Errorf("report %+v", rep)
	}
}

func TestTraceOfACall(t *testing.T) {
	for lang, c := range map[Language][2]string{
		Python: {"def f(a):\n    a.append(1)\n    return a", "f([5])"},
		CSharp: {"List<int> F(List<int> a)\n{\n    a.Add(1);\n    return a;\n}", "F(new List<int> { 5 })"},
	} {
		t.Run(string(lang), func(t *testing.T) {
			tr := run(t, lang, c[0], c[1])
			s := last(tr)
			if s.Event != trace.Return || s.Return == nil || texts(s.Object(s.Return.Ref).Items) != "5 1" {
				t.Errorf("last step %+v, problems %v", s, tr.Problems)
			}
		})
	}
}

// The rewritten program must compile for ordinary modern C#; if it does not, the
// host falls back to running without steps and leaves a notice.
func TestCSharpFeatures(t *testing.T) {
	code := `using System.Collections;
int total = 0;
int[] numbers = [3, 1, 2];
string label;
if (numbers.Length > 5) label = "big"; else if (numbers.Length > 2) label = "mid"; else label = "small";
foreach (var (value, index) in numbers.Select((v, i) => (v, i))) total += value * index;
var text = total switch { > 4 => "high", _ => "low" };
switch (label)
{
    case "mid":
        total++;
        break;
    default:
        throw new InvalidOperationException();
}
do { total--; } while (total > 0);
var queue = new Queue<int>(numbers);
while (queue.TryDequeue(out var head)) total += head;
int[,] grid = new int[2, 2]; grid[1, 0] = 9;
var heap = new PriorityQueue<string, int>(); heap.Enqueue("a", 2);
var point = new Point(1, 2) with { Y = 5 };
Span<int> span = stackalloc int[2]; span[0] = 1;
Func<int, int> twice = x => { var y = x * 2; return y; };
using (var reader = new StringReader("hi")) label = reader.ReadLine();
int? none = null; int @class = 4;
bool found = Find(numbers, 2, out int where);
for (;;) { if (total++ > 10) break; else continue; }
try { throw new Exception("x"); } catch (Exception e) when (e.Message == "x") { total = 1; } finally { total++; }
var box = new Box<int>(); box.Put(4); Bump(numbers);
foreach (var n in Evens(6)) total += n;
Swap(ref numbers[0], ref numbers[1]);
Console.WriteLine($"{total} {text} {label} {found} {where} {twice(2)} {box.Count} {point} {numbers[1]} {await Later()}");

static bool Find(int[] a, int want, out int at)
{
    for (at = 0; at < a.Length; at++) if (a[at] == want) return true;
    at = -1;
    return false;
}
static void Bump(int[] a) { ref int r = ref a[0]; r = 7; }
static void Swap(ref int a, ref int b) { int t = a; a = b; b = t; if (t > 100) return; }
static IEnumerable<int> Evens(int max) { for (int i = 0; i < max; i += 2) yield return i; }
static async Task<int> Later() { await Task.Delay(1); return 8; }
record Point(int X, int Y);
struct Pair { public int A; public Pair(int a) { A = a; Check(); } void Check() { A++; } }
class Box<T>
{
    readonly List<T> items = new();
    public int Count => items.Count;
    public T Put(T item) { items.Add(item); return item; }
}`
	tr := run(t, CSharp, code, "")
	if len(tr.Problems) > 0 || tr.Notice != "" {
		t.Fatalf("problems %v, notice %q", tr.Problems, tr.Notice)
	}
	if want := "8 high hi True 2 4 1 Point { X = 1, Y = 5 } 7 8\n"; tr.Output != want {
		t.Errorf("output %q, want %q", tr.Output, want)
	}
}

func TestPythonFeatures(t *testing.T) {
	code := `from collections import deque, defaultdict
import heapq
from dataclasses import dataclass, field
@dataclass
class P:
    x: int
    tags: list = field(default_factory=list)
class S:
    __slots__ = ("a", "b")
    def __init__(self):
        self.a = 1
squares = [n * n for n in range(4)]
groups = defaultdict(list)
for w in ["a", "bb", "cc"]:
    groups[len(w)].append(w)
q = deque([(0, "s")])
h = []
heapq.heappush(h, 4)
p, s = P(3), S()
def gen():
    yield 1
    yield 2
total = sum(gen())
try:
    {}["k"]
except KeyError as e:
    total += 1
loop = []
loop.append(loop)
print(total, squares[-1], f"{p}")`
	tr := run(t, Python, code, "")
	if len(tr.Problems) > 0 || tr.Output != "4 9 P(x=3, tags=[])\n" {
		t.Fatalf("problems %v, output %q", tr.Problems, tr.Output)
	}
	s := last(tr)
	if q := s.Object(variable(s.Top(), "q").Ref); q.Items[0].Text != "(0, 's')" {
		t.Errorf("queue %+v", q)
	}
	if loop := variable(s.Top(), "loop").Ref; s.Object(loop).Items[0].Ref != loop {
		t.Error("a list containing itself lost its link")
	}
}

func TestSandboxHidesComputer(t *testing.T) {
	need(t, Python)
	if !shared.Isolated() {
		t.Skip("no sandbox on this computer")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	home, _ := os.UserHomeDir()
	t.Setenv("LEETAL_TEST_SECRET", "hunter2")
	code := `import os, socket
def attempt(name, f):
    try:
        f()
        print(name, "allowed")
    except OSError:
        print(name, "blocked")
attempt("network", lambda: socket.create_connection(("127.0.0.1", ` + port + `), 1))
attempt("write", lambda: open("` + filepath.ToSlash(shared.cache) + `/x", "w"))
attempt("home", lambda: open("` + filepath.ToSlash(home) + `/x", "r"))
print("home files", os.listdir("` + filepath.ToSlash(home) + `") if os.path.isdir("` + filepath.ToSlash(home) + `") else [])
print("secret", "LEETAL_TEST_SECRET" in os.environ)
`
	tr := run(t, Python, code, "")
	for _, want := range []string{"network blocked", "write blocked", "home blocked", "home files []", "secret False"} {
		if !strings.Contains(tr.Output, want) {
			t.Errorf("missing %q in output:\n%s\n%v", want, tr.Output, tr.Problems)
		}
	}
}
