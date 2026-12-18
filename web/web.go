// Package web serves the locally bundled Kennembed dashboard.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static
var files embed.FS

func Handler() http.Handler {
	app, _ := fs.Sub(files, "static/app")
	if _, err := fs.Stat(app, "index.html"); err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "Dashboard unavailable. Build Kennembed with make build.", http.StatusServiceUnavailable)
		})
	}
	return http.FileServerFS(app)
}
