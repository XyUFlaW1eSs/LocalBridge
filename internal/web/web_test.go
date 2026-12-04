package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
)

func doRequest(mux *http.ServeMux, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func doRequestFollow(mux *http.ServeMux, target string) *httptest.ResponseRecorder {
	current := target
	for range 5 {
		rec := doRequest(mux, current)
		if rec.Code >= 300 && rec.Code < 400 {
			loc := rec.Header().Get("Location")
			if loc != "" {
				current = loc
				continue
			}
		}
		return rec
	}
	return doRequest(mux, current)
}

func TestEmbeddedGUIResources(t *testing.T) {
	mux := http.NewServeMux()
	Routes(mux)

	// Root and /app redirect cleanly to /app/.
	for _, route := range []string{"/", "/app"} {
		rec := doRequest(mux, route)
		if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/app/" {
			t.Fatalf("route %s status=%d location=%q", route, rec.Code, rec.Header().Get("Location"))
		}
	}

	// /app/ and /app/index.html serve index.html with strict CSP and Cache-Control: no-store.
	for _, route := range []string{"/app/", "/app/index.html"} {
		indexRec := doRequest(mux, route)
		if indexRec.Code != http.StatusOK || indexRec.Body.Len() == 0 {
			t.Fatalf("%s status=%d bytes=%d", route, indexRec.Code, indexRec.Body.Len())
		}
		if indexRec.Header().Get("Content-Security-Policy") != appContentSecurityPolicy {
			t.Fatalf("%s CSP mismatch: %q", route, indexRec.Header().Get("Content-Security-Policy"))
		}
		if indexRec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s Cache-Control=%q", route, indexRec.Header().Get("Cache-Control"))
		}
	}

	// /favicon.ico and /app/favicon.{ico,png} serve valid embedded icon binaries.
	for _, tc := range []struct {
		route       string
		contentType string
		prefix      []byte
	}{
		{route: "/favicon.ico", contentType: "image/x-icon", prefix: []byte{0x00, 0x00, 0x01, 0x00}},
		{route: "/app/favicon.ico", contentType: "image/x-icon", prefix: []byte{0x00, 0x00, 0x01, 0x00}},
		{route: "/app/favicon.png", contentType: "image/png", prefix: []byte{0x89, 'P', 'N', 'G'}},
	} {
		rec := doRequest(mux, tc.route)
		if rec.Code != http.StatusOK || rec.Body.Len() < len(tc.prefix) {
			t.Fatalf("%s status=%d bytes=%d", tc.route, rec.Code, rec.Body.Len())
		}
		if rec.Header().Get("Content-Type") != tc.contentType {
			t.Fatalf("%s Content-Type=%q, want %q", tc.route, rec.Header().Get("Content-Type"), tc.contentType)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s Cache-Control=%q", tc.route, rec.Header().Get("Cache-Control"))
		}
		if !strings.HasPrefix(rec.Body.String(), string(tc.prefix)) {
			t.Fatalf("%s payload does not start with expected magic header", tc.route)
		}
	}

	// Traversal attempts must resolve to 404 (even after ServeMux canonical redirects).
	for _, traversal := range []string{
		"/app/../internal/config/config.go",
		"/app/assets/../../web.go",
		"/app/%2e%2e/web.go",
		"/app/assets/%5c..%5cweb.go",
	} {
		rec := doRequestFollow(mux, traversal)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("traversal %q returned status=%d, want 404", traversal, rec.Code)
		}
	}

	// Discover every embedded built asset under static/ and verify serving, MIME types,
	// strict CSP compliance (no inline style=, no external CDN), and functional contracts.
	var (
		indexHTML  string
		jsBundle   strings.Builder
		cssBundle  strings.Builder
		jsCount    int
		cssCount   int
		assetCount int
	)

	err := fs.WalkDir(staticFiles, "static", func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(filePath, "static/")
		urlPath := "/app/" + rel
		if rel == "index.html" {
			urlPath = "/app/"
		}

		rec := doRequest(mux, urlPath)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || len(body) == 0 {
			t.Fatalf("asset %s status=%d bytes=%d", urlPath, rec.Code, len(body))
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("asset %s Cache-Control=%q", urlPath, rec.Header().Get("Cache-Control"))
		}

		contentType := rec.Header().Get("Content-Type")
		ext := strings.ToLower(path.Ext(rel))
		switch ext {
		case ".html":
			if !strings.HasPrefix(contentType, "text/html") {
				t.Fatalf("html asset %s has Content-Type %q", urlPath, contentType)
			}
			indexHTML = body
		case ".js", ".mjs":
			if !strings.HasPrefix(contentType, "text/javascript") && !strings.HasPrefix(contentType, "application/javascript") {
				t.Fatalf("js asset %s has Content-Type %q", urlPath, contentType)
			}
			jsBundle.WriteString(body)
			jsBundle.WriteByte('\n')
			jsCount++
		case ".css":
			if !strings.HasPrefix(contentType, "text/css") {
				t.Fatalf("css asset %s has Content-Type %q", urlPath, contentType)
			}
			cssBundle.WriteString(body)
			cssBundle.WriteByte('\n')
			cssCount++
		case ".png":
			if contentType != "image/png" {
				t.Fatalf("png asset %s has Content-Type %q", urlPath, contentType)
			}
		case ".ico":
			if contentType != "image/x-icon" {
				t.Fatalf("ico asset %s has Content-Type %q", urlPath, contentType)
			}
		}

		if ext == ".html" || ext == ".js" || ext == ".mjs" || ext == ".css" || ext == ".svg" || ext == ".json" {
			lowerBody := strings.ToLower(body)
			for _, forbidden := range []string{"cdn.", "cdnjs", "unpkg.com", "jsdelivr", "fonts.googleapis.com", "接受记录"} {
				if strings.Contains(lowerBody, forbidden) {
					t.Fatalf("embedded asset %s contains forbidden string %q", rel, forbidden)
				}
			}
			if ext == ".html" || ext == ".js" || ext == ".mjs" {
				if strings.Contains(lowerBody, "style=") {
					t.Fatalf("embedded asset %s must not contain inline style= under strict CSP", rel)
				}
			}
		}

		assetCount++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if assetCount < 3 || jsCount == 0 || cssCount == 0 {
		t.Fatalf("expected built HTML + JS + CSS assets, got total=%d js=%d css=%d", assetCount, jsCount, cssCount)
	}

	if !strings.Contains(indexHTML, "/app/assets/") {
		t.Fatalf("index.html must reference Vite assets under /app/assets/: %s", indexHTML)
	}
	if !strings.Contains(indexHTML, "/app/favicon.png") || !strings.Contains(indexHTML, "/app/favicon.ico") {
		t.Fatalf("index.html must link to /app/favicon.png and /app/favicon.ico: %s", indexHTML)
	}

	allJS := jsBundle.String()
	for _, required := range []string{
		// Terminology & bilingual support
		"文件传输",
		"文件分享",
		"接收记录",
		"剪贴板",
		"设置",
		"zh-CN",
		"File Transfer",
		"Receives",
		// Share & browser upload API contracts
		"/api/v1/files/browser-shares",
		"Idempotency-Key",
		"/api/v1/files/shares",
		"/qr.png",
		// Receive & mobile upload entry contracts
		"/api/v1/files/receivers/active",
		"/api/v1/files/receivers/ensure",
		"/api/v1/files/receivers/active/qr",
		"/api/v1/files/receivers/active/qr.png",
		"receive-link",
		"data-open-session",
		"refresh-receives",
		"clear-receives",
		"/api/v1/files/receives",
		"接收记录已清除（本地文件已保留）",
		"/api/v1/files/uploads/",
		"/approve",
		"/reject",
		// Real-time sync contracts
		"EventSource",
		"/api/v1/files/events",
		"visibilitychange",
		"hashchange",
		// Read-only clipboard status contract
		"/api/v1/clipboard/status",
		// Settings runtime/save/discard/reset contracts
		"/api/v1/settings/runtime",
		"/api/v1/settings/runtime/discard",
		"/api/v1/settings/runtime/reset",
		"has_unsaved_changes",
		"其他设备完整下载文件后播放提示音",
		"关闭开机自启",
		"Explorer 集成",
		"恢复其他默认项",
		// Desktop frameless window chrome contracts
		"window-controls-pill",
		"__LOCALBRIDGE_DESKTOP__",
		"__localbridgeWindowClose",
	} {
		if !strings.Contains(allJS, required) {
			t.Fatalf("embedded JS bundle is missing required contract %q", required)
		}
	}

	if strings.Contains(allJS, "分享创建完成时播放提示音") {
		t.Fatal("send notification setting must describe completed downloads, not share creation")
	}

	allCSS := cssBundle.String()
	if !strings.Contains(allCSS, ".dropzone{display:block") && !strings.Contains(allCSS, ".dropzone {\n  display: block;") {
		t.Fatal("embedded CSS must render .dropzone as a block container")
	}
	if !strings.Contains(allCSS, "backdrop-filter") {
		t.Fatal("embedded CSS must apply Liquid Glass backdrop-filter styling")
	}
	if !strings.Contains(allCSS, `data-theme="dark"`) && !strings.Contains(allCSS, "data-theme=dark") {
		t.Fatal("embedded CSS must include dark theme tokens")
	}
}
