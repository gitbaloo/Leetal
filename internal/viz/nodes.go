package viz

import (
	"slices"
	"strconv"
	"strings"

	"github.com/gitbaloo/Leetal/internal/trace"
)

const nodeHeight = 38

// child is a link out of a node.
type child struct {
	id    int
	field string
	label string // the key, for children kept in a map
	side  int    // -1 for left, 1 for right, 0 when order is all that matters
}

func (p *painter) children(o *trace.Object) []child {
	var out []child
	for _, l := range p.links[o.Type] {
		if isBack(l.field) {
			continue
		}
		v, _ := field(o, l.field)
		t := p.step.Object(v.Ref)
		if t == nil {
			continue
		}
		if !l.container {
			side := 0
			switch strings.ToLower(strings.TrimLeft(l.field, "_")) {
			case "left":
				side = -1
			case "right":
				side = 1
			}
			out = append(out, child{id: t.ID, field: l.field, side: side})
			continue
		}
		for i, v := range t.Items {
			if p.isNode(p.step.Object(v.Ref)) {
				out = append(out, child{id: v.Ref, field: l.field + strconv.Itoa(i)})
			}
		}
		for _, e := range t.Pairs {
			if p.isNode(p.step.Object(e.Value.Ref)) {
				out = append(out, child{id: e.Value.Ref, field: l.field + e.Key.Text, label: e.Key.Text})
			}
		}
	}
	return out
}

// nodes draws every node of one type: as rows if each has a single successor,
// otherwise as trees.
func (p *painter) nodes(typ string) *group {
	g := &group{id: "t" + typ}
	g.label(g.key("type"), typ, 0, 0, smallSize+1, Faint)

	var all []*trace.Object
	pointedAt := map[int]bool{}
	keys := map[int]string{} // how a parent's map refers to this node
	for i := range p.step.Heap {
		if o := &p.step.Heap[i]; o.Type == typ {
			all = append(all, o)
			for _, c := range p.children(o) {
				if c.id != o.ID {
					pointedAt[c.id] = true
					keys[c.id] = c.label
				}
			}
		}
	}
	slices.SortFunc(all, func(a, b *trace.Object) int { return a.ID - b.ID })
	// Start from nodes nothing points at; a circle has none, so then any will do.
	starts := slices.Clone(all)
	slices.SortStableFunc(starts, func(a, b *trace.Object) int {
		switch {
		case pointedAt[a.ID] == pointedAt[b.ID]:
			return 0
		case pointedAt[b.ID]:
			return -1
		}
		return 1
	})

	// A node without a value of its own, as in a trie, shows its key instead.
	text := func(o *trace.Object) (string, string) {
		main, detail := p.nodeText(o)
		if main == "" {
			main = clip(keys[o.ID], 12)
		}
		return main, detail
	}

	place := map[int]Point{} // centre of each node
	width := map[int]float32{}
	for _, o := range all {
		main, _ := text(o)
		width[o.ID] = max(nodeHeight, textWidth(main, textSize)+18)
	}
	if p.isChain(typ) {
		p.placeRows(g, starts, place, width)
	} else {
		p.placeTrees(g, starts, place, width)
	}

	for _, o := range all {
		at := place[o.ID]
		old := p.was(o.ID)
		main, detail := text(o)
		fill, ink := Surface, Ink
		if old != nil {
			before, _ := p.nodeText(old)
			if now, _ := p.nodeText(o); before != now {
				fill, ink = Changed, OnAccent
			}
		} else if p.prev != nil {
			fill, ink = Changed, OnAccent
		}
		var current, outer []string
		for _, n := range p.names[o.ID] {
			if n.current {
				current = append(current, n.text)
			} else {
				outer = append(outer, n.text)
			}
		}
		stroke := Outline
		if len(current) > 0 {
			stroke = Pointer
		}
		radius := float32(nodeHeight / 2)
		if p.isChain(typ) {
			radius = 6
		}
		id, w := strconv.Itoa(o.ID), width[o.ID]
		left, top := at.X-w/2, at.Y-nodeHeight/2
		g.box(g.key("%s", id), left, top, w, nodeHeight, radius, fill, stroke)
		g.text(g.key("%sv", id), main, left, top+9, w, textSize, ink)
		if detail != "" {
			g.text(g.key("%sd", id), detail, left-20, top+nodeHeight+1, w+40, smallSize, Faint)
		}
		if len(current) > 0 {
			g.above(g.key("%sp", id), strings.Join(current, ", "), at.X, top-19, smallSize+1, Pointer).Bold = true
		} else if len(outer) > 0 {
			g.above(g.key("%sp", id), strings.Join(outer, ", "), at.X, top-18, smallSize, Faint)
		}
	}
	return g
}

