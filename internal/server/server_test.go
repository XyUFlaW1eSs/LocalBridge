package server

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthEndpoint(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	recorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/system/health", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"status":"ok"`) {
		t.Fatalf("unexpected response: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestCapabilitiesEndpoint(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	s.SetRuntimeInfo(RuntimeInfo{Version: "test", DeviceID: "test-pc", DeviceName: "Test PC", Capabilities: []string{"clipboard.text.push"}})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	s.http.Handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || recorder.Header().Get("X-Request-ID") == "" {
		t.Fatalf("unexpected capabilities response: %d headers=%v", recorder.Code, recorder.Header())
	}
	var body struct {
		Version string `json:"version"`
		Device  struct {
			ID string `json:"id"`
		} `json:"device"`
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Version != "test" || body.Device.ID != "test-pc" || len(body.Capabilities) != 1 {
		t.Fatalf("unexpected capabilities body: %s", recorder.Body.String())
	}
}

func TestHTTPSCapabilitiesAdvertisePinnedLeaf(t *testing.T) {
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer tlsServer.Close()
	digest := sha256.Sum256(tlsServer.TLS.Certificates[0].Certificate[0])
	s := NewWithTLS("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, TLSConfig{Enabled: true, Certificate: tlsServer.TLS.Certificates[0], Fingerprint: fmt.Sprintf("%x", digest)})
	recorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil))
	var body struct {
		Scheme            string `json:"scheme"`
		CertificateSHA256 string `json:"certificate_sha256"`
		Transport         struct {
			Scheme string `json:"scheme"`
		} `json:"transport"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Scheme != "https" || body.Transport.Scheme != "https" || body.CertificateSHA256 != fmt.Sprintf("%x", digest) || s.http.TLSConfig.MinVersion != tls.VersionTLS12 || s.http.TLSConfig.MaxVersion != tls.VersionTLS13 {
		t.Fatalf("HTTPS capability or TLS policy is incorrect: %s", recorder.Body.String())
	}
}

func TestAuthentication(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	s.SetAuthToken("0123456789abcdef")
	s.SetPeerTokenValidator(func(token string) bool { return token == "peer-token" })

	unauthorized := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", unauthorized.Code, unauthorized.Body.String())
	}

	health := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/api/v1/system/health", nil))
	if health.Code != http.StatusOK {
		t.Fatalf("health should remain available for diagnostics, got %d", health.Code)
	}

	authorized := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	request.Header.Set("Authorization", "Bearer 0123456789abcdef")
	s.http.Handler.ServeHTTP(authorized, request)
	if authorized.Code != http.StatusOK {
		t.Fatalf("expected authenticated request to pass, got %d: %s", authorized.Code, authorized.Body.String())
	}

	peerAuthorized := httptest.NewRecorder()
	peerRequest := httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	peerRequest.Header.Set("Authorization", "Bearer peer-token")
	s.http.Handler.ServeHTTP(peerAuthorized, peerRequest)
	if peerAuthorized.Code != http.StatusOK {
		t.Fatalf("expected peer token request to pass, got %d: %s", peerAuthorized.Code, peerAuthorized.Body.String())
	}
}

func TestAuthenticatedServerAllowsLoopbackGUI(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("GET /app/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	})
	s.SetAuthToken("0123456789abcdef")
	for _, target := range []string{"/app/", "/favicon.ico"} {
		local := httptest.NewRequest(http.MethodGet, target, nil)
		local.RemoteAddr = "127.0.0.1:1234"
		localRecorder := httptest.NewRecorder()
		s.http.Handler.ServeHTTP(localRecorder, local)
		if localRecorder.Code != http.StatusOK {
			t.Fatalf("loopback %s should bypass management auth, got %d: %s", target, localRecorder.Code, localRecorder.Body.String())
		}
		remote := httptest.NewRequest(http.MethodGet, target, nil)
		remote.RemoteAddr = "192.168.1.9:1234"
		remoteRecorder := httptest.NewRecorder()
		s.http.Handler.ServeHTTP(remoteRecorder, remote)
		if remoteRecorder.Code != http.StatusUnauthorized {
			t.Fatalf("remote %s should remain protected, got %d: %s", target, remoteRecorder.Code, remoteRecorder.Body.String())
		}
	}
}

func TestAuthenticatedServerAllowsLoopbackClipboardStatusOnly(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("GET /api/v1/clipboard/status", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"module": "clipboard", "enabled": true, "has_latest": false})
		})
		mux.HandleFunc("GET /api/v1/clipboard/latest", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"content": "secret"})
		})
		mux.HandleFunc("POST /api/v1/clipboard", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"accepted": true})
		})
	})
	s.SetAuthToken("0123456789abcdef")

	for _, addr := range []string{"127.0.0.1:1234", "[::1]:1234"} {
		localStatus := httptest.NewRequest(http.MethodGet, "/api/v1/clipboard/status", nil)
		localStatus.RemoteAddr = addr
		recorder := httptest.NewRecorder()
		s.http.Handler.ServeHTTP(recorder, localStatus)
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"module":"clipboard"`) {
			t.Fatalf("loopback clipboard status (%s) should succeed without bearer token, got %d: %s", addr, recorder.Code, recorder.Body.String())
		}
	}

	remoteStatus := httptest.NewRequest(http.MethodGet, "/api/v1/clipboard/status", nil)
	remoteStatus.RemoteAddr = "192.168.1.9:1234"
	remoteStatusRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(remoteStatusRecorder, remoteStatus)
	if remoteStatusRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("non-loopback clipboard status without bearer token should return 401, got %d: %s", remoteStatusRecorder.Code, remoteStatusRecorder.Body.String())
	}

	remoteAuthedStatus := httptest.NewRequest(http.MethodGet, "/api/v1/clipboard/status", nil)
	remoteAuthedStatus.RemoteAddr = "192.168.1.9:1234"
	remoteAuthedStatus.Header.Set("Authorization", "Bearer 0123456789abcdef")
	remoteAuthedRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(remoteAuthedRecorder, remoteAuthedStatus)
	if remoteAuthedRecorder.Code != http.StatusOK {
		t.Fatalf("authenticated non-loopback clipboard status should return 200, got %d: %s", remoteAuthedRecorder.Code, remoteAuthedRecorder.Body.String())
	}

	localLatest := httptest.NewRequest(http.MethodGet, "/api/v1/clipboard/latest", nil)
	localLatest.RemoteAddr = "127.0.0.1:1234"
	localLatestRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(localLatestRecorder, localLatest)
	if localLatestRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("loopback clipboard latest without bearer token must return 401, got %d: %s", localLatestRecorder.Code, localLatestRecorder.Body.String())
	}

	localPush := httptest.NewRequest(http.MethodPost, "/api/v1/clipboard", strings.NewReader(`{"content":"hello"}`))
	localPush.RemoteAddr = "127.0.0.1:1234"
	localPush.Header.Set("Content-Type", "application/json")
	localPushRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(localPushRecorder, localPush)
	if localPushRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("loopback clipboard push without bearer token must return 401, got %d: %s", localPushRecorder.Code, localPushRecorder.Body.String())
	}
}

