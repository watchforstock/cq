package cq

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed web/dist
var frontendAssets embed.FS

func frontendHandler() http.Handler {
	assets, err := fs.Sub(frontendAssets, "web/dist")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "frontend assets are unavailable", http.StatusInternalServerError)
		})
	}
	return http.FileServer(http.FS(assets))
}
