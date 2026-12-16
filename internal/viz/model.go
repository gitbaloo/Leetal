package viz

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gitbaloo/Leetal/internal/trace"
)

// Model knows everything about one run that is needed to draw any of its steps.
// Structure is judged over the whole run, so that a lone list node is already
// drawn as a node before anything has been linked to it.
type Model struct {
	tr     *trace.Trace
	source []string

	links   map[string][]link // object type -> members that point to the same type
	indexes map[string]map[string]bool
	calls   []*call
	drawn   int // how many of calls fit in the picture
}

type link struct {
	field     string
	container bool // the links are inside a list or map, such as "children"
}

func isBack(name string) bool {
	switch strings.ToLower(strings.TrimLeft(name, "_")) {
	case "prev", "previous", "parent", "up":
		return true
	}
	return false
}

func looksLikeLink(name string) bool {
	switch strings.ToLower(strings.TrimLeft(name, "_")) {
	case "next", "prev", "previous", "left", "right", "parent", "child":
		return true
	}
	return false
}

func looksLikeLinks(name string) bool {
	switch strings.ToLower(strings.TrimLeft(name, "_")) {
	case "children", "child", "neighbors", "neighbours", "kids":
		return true
	}
	return false
}

func isNull(v trace.Value) bool { return v.Ref == 0 && (v.Text == "None" || v.Text == "null") }

var subscript = regexp.MustCompile(`([A-Za-z_][\w.]*)((?:\[[^\[\]]+\])+)`)
var midpoint = regexp.MustCompile(`([A-Za-z_]\w*)\s*=\s*([^=\n;]*(?:/|>>)[^=\n;]*)`)
var identifier = regexp.MustCompile(`[A-Za-z_]\w*`)

// NewModel studies a run. source is the program that produced it.
func NewModel(tr *trace.Trace, source string) *Model {
	m := &Model{
		tr: tr, source: strings.Split(source, "\n"),
		links: map[string][]link{}, indexes: map[string]map[string]bool{},
	}
	for i := range tr.Steps {
		s := &tr.Steps[i]
		for j := range s.Heap {
			m.findLinks(s, &s.Heap[j])
		}
	}
	for _, hit := range subscript.FindAllStringSubmatch(source, -1) {
		if m.indexes[hit[1]] == nil {
			m.indexes[hit[1]] = map[string]bool{}
		}
		for _, name := range identifier.FindAllString(hit[2], -1) {
			m.indexes[hit[1]][name] = true
		}
	}
	// In binary search low and high never index the list themselves, but the
	// middle is computed from them, so they are positions in it too.
	for _, hit := range midpoint.FindAllStringSubmatch(source, -1) {
		for _, used := range m.indexes {
			if used[hit[1]] {
				for _, name := range identifier.FindAllString(hit[2], -1) {
					used[name] = true
				}
			}
		}
	}
	m.findCalls()
	return m
}

func (m *Model) findLinks(s *trace.Step, o *trace.Object) {
	if o.Kind != trace.Struct {
		return
	}
	for _, f := range o.Fields {
		l := link{field: f.Name}
		found := isNull(f.Value) && looksLikeLink(f.Name)
		if t := s.Object(f.Value.Ref); t != nil {
			if t.Kind == trace.Struct {
				found = t.Type == o.Type
			} else {
				l.container = true
				found = looksLikeLinks(f.Name)
				for _, v := range elements(t) {
					if e := s.Object(v.Ref); e != nil && e.Type == o.Type {
						found = true
					}
				}
			}
		}
		if found && !slices.ContainsFunc(m.links[o.Type], func(k link) bool { return k.field == f.Name }) {
			m.links[o.Type] = append(m.links[o.Type], l)
		}
	}
}

func elements(o *trace.Object) []trace.Value {
	if o.Kind != trace.Map {
		return o.Items
	}
	var out []trace.Value
	for _, p := range o.Pairs {
		out = append(out, p.Value)
	}
	return out
}

func (m *Model) isNode(o *trace.Object) bool {
	return o != nil && o.Kind == trace.Struct && len(m.links[o.Type]) > 0
}

// isChain reports whether nodes of this type have a single way forward.
func (m *Model) isChain(typ string) bool {
	forward := 0
	for _, l := range m.links[typ] {
		if l.container {
			return false
		}
		if !isBack(l.field) {
			forward++
		}
	}
	return forward <= 1
}

func field(o *trace.Object, name string) (trace.Value, bool) {
	for _, f := range o.Fields {
		if f.Name == name {
			return f.Value, true
		}
	}
	return trace.Value{}, false
}

