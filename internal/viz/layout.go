package viz

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/gitbaloo/Leetal/internal/trace"
)

// Options are the learner's display choices.
type Options struct {
	Bars bool // draw lists of numbers as a bar chart as well
}

// Scene draws step i.
func (m *Model) Scene(i int, opt Options) Scene {
	if i < 0 || i >= len(m.tr.Steps) {
		return Scene{}
	}
	p := &painter{Model: m, opt: opt, i: i, step: &m.tr.Steps[i], names: map[int][]name{}}
	if i > 0 {
		p.prev = &m.tr.Steps[i-1]
	}
	p.nameObjects()

	groups := []*group{p.variables()}
	seen := map[string]bool{}
	for _, id := range p.order {
		o := p.step.Object(id)
		switch {
		case p.isNode(o):
			if !seen[o.Type] {
				seen[o.Type] = true
				groups = append(groups, p.nodes(o.Type))
			}
		case o.Kind == trace.Struct:
			groups = append(groups, p.card(o))
		case o.Kind == trace.Map:
			if g := p.graph(o); g != nil {
				groups = append(groups, g)
			} else {
				groups = append(groups, p.table(o))
			}
		case o.Kind == trace.Set:
			groups = append(groups, p.chips(o))
		default:
			if g := p.matrix(o); g != nil {
				groups = append(groups, g)
			} else {
				groups = append(groups, p.array(o))
			}
		}
	}
	if len(m.calls) > 0 {
		groups = append(groups, p.callTree())
	}
	return stackGroups(groups)
}

// name is a variable that refers to an object. Current ones belong to the
// function that is running; the others to its callers.
type name struct {
	text    string
	current bool
}

type painter struct {
	*Model
	opt        Options
	i          int
	step, prev *trace.Step
	names      map[int][]name
	order      []int // objects to draw, oldest first so that they stay in place
}

func (p *painter) nameObjects() {
	add := func(ref int, n name) bool {
		for _, old := range p.names[ref] {
			if old.text == n.text {
				return false
			}
		}
		if len(p.names[ref]) == 0 {
			p.order = append(p.order, ref)
		}
		p.names[ref] = append(p.names[ref], n)
		return true
	}
	var follow func(v trace.Value, n name, depth int)
	follow = func(v trace.Value, n name, depth int) {
		o := p.step.Object(v.Ref)
		if o == nil || !add(v.Ref, n) || depth > 2 || o.Kind != trace.Struct || p.isNode(o) {
			return
		}
		// A wrapper such as `class Stack { items }` is only interesting for
		// what is inside it.
		for _, f := range o.Fields {
			follow(f.Value, name{n.text + "." + f.Name, n.current}, depth+1)
		}
	}
	for d := len(p.step.Stack) - 1; d >= 0; d-- {
		for _, v := range p.step.Stack[d].Vars {
			follow(v.Value, name{v.Name, d == len(p.step.Stack)-1}, 0)
		}
	}
	slices.Sort(p.order)
}

// currentNames returns what the running function calls an object.
func (p *painter) currentNames(id int) []string {
	var out []string
	for _, n := range p.names[id] {
		if n.current {
			out = append(out, n.text)
		}
	}
	return out
}

// title writes the names and type of an object above it.
func (p *painter) title(g *group, o *trace.Object) float32 {
	current := strings.Join(p.currentNames(o.ID), ", ")
	var others []string
	for _, n := range p.names[o.ID] {
		if !n.current {
			others = append(others, n.text)
		}
	}
	x := float32(0)
	if current != "" {
		g.label(g.key("title"), current, 0, 0, textSize, Ink).Bold = true
		x = textWidth(current, textSize) + 10
	}
	note := o.Type
	if len(others) > 0 {
		note = strings.Join(others, ", ") + "  " + note
	}
	g.label(g.key("type"), note, x, 2, smallSize+1, Faint)
	return 26
}

func (p *painter) was(id int) *trace.Object { return p.prev.Object(id) }

func sameValue(a, b trace.Value) bool { return a.Ref == b.Ref && a.Text == b.Text }

// ---- plain variables

