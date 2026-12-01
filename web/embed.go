package web

import (
	"embed"
	"io/fs"
)

//go:generate npm run build

//go:embed all:dist
var distFS embed.FS

// DistFS returns a filesystem rooted at the compiled Svelte dist directory.
func DistFS() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}