// nodeText picks the value shown inside a node and the details shown below it.
func (m *Model) nodeText(o *trace.Object) (main, detail string) {
	var plain []trace.Field
	for _, f := range o.Fields {
		isLink := slices.ContainsFunc(m.links[o.Type], func(l link) bool { return l.field == f.Name })
		if f.Value.Ref == 0 && !isLink {
			plain = append(plain, f)
		}
	}
	best := -1
	for _, want := range []string{"val", "value", "data", "key", "item", "name"} {
		for i, f := range plain {
			if best < 0 && strings.EqualFold(strings.TrimLeft(f.Name, "_"), want) {
				best = i
			}
		}
	}
	if best < 0 && len(plain) > 0 && plain[0].Value.Type != "bool" {
		best = 0
	}
	var extra []string
	for i, f := range plain {
		if i == best {
			main = clip(f.Value.Text, 12)
		} else if len(extra) < 2 && !isNull(f.Value) && f.Value.Text != "False" && f.Value.Text != "false" {
			extra = append(extra, f.Name+"="+f.Value.Text)
		}
	}
	return main, clip(strings.Join(extra, " "), 18)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// summary describes a value in a few characters, for use inside a cell.
func (m *Model) summary(s *trace.Step, v trace.Value, depth int) string {
	o := s.Object(v.Ref)
	if o == nil {
		return clip(v.Text, 14)
	}
	switch {
	case o.Kind == trace.Struct:
		if main, _ := m.nodeText(o); main != "" {
			return o.Type + " " + main
		}
		return o.Type
	case depth > 0:
		return "…"
	}
	open, shut := "[", "]"
	var parts []string
	if o.Kind == trace.Map {
		open, shut = "{", "}"
		for _, p := range o.Pairs {
			parts = append(parts, m.summary(s, p.Key, 1)+":"+m.summary(s, p.Value, 1))
		}
	} else {
		if o.Kind == trace.Set {
			open, shut = "{", "}"
		}
		for _, v := range o.Items {
			parts = append(parts, m.summary(s, v, 1))
		}
	}
	return clip(open+strings.Join(parts, ", ")+shut, 24)
}

// ---- index expressions

// evaluate works out simple index expressions such as i, j+1, lo-1 and -1.
func evaluate(expr string, f *trace.Frame) (int, bool) {
	expr = strings.ReplaceAll(expr, " ", "")
	if expr == "" || f == nil {
		return 0, false
	}
	total, sign, start := 0, 1, 0
	term := func(end int) bool {
		t := expr[start:end]
		if t == "" {
			return start == 0 // a leading sign
		}
		n, err := strconv.Atoi(t)
		if err != nil {
			v, ok := intVar(f, t)
			if !ok {
				return false
			}
			n = v
		}
		total += sign * n
		return true
	}
	for i, r := range expr {
		if r != '+' && r != '-' {
			continue
		}
		if !term(i) {
			return 0, false
		}
		sign, start = 1, i+1
		if r == '-' {
			sign = -1
		}
	}
	if start == len(expr) || !term(len(expr)) {
		return 0, false
	}
	return total, true
}

func intVar(f *trace.Frame, name string) (int, bool) {
	for _, v := range f.Vars {
		if v.Name == name && v.Value.Ref == 0 {
			n, err := strconv.Atoi(v.Value.Text)
			return n, err == nil
		}
	}
	return 0, false
}

// reads returns the positions that the line about to run uses to index any of
// the given names: {2} for a[i] when i is 2, {1, 0} for grid[r][c] or grid[r, c].
func (m *Model) reads(s *trace.Step, names []string) [][]int {
	if s.Event != trace.Line || s.Line < 1 || s.Line > len(m.source) {
		return nil
	}
	var out [][]int
	for _, hit := range subscript.FindAllStringSubmatch(m.source[s.Line-1], -1) {
		if !slices.Contains(names, hit[1]) {
			continue
		}
		var at []int
		inner := strings.ReplaceAll(strings.Trim(hit[2], "[]"), "][", ",")
		for _, e := range strings.Split(inner, ",") {
			n, ok := evaluate(e, s.Top())
			if !ok {
				at = nil
				break
			}
			at = append(at, n)
		}
		if at != nil {
			out = append(out, at)
		}
	}
	return out
}

// ---- call tree

// call is one function call in the tree drawn for recursive programs.
type call struct {
	id, depth   int
	fn, args    string
	parent      *call
	children    []*call
	first, last int // steps between which it is on the stack
	returned    string
	x           float32
}

const maxCalls = 63

// findCalls rebuilds the tree of calls from the stacks, if there is recursion.
func (m *Model) findCalls() {
	byID := map[int]*call{}
	var order []*call
	recursive := false
	for i := range m.tr.Steps {
		s := &m.tr.Steps[i]
		var parent *call
		for d := range s.Stack {
			f := &s.Stack[d]
			c := byID[f.ID]
			if c == nil {
				c = &call{id: f.ID, fn: f.Func, parent: parent, first: i, depth: d}
				var args []string
				for _, v := range f.Vars {
					if v.Name != "this" && v.Name != "self" {
						args = append(args, clip(m.summary(s, v.Value, 0), 12))
					}
				}
				c.args = clip(strings.Join(args, ", "), 18)
				byID[f.ID] = c
				order = append(order, c)
				for up := parent; up != nil; up = up.parent {
					recursive = recursive || up.fn == c.fn
				}
			}
			c.last = i
			parent = c
		}
		if top := s.Top(); top != nil && s.Event == trace.Return && s.Return != nil && !isNull(*s.Return) {
			byID[top.ID].returned = clip(m.summary(s, *s.Return, 0), 12)
		}
	}
	if !recursive {
		return
	}
	// Only functions that take part in the recursion are worth showing.
	for _, c := range order {
		if c.fn == "main" && c.parent == nil {
			continue
		}
		m.calls = append(m.calls, c)
	}
	m.drawn = min(len(m.calls), maxCalls)
	for _, c := range m.calls[:m.drawn] {
		if c.parent != nil {
			c.parent.children = append(c.parent.children, c)
		}
	}
}
