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
	reset := strings.Index(content, "/api/v1/settings/runtime/reset")
	if confirm < 0 || reset < 0 || confirm > reset {
		t.Fatal("settings reset must confirm before calling the reset API")
	}
	if !strings.Contains(content, "return;") || !strings.Contains(content, "/api/v1/settings/runtime/reset") {
		t.Fatal("settings reset cancellation must return before the reset API call")
	}
	for _, phrase := range []string{"关闭开机自启", "Explorer 集成", "恢复其他默认项"} {
		if !strings.Contains(content, phrase) {
			t.Fatalf("settings reset confirmation is missing %q", phrase)
		}
	}
	if strings.Contains(content, "style=") {
		t.Fatal("embedded app.js must not contain inline style attributes under strict CSP")
	}
	if strings.Contains(content, "接受记录") || !strings.Contains(content, "接收记录") {
		t.Fatal("embedded app.js must use consistent 接收记录 terminology")
	}
	for _, required := range []string{
		"hashchange",
		"/api/v1/settings/runtime",
		"/api/v1/settings/runtime/discard",
		"has_unsaved_changes",
		"typeof EventSource",
		"new EventSource('/api/v1/files/events')",
		"addEventListener('receives'",
		"onmessage",
		"visibilitychange",
		"triggerFocusRefresh",
	} {
		if !strings.Contains(content, required) {
			t.Fatalf("embedded app.js is missing %q", required)
		}
	}
	receivesStart := strings.Index(content, "function renderReceives()")
	receivesEnd := strings.Index(content, "function collectSettings()")
	if receivesStart < 0 || receivesEnd <= receivesStart {
		t.Fatal("embedded app.js is missing renderReceives function boundaries")
	}
	receivesBlock := content[receivesStart:receivesEnd]
	refreshBtnPos := strings.Index(receivesBlock, `id="refresh-receives"`)
	clearBtnPos := strings.Index(receivesBlock, `id="clear-receives"`)
	if refreshBtnPos < 0 || clearBtnPos < 0 || refreshBtnPos >= clearBtnPos {
		t.Fatalf("renderReceives must place #refresh-receives before #clear-receives (refresh=%d clear=%d)", refreshBtnPos, clearBtnPos)
	}
	if !strings.Contains(receivesBlock, `$('#clear-receives')`) ||
		!strings.Contains(receivesBlock, "/api/v1/files/receives") ||
		!strings.Contains(receivesBlock, "method: 'DELETE'") ||
		!strings.Contains(receivesBlock, "接收记录已清除（本地文件已保留）") {
		t.Fatal("renderReceives #clear-receives handler must DELETE /api/v1/files/receives and notify user")
	}

	indexResp, err := http.Get(server.URL + "/app/")
	if err != nil {
		t.Fatal(err)
	}
	indexHTML := string(mustReadAll(t, indexResp))
	if strings.Contains(indexHTML, "接受记录") || !strings.Contains(indexHTML, "接收记录") {
		t.Fatal("embedded index.html must use consistent 接收记录 terminology")
	}

	cssResp, err := http.Get(server.URL + "/app/styles.css")
	if err != nil {
		t.Fatal(err)
	}
	cssContent := string(mustReadAll(t, cssResp))
	if !strings.Contains(cssContent, ".dropzone {\n  display: block;") && !strings.Contains(cssContent, ".dropzone{display:block") {
		t.Fatal("styles.css must render .dropzone as a block container")
	}
	if strings.Contains(cssContent, ".row-actions .button.small{display:none}") || strings.Contains(cssContent, ".row-actions .button.small {\n    display: none;") {
		t.Fatal("styles.css must not hide small action buttons on narrow screens")
	}
}

func mustReadAll(t *testing.T, response *http.Response) []byte {
	t.Helper()
	data, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return data
}
