//go:build frontend

package web

import (
	"embed"
	"io/fs"
)

//go:embed dist
var dist embed.FS

var Assets = bundle()

func bundle() fs.FS {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return files
}
