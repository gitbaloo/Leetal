// Package viz turns a recorded program run into pictures of its data.
//
// Model decides what to draw: it works out which objects form lists, trees and
// graphs and lays them out as a Scene of simple shapes, without touching the UI.
// View draws a Scene and animates the change from the previous one.
package viz

import "fmt"

// Tone is a colour by meaning; View maps it to the current palette.
type Tone int

const (
	None     Tone = iota
	Surface       // an ordinary cell
	Outline       // ordinary borders and links
	Ink           // ordinary text
	Faint         // secondary text
	Changed       // a value that just changed
	Pointer       // a variable pointing at something
	Active        // what the current line reads
	Visited       // a node in a "visited" collection
	OnAccent      // text on top of Changed or Visited
)

// ShapeKind is the geometry of a Shape.
type ShapeKind int

const (
	Box ShapeKind = iota
	Text
	Line  // from (X, Y) to (X+W, Y+H)
	Arrow // like Line, with a head at the end
)

// Shape is one thing to draw. Shapes with the same Key in consecutive scenes
// are the same thing, so View moves it instead of redrawing it.
type Shape struct {
	Key        string
	Kind       ShapeKind
	X, Y, W, H float32
	Radius     float32
	Text       string
	Size       float32
	Bold       bool
	Left       bool // align text left instead of centring it
	Fill       Tone
	Stroke     Tone // also the text colour and line colour
	Thick      bool
	// From is where the shape starts its animation, if not at its old place.
	From *Point
}

// Point is a position in a Scene.
type Point struct{ X, Y float32 }

// Scene is a complete picture.
type Scene struct {
	Shapes []Shape
	W, H   float32
}

// find returns the shape with the given key, or nil.
func (s *Scene) find(key string) *Shape {
	for i := range s.Shapes {
		if s.Shapes[i].Key == key {
			return &s.Shapes[i]
		}
	}
	return nil
}

const (
	textSize  = 14
	smallSize = 11
	margin    = 16
)

// All scene text is monospaced, so its width can be computed without a canvas.
func textWidth(s string, size float32) float32 {
	return float32(len([]rune(s))) * size * 0.61
}

// group collects the shapes of one section, positioned relative to its corner.
type group struct {
	id     string
	back   []Shape // drawn first: links
	shapes []Shape
	w, h   float32
}

func (g *group) grow(x, y float32) {
	g.w, g.h = max(g.w, x), max(g.h, y)
}

func (g *group) key(format string, args ...any) string {
	return g.id + "/" + fmt.Sprintf(format, args...)
}

func (g *group) box(key string, x, y, w, h, radius float32, fill, stroke Tone) *Shape {
	g.shapes = append(g.shapes, Shape{Key: key, Kind: Box, X: x, Y: y, W: w, H: h, Radius: radius, Fill: fill, Stroke: stroke, Thick: stroke == Active})
	g.grow(x+w, y+h)
	return &g.shapes[len(g.shapes)-1]
}

func (g *group) text(key, text string, x, y, w, size float32, tone Tone) *Shape {
	g.shapes = append(g.shapes, Shape{Key: key, Kind: Text, X: x, Y: y, W: w, H: size * 1.4, Text: text, Size: size, Stroke: tone})
	// Centred text may be wider than the space it is centred in.
	g.grow(x+max(w, (w+textWidth(text, size))/2), y+size*1.4)
	return &g.shapes[len(g.shapes)-1]
}

func (g *group) label(key, text string, x, y, size float32, tone Tone) *Shape {
	s := g.text(key, text, x, y, textWidth(text, size), size, tone)
	s.Left = true
	return s
}

// above writes a name centred over x, but never past the left edge.
func (g *group) above(key, text string, x, y, size float32, tone Tone) *Shape {
	return g.label(key, text, max(0, x-textWidth(text, size)/2), y, size, tone)
}

func (g *group) link(key string, kind ShapeKind, x1, y1, x2, y2 float32, tone Tone) {
	g.back = append(g.back, Shape{Key: key, Kind: kind, X: x1, Y: y1, W: x2 - x1, H: y2 - y1, Stroke: tone})
	g.grow(max(x1, x2), max(y1, y2))
}

// stackGroups places sections below each other.
func stackGroups(groups []*group) Scene {
	var s Scene
	y := float32(margin)
	for _, g := range groups {
		if len(g.shapes) == 0 {
			continue
		}
		for _, list := range [][]Shape{g.back, g.shapes} {
			for _, sh := range list {
				sh.X += margin
				sh.Y += y
				if sh.From != nil {
					sh.From = &Point{sh.From.X + margin, sh.From.Y + y}
				}
				s.Shapes = append(s.Shapes, sh)
			}
		}
		s.W = max(s.W, g.w+2*margin)
		y += g.h + 22
	}
	s.H = y
	return s
}