func TestRequestIDValidation(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/health", nil)
	request.Header.Set("X-Request-ID", "bad value\r\n")
	s.http.Handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !validRequestID(recorder.Header().Get("X-Request-ID")) || recorder.Header().Get("X-Request-ID") == "bad value\r\n" {
		t.Fatalf("request ID was not sanitized: %q", recorder.Header().Get("X-Request-ID"))
	}
}

func TestPublicPathPrefixStillRequiresCapabilityHandler(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	s.SetAuthToken("0123456789abcdef")
	s.SetPublicPathPrefixes("/share/", "/receive/")
	public := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/share/random-capability", nil)
	s.http.Handler.ServeHTTP(public, request)
	if public.Code != http.StatusNotFound {
		t.Fatalf("public capability path should reach route handler, got auth status %d", public.Code)
	}
	protected := httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	s.http.Handler.ServeHTTP(protected, request)
	if protected.Code != http.StatusUnauthorized {
		t.Fatalf("management path should remain protected, got %d", protected.Code)
	}
}

func TestAuthenticatedContextMarker(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("GET /api/v1/test-auth-context", func(w http.ResponseWriter, r *http.Request) {
			if !Authenticated(r) {
				writeError(w, http.StatusForbidden, "missing auth marker", requestIDFrom(r))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	})
	s.SetAuthToken("0123456789abcdef")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/test-auth-context", nil)
	request.Header.Set("Authorization", "Bearer 0123456789abcdef")
	recorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("authenticated context marker missing, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestEffectiveConfigDiagnosticsAccess(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	s.SetRuntimeConfig(map[string]any{"schema_version": 1, "effective": map[string]any{"security": map[string]any{"bearer_token_configured": false}}})

	remote := httptest.NewRequest(http.MethodGet, "/api/v1/system/config", nil)
	remote.RemoteAddr = "192.168.1.20:1234"
	remoteRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(remoteRecorder, remote)
	if remoteRecorder.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated remote diagnostics should be forbidden, got %d: %s", remoteRecorder.Code, remoteRecorder.Body.String())
	}

	local := httptest.NewRequest(http.MethodGet, "/api/v1/system/config", nil)
	local.RemoteAddr = "127.0.0.1:1234"
	localRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(localRecorder, local)
	if localRecorder.Code != http.StatusOK || !strings.Contains(localRecorder.Body.String(), `"schema_version":1`) {
		t.Fatalf("loopback diagnostics failed: %d %s", localRecorder.Code, localRecorder.Body.String())
	}
}

func TestEffectiveConfigDiagnosticsRequireManagementToken(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	s.SetAuthToken("0123456789abcdef")
	s.SetPeerTokenValidator(func(token string) bool { return token == "peer-token" })
	s.SetRuntimeConfig(map[string]any{"schema_version": 1})

	localWithoutToken := httptest.NewRequest(http.MethodGet, "/api/v1/system/config", nil)
	localWithoutToken.RemoteAddr = "127.0.0.1:1234"
	localWithoutTokenRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(localWithoutTokenRecorder, localWithoutToken)
	if localWithoutTokenRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("authenticated deployment allowed tokenless loopback diagnostics: %d %s", localWithoutTokenRecorder.Code, localWithoutTokenRecorder.Body.String())
	}

	peer := httptest.NewRequest(http.MethodGet, "/api/v1/system/config", nil)
	peer.RemoteAddr = "192.168.1.20:1234"
	peer.Header.Set("Authorization", "Bearer peer-token")
	peerRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(peerRecorder, peer)
	if peerRecorder.Code != http.StatusForbidden {
		t.Fatalf("peer token read management diagnostics: %d %s", peerRecorder.Code, peerRecorder.Body.String())
	}

	management := httptest.NewRequest(http.MethodGet, "/api/v1/system/config", nil)
	management.RemoteAddr = "192.168.1.20:1234"
	management.Header.Set("Authorization", "Bearer 0123456789abcdef")
	managementRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(managementRecorder, management)
	if managementRecorder.Code != http.StatusOK {
		t.Fatalf("management token could not read diagnostics: %d %s", managementRecorder.Code, managementRecorder.Body.String())
	}
}

