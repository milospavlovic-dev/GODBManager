// Package web holds the frontend: plain HTML, CSS and ES modules, no build
// step (ADR-0001). It is embedded into the binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html icon.svg css js wasm
var files embed.FS

// FS returns the frontend files.
func FS() fs.FS { return files }
