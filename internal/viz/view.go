package viz

import (
	"image/color"
	"math"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/gitbaloo/Leetal/internal/style"
)

// View draws Scenes. Shapes that keep their key glide to their new place.
type View struct {
	widget.BaseWidget

	// Duration of the transition between scenes; zero switches at once.
	Duration time.Duration

	scene Scene
	items map[string]*item
	box   *fyne.Container
	anim  *fyne.Animation
}

// NewView returns an empty View.
func NewView() *View {
	v := &View{Duration: 220 * time.Millisecond, items: map[string]*item{}, box: container.NewWithoutLayout()}
	v.ExtendBaseWidget(v)
	return v
}

// geometry is the part of a shape that can be animated.
type geometry struct {
	x, y, w, h   float32
	fill, stroke color.NRGBA
}

type item struct {
	shape    Shape
	from, to geometry
	objects  []fyne.CanvasObject
}

func tone(t Tone, p style.Palette) color.NRGBA {
	switch t {
	case Surface:
		return p.Raised
	case Outline:
		return p.Border
	case Ink:
		return p.Text
	case Faint:
		return p.Muted
	case Changed:
		return p.Pollen
	case Pointer:
		return p.Leaf
	case Active:
		return p.Petal
	case Visited:
		return p.Sky
	case OnAccent:
		return p.OnAccent
	}
	return color.NRGBA{}
}

// target is where a shape ends up once any animation is over.
func target(s Shape, p style.Palette) geometry {
	g := geometry{x: s.X, y: s.Y, w: s.W, h: s.H, fill: tone(s.Fill, p), stroke: tone(s.Stroke, p)}
	if s.Stroke == Outline && s.Kind != Box {
		g.stroke = p.Muted // thin links need more contrast than cell borders
	}
	return g
}

// SetScene replaces the scene, animating from the one before it.
func (v *View) SetScene(s Scene) {
	if v.anim != nil {
		v.anim.Stop()
		v.anim = nil
	}
	p := style.Current()
	items := make(map[string]*item, len(s.Shapes))
	v.box.Objects = v.box.Objects[:0]
	moving := false
	for _, sh := range s.Shapes {
		it := v.items[sh.Key]
		goal := target(sh, p)
		if it == nil || it.shape.Kind != sh.Kind {
			it = &item{objects: newObjects(sh.Kind)}
			it.from = goal
		} else {
			it.from = it.to
		}
		if sh.From != nil {
			it.from.x, it.from.y = sh.From.X, sh.From.Y
		}
		if sh.Kind == Text {
			it.from.stroke = goal.stroke // readable from the first frame
		}
		it.shape, it.to = sh, goal
		moving = moving || it.from != it.to
		items[sh.Key] = it
		v.box.Objects = append(v.box.Objects, it.objects...)
	}
	v.items, v.scene = items, s

	if !moving || v.Duration == 0 {
		v.draw(1)
		v.Refresh()
		return
	}
	v.draw(0)
	v.Refresh()
	v.anim = fyne.NewAnimation(v.Duration, v.draw)
	v.anim.Curve = fyne.AnimationEaseInOut
	v.anim.Start()
}

func mix(a, b, t float32) float32 { return a + (b-a)*t }

func mixColor(a, b color.NRGBA, t float32) color.NRGBA {
	f := func(x, y uint8) uint8 { return uint8(mix(float32(x), float32(y), t) + 0.5) }
	return color.NRGBA{R: f(a.R, b.R), G: f(a.G, b.G), B: f(a.B, b.B), A: f(a.A, b.A)}
}

// draw places every shape at a moment between the old scene (0) and the new (1).
func (v *View) draw(t float32) {
	for _, it := range v.items {
		if t > 0 && t < 1 && it.from == it.to {
			continue
		}
		it.draw(geometry{
			x: mix(it.from.x, it.to.x, t), y: mix(it.from.y, it.to.y, t),
			w: mix(it.from.w, it.to.w, t), h: mix(it.from.h, it.to.h, t),
			fill: mixColor(it.from.fill, it.to.fill, t), stroke: mixColor(it.from.stroke, it.to.stroke, t),
		})
	}
}

func newObjects(k ShapeKind) []fyne.CanvasObject {
	switch k {
	case Box:
		return []fyne.CanvasObject{canvas.NewRectangle(color.Transparent)}
	case Text:
		return []fyne.CanvasObject{canvas.NewText("", color.Transparent)}
	case Line:
		return []fyne.CanvasObject{canvas.NewLine(color.Transparent)}
	}
	return []fyne.CanvasObject{canvas.NewLine(color.Transparent), canvas.NewLine(color.Transparent), canvas.NewLine(color.Transparent)}
}

func (it *item) draw(g geometry) {
	switch it.shape.Kind {
	case Box:
		r := it.objects[0].(*canvas.Rectangle)
		r.FillColor, r.StrokeColor, r.CornerRadius = g.fill, g.stroke, it.shape.Radius
		r.StrokeWidth = 1
		if it.shape.Thick {
			r.StrokeWidth = 2.5
		}
		if it.shape.Stroke == None {
			r.StrokeWidth = 0
		}
		r.Move(fyne.NewPos(g.x, g.y))
		r.Resize(fyne.NewSize(g.w, g.h))
		r.Refresh()
	case Text:
		t := it.objects[0].(*canvas.Text)
		t.Text, t.Color, t.TextSize = it.shape.Text, g.stroke, it.shape.Size
		t.TextStyle = fyne.TextStyle{Monospace: true, Bold: it.shape.Bold}
		t.Alignment = fyne.TextAlignCenter
		if it.shape.Left {
			t.Alignment = fyne.TextAlignLeading
		}
		t.Move(fyne.NewPos(g.x, g.y))
		t.Resize(fyne.NewSize(g.w, g.h))
		t.Refresh()
	default:
		line := func(i int, x1, y1, x2, y2 float32) {
			l := it.objects[i].(*canvas.Line)
			l.StrokeColor, l.StrokeWidth = g.stroke, 1.8
			l.Position1, l.Position2 = fyne.NewPos(x1, y1), fyne.NewPos(x2, y2)
			l.Refresh()
		}
		x2, y2 := g.x+g.w, g.y+g.h
		line(0, g.x, g.y, x2, y2)
		if it.shape.Kind == Arrow {
			a := math.Atan2(float64(g.h), float64(g.w))
			for i, spread := range []float64{0.45, -0.45} {
				line(i+1, x2, y2, x2-float32(8*math.Cos(a+spread)), y2-float32(8*math.Sin(a+spread)))
			}
		}
	}
}

// MinSize is the size of the whole scene.
func (v *View) MinSize() fyne.Size { return fyne.NewSize(v.scene.W, v.scene.H) }

// CreateRenderer implements fyne.Widget.
func (v *View) CreateRenderer() fyne.WidgetRenderer { return &viewRenderer{v} }

type viewRenderer struct{ v *View }

func (r *viewRenderer) Layout(s fyne.Size)           { r.v.box.Resize(s) }
func (r *viewRenderer) MinSize() fyne.Size           { return r.v.MinSize() }
func (r *viewRenderer) Objects() []fyne.CanvasObject { return []fyne.CanvasObject{r.v.box} }
func (r *viewRenderer) Destroy()                     {}

func (r *viewRenderer) Refresh() {
	// The palette may have changed along with the app's theme.
	p := style.Current()
	recoloured := false
	for _, it := range r.v.items {
		if goal := target(it.shape, p); goal != it.to {
			it.from, it.to, recoloured = goal, goal, true
		}
	}
	if recoloured {
		r.v.draw(1)
	}
	r.v.box.Refresh()
}