// linkTone highlights a link that was made or redirected by the last step.
func (p *painter) linkTone(o *trace.Object, fieldName string, to int) Tone {
	old := p.was(o.ID)
	if old == nil {
		return Outline
	}
	if v, ok := field(old, fieldName); ok && v.Ref == to {
		return Outline
	}
	if _, ok := field(o, fieldName); !ok {
		return Outline // the link is inside a container
	}
	return Changed
}

func (p *painter) placeRows(g *group, starts []*trace.Object, place map[int]Point, width map[int]float32) {
	const gap, rowHeight = 46, 92
	y := float32(62)
	var rows [][]*trace.Object
	for _, o := range starts {
		var row []*trace.Object
		x := float32(0)
		for o != nil {
			if _, done := place[o.ID]; done {
				break
			}
			w := width[o.ID]
			place[o.ID] = Point{x + w/2, y}
			x += w + gap
			row = append(row, o)
			next := p.children(o)
			if len(next) == 0 {
				break
			}
			o = p.step.Object(next[0].id)
		}
		if row != nil {
			rows = append(rows, row)
			y += rowHeight
		}
	}
	for _, row := range rows {
		for _, o := range row {
			a := place[o.ID]
			right := a.X + width[o.ID]/2
			for _, l := range p.links[o.Type] {
				v, ok := field(o, l.field)
				if !ok || strings.EqualFold(strings.TrimLeft(l.field, "_"), "parent") {
					continue
				}
				key := g.key("%d.%s", o.ID, l.field)
				tone := p.linkTone(o, l.field, v.Ref)
				b, linked := place[v.Ref]
				switch {
				case !linked:
					if !isBack(l.field) { // show where the list ends
						g.link(key, Arrow, right, a.Y, right+20, a.Y, tone)
						g.label(g.key("%d.end", o.ID), v.Text, right+25, a.Y-8, smallSize, Faint)
					}
				case isBack(l.field):
					if b.Y == a.Y && b.X < a.X {
						g.link(key, Arrow, a.X-width[o.ID]/2, a.Y+9, b.X+width[v.Ref]/2+3, a.Y+9, Faint)
					}
				case b.Y == a.Y && b.X > a.X:
					lift := float32(0)
					if p.hasBack(o.Type) {
						lift = 9 // leave room for the arrow pointing back
					}
					g.link(key, Arrow, right, a.Y-lift, b.X-width[v.Ref]/2-3, a.Y-lift, tone)
				case b.Y == a.Y: // a circle: go back underneath
					low := a.Y + nodeHeight/2 + 18
					g.link(key+"a", Line, a.X, a.Y+nodeHeight/2, a.X, low, tone)
					g.link(key+"b", Line, a.X, low, b.X, low, tone)
					g.link(key+"c", Arrow, b.X, low, b.X, b.Y+nodeHeight/2+2, tone)
				default: // joins another row
					edge := b.Y + nodeHeight/2 + 2
					if b.Y > a.Y {
						edge = b.Y - nodeHeight/2 - 2
					}
					g.link(key, Arrow, right, a.Y, b.X, edge, tone)
				}
			}
		}
	}
}

func (p *painter) hasBack(typ string) bool {
	return slices.ContainsFunc(p.links[typ], func(l link) bool { return isBack(l.field) })
}

