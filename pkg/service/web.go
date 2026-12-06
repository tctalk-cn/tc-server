package service

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed web/*.html
var webFiles embed.FS

// webHandler 提供内置的推流/播放页面
func webHandler() http.Handler {
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		return http.NotFoundHandler()
	}
	return http.FileServer(http.FS(sub))
}
