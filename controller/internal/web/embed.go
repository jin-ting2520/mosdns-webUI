package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

// static 是构建阶段复制 WebUI dist 后的嵌入目录。
//
//go:embed all:static placeholder.html
var files embed.FS

func Handler() http.Handler {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	staticFiles := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		// Vue 使用 History 路由；非静态资源路径应由前端入口接管，避免刷新页面时 404。
		if path == "" || !strings.Contains(path, ".") {
			w.Header().Set("Cache-Control", "no-cache")
			index, err := fs.ReadFile(sub, "index.html")
			if err != nil {
				index, err = files.ReadFile("placeholder.html")
				if err != nil {
					http.Error(w, "web entry is unavailable", http.StatusInternalServerError)
					return
				}
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(index)
			return
		}
		if path == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(path, "assets/") {
			// Vite 产物带内容 hash，可长期缓存。
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		staticFiles.ServeHTTP(w, r)
	})
}
