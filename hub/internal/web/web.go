// Package web holds the built hub-web, which the hub serves at /.
package web

import (
	"embed"
	"io/fs"
)

// dist is hub-web's build (`npm run build` in hub-web writes it here), and
// dist-placeholder stands in until it exists, so the hub builds without npm.
//
//go:embed dist*
var files embed.FS

// Files returns hub-web's built files, or a page saying hub-web is not built.
func Files() fs.FS {
	for _, dir := range []string{"dist", "dist-placeholder"} {
		if sub, err := fs.Sub(files, dir); err == nil {
			if _, err := fs.Stat(sub, "index.html"); err == nil {
				return sub
			}
		}
	}
	panic("web: no index.html embedded")
}
