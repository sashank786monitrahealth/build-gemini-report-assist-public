// Package web holds the built Vue interface, embedded into the server binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Files returns the built interface.
func Files() (fs.FS, error) { return fs.Sub(dist, "dist") }
