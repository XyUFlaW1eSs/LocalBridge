package web

import (
	"embed"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
)

const appContentSecurityPolicy = "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; form-action 'none'; object-src 'none'"

//go:embed static
var staticFiles embed.FS

func Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /", redirectRoot)
	mux.HandleFunc("GET /favicon.ico", serveFavicon)
	mux.HandleFunc("GET /app", redirectApp)
	mux.HandleFunc("GET /app/{asset...}", serveAsset)
}

func serveFavicon(w http.ResponseWriter, r *http.Request) {
	serve(w, r, "static/favicon.ico")
}

func redirectRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" {
		http.Redirect(w, r, "/app/", http.StatusTemporaryRedirect)
		return
	}
	http.NotFound(w, r)
}

func redirectApp(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/app/", http.StatusTemporaryRedirect)
}

func serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", appContentSecurityPolicy)
	serve(w, r, "static/index.html")
}

func serveAsset(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.PathValue("asset"), "/")
	if strings.Contains(raw, "\\") {
		http.NotFound(w, r)
		return
	}
	asset := path.Clean(raw)
	if asset == "." || asset == "" || asset == "index.html" {
		serveIndex(w, r)
		return
	}
	if asset == ".." || strings.HasPrefix(asset, "../") || strings.Contains(asset, "\\") {
		http.NotFound(w, r)
		return
	}
	serve(w, r, "static/"+asset)
}

func contentTypeForAsset(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".json":
		return "application/json; charset=utf-8"
	case ".ico":
		return "image/x-icon"
	default:
		return mime.TypeByExtension(path.Ext(name))
	}
}

func serve(w http.ResponseWriter, r *http.Request, name string) {
	file, err := staticFiles.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	if contentType := contentTypeForAsset(name); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Cache-Control", "no-store")
	reader, ok := file.(io.ReadSeeker)
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), reader)
}
