package web

import (
	"bytes"
	"embed"
	"html"
	"io/fs"
	"net/http"
	"strings"
)

// static 是构建阶段复制 WebUI dist 后的嵌入目录。
//
//go:embed all:static placeholder.html
var files embed.FS

// Handler 返回 WebUI 静态资源处理器。basePath 为空表示部署在根路径；
// 非空（例如 /mosdns）时会在 index.html 注入 <base href="/mosdns/">，
// 使前端相对资源、路由和 API 前缀都落在该挂载路径下。
func Handler(basePath string) http.Handler {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	staticFiles := http.FileServer(http.FS(sub))
	baseHref := ""
	if basePath != "" {
		baseHref = strings.TrimRight(basePath, "/") + "/"
	}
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
			if baseHref != "" {
				index = injectBaseHref(index, baseHref)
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

func injectBaseHref(index []byte, baseHref string) []byte {
	if bytes.Contains(index, []byte("<base ")) {
		return index
	}
	tag := []byte(`<base href="` + html.EscapeString(baseHref) + `">`)
	if bytes.Contains(index, []byte("<head>")) {
		replacement := append([]byte("<head>\n    "), tag...)
		replacement = append(replacement, '\n')
		return bytes.Replace(index, []byte("<head>"), replacement, 1)
	}
	return append(tag, index...)
}
