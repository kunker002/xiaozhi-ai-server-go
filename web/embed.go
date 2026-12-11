// Package web embeds the built manager console (web/dist).
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the built console files.
func FS() fs.FS {
	sub, _ := fs.Sub(dist, "dist")
	return sub
}
