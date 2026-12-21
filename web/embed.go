package web

import (
	"embed"
	"io/fs"
)

//go:embed dist
var embeddedDist embed.FS

// DistFS returns the filesystem rooted at web/dist.
func DistFS() (fs.FS, error) {
	return fs.Sub(embeddedDist, "dist")
}