// variables shows the running function's simple values in a row at the top.
func (p *painter) variables() *group {
	g := &group{id: "vars"}
	g.grow(0, 48) // always take up space, so that the rest does not jump around
	f := p.step.Top()
	if f == nil {
		return g
	}
	var before *trace.Frame
	if p.prev != nil {
		for i := range p.prev.Stack {
			if p.prev.Stack[i].ID == f.ID {
				before = &p.prev.Stack[i]
			}
		}
	}
	x := float32(0)
	chip := func(key, label, value string, fill, stroke, ink Tone) {
		w := max(40, textWidth(value, textSize)+18, textWidth(label, smallSize)+6)
		g.text(g.key("%s.n", key), label, x, 0, w, smallSize, Faint)
		g.box(g.key("%s.b", key), x, 18, w, 28, 6, fill, stroke)
		g.text(g.key("%s.v", key), value, x, 22, w, textSize, ink)
		x += w + 8
	}
	for _, v := range f.Vars {
		if v.Value.Ref != 0 {
			continue
		}
		fill, ink := Surface, Ink
		if before != nil && p.step.Event != trace.Call {
			changed := true
			for _, old := range before.Vars {
				if old.Name == v.Name && sameValue(old.Value, v.Value) {
					changed = false
				}
			}
			if changed {
				fill, ink = Changed, OnAccent
			}
		}
		chip(v.Name, v.Name, clip(v.Value.Text, 24), fill, Outline, ink)
	}
	if r := p.step.Return; r != nil && p.step.Event == trace.Return && !isNull(*r) {
		chip("return", "returns", p.summary(p.step, *r, 0), Surface, Pointer, Pointer)
	}
	if len(g.shapes) == 0 {
		none := "no variables yet"
		if len(f.Vars) > 0 {
			none = "no simple variables here"
		}
		g.label(g.key("none"), none, 0, 22, smallSize, Faint)
	}
	return g
}

// ---- lists

func (p *painter) pointersInto(o *trace.Object) map[int][]string {
	out := map[int][]string{}
	f := p.step.Top()
	if f == nil {
		return out
	}
	used := map[string]bool{}
	for _, n := range p.currentNames(o.ID) {
		for v := range p.indexes[n] {
			used[v] = true
		}
	}
	for _, v := range f.Vars {
		if at, ok := intVar(f, v.Name); ok && used[v.Name] && at >= 0 && at <= len(o.Items) {
			out[at] = append(out[at], v.Name)
		}
	}
	return out
}

// swapped finds two positions that traded values since the previous step.
func swapped(old, now *trace.Object) (int, int, bool) {
	if old == nil || len(old.Items) != len(now.Items) {
		return 0, 0, false
	}
	var diff []int
	for i := range now.Items {
		if !sameValue(old.Items[i], now.Items[i]) {
			diff = append(diff, i)
		}
	}
	if len(diff) != 2 || !sameValue(old.Items[diff[0]], now.Items[diff[1]]) || !sameValue(old.Items[diff[1]], now.Items[diff[0]]) {
		return 0, 0, false
	}
	return diff[0], diff[1], true
}

const barHeight = 72

