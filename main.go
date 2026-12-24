// Leaks Manager is a desktop app for managing a music library.
package main

import (
	"embed"
	"io/fs"
	"log"

	"leaks-manager/internal/app"
)

// svelte/build holds only .gitkeep until the renderer is built, which is enough for the
// embed to compile. The all: prefix is needed for SvelteKit's _app folder.
//
//go:embed all:svelte/build
var renderer embed.FS

func main() {
	build, err := fs.Sub(renderer, "svelte/build")
	if err != nil {
		log.Fatal(err)
	}
	if err := app.Run(build); err != nil {
		log.Fatal(err)
	}
}