func (p *painter) placeTrees(g *group, starts []*trace.Object, place map[int]Point, width map[int]float32) {
	const gap, level = 14, 74
	x := float32(0)
	var walk func(o *trace.Object, depth int)
	walk = func(o *trace.Object, depth int) {
		place[o.ID] = Point{} // reserve, so that a loop ends
		var left, right []child
		for _, c := range p.children(o) {
			if c.side < 0 {
				left = append(left, c)
			} else {
				right = append(right, c)
			}
		}
		visit := func(cs []child) (first, last float32, n int) {
			for _, c := range cs {
				if _, done := place[c.id]; done {
					continue
				}
				walk(p.step.Object(c.id), depth+1)
				at := place[c.id].X
				if n == 0 {
					first = at
				}
				last = at
				n++
			}
			return
		}
		y := 58 + float32(depth)*level
		visit(left)
		if sided := len(left) > 0 || slices.ContainsFunc(right, func(c child) bool { return c.side > 0 }); sided {
			// Binary: a node sits between its left and right subtree, so a single
			// child is still clearly on one side.
			place[o.ID] = Point{x + width[o.ID]/2, y}
			x += width[o.ID] + gap
			visit(right)
			return
		}
		first, last, n := visit(right)
		if n == 0 {
			place[o.ID] = Point{x + width[o.ID]/2, y}
			x += width[o.ID] + gap
			return
		}
		place[o.ID] = Point{(first + last) / 2, y}
	}
	for _, o := range starts {
		if _, done := place[o.ID]; !done {
			walk(o, 0)
			x += 24
		}
	}
	for _, o := range starts {
		a := place[o.ID]
		for _, c := range p.children(o) {
			b := place[c.id]
			g.link(g.key("%d.%s", o.ID, c.field), Line, a.X, a.Y+nodeHeight/2, b.X, b.Y-nodeHeight/2, p.linkTone(o, c.field, c.id))
			if main, _ := p.nodeText(p.step.Object(c.id)); c.label != "" && main != "" {
				g.text(g.key("%d.%sl", o.ID, c.field), c.label, (a.X+b.X)/2-30, (a.Y+b.Y)/2-9, 36, smallSize, Pointer)
			}
		}
	}
}

// ---- calls

// callTree shows how a recursive function unfolds. Positions come from the
// complete tree, so calls appear in place without pushing others around.
func (p *painter) callTree() *group {
	g := &group{id: "calls"}
	g.label(g.key("title"), "calls", 0, 0, textSize, Ink).Bold = true
	calls := p.calls[:p.drawn]
	width := float32(44)
	text := func(c *call) string { return c.fn + "(" + c.args + ")" }
	longest := 0
	for _, c := range calls {
		longest = max(longest, len([]rune(text(c))))
	}
	// Wide trees only have room for the arguments.
	short := longest > 12 && len(calls) > 15
	if short {
		text = func(c *call) string { return "(" + c.args + ")" }
	}
	for _, c := range calls {
		width = max(width, textWidth(text(c), smallSize+1)+14)
	}

	x := float32(0)
	var place func(c *call)
	place = func(c *call) {
		if len(c.children) == 0 {
			c.x = x
			x += width + 8
			return
		}
		for _, k := range c.children {
			place(k)
		}
		c.x = (c.children[0].x + c.children[len(c.children)-1].x) / 2
	}
	shallowest := calls[0].depth
	for _, c := range calls {
		shallowest = min(shallowest, c.depth)
		if c.parent == nil || !slices.Contains(calls, c.parent) {
			place(c)
		}
	}
	top := p.step.Top()
	const h, level = 40, 66
	for _, c := range calls {
		y := 28 + float32(c.depth-shallowest)*level
		g.grow(c.x+width, y+h)
		if c.first > p.i {
			continue
		}
		if c.parent != nil && slices.Contains(calls, c.parent) {
			g.link(g.key("%dl", c.id), Line, c.parent.x+width/2, y-level+h, c.x+width/2, y, Outline)
		}
		fill, stroke, ink := Surface, Outline, Ink
		switch {
		case top != nil && top.ID == c.id:
			stroke = Active
		case c.last < p.i:
			fill, ink = None, Faint
		}
		g.box(g.key("%d", c.id), c.x, y, width, h, 6, fill, stroke)
		returned := c.returned != "" && c.last <= p.i
		textY := y + 12
		if returned {
			textY = y + 4
			g.text(g.key("%dr", c.id), "= "+c.returned, c.x, y+21, width, smallSize, Pointer).Bold = true
		}
		g.text(g.key("%dt", c.id), text(c), c.x, textY, width, smallSize+1, ink)
	}
	if hidden := len(p.calls) - p.drawn; hidden > 0 {
		g.label(g.key("more"), "the next "+strconv.Itoa(hidden)+" calls are not shown", 52, 3, smallSize, Faint)
	}
	return g
}
