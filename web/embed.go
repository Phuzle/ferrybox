// Package web holds the dashboard's build output, embedded into the ferrybox
// binary. The React source is beside this file; internal/web serves it.
package web

import (
	"embed"
	"io/fs"
)

// dist holds dist/README.md always, and dist/app once `bun run build` has
// run in this folder.
//
//go:embed dist
var dist embed.FS

// App returns the built dashboard, or nil if this binary was built without
// it.
func App() fs.FS {
	app, err := fs.Sub(dist, "dist/app")
	if err != nil {
		return nil
	}
	if _, err := fs.Stat(app, "index.html"); err != nil {
		return nil
	}
	return app
}