func TestRequestLoggingLevelsAndRedaction(t *testing.T) {
	newTestServer := func(level slog.Level, buf *bytes.Buffer) *Server {
		return New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: level})), func(mux *http.ServeMux) {
			mux.HandleFunc("GET /app/assets/index.js", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
			mux.HandleFunc("GET /api/v1/files/shares", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
			mux.HandleFunc("GET /api/v1/clipboard/status", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
			mux.HandleFunc("POST /api/v1/clipboard", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
			mux.HandleFunc("GET /api/v1/boom", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
		})
	}

	var infoBuf bytes.Buffer
	infoServer := newTestServer(slog.LevelInfo, &infoBuf)
	for _, target := range []string{
		"/api/v1/system/health",
		"/app/assets/index.js",
		"/api/v1/files/shares",
		"/api/v1/clipboard/status",
	} {
		rec := httptest.NewRecorder()
		infoServer.http.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", target, rec.Code)
		}
	}
	if infoBuf.Len() != 0 {
		t.Fatalf("quiet 200 requests must not log at INFO level:\n%s", infoBuf.String())
	}

	infoServer.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/v1/clipboard", nil))
	if !strings.Contains(infoBuf.String(), "level=INFO") || !strings.Contains(infoBuf.String(), "POST /api/v1/clipboard") {
		t.Fatalf("business request missing INFO log: %s", infoBuf.String())
	}

	infoBuf.Reset()
	infoServer.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/missing", nil))
	if !strings.Contains(infoBuf.String(), "level=WARN") || !strings.Contains(infoBuf.String(), "request_id=") {
		t.Fatalf("404 must log at WARN with request_id: %s", infoBuf.String())
	}

	infoBuf.Reset()
	infoServer.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/boom", nil))
	if !strings.Contains(infoBuf.String(), "level=ERROR") || !strings.Contains(infoBuf.String(), "request_id=") {
		t.Fatalf("500 must log at ERROR with request_id: %s", infoBuf.String())
	}

	var debugBuf bytes.Buffer
	debugServer := newTestServer(slog.LevelDebug, &debugBuf)
	debugServer.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/system/health", nil))
	if !strings.Contains(debugBuf.String(), "level=DEBUG") || !strings.Contains(debugBuf.String(), "GET /api/v1/system/health") {
		t.Fatalf("quiet request missing at DEBUG level: %s", debugBuf.String())
	}
}

func TestCustomLocalManagementRulesOverrideDefaultsAndPreserveBaseAndClipboardBoundaries(t *testing.T) {
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /app/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /api/v1/custom/status", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /api/v1/customprefix/items", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /api/v1/files/shares", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /api/v1/clipboard/status", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /api/v1/clipboard/latest", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("POST /api/v1/clipboard", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	})
	s.SetAuthToken("0123456789abcdef")
	s.SetLocalManagementRules([]string{"/api/v1/custom/status", ""}, []string{"/api/v1/customprefix/"})

	for _, path := range []string{"/", "/app/", "/favicon.ico", "/api/v1/system/health", "/api/v1/custom/status", "/api/v1/customprefix/items"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		s.http.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected loopback GET %s to succeed with 200, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// Default module rules not included in SetLocalManagementRules should now require auth,
	// and base system capabilities + clipboard content routes must remain protected.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/files/shares"},
		{http.MethodGet, "/api/v1/clipboard/status"},
		{http.MethodGet, "/api/v1/clipboard/latest"},
		{http.MethodPost, "/api/v1/clipboard"},
		{http.MethodGet, "/api/v1/system/capabilities"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		s.http.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected %s %s to require auth (401), got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Remote requests to custom local management paths must still require auth.
	remoteReq := httptest.NewRequest(http.MethodGet, "/api/v1/custom/status", nil)
	remoteReq.RemoteAddr = "192.168.1.50:1234"
	remoteRec := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(remoteRec, remoteReq)
	if remoteRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected remote custom local management path to return 401, got %d", remoteRec.Code)
	}
}

func TestCustomQuietGetRulesOverrideDefaultsAndPreserveBasePaths(t *testing.T) {
	var infoBuf bytes.Buffer
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(&infoBuf, &slog.HandlerOptions{Level: slog.LevelInfo})), func(mux *http.ServeMux) {
		mux.HandleFunc("GET /app/assets/main.js", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /api/v1/custom/poll", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("POST /api/v1/custom/poll", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /api/v1/quietprefix/item", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("GET /api/v1/files/shares", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	})
	s.SetQuietGetRules([]string{"/api/v1/custom/poll"}, []string{"/api/v1/quietprefix/"})

	for _, target := range []string{
		"/api/v1/system/health",
		"/api/v1/system/capabilities",
		"/app/assets/main.js",
		"/api/v1/custom/poll",
		"/api/v1/quietprefix/item",
	} {
		rec := httptest.NewRecorder()
		s.http.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", target, rec.Code)
		}
	}
	if infoBuf.Len() != 0 {
		t.Fatalf("expected base and custom quiet GET routes to skip INFO logging, got:\n%s", infoBuf.String())
	}

	// Non-GET on quiet path must still log at INFO.
	s.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/v1/custom/poll", nil))
	if !strings.Contains(infoBuf.String(), "POST /api/v1/custom/poll") {
		t.Fatalf("expected POST on quiet path to log at INFO, got: %s", infoBuf.String())
	}

	// Default quiet path omitted from custom rules should now log at INFO.
	infoBuf.Reset()
	s.http.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/files/shares", nil))
	if !strings.Contains(infoBuf.String(), "GET /api/v1/files/shares") {
		t.Fatalf("expected overridden default quiet path to log at INFO, got: %s", infoBuf.String())
	}
}
