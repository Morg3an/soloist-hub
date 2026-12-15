// Package web holds the built dashboard: web/dist, written by `bun run build` in this folder.
package web

import (
	"embed"
	"io/fs"
)

// dist always holds .gitkeep, so the Go build works before the first web build.
//
//go:embed all:dist
var dist embed.FS

// Files returns the built files, rooted at dist.
func Files() fs.FS {
	f, _ := fs.Sub(dist, "dist") // errors only for an invalid path, and "dist" is valid
	return f
}
