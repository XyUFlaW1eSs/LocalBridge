package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
	"github.com/skip2/go-qrcode"
)

func testConfig(t *testing.T) config.FilesConfig {
	t.Helper()
	return config.FilesConfig{
		Enabled: true, StorePath: filepath.Join(t.TempDir(), "files.json"), ShareDir: filepath.Join(t.TempDir(), "shared"), ReceiveDir: filepath.Join(t.TempDir(), "received"),
		MaxFileBytes: 8 * 1024 * 1024, MaxTotalBytes: 16 * 1024 * 1024, MaxFilesPerShare: 10,
		ShareTTL: time.Hour, UploadTTL: time.Hour,
	}
}

func TestShareMetadataDownloadRangeAndIdempotency(t *testing.T) {
	cfg := testConfig(t)
	source := filepath.Join(t.TempDir(), "hello.txt")
	if err := os.WriteFile(source, []byte("hello resumable world"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()

	body, _ := json.Marshal(map[string]any{"files": []map[string]string{{"path": source}}})
	request, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/files/shares", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "share-1")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create share status=%d body=%s", response.StatusCode, readBody(response))
	}
	var share Share
	if err := json.NewDecoder(response.Body).Decode(&share); err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if len(share.Files) != 1 || share.Token == "" || share.Files[0].Name != "hello.txt" {
		t.Fatalf("unexpected share: %#v", share)
	}
	qrResponse, err := http.Get(server.URL + "/api/v1/files/shares/" + share.ID + "/qr")
	if err != nil || qrResponse.StatusCode != http.StatusOK {
		t.Fatalf("qr payload failed: err=%v status=%d", err, qrResponse.StatusCode)
	}
	var qr QRPayload
	if err := json.NewDecoder(qrResponse.Body).Decode(&qr); err != nil {
		t.Fatal(err)
	}
	_ = qrResponse.Body.Close()
	if qr.Version != 1 || qr.Type != "localbridge.share" || !strings.Contains(qr.URL, "/share/"+share.Token) {
		t.Fatalf("unexpected qr payload: %#v", qr)
	}
	qrImage, err := http.Get(server.URL + "/api/v1/files/shares/" + share.ID + "/qr.png")
	if err != nil || qrImage.StatusCode != http.StatusOK || qrImage.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("unexpected QR image response: err=%v status=%d type=%q", err, qrImage.StatusCode, qrImage.Header.Get("Content-Type"))
	}
	imageBytes := readBytes(qrImage)
	if len(imageBytes) < 8 || string(imageBytes[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("QR response is not a PNG: %d bytes", len(imageBytes))
	}

	request, _ = http.NewRequest(http.MethodPost, server.URL+"/api/v1/files/shares", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "share-1")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var duplicate Share
	if err := json.NewDecoder(response.Body).Decode(&duplicate); err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if duplicate.ID != share.ID || duplicate.Token != share.Token {
		t.Fatalf("idempotency created a new share: %#v %#v", share, duplicate)
	}

	metadata, err := http.Get(server.URL + "/share/" + share.Token + "/metadata")
	if err != nil {
		t.Fatal(err)
	}
	if metadata.StatusCode != http.StatusOK {
		t.Fatalf("metadata status=%d", metadata.StatusCode)
	}
	_ = metadata.Body.Close()
	page, err := http.Get(server.URL + "/share/" + share.Token)
	if err != nil || page.StatusCode != http.StatusOK || !strings.Contains(readBody(page), "Shared files") {
		t.Fatalf("share page failed: err=%v status=%d", err, page.StatusCode)
	}

	download, err := http.NewRequest(http.MethodGet, server.URL+"/share/"+share.Token+"/files/"+share.Files[0].ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	download.Header.Set("Range", "bytes=6-14")
	response, err = http.DefaultClient.Do(download)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusPartialContent || string(readBytes(response)) != "resumable" {
		t.Fatalf("range response status=%d body=%q", response.StatusCode, readBody(response))
	}
	if err := os.WriteFile(source, []byte("HELLO resumable world"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := http.Get(server.URL + "/share/" + share.Token + "/files/" + share.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if changed.StatusCode != http.StatusGone {
		t.Fatalf("changed source should be rejected, got %d body=%s", changed.StatusCode, readBody(changed))
	}
}

func TestPublicSharePageRendersAllFilesWithSafeMediaPreviewsAndFallbacks(t *testing.T) {
	cfg := testConfig(t)
	root := t.TempDir()
	paths := []string{
		filepath.Join(root, "photo.png"),
		filepath.Join(root, "clip.mp4"),
		filepath.Join(root, "notes.txt"),
		filepath.Join(root, "manual.pdf"),
		filepath.Join(root, "danger.html"),
		filepath.Join(root, "amp&name.txt"),
	}
	contents := []byte("safe test content")
	for _, path := range paths {
		if err := os.WriteFile(path, contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	share, err := store.CreateShare(paths, "mobile-page", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	page, err := http.Get(server.URL + "/share/" + share.Token)
	if err != nil {
		t.Fatal(err)
	}
	html := readBody(page)
	if page.StatusCode != http.StatusOK {
		t.Fatalf("share page status=%d body=%s", page.StatusCode, html)
	}
	assertDynamicPageCSP(t, page, html)
	page2, err := http.Get(server.URL + "/share/" + share.Token)
	if err != nil {
		t.Fatal(err)
	}
	html2 := readBody(page2)
	if page2.StatusCode != http.StatusOK {
		t.Fatalf("second share page status=%d body=%s", page2.StatusCode, html2)
	}
	assertDynamicPageCSP(t, page2, html2)
	if page.Header.Get("Content-Security-Policy") == page2.Header.Get("Content-Security-Policy") {
		t.Fatal("share page nonce was reused")
	}
	for _, file := range share.Files {
		displayName := strings.ReplaceAll(file.Name, "&", "&amp;")
		if !strings.Contains(html, displayName) || !strings.Contains(html, file.MIMEType) || !strings.Contains(html, "bytes") || !strings.Contains(html, fileURL("/share/"+share.Token, file.ID, false)) {
			t.Fatalf("share page omitted file metadata or links for %#v: %s", file, html)
		}
	}
	if !strings.Contains(html, "photo.png") || !strings.Contains(html, "<img loading=\"lazy\"") || !strings.Contains(html, "decoding=\"async\"") {
		t.Fatal("image preview was not rendered with lazy loading")
	}
	if !strings.Contains(html, "clip.mp4") || !strings.Contains(html, "<video controls preload=\"metadata\" playsinline") {
		t.Fatal("video preview was not rendered with metadata preload and controls")
	}
	if !strings.Contains(html, "manual.pdf") || !strings.Contains(html, "danger.html") || !strings.Contains(html, "下载") || !strings.Contains(html, "打开") {
		t.Fatal("open/download fallbacks are missing")
	}
	if !strings.Contains(html, "amp&amp;name.txt") || strings.Contains(html, root) {
		t.Fatal("filename escaping or source path protection failed")
	}
	if !strings.Contains(html, "navigator.share") || !strings.Contains(html, "navigator.canShare") || !strings.Contains(html, "window.isSecureContext") {
		t.Fatal("progressive system sharing is missing")
	}
	if strings.Contains(html, "arrayBuffer()") || strings.Contains(html, "fetch(") {
		t.Fatal("share page attempts to load complete files into JavaScript")
	}
}

func TestDownloadAttachmentAndSafeInlineRangeBehavior(t *testing.T) {
	cfg := testConfig(t)
	root := t.TempDir()
	imagePath := filepath.Join(root, "photo.png")
	unsafePath := filepath.Join(root, "unsafe.html")
	if err := os.WriteFile(imagePath, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unsafePath, []byte("<script>unsafe()</script>"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	share, err := store.CreateShare([]string{imagePath, unsafePath}, "download-behavior", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	imageID := share.Files[0].ID
	unsafeID := share.Files[1].ID

	ordinary, err := http.Get(server.URL + "/share/" + share.Token + "/files/" + imageID)
	if err != nil {
		t.Fatal(err)
	}
	ordinaryBody := readBytes(ordinary)
	if ordinary.StatusCode != http.StatusOK || string(ordinaryBody) != "0123456789" || !strings.HasPrefix(ordinary.Header.Get("Content-Disposition"), "attachment;") || ordinary.Header.Get("X-Content-Type-Options") != "nosniff" || ordinary.Header.Get("Content-Length") != "10" {
		t.Fatalf("ordinary download headers/body are incorrect: status=%d headers=%v body=%q", ordinary.StatusCode, ordinary.Header, ordinaryBody)
	}
	if ordinary.Header.Get("Content-Security-Policy") != "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; sandbox" || ordinary.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("ordinary download security headers are incorrect: %v", ordinary.Header)
	}

	headRequest, err := http.NewRequest(http.MethodHead, server.URL+"/share/"+share.Token+"/files/"+imageID, nil)
	if err != nil {
		t.Fatal(err)
	}
	headResponse, err := http.DefaultClient.Do(headRequest)
	if err != nil {
		t.Fatal(err)
	}
	if headResponse.StatusCode != http.StatusOK || headResponse.Header.Get("Content-Length") != "10" || headResponse.Header.Get("Content-Disposition") == "" {
		t.Fatalf("HEAD download response is incorrect: status=%d headers=%v", headResponse.StatusCode, headResponse.Header)
	}
	_ = headResponse.Body.Close()

	inlineRequest, err := http.NewRequest(http.MethodGet, server.URL+"/share/"+share.Token+"/files/"+imageID+"?disposition=inline", nil)
	if err != nil {
		t.Fatal(err)
	}
	inlineRequest.Header.Set("Range", "bytes=2-5")
	inlineResponse, err := http.DefaultClient.Do(inlineRequest)
	if err != nil {
		t.Fatal(err)
	}
	inlineBody := readBytes(inlineResponse)
	if inlineResponse.StatusCode != http.StatusPartialContent || string(inlineBody) != "2345" || !strings.HasPrefix(inlineResponse.Header.Get("Content-Disposition"), "inline;") || inlineResponse.Header.Get("Content-Range") != "bytes 2-5/10" || inlineResponse.Header.Get("Content-Length") != "4" || inlineResponse.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("inline range response is incorrect: status=%d headers=%v body=%q", inlineResponse.StatusCode, inlineResponse.Header, inlineBody)
	}

	inlineHeadRequest, err := http.NewRequest(http.MethodHead, server.URL+"/share/"+share.Token+"/files/"+imageID+"?disposition=inline", nil)
	if err != nil {
		t.Fatal(err)
	}
	inlineHead, err := http.DefaultClient.Do(inlineHeadRequest)
	if err != nil {
		t.Fatal(err)
	}
	if inlineHead.StatusCode != http.StatusOK || !strings.HasPrefix(inlineHead.Header.Get("Content-Disposition"), "inline;") || inlineHead.Header.Get("Content-Length") != "10" {
		t.Fatalf("inline HEAD response is incorrect: status=%d headers=%v", inlineHead.StatusCode, inlineHead.Header)
	}
	_ = inlineHead.Body.Close()

	unsafeInline, err := http.Get(server.URL + "/share/" + share.Token + "/files/" + unsafeID + "?disposition=inline")
	if err != nil {
		t.Fatal(err)
	}
	if unsafeInline.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsafe HTML inline preview was not refused: status=%d body=%s", unsafeInline.StatusCode, readBody(unsafeInline))
	}
	unsafeDownload, err := http.Get(server.URL + "/share/" + share.Token + "/files/" + unsafeID)
	if err != nil {
		t.Fatal(err)
	}
	if unsafeDownload.StatusCode != http.StatusOK || !strings.HasPrefix(unsafeDownload.Header.Get("Content-Disposition"), "attachment;") || unsafeDownload.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unsafe file fallback is not attachment: status=%d headers=%v", unsafeDownload.StatusCode, unsafeDownload.Header)
	}
	_ = unsafeDownload.Body.Close()
}

func TestPublicURLsUseCanonicalBaseAndNeverEchoForgedHost(t *testing.T) {
	cfg := testConfig(t)
	source := filepath.Join(t.TempDir(), "share.txt")
	if err := os.WriteFile(source, []byte("share"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	module.SetPublicBaseURLProvider(func() string { return "http://192.168.60.9:38899" })
	mux := http.NewServeMux()
	module.Routes(mux)

	create := httptest.NewRequest(http.MethodPost, "http://attacker.example:4444/api/v1/files/shares", strings.NewReader(`{"files":[{"path":"`+strings.ReplaceAll(source, `\`, `\\`)+`"}]}`))
	create.Header.Set("Content-Type", "application/json")
	create.RemoteAddr = "127.0.0.1:1234"
	created := httptest.NewRecorder()
	mux.ServeHTTP(created, create)
	if created.Code != http.StatusCreated {
		t.Fatalf("share create status=%d body=%s", created.Code, created.Body.String())
	}
	var share Share
	if err := json.Unmarshal(created.Body.Bytes(), &share); err != nil {
		t.Fatal(err)
	}
	expected := "http://192.168.60.9:38899/share/" + share.Token
	if share.URL != expected || strings.Contains(share.URL, "attacker.example") {
		t.Fatalf("share URL used an unsafe authority: %q", share.URL)
	}

	qrRequest := httptest.NewRequest(http.MethodGet, "http://attacker.example:4444/api/v1/files/shares/"+share.ID+"/qr", nil)
	qrRequest.RemoteAddr = "127.0.0.1:1234"
	qrRecorder := httptest.NewRecorder()
	mux.ServeHTTP(qrRecorder, qrRequest)
	if qrRecorder.Code != http.StatusOK {
		t.Fatalf("QR JSON status=%d body=%s", qrRecorder.Code, qrRecorder.Body.String())
	}
	var qr QRPayload
	if err := json.Unmarshal(qrRecorder.Body.Bytes(), &qr); err != nil {
		t.Fatal(err)
	}
	if qr.URL != expected {
		t.Fatalf("QR JSON URL mismatch: %q", qr.URL)
	}

	pngRequest := httptest.NewRequest(http.MethodGet, "http://attacker.example:4444/api/v1/files/shares/"+share.ID+"/qr.png", nil)
	pngRequest.RemoteAddr = "127.0.0.1:1234"
	pngRecorder := httptest.NewRecorder()
	mux.ServeHTTP(pngRecorder, pngRequest)
	if pngRecorder.Code != http.StatusOK || pngRecorder.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("QR PNG status/type=%d/%q", pngRecorder.Code, pngRecorder.Header().Get("Content-Type"))
	}
	expectedPNG, err := qrcode.Encode(expected, qrcode.Medium, 256)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pngRecorder.Body.Bytes(), expectedPNG) || bytes.Contains(pngRecorder.Body.Bytes(), []byte("attacker.example")) {
		t.Fatal("QR PNG was not generated from the canonical URL")
	}

	metadataRequest := httptest.NewRequest(http.MethodGet, "http://attacker.example:4444/share/"+share.Token+"/metadata", nil)
	metadataRecorder := httptest.NewRecorder()
	mux.ServeHTTP(metadataRecorder, metadataRequest)
	var metadata Share
	if metadataRecorder.Code != http.StatusOK || json.Unmarshal(metadataRecorder.Body.Bytes(), &metadata) != nil || metadata.URL != expected {
		t.Fatalf("public share metadata URL mismatch: status=%d body=%s", metadataRecorder.Code, metadataRecorder.Body.String())
	}

	receiverRequest := httptest.NewRequest(http.MethodPost, "http://attacker.example:4444/api/v1/files/receivers", nil)
	receiverRequest.RemoteAddr = "127.0.0.1:1234"
	receiverRecorder := httptest.NewRecorder()
	mux.ServeHTTP(receiverRecorder, receiverRequest)
	if receiverRecorder.Code != http.StatusCreated {
		t.Fatalf("receiver create status=%d body=%s", receiverRecorder.Code, receiverRecorder.Body.String())
	}
	var receiver Receiver
	if err := json.Unmarshal(receiverRecorder.Body.Bytes(), &receiver); err != nil {
		t.Fatal(err)
	}
	if receiver.Token != "" || !strings.HasPrefix(receiver.URL, "http://192.168.60.9:38899/receive/") || strings.Contains(receiver.URL, "attacker.example") {
		t.Fatalf("receiver URL used an unsafe authority: %q", receiver.URL)
	}
	receiverExpected := receiver.URL
	receiverToken := strings.TrimPrefix(receiver.URL, "http://192.168.60.9:38899/receive/")
	if receiverToken == "" || strings.Contains(receiverToken, "/") {
		t.Fatalf("receiver URL did not contain a capability token: %q", receiver.URL)
	}
	receiverMetadataRequest := httptest.NewRequest(http.MethodGet, "http://attacker.example:4444/receive/"+receiverToken+"/metadata", nil)
	receiverMetadataRecorder := httptest.NewRecorder()
	mux.ServeHTTP(receiverMetadataRecorder, receiverMetadataRequest)
	var receiverMetadata Receiver
	if receiverMetadataRecorder.Code != http.StatusOK || json.Unmarshal(receiverMetadataRecorder.Body.Bytes(), &receiverMetadata) != nil || receiverMetadata.URL != receiverExpected {
		t.Fatalf("public receiver metadata URL mismatch: status=%d body=%s", receiverMetadataRecorder.Code, receiverMetadataRecorder.Body.String())
	}
	receiverQRRequest := httptest.NewRequest(http.MethodGet, "http://attacker.example:4444/api/v1/files/receivers/active/qr", nil)
	receiverQRRequest.RemoteAddr = "127.0.0.1:1234"
	receiverQRRecorder := httptest.NewRecorder()
	mux.ServeHTTP(receiverQRRecorder, receiverQRRequest)
	var receiverQR QRPayload
	if receiverQRRecorder.Code != http.StatusOK || json.Unmarshal(receiverQRRecorder.Body.Bytes(), &receiverQR) != nil || receiverQR.URL != receiverExpected || strings.Contains(receiverQR.URL, "attacker.example") {
		t.Fatalf("receiver QR JSON used an unsafe authority: status=%d body=%s", receiverQRRecorder.Code, receiverQRRecorder.Body.String())
	}
	receiverPNGRequest := httptest.NewRequest(http.MethodGet, "http://attacker.example:4444/api/v1/files/receivers/active/qr.png", nil)
	receiverPNGRequest.RemoteAddr = "127.0.0.1:1234"
	receiverPNGRecorder := httptest.NewRecorder()
	mux.ServeHTTP(receiverPNGRecorder, receiverPNGRequest)
	expectedReceiverPNG, err := qrcode.Encode(receiverExpected, qrcode.Medium, 256)
	if err != nil {
		t.Fatal(err)
	}
	if receiverPNGRecorder.Code != http.StatusOK || receiverPNGRecorder.Header().Get("Content-Type") != "image/png" || !bytes.Equal(receiverPNGRecorder.Body.Bytes(), expectedReceiverPNG) || bytes.Contains(receiverPNGRecorder.Body.Bytes(), []byte("attacker.example")) {
		t.Fatalf("receiver QR PNG used an unsafe authority: status=%d type=%q", receiverPNGRecorder.Code, receiverPNGRecorder.Header().Get("Content-Type"))
	}
}

func TestConfiguredResolverWithoutLANAddressRefusesQRAndReturnsEmptyURLs(t *testing.T) {
	cfg := testConfig(t)
	source := filepath.Join(t.TempDir(), "share.txt")
	if err := os.WriteFile(source, []byte("share"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	module.SetPublicBaseURLProvider(func() string { return "" })
	mux := http.NewServeMux()
	module.Routes(mux)

	create := httptest.NewRequest(http.MethodPost, "/api/v1/files/shares", strings.NewReader(`{"files":[{"path":"`+strings.ReplaceAll(source, `\`, `\\`)+`"}]}`))
	create.Header.Set("Content-Type", "application/json")
	create.RemoteAddr = "127.0.0.1:1234"
	created := httptest.NewRecorder()
	mux.ServeHTTP(created, create)
	if created.Code != http.StatusCreated {
		t.Fatalf("share create status=%d body=%s", created.Code, created.Body.String())
	}
	var share Share
	if err := json.Unmarshal(created.Body.Bytes(), &share); err != nil {
		t.Fatal(err)
	}
	if share.URL != "" {
		t.Fatalf("restricted share exposed URL %q", share.URL)
	}
	for _, path := range []string{"/api/v1/files/shares/" + share.ID + "/qr", "/api/v1/files/shares/" + share.ID + "/qr.png"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.RemoteAddr = "127.0.0.1:1234"
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("restricted QR path %s returned %d body=%s", path, recorder.Code, recorder.Body.String())
		}
	}
	metadata := httptest.NewRecorder()
	mux.ServeHTTP(metadata, httptest.NewRequest(http.MethodGet, "/share/"+share.Token+"/metadata", nil))
	var public Share
	if metadata.Code != http.StatusOK || json.Unmarshal(metadata.Body.Bytes(), &public) != nil || public.URL != "" {
		t.Fatalf("restricted public metadata exposed URL: status=%d body=%s", metadata.Code, metadata.Body.String())
	}

	receiver := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/files/receivers", nil)
	request.RemoteAddr = "127.0.0.1:1234"
	mux.ServeHTTP(receiver, request)
	if receiver.Code != http.StatusCreated {
		t.Fatalf("restricted receiver create status=%d body=%s", receiver.Code, receiver.Body.String())
	}
	var createdReceiver Receiver
	if err := json.Unmarshal(receiver.Body.Bytes(), &createdReceiver); err != nil {
		t.Fatal(err)
	}
	if createdReceiver.URL != "" || createdReceiver.Token != "" {
		t.Fatalf("restricted receiver exposed URL %q", createdReceiver.URL)
	}
	activeReceiver, ok := store.ActiveReceiver(time.Now().UTC())
	if !ok {
		t.Fatal("restricted receiver was not persisted")
	}
	receiverMetadata := httptest.NewRecorder()
	mux.ServeHTTP(receiverMetadata, httptest.NewRequest(http.MethodGet, "/receive/"+activeReceiver.Token+"/metadata", nil))
	var publicReceiver Receiver
	if receiverMetadata.Code != http.StatusOK || json.Unmarshal(receiverMetadata.Body.Bytes(), &publicReceiver) != nil || publicReceiver.URL != "" {
		t.Fatalf("restricted receiver metadata exposed URL: status=%d body=%s", receiverMetadata.Code, receiverMetadata.Body.String())
	}
}

func TestActiveReceiverManagementReusesCapabilityAndGeneratesOfflineQR(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	module.SetPublicBaseURLProvider(func() string { return "http://192.168.60.9:38899" })
	mux := http.NewServeMux()
	module.Routes(mux)
	request := func(method, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.RemoteAddr = "127.0.0.1:4321"
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, r)
		return recorder
	}

	if response := request(http.MethodGet, "/api/v1/files/receivers/active"); response.Code != http.StatusNotFound {
		t.Fatalf("missing active receiver status=%d body=%s", response.Code, response.Body.String())
	}
	created := request(http.MethodPost, "/api/v1/files/receivers")
	if created.Code != http.StatusCreated {
		t.Fatalf("create receiver status=%d body=%s", created.Code, created.Body.String())
	}
	var receiver Receiver
	if err := json.Unmarshal(created.Body.Bytes(), &receiver); err != nil {
		t.Fatal(err)
	}
	if receiver.Token != "" || !strings.HasPrefix(receiver.URL, "http://192.168.60.9:38899/receive/") {
		t.Fatalf("management response leaked or omitted receiver capability: %#v", receiver)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(created.Body.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	if _, exists := fields["token"]; exists {
		t.Fatalf("management response included raw token field: %s", created.Body.String())
	}

	active := request(http.MethodGet, "/api/v1/files/receivers/active")
	if active.Code != http.StatusOK {
		t.Fatalf("active receiver status=%d body=%s", active.Code, active.Body.String())
	}
	var reused Receiver
	if err := json.Unmarshal(active.Body.Bytes(), &reused); err != nil {
		t.Fatal(err)
	}
	if reused.ID != receiver.ID || reused.URL != receiver.URL || reused.Token != "" {
		t.Fatalf("active receiver was not reused safely: created=%#v active=%#v", receiver, reused)
	}
	createdAgain := request(http.MethodPost, "/api/v1/files/receivers/ensure")
	if createdAgain.Code != http.StatusOK {
		t.Fatalf("ensure receiver status=%d body=%s", createdAgain.Code, createdAgain.Body.String())
	}
	var reusedAgain Receiver
	if err := json.Unmarshal(createdAgain.Body.Bytes(), &reusedAgain); err != nil {
		t.Fatal(err)
	}
	if reusedAgain.ID != receiver.ID || reusedAgain.URL != receiver.URL {
		t.Fatalf("second create made a new active receiver: %#v %#v", receiver, reusedAgain)
	}
	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	persisted, ok := reloaded.ActiveReceiver(time.Now().UTC())
	if !ok || persisted.ID != receiver.ID || persisted.Token == "" {
		t.Fatalf("active receiver was not reusable after restart: %#v ok=%v", persisted, ok)
	}
	compatStore, err := NewStore(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	compatModule := NewWithStore(compatStore, nil)
	compatMux := http.NewServeMux()
	compatModule.Routes(compatMux)
	firstCreate := httptest.NewRecorder()
	firstRequest := httptest.NewRequest(http.MethodPost, "/api/v1/files/receivers", nil)
	firstRequest.RemoteAddr = "127.0.0.1:4321"
	compatMux.ServeHTTP(firstCreate, firstRequest)
	secondCreate := httptest.NewRecorder()
	secondRequest := httptest.NewRequest(http.MethodPost, "/api/v1/files/receivers", nil)
	secondRequest.RemoteAddr = "127.0.0.1:4321"
	compatMux.ServeHTTP(secondCreate, secondRequest)
	var firstReceiver, secondReceiver Receiver
	if firstCreate.Code != http.StatusCreated || secondCreate.Code != http.StatusCreated || json.Unmarshal(firstCreate.Body.Bytes(), &firstReceiver) != nil || json.Unmarshal(secondCreate.Body.Bytes(), &secondReceiver) != nil || firstReceiver.ID == secondReceiver.ID {
		t.Fatalf("legacy create semantics changed: first=%d/%s second=%d/%s", firstCreate.Code, firstCreate.Body.String(), secondCreate.Code, secondCreate.Body.String())
	}
	list := request(http.MethodGet, "/api/v1/files/receivers")
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), `"token"`) {
		t.Fatalf("receiver list leaked token data: status=%d body=%s", list.Code, list.Body.String())
	}

	qr := request(http.MethodGet, "/api/v1/files/receivers/active/qr")
	if qr.Code != http.StatusOK {
		t.Fatalf("receiver QR JSON status=%d body=%s", qr.Code, qr.Body.String())
	}
	var payload QRPayload
	if err := json.Unmarshal(qr.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Version != 1 || payload.Type != "localbridge.receive" || payload.URL != receiver.URL {
		t.Fatalf("unexpected receiver QR payload: %#v", payload)
	}
	png := request(http.MethodGet, "/api/v1/files/receivers/active/qr.png")
	if png.Code != http.StatusOK || png.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("receiver QR PNG status/type=%d/%q", png.Code, png.Header().Get("Content-Type"))
	}
	expectedPNG, err := qrcode.Encode(receiver.URL, qrcode.Medium, 256)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(png.Body.Bytes(), expectedPNG) {
		t.Fatal("receiver QR PNG was not generated from the canonical capability URL")
	}

	store.mu.Lock()
	for id, value := range store.receivers {
		value.ExpiresAt = time.Now().UTC().Add(-time.Minute)
		store.receivers[id] = value
	}
	store.mu.Unlock()
	if response := request(http.MethodGet, "/api/v1/files/receivers/active/qr"); response.Code != http.StatusNotFound {
		t.Fatalf("expired receiver QR status=%d body=%s", response.Code, response.Body.String())
	}
	if response := request(http.MethodGet, "/api/v1/files/receivers/active/qr.png"); response.Code != http.StatusNotFound {
		t.Fatalf("expired receiver QR PNG status=%d body=%s", response.Code, response.Body.String())
	}

	noLANStore, err := NewStore(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	noLANReceiver, err := noLANStore.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	noLANModule := NewWithStore(noLANStore, nil)
	noLANModule.SetPublicBaseURLProvider(func() string { return "" })
	noLANMux := http.NewServeMux()
	noLANModule.Routes(noLANMux)
	for _, target := range []string{"/api/v1/files/receivers/active/qr", "/api/v1/files/receivers/active/qr.png"} {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.RemoteAddr = "127.0.0.1:4321"
		recorder := httptest.NewRecorder()
		noLANMux.ServeHTTP(recorder, r)
		if recorder.Code != http.StatusServiceUnavailable || bytes.Contains(recorder.Body.Bytes(), []byte(noLANReceiver.Token)) {
			t.Fatalf("no-LAN receiver QR target=%s status=%d body=%s", target, recorder.Code, recorder.Body.String())
		}
	}
}

func TestBrowserMultipartCreatesSingleShareWithoutPathLeak(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	for name, content := range map[string]string{"one.txt": "one", "two.txt": "two"} {
		part, err := writer.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/files/browser-shares", body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Idempotency-Key", "browser-share-1")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	data := readBytes(response)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("browser share status=%d body=%s", response.StatusCode, data)
	}
	var share Share
	if err := json.Unmarshal(data, &share); err != nil {
		t.Fatal(err)
	}
	if len(share.Files) != 2 || strings.Contains(string(data), "source_path") || strings.Contains(string(data), cfg.ShareDir) {
		t.Fatalf("browser share leaked path or split batch: files=%d body=%s", len(share.Files), data)
	}
	for _, file := range share.Files {
		entries, err := os.ReadDir(store.shareDir)
		matches := 0
		for _, entry := range entries {
			if entry.IsDir() {
				children, _ := os.ReadDir(filepath.Join(store.shareDir, entry.Name()))
				for _, child := range children {
					if child.Name() == file.Name {
						matches++
					}
				}
			}
		}
		if err != nil || matches != 1 {
			t.Fatalf("controlled share file missing for %s in %s: matches=%d err=%v", file.Name, store.shareDir, matches, err)
		}
	}
}

func TestShareLifecycleCleansOwnedFilesWithoutDeletingNativeSources(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ownedPath := filepath.Join(cfg.ShareDir, "owned", "browser.txt")
	if err := os.MkdirAll(filepath.Dir(ownedPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownedPath, []byte("browser"), 0600); err != nil {
		t.Fatal(err)
	}
	nativePath := filepath.Join(t.TempDir(), "native.txt")
	if err := os.WriteFile(nativePath, []byte("native"), 0600); err != nil {
		t.Fatal(err)
	}
	owned, err := store.CreateOwnedShare([]string{ownedPath}, "owned-share", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	native, err := store.CreateShare([]string{nativePath}, "native-share", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteShare(owned.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ownedPath); !os.IsNotExist(err) {
		t.Fatalf("owned browser file survived deletion: %v", err)
	}
	if _, err := os.Stat(nativePath); err != nil {
		t.Fatalf("native source was deleted with share: %v", err)
	}
	if err := store.DeleteAllShares(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(nativePath); err != nil {
		t.Fatalf("native source was deleted by clear-all: %v", err)
	}
	if _, ok := store.GetShare(native.ID, time.Now().UTC()); ok {
		t.Fatal("clear-all left a native share record")
	}
}

func TestExpiredOwnedShareReclaimsFilesAndRestartRemovesTemps(t *testing.T) {
	cfg := testConfig(t)
	if err := os.MkdirAll(cfg.ShareDir, 0700); err != nil {
		t.Fatal(err)
	}
	staleTemp := filepath.Join(cfg.ShareDir, ".localbridge-share-stale.upload")
	if err := os.WriteFile(staleTemp, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staleTemp); !os.IsNotExist(err) {
		t.Fatalf("stale browser temporary file survived restart: %v", err)
	}
	ownedPath := filepath.Join(cfg.ShareDir, "expired", "expired.txt")
	if err := os.MkdirAll(filepath.Dir(ownedPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownedPath, []byte("expired"), 0600); err != nil {
		t.Fatal(err)
	}
	nativePath := filepath.Join(t.TempDir(), "expired-native.txt")
	if err := os.WriteFile(nativePath, []byte("native"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-2 * time.Hour)
	owned, err := store.CreateOwnedShare([]string{ownedPath}, "expired-owned", old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateShare([]string{nativePath}, "expired-native", old); err != nil {
		t.Fatal(err)
	}
	shares := store.ListShares(time.Now().UTC())
	if len(shares) != 2 || owned.Status != shareStatusActive {
		t.Fatalf("unexpected expired share listing: %#v", shares)
	}
	if _, err := os.Stat(ownedPath); !os.IsNotExist(err) {
		t.Fatalf("expired owned file survived cleanup: %v", err)
	}
	if _, err := os.Stat(nativePath); err != nil {
		t.Fatalf("expired native source was deleted: %v", err)
	}
	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.ListShares(time.Now().UTC())) != 2 {
		t.Fatal("expired share records were not persisted across restart")
	}
	if _, err := os.Stat(ownedPath); !os.IsNotExist(err) {
		t.Fatalf("expired owned file reappeared after restart: %v", err)
	}
}

func TestReceiveContentRangeResumeReplayAndPersistence(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("0123456789abcdef")
	digest := sha256.Sum256(content)
	upload, err := store.CreateUpload(receiver.Token, "received.txt", int64(len(content)), hex.EncodeToString(digest[:]), "upload-1", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Upload(upload.ID, receiver.Token, 0, int64(len(content)), content[:8], time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if state, err := store.Upload(upload.ID, receiver.Token, 0, int64(len(content)), content[:8], time.Now().UTC()); err != nil || state.ReceivedBytes != 8 {
		t.Fatalf("replay failed: state=%#v err=%v", state, err)
	}
	if _, err := store.Upload(upload.ID, receiver.Token, 0, int64(len(content)), []byte("XXXXXXXX"), time.Now().UTC()); err == nil {
		t.Fatal("conflicting replay should fail")
	}
	completed, err := store.Upload(upload.ID, receiver.Token, 8, int64(len(content)), content[8:], time.Now().UTC())
	if err != nil || completed.Status != uploadStatusDone {
		t.Fatalf("complete upload: state=%#v err=%v", completed, err)
	}
	if _, err := store.Upload(upload.ID, receiver.Token, 8, int64(len(content)), content[8:], time.Now().UTC()); err != nil {
		t.Fatalf("completed replay should be idempotent: %v", err)
	}
	if len(store.ListReceives()) != 1 {
		t.Fatalf("expected one receive record")
	}

	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if state, ok := reloaded.GetUpload(upload.ID); !ok || state.Status != uploadStatusDone {
		t.Fatalf("upload was not persisted: %#v %v", state, ok)
	}
}

func TestRecoverCompletedUploadAfterRenameCrash(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("recover me")
	digest := sha256.Sum256(content)
	upload, err := store.CreateUpload(receiver.Token, "crash.txt", int64(len(content)), hex.EncodeToString(digest[:]), "crash-1", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.partPath(upload.ID), content, 0600); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	persisted := store.uploads[upload.ID]
	persisted.ReceivedBytes = persisted.Size
	store.uploads[upload.ID] = persisted
	if err := store.saveLocked(); err != nil {
		store.mu.Unlock()
		t.Fatal(err)
	}
	store.mu.Unlock()
	if err := os.Rename(store.partPath(upload.ID), store.finalPath(upload.ID, upload.Name)); err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	recovered, ok := reloaded.GetUpload(upload.ID)
	if !ok || recovered.Status != uploadStatusDone || len(reloaded.ListReceives()) != 1 {
		t.Fatalf("rename crash was not recovered: upload=%#v ok=%v receives=%#v", recovered, ok, reloaded.ListReceives())
	}
}

func TestReceiveHTTPRejectsTraversalAndBadRanges(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	receivePage, err := http.Get(server.URL + "/receive/" + receiver.Token)
	if err != nil || receivePage.StatusCode != http.StatusOK {
		t.Fatalf("receive page failed: err=%v status=%d", err, receivePage.StatusCode)
	}
	receiveHTML := readBody(receivePage)
	assertDynamicPageCSP(t, receivePage, receiveHTML)
	if !strings.Contains(receiveHTML, "Idempotency-Key") || !strings.Contains(receiveHTML, "session_id") || !strings.Contains(receiveHTML, "sessionBatch") || !strings.Contains(receiveHTML, "await sendFile(file,batch.id)") || strings.Contains(receiveHTML, "await file.arrayBuffer()") {
		t.Fatal("receive page does not expose resumable upload behavior without whole-file hashing")
	}
	for _, fragment := range []string{
		"const memoryStorage=new Map()",
		"function storageGet(key)",
		"function storageSet(key,value)",
		"function storageRemove(key)",
		"typeof localStorage!=='undefined'",
		"typeof TextEncoder!=='undefined'",
		"typeof crypto==='undefined'||!crypto.subtle||typeof crypto.subtle.digest!=='function'",
		"catch(error){return ''}",
		"function stableHash128(value)",
		"lb-fallback128-",
		"return digest?'lb-'+digest:'lb-fallback128-'",
		"return hex32(h1)+hex32(h2)+hex32(h3)+hex32(h4)",
		"const saved=storageGet(storageKey)",
		"storageSet(storageKey,upload.id)",
		"storageRemove(storageKey)",
	} {
		if !strings.Contains(receiveHTML, fragment) {
			t.Fatalf("receive page upload compatibility contract is missing %q", fragment)
		}
	}
	uploadKeyStart := strings.Index(receiveHTML, "async function uploadKey(file)")
	randomStart := strings.Index(receiveHTML, "function randomHex(length)")
	if uploadKeyStart < 0 || randomStart <= uploadKeyStart || strings.Contains(receiveHTML[uploadKeyStart:randomStart], "crypto.subtle") || strings.Contains(receiveHTML, "const saved=localStorage.getItem") || strings.Contains(receiveHTML, "localStorage.setItem(storageKey,upload.id)") {
		t.Fatal("receive page still uses unprotected per-file Web Crypto or storage access")
	}
	if strings.Contains(receiveHTML, "hex32(h1^h2^h3^h4)+hex32(h2^h1)+hex32(h3^h1)+hex32(h4^h1)") {
		t.Fatal("receive page fallback hash still has a fixed XOR relationship between output words")
	}
	remote := httptest.NewRequest(http.MethodGet, "/api/v1/files/shares", nil)
	remote.RemoteAddr = "192.168.1.77:54321"
	remoteRecorder := httptest.NewRecorder()
	mux.ServeHTTP(remoteRecorder, remote)
	if remoteRecorder.Code != http.StatusForbidden {
		t.Fatalf("remote management request should be forbidden, got %d body=%s", remoteRecorder.Code, remoteRecorder.Body.String())
	}
	body, _ := json.Marshal(map[string]any{"name": "../escape.txt", "size": 4})
	response, err := http.Post(server.URL+"/receive/"+receiver.Token+"/uploads", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("traversal name status=%d body=%s", response.StatusCode, readBody(response))
	}

	body, _ = json.Marshal(map[string]any{"name": "safe.txt", "size": 4})
	response, err = http.Post(server.URL+"/receive/"+receiver.Token+"/uploads", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var upload Upload
	if err := json.NewDecoder(response.Body).Decode(&upload); err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	statusResponse, err := http.Get(server.URL + "/receive/" + receiver.Token + "/uploads/" + upload.ID)
	if err != nil || statusResponse.StatusCode != http.StatusOK {
		t.Fatalf("upload status failed: err=%v status=%d", err, statusResponse.StatusCode)
	}
	_ = statusResponse.Body.Close()
	request, _ := http.NewRequest(http.MethodPut, server.URL+"/receive/"+receiver.Token+"/uploads/"+upload.ID, strings.NewReader("abcd"))
	request.Header.Set("Content-Range", "bytes 2-5/4")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad offset status=%d body=%s", response.StatusCode, readBody(response))
	}
}

func TestReceiveApprovalWorkflow(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requestedEvents := bus.Subscribe(ctx, eventbus.FileReceiveRequested, 4)
	module := NewWithStoreAndBus(store, bus, nil)
	module.SetAutoAcceptProvider(func() bool { return false })
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	metadata, _ := json.Marshal(map[string]any{"name": "approval.txt", "size": 4})
	create := func(key string) (*http.Response, Upload) {
		t.Helper()
		request, _ := http.NewRequest(http.MethodPost, server.URL+"/receive/"+receiver.Token+"/uploads", bytes.NewReader(metadata))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		response, requestErr := http.DefaultClient.Do(request)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		var upload Upload
		if err := json.NewDecoder(response.Body).Decode(&upload); err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		return response, upload
	}

	response, upload := create("approval-1")
	if response.StatusCode != http.StatusAccepted || upload.Status != uploadStatusPending {
		t.Fatalf("pending upload status=%d upload=%#v", response.StatusCode, upload)
	}
	select {
	case event := <-requestedEvents:
		if event.Type != eventbus.FileReceiveRequested {
			t.Fatalf("unexpected request event: %#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("file.receive_requested event was not published")
	}
	response, retry := create("approval-1")
	if response.StatusCode != http.StatusAccepted || retry.ID != upload.ID {
		t.Fatalf("idempotent pending retry status=%d upload=%#v", response.StatusCode, retry)
	}
	select {
	case event := <-requestedEvents:
		t.Fatalf("idempotent retry published another request event: %#v", event)
	case <-time.After(50 * time.Millisecond):
	}

	chunk, _ := http.NewRequest(http.MethodPut, server.URL+"/receive/"+receiver.Token+"/uploads/"+upload.ID, strings.NewReader("data"))
	chunk.Header.Set("Content-Range", "bytes 0-3/4")
	response, err = http.DefaultClient.Do(chunk)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("pending upload accepted data: status=%d body=%s", response.StatusCode, readBody(response))
	}
	_ = response.Body.Close()

	remoteApprove := httptest.NewRequest(http.MethodPost, "/api/v1/files/uploads/"+upload.ID+"/approve", nil)
	remoteApprove.RemoteAddr = "192.168.1.55:43210"
	remoteRecorder := httptest.NewRecorder()
	mux.ServeHTTP(remoteRecorder, remoteApprove)
	if remoteRecorder.Code != http.StatusForbidden {
		t.Fatalf("remote approval should be forbidden, got %d", remoteRecorder.Code)
	}

	response, err = http.Post(server.URL+"/api/v1/files/uploads/"+upload.ID+"/approve", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("approve status=%d body=%s", response.StatusCode, readBody(response))
	}
	_ = response.Body.Close()
	chunk, _ = http.NewRequest(http.MethodPut, server.URL+"/receive/"+receiver.Token+"/uploads/"+upload.ID, strings.NewReader("data"))
	chunk.Header.Set("Content-Range", "bytes 0-3/4")
	response, err = http.DefaultClient.Do(chunk)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("approved upload did not complete: status=%d body=%s", response.StatusCode, readBody(response))
	}
	_ = response.Body.Close()

	response, rejected := create("approval-2")
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("second pending upload status=%d", response.StatusCode)
	}
	response, err = http.Post(server.URL+"/api/v1/files/uploads/"+rejected.ID+"/reject", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("reject status=%d body=%s", response.StatusCode, readBody(response))
	}
	_ = response.Body.Close()
	statusResponse, err := http.Get(server.URL + "/receive/" + receiver.Token + "/uploads/" + rejected.ID)
	if err != nil {
		t.Fatal(err)
	}
	var rejectedState Upload
	if err := json.NewDecoder(statusResponse.Body).Decode(&rejectedState); err != nil {
		t.Fatal(err)
	}
	_ = statusResponse.Body.Close()
	if rejectedState.Status != uploadStatusRejected {
		t.Fatalf("rejected state=%#v", rejectedState)
	}
	response, retried := create("approval-2")
	if response.StatusCode != http.StatusAccepted || retried.Status != uploadStatusPending || retried.ID == rejected.ID {
		t.Fatalf("rejected upload was not restartable: status=%d upload=%#v", response.StatusCode, retried)
	}
}

func TestReceiveSessionIdentityAndLegacyMigration(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	create := func(name, key, sessionID string) (Upload, int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"name": name, "size": 4, "session_id": sessionID})
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/receive/"+receiver.Token+"/uploads", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		var upload Upload
		if response.Code == http.StatusCreated || response.Code == http.StatusAccepted {
			if err := json.Unmarshal(response.Body.Bytes(), &upload); err != nil {
				t.Fatal(err)
			}
		}
		return upload, response.Code
	}

	first, status := create("one.txt", "session-a-one", "batch-a")
	if status != http.StatusCreated || first.SessionID != "batch-a" {
		t.Fatalf("first session upload status=%d upload=%#v", status, first)
	}
	second, status := create("two.txt", "session-a-two", "batch-a")
	if status != http.StatusCreated || second.SessionID != first.SessionID {
		t.Fatalf("same-batch upload status=%d upload=%#v", status, second)
	}
	other, status := create("three.txt", "session-b-one", "batch-b")
	if status != http.StatusCreated || other.SessionID == first.SessionID {
		t.Fatalf("different-batch upload status=%d upload=%#v", status, other)
	}
	if _, status := create("invalid.txt", "session-invalid", "../bad"); status != http.StatusBadRequest {
		t.Fatalf("invalid session id status=%d", status)
	}
	conflict, status := create("one-retry.txt", "session-a-one", "batch-b")
	if status != http.StatusBadRequest || conflict.ID != "" {
		t.Fatalf("idempotency session conflict status=%d upload=%#v", status, conflict)
	}
	retry, status := create("one.txt", "session-a-one", "batch-a")
	if status != http.StatusCreated || retry.ID != first.ID || retry.SessionID != first.SessionID {
		t.Fatalf("idempotent retry changed session identity status=%d upload=%#v", status, retry)
	}
	if legacyConflict, status := create("one.txt", "session-a-one", ""); status != http.StatusBadRequest || legacyConflict.ID != "" {
		t.Fatalf("legacy empty session reused an explicit-session upload status=%d upload=%#v", status, legacyConflict)
	}

	if _, err := store.Upload(first.ID, receiver.Token, 0, 4, []byte("data"), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	pending, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "pending.txt", 1, "", "session-pending", "batch-a", false, time.Now().UTC())
	if err != nil || !created || pending.Status != uploadStatusPending || pending.SessionID != "batch-a" {
		t.Fatalf("pending upload lost session identity: upload=%#v created=%v err=%v", pending, created, err)
	}
	receives := store.ListReceives()
	if len(receives) != 1 || receives[0].SessionID != first.SessionID {
		t.Fatalf("completed receive did not inherit session identity: %#v", receives)
	}
	listedRequest := httptest.NewRequest(http.MethodGet, "/api/v1/files/receives", nil)
	listedRequest.RemoteAddr = "127.0.0.1:1234"
	listed := httptest.NewRecorder()
	mux.ServeHTTP(listed, listedRequest)
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"session_id":"batch-a"`) || strings.Contains(listed.Body.String(), cfg.ReceiveDir) || strings.Contains(listed.Body.String(), receiver.Token) {
		t.Fatalf("receive management response leaked protected data: status=%d body=%s", listed.Code, listed.Body.String())
	}

	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	persisted, ok := reloaded.GetUpload(first.ID)
	persistedPending, pendingOK := reloaded.GetUpload(pending.ID)
	if !ok || persisted.SessionID != first.SessionID || !pendingOK || persistedPending.SessionID != "batch-a" {
		t.Fatalf("session identity did not survive restart: %#v ok=%v", persisted, ok)
	}

	data, err := os.ReadFile(cfg.StorePath)
	if err != nil {
		t.Fatal(err)
	}
	var state fileState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	for i := range state.Receives {
		if state.Receives[i].UploadID == first.ID {
			state.Receives[i].SessionID = ""
		}
	}
	legacyData, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StorePath, legacyData, 0600); err != nil {
		t.Fatal(err)
	}
	reloadedRecord, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if records := reloadedRecord.ListReceives(); len(records) != 1 || records[0].SessionID != first.SessionID {
		t.Fatalf("receive record did not inherit upload session during migration: %#v", records)
	}

	data, err = os.ReadFile(cfg.StorePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	for i := range state.Uploads {
		if state.Uploads[i].ID == first.ID {
			state.Uploads[i].SessionID = ""
		}
	}
	for i := range state.Receives {
		if state.Receives[i].UploadID == first.ID {
			state.Receives[i].SessionID = ""
		}
	}
	legacyData, err = json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StorePath, legacyData, 0600); err != nil {
		t.Fatal(err)
	}
	legacyStore, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	legacyUpload, ok := legacyStore.GetUpload(first.ID)
	legacyRecords := legacyStore.ListReceives()
	if !ok || legacyUpload.SessionID != fallbackSessionID(first.ID) || len(legacyRecords) != 1 || legacyRecords[0].SessionID != fallbackSessionID(first.ID) {
		t.Fatalf("legacy session fallback was not stable: upload=%#v records=%#v", legacyUpload, legacyRecords)
	}
}

func TestUploadIdempotencyRequiresMatchingMetadata(t *testing.T) {
	store, err := NewStore(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	hash := strings.Repeat("a", 64)
	first, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, " report 中文.txt ", 10, hash, "metadata-key", "batch-a", true, now)
	if err != nil || !created {
		t.Fatalf("create initial upload: upload=%#v created=%v err=%v", first, created, err)
	}
	retry, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "report 中文.txt", 10, hash, "metadata-key", "batch-a", true, now)
	if err != nil || created || retry.ID != first.ID {
		t.Fatalf("matching idempotent retry did not return the existing upload: upload=%#v created=%v err=%v", retry, created, err)
	}
	legacyAgainstExplicit, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "report 中文.txt", 10, hash, "metadata-key", "", true, now)
	if err == nil || err.Error() != "idempotency key conflicts with an existing upload" || created || legacyAgainstExplicit.ID != "" {
		t.Fatalf("legacy empty session unexpectedly reused an explicit-session upload: upload=%#v created=%v err=%v", legacyAgainstExplicit, created, err)
	}

	for _, test := range []struct {
		name      string
		fileName  string
		size      int64
		hash      string
		sessionID string
	}{
		{name: "name", fileName: "other.txt", size: 10, hash: hash, sessionID: "batch-a"},
		{name: "size", fileName: "report 中文.txt", size: 11, hash: hash, sessionID: "batch-a"},
		{name: "hash", fileName: "report 中文.txt", size: 10, hash: strings.Repeat("b", 64), sessionID: "batch-a"},
		{name: "hash empty", fileName: "report 中文.txt", size: 10, hash: "", sessionID: "batch-a"},
		{name: "session", fileName: "report 中文.txt", size: 10, hash: hash, sessionID: "batch-b"},
	} {
		t.Run(test.name, func(t *testing.T) {
			upload, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, test.fileName, test.size, test.hash, "metadata-key", test.sessionID, true, now)
			if err == nil || err.Error() != "idempotency key conflicts with an existing upload" || created || upload.ID != "" {
				t.Fatalf("conflicting %s metadata was not rejected generically: upload=%#v created=%v err=%v", test.name, upload, created, err)
			}
		})
	}

	legacy, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "legacy.txt", 3, "", "legacy-key", "", true, now)
	if err != nil || !created || !strings.HasPrefix(legacy.SessionID, "legacy-") {
		t.Fatalf("create legacy upload: upload=%#v created=%v err=%v", legacy, created, err)
	}
	legacyRetry, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "legacy.txt", 3, "", "legacy-key", "", true, now)
	if err != nil || created || legacyRetry.ID != legacy.ID {
		t.Fatalf("legacy retry conflicted with its server fallback session: upload=%#v created=%v err=%v", legacyRetry, created, err)
	}
	explicitAgainstLegacy, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "legacy.txt", 3, "", "legacy-key", "batch-explicit", true, now)
	if err == nil || err.Error() != "idempotency key conflicts with an existing upload" || created || explicitAgainstLegacy.ID != "" {
		t.Fatalf("explicit session unexpectedly reused a legacy upload: upload=%#v created=%v err=%v", explicitAgainstLegacy, created, err)
	}
	exactLegacySession, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "legacy.txt", 3, "", "legacy-key", legacy.SessionID, true, now)
	if err != nil || created || exactLegacySession.ID != legacy.ID {
		t.Fatalf("exact explicit legacy session did not reuse its upload: upload=%#v created=%v err=%v", exactLegacySession, created, err)
	}
}

func TestFailedAndRejectedUploadsReleaseIdempotencyKeys(t *testing.T) {
	store, err := NewStore(testConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	rejected, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "rejected.txt", 4, "", "released-rejected", "batch-old", false, now)
	if err != nil || !created {
		t.Fatalf("create rejected candidate: upload=%#v created=%v err=%v", rejected, created, err)
	}
	if _, err := store.RejectUpload(rejected.ID, now); err != nil {
		t.Fatal(err)
	}
	rejectedRetry, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "replacement.txt", 2, "", "released-rejected", "batch-new", true, now)
	if err != nil || !created || rejectedRetry.ID == rejected.ID {
		t.Fatalf("rejected upload did not release its key: upload=%#v created=%v err=%v", rejectedRetry, created, err)
	}

	failed, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "failed.txt", 4, strings.Repeat("0", 64), "released-failed", "batch-old", true, now)
	if err != nil || !created {
		t.Fatalf("create failed candidate: upload=%#v created=%v err=%v", failed, created, err)
	}
	if _, err := store.Upload(failed.ID, receiver.Token, 0, 4, []byte("data"), now); err == nil {
		t.Fatal("expected hash mismatch to fail the upload")
	}
	failedRetry, created, err := store.CreateUploadWithApprovalAndSession(receiver.Token, "replacement.bin", 2, "", "released-failed", "batch-new", true, now)
	if err != nil || !created || failedRetry.ID == failed.ID {
		t.Fatalf("failed upload did not release its key: upload=%#v created=%v err=%v", failedRetry, created, err)
	}
}

func TestLegacyReceiveRecordPathMigrationAndSafeDelete(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	upload, err := store.CreateUpload(receiver.Token, "legacy.txt", 4, "", "legacy-path", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Upload(upload.ID, receiver.Token, 0, 4, []byte("data"), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	records := store.ListReceives()
	if len(records) != 1 || records[0].Path == "" {
		t.Fatalf("completed receive was not created: %#v", records)
	}
	recordID := records[0].ID
	expectedPath := store.finalPath(upload.ID, upload.Name)
	if records[0].Path != expectedPath {
		t.Fatalf("unexpected final path: got=%q want=%q", records[0].Path, expectedPath)
	}

	data, err := os.ReadFile(cfg.StorePath)
	if err != nil {
		t.Fatal(err)
	}
	var state fileState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	for i := range state.Receives {
		if state.Receives[i].UploadID == upload.ID {
			state.Receives[i].Path = ""
		}
	}
	legacyData, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StorePath, legacyData, 0600); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	recovered, ok := reloaded.GetUpload(upload.ID)
	if !ok || recovered.Status != uploadStatusDone {
		t.Fatalf("legacy upload was not retained: %#v ok=%v", recovered, ok)
	}
	recoveredRecords := reloaded.ListReceives()
	if len(recoveredRecords) != 1 || recoveredRecords[0].Path != expectedPath {
		t.Fatalf("legacy receive path was not reconstructed: %#v want=%q", recoveredRecords, expectedPath)
	}
	persistedData, err := os.ReadFile(cfg.StorePath)
	if err != nil {
		t.Fatal(err)
	}
	var persistedState fileState
	if err := json.Unmarshal(persistedData, &persistedState); err != nil {
		t.Fatal(err)
	}
	if len(persistedState.Receives) != 1 || persistedState.Receives[0].Path != expectedPath {
		t.Fatalf("reconstructed receive path was not persisted: %#v", persistedState.Receives)
	}
	if err := reloaded.DeleteReceive(recordID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(expectedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DeleteReceive did not remove reconstructed file: err=%v", err)
	}

	missing, err := reloaded.CreateUpload(receiver.Token, "missing.txt", 4, "", "missing-path", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reloaded.Upload(missing.ID, receiver.Token, 0, 4, []byte("data"), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	missingPath := reloaded.finalPath(missing.ID, missing.Name)
	if err := os.WriteFile(missingPath, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(cfg.StorePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	for i := range state.Receives {
		if state.Receives[i].UploadID == missing.ID {
			state.Receives[i].Path = ""
		}
	}
	legacyData, err = json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StorePath, legacyData, 0600); err != nil {
		t.Fatal(err)
	}
	safeFailure, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var missingRecord ReceiveRecord
	for _, record := range safeFailure.ListReceives() {
		if record.UploadID == missing.ID {
			missingRecord = record
		}
	}
	if missingRecord.ID == "" || missingRecord.Path != "" {
		t.Fatalf("mismatched historical file became operable: %#v", missingRecord)
	}
	if _, err := os.Stat(missingPath); err != nil {
		t.Fatalf("mismatched candidate file unexpectedly disappeared: %v", err)
	}
}

func TestPendingUploadSurvivesRestart(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	upload, created, err := store.CreateUploadWithApproval(receiver.Token, "pending.txt", 4, "", "pending-restart", false, time.Now().UTC())
	if err != nil || !created || upload.Status != uploadStatusPending {
		t.Fatalf("create pending upload: upload=%#v created=%v err=%v", upload, created, err)
	}
	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	persisted, ok := reloaded.GetUpload(upload.ID)
	if !ok || persisted.Status != uploadStatusPending {
		t.Fatalf("pending upload did not survive restart: upload=%#v ok=%v", persisted, ok)
	}
	approved, err := reloaded.ApproveUpload(upload.ID, time.Now().UTC())
	if err != nil || approved.Status != uploadStatusActive {
		t.Fatalf("approve reloaded upload: upload=%#v err=%v", approved, err)
	}
}

func TestShareCreationDoesNotPublishSentEvent(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sentEvents := bus.Subscribe(ctx, eventbus.FileSent, 4)
	module := NewWithStoreAndBus(store, bus, nil)

	source := filepath.Join(t.TempDir(), "event.txt")
	if err := os.WriteFile(source, []byte("event"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := module.CreateShare([]string{source}, "event-share"); err != nil {
		t.Fatal(err)
	}
	assertNoSentEvent(t, sentEvents, "ordinary share creation")
	if _, err := module.CreateShare([]string{source}, "event-share"); err != nil {
		t.Fatal(err)
	}
	assertNoSentEvent(t, sentEvents, "idempotent share retry")
}

func TestBrowserShareCreationDoesNotPublishSentEvent(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sentEvents := bus.Subscribe(ctx, eventbus.FileSent, 4)
	module := NewWithStoreAndBus(store, bus, nil)
	mux := http.NewServeMux()
	module.Routes(mux)

	request := browserShareRequest(t, "browser-event.txt", []byte("browser event"), "browser-event")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("browser share status=%d body=%s", response.Code, response.Body.String())
	}
	assertNoSentEvent(t, sentEvents, "browser share creation")

	request = browserShareRequest(t, "browser-event.txt", []byte("browser event"), "browser-event")
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("browser share retry status=%d body=%s", response.Code, response.Body.String())
	}
	assertNoSentEvent(t, sentEvents, "idempotent browser share retry")
}

func TestCompletedDownloadPublishesSafeEventAndOnlyOncePerRequest(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sentEvents := bus.Subscribe(ctx, eventbus.FileSent, 8)
	module := NewWithStoreAndBus(store, bus, nil)
	source := filepath.Join(t.TempDir(), "event.txt")
	if err := os.WriteFile(source, []byte("event"), 0600); err != nil {
		t.Fatal(err)
	}
	share, err := store.CreateShare([]string{source}, "completed-download", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	fileURL := server.URL + "/share/" + share.Token + "/files/" + share.Files[0].ID

	response, err := http.Get(fileURL)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(readBytes(response)) != "event" {
		t.Fatalf("complete download status=%d", response.StatusCode)
	}
	assertSentFileEvent(t, sentEvents, share.ID, share.Files[0], source)

	response, err = http.Get(fileURL)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(readBytes(response)) != "event" {
		t.Fatalf("repeat complete download status=%d", response.StatusCode)
	}
	assertSentFileEvent(t, sentEvents, share.ID, share.Files[0], source)

	headRequest, _ := http.NewRequest(http.MethodHead, fileURL, nil)
	response, err = http.DefaultClient.Do(headRequest)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("HEAD status=%d", response.StatusCode)
	}
	_ = response.Body.Close()
	assertNoSentEvent(t, sentEvents, "HEAD download")

	rangeRequest, _ := http.NewRequest(http.MethodGet, fileURL, nil)
	rangeRequest.Header.Set("Range", "bytes=0-4")
	response, err = http.DefaultClient.Do(rangeRequest)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusPartialContent || string(readBytes(response)) != "event" {
		t.Fatalf("full-range download status=%d", response.StatusCode)
	}
	assertNoSentEvent(t, sentEvents, "full-range download")

	invalidRange, _ := http.NewRequest(http.MethodGet, fileURL, nil)
	invalidRange.Header.Set("Range", "bytes=99-100")
	response, err = http.DefaultClient.Do(invalidRange)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("invalid range status=%d", response.StatusCode)
	}
	_ = response.Body.Close()
	assertNoSentEvent(t, sentEvents, "invalid range download")

	conditional, _ := http.NewRequest(http.MethodGet, fileURL, nil)
	conditional.Header.Set("If-Modified-Since", time.Now().UTC().Format(http.TimeFormat))
	response, err = http.DefaultClient.Do(conditional)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	assertNoSentEvent(t, sentEvents, "conditional download")

	canceledContext, cancelRequest := context.WithCancel(context.Background())
	canceledRequest := httptest.NewRequest(http.MethodGet, fileURL, nil).WithContext(canceledContext)
	cancelRequest()
	canceledRecorder := httptest.NewRecorder()
	mux.ServeHTTP(canceledRecorder, canceledRequest)
	assertNoSentEvent(t, sentEvents, "canceled download")

	failingRecorder := &downloadTestResponseWriter{mode: "error"}
	failingRequest := httptest.NewRequest(http.MethodGet, fileURL, nil)
	mux.ServeHTTP(failingRecorder, failingRequest)
	assertNoSentEvent(t, sentEvents, "write-failed download")

	shortRecorder := &downloadTestResponseWriter{mode: "short"}
	shortRequest := httptest.NewRequest(http.MethodGet, fileURL, nil)
	mux.ServeHTTP(shortRecorder, shortRequest)
	assertNoSentEvent(t, sentEvents, "short-write download")

	if err := os.WriteFile(source, []byte("CHANGED"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := http.Get(fileURL)
	if err != nil {
		t.Fatal(err)
	}
	if changed.StatusCode != http.StatusGone {
		t.Fatalf("changed source status=%d", changed.StatusCode)
	}
	_ = changed.Body.Close()
	assertNoSentEvent(t, sentEvents, "changed source download")
}

func TestReceiveCompletionStillPublishesReceivedEvent(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	receivedEvents := bus.Subscribe(ctx, eventbus.FileReceived, 1)
	module := NewWithStoreAndBus(store, bus, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	metadata, _ := json.Marshal(map[string]any{"name": "received.txt", "size": 4})
	response, err := http.Post(server.URL+"/receive/"+receiver.Token+"/uploads", "application/json", bytes.NewReader(metadata))
	if err != nil {
		t.Fatal(err)
	}
	var upload Upload
	if err := json.NewDecoder(response.Body).Decode(&upload); err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	request, _ := http.NewRequest(http.MethodPut, server.URL+"/receive/"+receiver.Token+"/uploads/"+upload.ID, strings.NewReader("data"))
	request.Header.Set("Content-Range", "bytes 0-3/4")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("complete upload status=%d body=%s", response.StatusCode, readBody(response))
	}
	_ = response.Body.Close()
	select {
	case event := <-receivedEvents:
		if event.Type != eventbus.FileReceived {
			t.Fatalf("unexpected receive event: %#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("file.received event was not published")
	}
}

func TestDownloadCompletionRejectsNonFinalResponsesAndConditions(t *testing.T) {
	digest := sha256.Sum256([]byte("event"))
	file := File{ID: "file", Size: 5, SHA256: hex.EncodeToString(digest[:])}
	for _, status := range []int{http.StatusPartialContent, http.StatusNotModified, http.StatusRequestedRangeNotSatisfiable} {
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/share/token/files/file", nil)
		writer := newDownloadResponseWriter(httptest.NewRecorder())
		writer.status = status
		writer.bytes = file.Size
		_, _ = writer.digest.Write([]byte("event"))
		if downloadCompleted(request, writer, file) {
			t.Fatalf("status %d was treated as a completed download", status)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/share/token/files/file", nil)
	request.Header.Set("If-None-Match", "etag")
	writer := newDownloadResponseWriter(httptest.NewRecorder())
	writer.status = http.StatusOK
	writer.bytes = file.Size
	_, _ = writer.digest.Write([]byte("event"))
	if downloadCompleted(request, writer, file) {
		t.Fatal("conditional request was treated as a completed download")
	}
}

func assertSentFileEvent(t *testing.T, events <-chan eventbus.Event, shareID string, file File, forbidden string) {
	t.Helper()
	select {
	case event := <-events:
		if event.Type != eventbus.FileSent {
			t.Fatalf("unexpected sent event: %#v", event)
		}
		payload, ok := event.Data.(map[string]any)
		if !ok || payload["share_id"] != shareID || payload["file_id"] != file.ID || payload["size"] != file.Size || len(payload) != 3 {
			t.Fatalf("unsafe or incomplete sent event: %#v", event.Data)
		}
		encoded, _ := json.Marshal(event.Data)
		if strings.Contains(string(encoded), forbidden) || strings.Contains(string(encoded), file.Name) {
			t.Fatalf("sent event contains forbidden data: %s", encoded)
		}
	case <-time.After(time.Second):
		t.Fatal("completed download did not publish file.sent event")
	}
}

func assertNoSentEvent(t *testing.T, events <-chan eventbus.Event, operation string) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("%s published an unexpected file.sent event: %#v", operation, event)
	case <-time.After(100 * time.Millisecond):
	}
}

func browserShareRequest(t *testing.T, name string, content []byte, idempotencyKey string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("files", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/files/browser-shares", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Idempotency-Key", idempotencyKey)
	request.RemoteAddr = "127.0.0.1:1234"
	return request
}

type downloadTestResponseWriter struct {
	header http.Header
	status int
	mode   string
}

func (w *downloadTestResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *downloadTestResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *downloadTestResponseWriter) Write(p []byte) (int, error) {
	if w.mode == "error" {
		return 0, errors.New("injected response write failure")
	}
	if w.mode == "short" && len(p) > 0 {
		return len(p) - 1, nil
	}
	return len(p), nil
}

func readBytes(response *http.Response) []byte {
	data, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	return data
}

func assertDynamicPageCSP(t *testing.T, response *http.Response, html string) {
	t.Helper()
	csp := response.Header.Get("Content-Security-Policy")
	if csp == "" || strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") || !strings.Contains(csp, "connect-src 'self'") {
		t.Fatalf("dynamic page CSP is not strict: %q", csp)
	}
	stylePrefix := `<style nonce="`
	styleStart := strings.Index(html, stylePrefix)
	if styleStart < 0 {
		t.Fatal("dynamic page style nonce is missing")
	}
	styleStart += len(stylePrefix)
	styleEnd := strings.Index(html[styleStart:], `"`)
	if styleEnd <= 0 {
		t.Fatal("dynamic page style nonce is malformed")
	}
	styleNonce := html[styleStart : styleStart+styleEnd]
	scriptPrefix := `<script nonce="`
	scriptStart := strings.Index(html, scriptPrefix)
	if scriptStart < 0 {
		t.Fatal("dynamic page script nonce is missing")
	}
	scriptStart += len(scriptPrefix)
	scriptEnd := strings.Index(html[scriptStart:], `"`)
	if scriptEnd <= 0 {
		t.Fatal("dynamic page script nonce is malformed")
	}
	scriptNonce := html[scriptStart : scriptStart+scriptEnd]
	if len(styleNonce) != 64 || len(scriptNonce) != 64 || styleNonce != scriptNonce || !strings.Contains(csp, "style-src 'nonce-"+styleNonce+"'") || !strings.Contains(csp, "script-src 'nonce-"+scriptNonce+"'") {
		t.Fatalf("CSP and HTML nonces do not match: style=%q script=%q csp=%q", styleNonce, scriptNonce, csp)
	}
}

func readBody(response *http.Response) string { return string(readBytes(response)) }
