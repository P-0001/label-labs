// Package frontend owns the static files embedded in the Wails executable.
package frontend

import (
	"embed"
	"io/fs"
)

// files always contains the window icon. Production builds temporarily stage
// the minified renderer (including api.js) at assets/app before compiling.
//
//go:embed all:assets
var files embed.FS

// Production returns the minified renderer staged by scripts/build-wails.ps1.
func Production() (fs.FS, error) {
	return fs.Sub(files, "assets/app")
}

// Icon returns the window icon, compiled in so the standalone exe has no sub process file.
func Icon() []byte {
	icon, err := files.ReadFile("assets/icon.png")
	if err != nil {
		panic(err)
	}
	return icon
}