func (p *painter) array(o *trace.Object) *group {
	g := &group{id: "o" + strconv.Itoa(o.ID)}
	top := p.title(g, o)
	old := p.was(o.ID)

	labels := make([]string, len(o.Items))
	numbers := make([]float64, len(o.Items))
	bars := p.opt.Bars && len(o.Items) > 1
	highest := 0.0
	w := float32(42)
	for i, v := range o.Items {
		labels[i] = p.summary(p.step, v, 0)
		w = max(w, textWidth(labels[i], textSize)+16)
		n, err := strconv.ParseFloat(v.Text, 64)
		if err != nil || n < 0 || v.Ref != 0 {
			bars = false
		}
		numbers[i] = n
		highest = max(highest, n)
	}
	if bars && highest > 0 {
		for i, n := range numbers {
			h := max(3, float32(n/highest)*barHeight)
			g.box(g.key("bar%d", i), float32(i)*w+5, top+barHeight-h, w-10, h, 3, Visited, None)
		}
		top += barHeight + 4
	}

	active := map[int]bool{}
	for _, at := range p.reads(p.step, p.currentNames(o.ID)) {
		i := at[0]
		if i < 0 {
			i += len(o.Items) // Python counts from the end
		}
		active[i] = true
	}
	if len(o.Items) == 0 {
		g.box(g.key("empty"), 0, top, w, 40, 4, None, Outline)
		g.text(g.key("emptyText"), "empty", 0, top+12, w, smallSize, Faint)
	}
	var outlined []Shape
	for i := range o.Items {
		x := float32(i) * w
		fill, ink := Surface, Ink
		if old != nil && (i >= len(old.Items) || !sameValue(old.Items[i], o.Items[i])) {
			fill, ink = Changed, OnAccent
		}
		g.box(g.key("cell%d", i), x, top, w, 40, 4, fill, Outline)
		if active[i] {
			outlined = append(outlined, Shape{Key: g.key("active%d", i), Kind: Box, X: x, Y: top, W: w, H: 40, Radius: 4, Stroke: Active, Thick: true})
		}
		g.text(g.key("value%d", i), labels[i], x, top+10, w, textSize, ink)
		g.text(g.key("index%d", i), strconv.Itoa(i), x, top+43, w, smallSize, Faint)
	}
	g.shapes = append(g.shapes, outlined...) // over the neighbouring cells' borders
	if i, j, ok := swapped(old, o); ok {
		for _, pair := range [][2]int{{i, j}, {j, i}} {
			for _, part := range []string{"value%d", "bar%d"} {
				to, from := g.find(g.key(part, pair[0])), float32(pair[1])*w
				if to != nil {
					to.From = &Point{from + to.X - float32(pair[0])*w, to.Y}
				}
			}
		}
	}
	y := top + 60
	for at, names := range p.pointersInto(o) {
		x := float32(at) * w
		g.text(g.key("ptr%d", at), "↑", x, y-2, w, textSize, Pointer)
		g.text(g.key("ptrName%d", at), strings.Join(names, ","), x, y+14, w, textSize, Pointer).Bold = true
	}
	for _, n := range p.names[o.ID] {
		if len(p.indexes[n.text]) > 0 { // keep room for pointers that come and go
			g.grow(0, y+32)
		}
	}
	if end := endLabel(o.Type); end != "" && len(o.Items) > 0 {
		g.label(g.key("end"), "← "+end+" is at 0", float32(len(o.Items))*w+10, top+13, smallSize, Faint)
	}
	if o.More > 0 {
		g.label(g.key("more"), "+"+strconv.Itoa(o.More)+" more", float32(len(o.Items))*w+10, top+13, smallSize, Faint)
	}
	return g
}

func (g *group) find(key string) *Shape {
	for i := range g.shapes {
		if g.shapes[i].Key == key {
			return &g.shapes[i]
		}
	}
	return nil
}

func endLabel(typ string) string {
	switch {
	case strings.HasPrefix(typ, "Stack<"):
		return "top"
	case strings.HasPrefix(typ, "Queue<"), typ == "deque":
		return "front"
	}
	return ""
}

// matrix draws a list of equally simple lists as a grid, or returns nil.
func (p *painter) matrix(o *trace.Object) *group {
	if len(o.Items) == 0 {
		return nil
	}
	rows := make([]*trace.Object, len(o.Items))
	w := float32(34)
	for r, v := range o.Items {
		row := p.step.Object(v.Ref)
		if row == nil || row.Kind != trace.List || len(row.Items) == 0 {
			return nil
		}
		for _, c := range row.Items {
			if c.Ref != 0 {
				return nil
			}
			w = max(w, textWidth(clip(c.Text, 10), textSize)+14)
		}
		rows[r] = row
	}
	g := &group{id: "o" + strconv.Itoa(o.ID)}
	top := p.title(g, o) + 16
	const h, left = 32, 26
	active := map[[2]int]bool{}
	for _, at := range p.reads(p.step, p.currentNames(o.ID)) {
		for c := range rows[min(max(at[0], 0), len(rows)-1)].Items {
			if len(at) == 1 || at[1] == c {
				active[[2]int{at[0], c}] = true
			}
		}
	}
	var outlined []Shape
	for r, row := range rows {
		y := top + float32(r)*h
		g.text(g.key("r%d", r), strconv.Itoa(r), 0, y+8, left-6, smallSize, Faint)
		old := p.was(row.ID)
		for c, v := range row.Items {
			x := left + float32(c)*w
			if g.find(g.key("c%d", c)) == nil {
				g.text(g.key("c%d", c), strconv.Itoa(c), x, top-17, w, smallSize, Faint)
			}
			fill, ink := Surface, Ink
			if old != nil && (c >= len(old.Items) || !sameValue(old.Items[c], v)) {
				fill, ink = Changed, OnAccent
			}
			g.box(g.key("%d.%d", r, c), x, y, w, h, 3, fill, Outline)
			g.text(g.key("%d.%dv", r, c), clip(v.Text, 10), x, y+7, w, textSize, ink)
			if active[[2]int{r, c}] {
				outlined = append(outlined, Shape{Key: g.key("active%d.%d", r, c), Kind: Box, X: x, Y: y, W: w, H: h, Radius: 3, Stroke: Active, Thick: true})
			}
		}
	}
	g.shapes = append(g.shapes, outlined...)
	return g
}

