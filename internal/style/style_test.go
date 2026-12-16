package style

import (
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
)

// Fyne repaints an icon only when it is given another resource, so a change of
// theme has to come with other resources.
func TestIconsFollowTheme(t *testing.T) {
	test.NewTempApp(t)
	light, dark := &Theme{Mode: ModeLight}, &Theme{Mode: ModeDark}
	name := theme.IconNameArrowDropDown
	if light.Icon(name) != light.Icon(name) {
		t.Error("the icon changes although the theme does not")
	}
	if light.Icon(name) == dark.Icon(name) {
		t.Error("light and dark share an icon")
	}
}
