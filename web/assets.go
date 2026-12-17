//go:build !frontend

package web

import (
	"embed"
	"io/fs"
)

//go:embed fallback
var fallback embed.FS

var Assets, _ = fs.Sub(fallback, "fallback")