// ---- sets, maps and plain objects

func (p *painter) chips(o *trace.Object) *group {
	g := &group{id: "o" + strconv.Itoa(o.ID)}
	top := p.title(g, o)
	old := p.was(o.ID)
	x, y := float32(0), top
	if len(o.Items) == 0 {
		g.box(g.key("empty"), 0, top, 52, 30, 15, None, Outline)
		g.text(g.key("emptyText"), "empty", 0, top+7, 52, smallSize, Faint)
	}
	for _, v := range o.Items {
		text := p.summary(p.step, v, 0)
		w := max(34, textWidth(text, textSize)+20)
		if x > 0 && x+w > 560 {
			x, y = 0, y+36
		}
		fill, ink := Surface, Ink
		if old != nil && !slices.ContainsFunc(old.Items, func(u trace.Value) bool { return sameValue(u, v) }) {
			fill, ink = Changed, OnAccent
		}
		key := v.Text + "#" + strconv.Itoa(v.Ref)
		g.box(g.key("%s", key), x, y, w, 30, 15, fill, Outline)
		g.text(g.key("%sv", key), text, x, y+5, w, textSize, ink)
		x += w + 6
	}
	return g
}

func (p *painter) table(o *trace.Object) *group {
	g := &group{id: "o" + strconv.Itoa(o.ID)}
	top := p.title(g, o)
	old := p.was(o.ID)
	if len(o.Pairs) == 0 {
		g.box(g.key("empty"), 0, top, 52, 30, 4, None, Outline)
		g.text(g.key("emptyText"), "empty", 0, top+7, 52, smallSize, Faint)
	}
	kw, vw := float32(40), float32(40)
	for _, e := range o.Pairs {
		kw = max(kw, textWidth(p.summary(p.step, e.Key, 0), textSize)+18)
		vw = max(vw, textWidth(p.summary(p.step, e.Value, 0), textSize)+18)
	}
	const perColumn = 8
	for i, e := range o.Pairs {
		x := float32(i/perColumn) * (kw + vw + 20)
		y := top + float32(i%perColumn)*30
		fill, ink := Surface, Ink
		if old != nil && !slices.ContainsFunc(old.Pairs, func(u trace.Pair) bool { return sameValue(u.Key, e.Key) && sameValue(u.Value, e.Value) }) {
			fill, ink = Changed, OnAccent
		}
		g.box(g.key("%d.k", i), x, y, kw, 30, 3, None, Outline)
		g.text(g.key("%d.kt", i), p.summary(p.step, e.Key, 0), x, y+6, kw, textSize, Pointer)
		g.box(g.key("%d.v", i), x+kw, y, vw, 30, 3, fill, Outline)
		g.text(g.key("%d.vt", i), p.summary(p.step, e.Value, 0), x+kw, y+6, vw, textSize, ink)
	}
	return g
}

func (p *painter) card(o *trace.Object) *group {
	g := &group{id: "o" + strconv.Itoa(o.ID)}
	var simple []trace.Field
	for _, f := range o.Fields {
		if f.Value.Ref == 0 {
			simple = append(simple, f)
		}
	}
	if len(simple) == 0 {
		return g // its contents are drawn on their own
	}
	top := p.title(g, o)
	old := p.was(o.ID)
	x := float32(0)
	for _, f := range simple {
		text := clip(f.Value.Text, 20)
		w := max(44, textWidth(text, textSize)+18, textWidth(f.Name, smallSize)+8)
		fill, ink := Surface, Ink
		if old != nil {
			if v, ok := field(old, f.Name); !ok || !sameValue(v, f.Value) {
				fill, ink = Changed, OnAccent
			}
		}
		g.text(g.key("%s.n", f.Name), f.Name, x, top, w, smallSize, Faint)
		g.box(g.key("%s.b", f.Name), x, top+18, w, 28, 4, fill, Outline)
		g.text(g.key("%s.v", f.Name), text, x, top+22, w, textSize, ink)
		x += w + 4
	}
	return g
}

// ---- graphs

