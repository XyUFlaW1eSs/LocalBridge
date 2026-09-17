package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedGUIResources(t *testing.T) {
	mux := http.NewServeMux()
	Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	for _, asset := range []string{"/", "/app/", "/app/app.js", "/app/styles.css"} {
		response, err := http.Get(server.URL + asset)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK || len(data) == 0 {
			t.Fatalf("asset %s status=%d bytes=%d", asset, response.StatusCode, len(data))
		}
		if asset == "/app/" && response.Header.Get("Content-Security-Policy") != appContentSecurityPolicy {
			t.Fatalf("app CSP is not strict or was not applied: %q", response.Header.Get("Content-Security-Policy"))
		}
	}
	response, err := http.Get(server.URL + "/app/../internal/config/config.go")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("asset traversal status=%d", response.StatusCode)
	}
	_ = response.Body.Close()
	response, err = http.Get(server.URL + "/app/app.js")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	content := string(data)
	if !strings.Contains(content, "文件分享") || strings.Contains(content, "cdn") {
		t.Fatal("embedded GUI content is missing or uses an external CDN")
	}
	if !strings.Contains(content, "其他设备完整下载文件后播放提示音") || strings.Contains(content, "分享创建完成时播放提示音") {
		t.Fatal("send notification setting does not describe completed downloads")
	}
	for _, required := range []string{
		"/api/v1/files/receivers/active",
		"/api/v1/files/receivers/ensure",
		"/api/v1/files/receivers/active/qr",
		"/api/v1/files/receivers/active/qr.png",
		"class=\"receive-link\"",
		"receiveGroups()",
		"data-open-session",
	} {
		if !strings.Contains(content, required) {
			t.Fatalf("embedded GUI is missing receive workflow contract %q", required)
		}
	}
	confirm := strings.Index(content, "window.confirm('")
	reset := strings.Index(content, "/api/v1/settings/reset")
	if confirm < 0 || reset < 0 || confirm > reset {
		t.Fatal("settings reset must confirm before calling the reset API")
	}
	if !strings.Contains(content, "return;try{state.settings=await api('/api/v1/settings/reset'") {
		t.Fatal("settings reset cancellation must return before the reset API call")
	}
	for _, phrase := range []string{"关闭开机自启", "Explorer 集成", "恢复其他默认项"} {
		if !strings.Contains(content, phrase) {
			t.Fatalf("settings reset confirmation is missing %q", phrase)
		}
	}
}
