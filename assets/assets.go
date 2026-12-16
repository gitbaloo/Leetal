// Package assets holds the files that are built into the app.
package assets

import (
	_ "embed"

	"fyne.io/fyne/v2"
)

//go:embed icon.png
var icon []byte

// Icon is the Leetal mark. It is a bitmap because Fyne draws the corners of
// logo.svg square, and is made with: rsvg-convert -w 512 -h 512 logo.svg -o icon.png
var Icon = fyne.NewStaticResource("icon.png", icon)
