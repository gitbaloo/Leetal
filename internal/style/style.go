// Package style holds Leetal's colours and the Fyne theme built from them.
package style

import (
	"image/color"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// Palette is the full set of colours the app draws with. The accent names carry
// meaning in the visualiser: Pollen marks what just changed, Leaf marks
// variables pointing at something, Sky marks what has been visited.
type Palette struct {
	Background, Surface, Raised, Border color.NRGBA
	Text, Muted                         color.NRGBA
	Petal, Leaf, Pollen, Sky, Danger    color.NRGBA
	// OnAccent is readable on top of Leaf, Pollen and Sky fills.
	OnAccent color.NRGBA
	// OnPetal is readable on top of a Petal fill.
	OnPetal color.NRGBA
}

func hex(v uint32) color.NRGBA {
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

var dark = Palette{
	Background: hex(0x16131F), Surface: hex(0x1F1B2B), Raised: hex(0x2B263A), Border: hex(0x443D5C),
	Text: hex(0xECE8F5), Muted: hex(0xA49CBC),
	Petal: hex(0xFF7A9C), Leaf: hex(0x57CC99), Pollen: hex(0xF9C74F), Sky: hex(0x7DB8FF), Danger: hex(0xFF6B57),
	OnAccent: hex(0x1B1626), OnPetal: hex(0x1B1626),
}

var light = Palette{
	Background: hex(0xFAF7FC), Surface: hex(0xFFFFFF), Raised: hex(0xF0EAF5), Border: hex(0xCFC4DB),
	Text: hex(0x241C33), Muted: hex(0x665B7C),
	Petal: hex(0xC22B5B), Leaf: hex(0x1A7A52), Pollen: hex(0xF2BE3A), Sky: hex(0x9CC8F7), Danger: hex(0xBF2F1C),
	OnAccent: hex(0x241C33), OnPetal: hex(0xFFFFFF),
}

// For returns the palette for a light or dark variant.
func For(v fyne.ThemeVariant) Palette {
	if v == theme.VariantLight {
		return light
	}
	return dark
}

// Current returns the palette matching what the running app shows now.
func Current() Palette {
	app := fyne.CurrentApp()
	if app == nil {
		return dark
	}
	if t, ok := app.Settings().Theme().(*Theme); ok {
		return For(t.resolve(app.Settings().ThemeVariant()))
	}
	return For(app.Settings().ThemeVariant())
}

// WithAlpha returns c at the given opacity (0-255).
func WithAlpha(c color.NRGBA, a uint8) color.NRGBA {
	c.A = a
	return c
}

// Mode selects light, dark, or whatever the desktop uses.
type Mode string

const (
	ModeSystem Mode = "system"
	ModeLight  Mode = "light"
	ModeDark   Mode = "dark"
)

// Theme is Leetal's Fyne theme.
type Theme struct {
	Mode Mode

	mu    sync.Mutex
	icons map[iconKey]fyne.Resource
}

type iconKey struct {
	name    fyne.ThemeIconName
	variant fyne.ThemeVariant
}

var _ fyne.Theme = (*Theme)(nil)

func (t *Theme) resolve(v fyne.ThemeVariant) fyne.ThemeVariant {
	switch t.Mode {
	case ModeLight:
		return theme.VariantLight
	case ModeDark:
		return theme.VariantDark
	}
	return v
}

// Color implements fyne.Theme.
func (t *Theme) Color(name fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	v = t.resolve(v)
	p := For(v)
	switch name {
	case theme.ColorNameBackground:
		return p.Background
	case theme.ColorNameForeground:
		return p.Text
	case theme.ColorNameButton, theme.ColorNameHeaderBackground:
		return p.Raised
	case theme.ColorNameInputBackground, theme.ColorNameMenuBackground, theme.ColorNameOverlayBackground:
		return p.Surface
	case theme.ColorNameInputBorder, theme.ColorNameSeparator:
		return p.Border
	case theme.ColorNamePlaceHolder:
		return p.Muted
	case theme.ColorNameDisabled:
		return WithAlpha(p.Muted, 0xD0) // also used for unimportant text
	case theme.ColorNamePrimary, theme.ColorNameHyperlink:
		return p.Petal
	case theme.ColorNameForegroundOnPrimary:
		return p.OnPetal
	case theme.ColorNameFocus:
		return WithAlpha(p.Petal, 0x55)
	case theme.ColorNameSelection:
		return WithAlpha(p.Petal, 0x40)
	case theme.ColorNameHover:
		return WithAlpha(p.Muted, 0x26)
	case theme.ColorNameShadow: // also the bars between panes
		if v == theme.VariantLight {
			return WithAlpha(p.Text, 0x22)
		}
	case theme.ColorNameSuccess:
		return p.Leaf
	case theme.ColorNameError:
		return p.Danger
	case theme.ColorNameWarning:
		return p.Pollen
	}
	return theme.DefaultTheme().Color(name, v)
}

// Font implements fyne.Theme.
func (t *Theme) Font(s fyne.TextStyle) fyne.Resource { return theme.DefaultTheme().Font(s) }

// Icon implements fyne.Theme. Fyne only repaints an icon when it is given
// another resource, so light and dark each get their own copy. Otherwise icons
// would keep their old colour when the theme changes.
func (t *Theme) Icon(n fyne.ThemeIconName) fyne.Resource {
	r := theme.DefaultTheme().Icon(n)
	themed, ok := r.(*theme.ThemedResource)
	app := fyne.CurrentApp()
	if !ok || app == nil {
		return r
	}
	key := iconKey{n, t.resolve(app.Settings().ThemeVariant())}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.icons[key] == nil {
		if t.icons == nil {
			t.icons = map[iconKey]fyne.Resource{}
		}
		twin := *themed
		t.icons[key] = &twin
	}
	return t.icons[key]
}

// Size implements fyne.Theme.
func (t *Theme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		return 6
	}
	return theme.DefaultTheme().Size(n)
}
