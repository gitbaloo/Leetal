package viz

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gitbaloo/Leetal/internal/trace"
)

// Narrate describes step i in a sentence or two: what just changed and what
// happens next.
func (m *Model) Narrate(i int) string {
	if i < 0 || i >= len(m.tr.Steps) {
		return ""
	}
	s := &m.tr.Steps[i]
	f := s.Top()
	if f == nil {
		return ""
	}
	var parts []string
	if i > 0 && s.Event != trace.Call {
		if c := m.changes(&m.tr.Steps[i-1], s); c != "" {
			parts = append(parts, c)
		}
	}
	switch s.Event {
	case trace.Call:
		var args []string
		for _, v := range f.Vars {
			args = append(args, v.Name+" = "+m.summary(s, v.Value, 0))
		}
		if len(args) == 0 {
			parts = append(parts, "Call "+f.Func+".")
		} else {
			parts = append(parts, "Call "+f.Func+" with "+strings.Join(args, ", ")+".")
		}
	case trace.Return:
		if s.Return == nil || isNull(*s.Return) {
			parts = append(parts, f.Func+" is done.")
		} else {
			parts = append(parts, f.Func+" returns "+m.summary(s, *s.Return, 0)+".")
		}
	case trace.End:
		parts = append(parts, "The program is done.")
	case trace.Raise:
		parts = append(parts, fmt.Sprintf("Line %d throws an exception.", s.Line))
	default:
		code := ""
		if s.Line >= 1 && s.Line <= len(m.source) {
			code = ": " + clip(strings.TrimSpace(m.source[s.Line-1]), 60)
		}
		parts = append(parts, fmt.Sprintf("Next is line %d%s", s.Line, code))
	}
	return strings.Join(parts, " ")
}

func (m *Model) changes(old, now *trace.Step) string {
	var out []string
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	f := now.Top()
	names := map[int]string{}
	for _, v := range f.Vars {
		if v.Value.Ref != 0 && names[v.Value.Ref] == "" {
			names[v.Value.Ref] = v.Name
		}
	}
	for _, before := range old.Stack {
		if before.ID != f.ID {
			continue
		}
		for _, v := range f.Vars {
			known := false
			for _, b := range before.Vars {
				if b.Name != v.Name {
					continue
				}
				known = true
				if !sameValue(b.Value, v.Value) {
					say("%s went from %s to %s", v.Name, m.summary(old, b.Value, 0), m.summary(now, v.Value, 0))
				}
			}
			if !known {
				say("%s is now %s", v.Name, m.summary(now, v.Value, 0))
			}
		}
	}
	for id, name := range names {
		a, b := old.Object(id), now.Object(id)
		if a == nil || b == nil {
			continue
		}
		switch {
		case b.Kind == trace.List && len(a.Items) == len(b.Items):
			if i, j, ok := swapped(a, b); ok {
				say("%s[%d] and %s[%d] swapped", name, i, name, j)
				continue
			}
			for i := range b.Items {
				if !sameValue(a.Items[i], b.Items[i]) {
					say("%s[%d] became %s", name, i, m.summary(now, b.Items[i], 0))
				}
			}
		case b.Kind == trace.List || b.Kind == trace.Set:
			if d := len(b.Items) - len(a.Items); d != 0 {
				say("%s went from %s to %s", name, count(len(a.Items)), count(len(b.Items)))
			}
		case b.Kind == trace.Map:
			for _, p := range b.Pairs {
				changed := true
				for _, q := range a.Pairs {
					changed = changed && !(sameValue(p.Key, q.Key) && sameValue(p.Value, q.Value))
				}
				if changed {
					say("%s[%s] became %s", name, p.Key.Text, m.summary(now, p.Value, 0))
				}
			}
		case b.Kind == trace.Struct:
			for _, g := range b.Fields {
				if v, ok := field(a, g.Name); !ok || !sameValue(v, g.Value) {
					say("%s.%s became %s", name, g.Name, m.summary(now, g.Value, 0))
				}
			}
		}
	}
	if len(out) == 0 {
		return ""
	}
	if len(out) > 3 {
		out = append(out[:3], "more")
	}
	text := strings.Join(out, ", ")
	return text + "."
}

func count(n int) string {
	if n == 1 {
		return "1 item"
	}
	return strconv.Itoa(n) + " items"
}

// Stack lists every active call and its variables at step i, innermost first.
func (m *Model) Stack(i int) string {
	if i < 0 || i >= len(m.tr.Steps) {
		return ""
	}
	s := &m.tr.Steps[i]
	var b strings.Builder
	for d := len(s.Stack) - 1; d >= 0; d-- {
		f := &s.Stack[d]
		fmt.Fprintf(&b, "%s  (line %d)\n", f.Func, f.Line)
		for _, v := range f.Vars {
			fmt.Fprintf(&b, "    %s = %s\n", v.Name, m.summary(s, v.Value, 0))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