// graph draws a map from each node to its neighbours, or returns nil if the map
// is something else.
func (p *painter) graph(o *trace.Object) *group {
	if len(o.Pairs) < 2 {
		return nil
	}
	at := map[string]int{}
	for i, e := range o.Pairs {
		if e.Key.Ref != 0 {
			return nil
		}
		at[e.Key.Text] = i
	}
	type edge struct {
		from, to int
		label    string
	}
	var edges []edge
	has := map[[2]int]bool{}
	for i, e := range o.Pairs {
		next := p.step.Object(e.Value.Ref)
		if next == nil || next.Kind == trace.Struct {
			return nil
		}
		add := func(v trace.Value, label string) bool {
			to, ok := at[v.Text]
			if !ok || v.Ref != 0 {
				return false
			}
			edges = append(edges, edge{i, to, label})
			has[[2]int{i, to}] = true
			return true
		}
		for _, v := range next.Items {
			if !add(v, "") {
				return nil
			}
		}
		for _, n := range next.Pairs { // {"a": {"b": 4}} has weighted edges
			if !add(n.Key, n.Value.Text) {
				return nil
			}
		}
	}
	if len(edges) == 0 {
		return nil
	}

	g := &group{id: "o" + strconv.Itoa(o.ID)}
	top := p.title(g, o) + 18
	n := len(o.Pairs)
	size := float32(40)
	for _, e := range o.Pairs {
		size = max(size, textWidth(clip(e.Key.Text, 10), textSize)+16)
	}
	radius := max(74, float32(n)*size*0.24)
	cx, cy := radius+size/2+20, top+radius+20
	pos := func(i int) (float64, float64) {
		a := 2*math.Pi*float64(i)/float64(n) - math.Pi/2
		return float64(cx) + float64(radius)*1.25*math.Cos(a), float64(cy) + float64(radius)*math.Sin(a)
	}
	cx += radius * 0.25
	for _, e := range edges {
		if has[[2]int{e.to, e.from}] && e.from > e.to {
			continue // one line for both directions
		}
		x1, y1 := pos(e.from)
		x2, y2 := pos(e.to)
		d := math.Hypot(x2-x1, y2-y1)
		if d == 0 {
			continue
		}
		kind := Arrow
		if has[[2]int{e.to, e.from}] {
			kind = Line
		}
		// Stop at the edge of the node so that the arrow head is visible.
		trimX, trimY := (x2-x1)/d*float64(size/2+2), (y2-y1)/d*22
		g.link(g.key("e%d-%d", e.from, e.to), kind, float32(x1+trimX), float32(y1+trimY), float32(x2-trimX), float32(y2-trimY), Outline)
		if e.label != "" {
			g.text(g.key("w%d-%d", e.from, e.to), clip(e.label, 6), float32((x1+x2)/2)-18, float32((y1+y2)/2)-16, 36, smallSize, Faint)
		}
	}

	visited, here := p.nodeMarks(at)
	for i, e := range o.Pairs {
		x, y := pos(i)
		left, up := float32(x)-size/2, float32(y)-20
		fill, stroke, ink := Surface, Outline, Ink
		if visited[i] {
			fill, ink = Visited, OnAccent
		}
		if len(here[i]) > 0 {
			stroke = Active
		}
		g.box(g.key("n%d", i), left, up, size, 40, 20, fill, stroke)
		g.text(g.key("n%dt", i), clip(e.Key.Text, 10), left, up+10, size, textSize, ink)
		if len(here[i]) > 0 {
			label := up - 18
			if float32(y) > cy+1 { // the edges of the lower nodes run upwards
				label = up + 42
			}
			g.text(g.key("n%dp", i), strings.Join(here[i], ","), left-20, label, size+40, smallSize+1, Pointer).Bold = true
		}
	}
	return g
}

// nodeMarks finds graph nodes that are in a set or visited list, and the ones
// that a variable with a telling name is currently at.
func (p *painter) nodeMarks(at map[string]int) (map[int]bool, map[int][]string) {
	visited, here := map[int]bool{}, map[int][]string{}
	f := p.step.Top()
	if f == nil {
		return visited, here
	}
	for _, v := range f.Vars {
		if o := p.step.Object(v.Value.Ref); o != nil {
			lower := strings.ToLower(v.Name)
			if o.Kind == trace.Set || strings.Contains(lower, "visited") || strings.Contains(lower, "seen") {
				for _, item := range o.Items {
					if i, ok := at[item.Text]; ok {
						visited[i] = true
					}
				}
			}
			continue
		}
		i, ok := at[v.Value.Text]
		if !ok {
			continue
		}
		switch strings.ToLower(v.Name) {
		case "node", "cur", "curr", "current", "u", "v", "n", "next", "neighbor", "neighbour", "nb", "nei", "start", "vertex":
			here[i] = append(here[i], v.Name)
		default:
			if v.Value.Type == "str" || v.Value.Type == "string" {
				here[i] = append(here[i], v.Name)
			}
		}
	}
	return visited, here
}
