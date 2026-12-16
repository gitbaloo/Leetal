// Leetal teaches data structures and algorithms by showing programs run.
package main

import (
	"log"
	"os"
	"path/filepath"

	"fyne.io/fyne/v2/app"

	"github.com/gitbaloo/Leetal/internal/ui"
)

func main() {
	config, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		log.Fatal(err)
	}
	a, err := ui.New(app.NewWithID("io.github.gitbaloo.leetal"), filepath.Join(config, "leetal"), filepath.Join(cache, "leetal"))
	if err != nil {
		log.Fatal(err)
	}
	a.Run()
}
