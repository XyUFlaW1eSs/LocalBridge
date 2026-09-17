package server

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserSecurityUnsafeMethodsAndCompatibility(t *testing.T) {
	var calls int
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v1/test-state", func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusNoContent)
		})
	})

	request := httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/test-state", nil)
	request.Header.Set("Origin", "http://example.test")
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	recorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent || calls != 1 {
		t.Fatalf("same-origin POST was rejected or handler count is wrong: status=%d calls=%d body=%s", recorder.Code, calls, recorder.Body.String())
	}

	request = httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/test-state", nil)
	recorder = httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent || calls != 2 {
		t.Fatalf("headerless non-browser POST was not kept compatible: status=%d calls=%d", recorder.Code, calls)
	}

	for _, test := range []struct {
		name   string
		origin string
		fetch  string
	}{
		{name: "cross host", origin: "http://other.test", fetch: "same-origin"},
		{name: "cross port", origin: "http://example.test:8080", fetch: "same-origin"},
		{name: "cross scheme", origin: "https://example.test", fetch: "same-origin"},
		{name: "null", origin: "null", fetch: "none"},
		{name: "userinfo", origin: "http://user@example.test", fetch: "same-origin"},
		{name: "path", origin: "http://example.test/path", fetch: "same-origin"},
		{name: "query", origin: "http://example.test/?secret=token", fetch: "same-origin"},
		{name: "fragment", origin: "http://example.test/#secret", fetch: "same-origin"},
		{name: "empty query", origin: "http://example.test?", fetch: "same-origin"},
		{name: "empty fragment", origin: "http://example.test#", fetch: "same-origin"},
		{name: "bad port", origin: "http://example.test:bad", fetch: "same-origin"},
		{name: "cross-site fetch", origin: "http://example.test", fetch: "cross-site"},
		{name: "same-site fetch", origin: "http://example.test", fetch: "same-site"},
		{name: "unknown fetch", origin: "http://example.test", fetch: "future-value"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/test-state", nil)
			request.Header.Set("Origin", test.origin)
			request.Header.Set("Sec-Fetch-Site", test.fetch)
			recorder := httptest.NewRecorder()
			s.http.Handler.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusForbidden || calls != 2 {
				t.Fatalf("unsafe cross-site request reached handler: status=%d calls=%d body=%s", recorder.Code, calls, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), `"request_id"`) || strings.Contains(recorder.Body.String(), test.origin) {
				t.Fatalf("rejection is not a stable non-echoing JSON envelope: %s", recorder.Body.String())
			}
		})
	}

	request = httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/test-state", nil)
	request.Header.Add("Origin", "http://example.test")
	request.Header.Add("Origin", "http://other.test")
	recorder = httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden || calls != 2 {
		t.Fatalf("multiple Origin values should be rejected: status=%d calls=%d", recorder.Code, calls)
	}

	request = httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/test-state", nil)
	request.Header.Add("Sec-Fetch-Site", "same-origin")
	request.Header.Add("Sec-Fetch-Site", "none")
	recorder = httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden || calls != 2 {
		t.Fatalf("multiple Fetch Metadata values should be rejected: status=%d calls=%d", recorder.Code, calls)
	}
}

func TestBrowserSecurityGETBoundaryAndPublicNavigation(t *testing.T) {
	var managementCalls, publicCalls, publicWriteCalls int
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("GET /api/v1/test-read", func(w http.ResponseWriter, r *http.Request) { managementCalls++; w.WriteHeader(http.StatusNoContent) })
		mux.HandleFunc("GET /share/capability", func(w http.ResponseWriter, r *http.Request) { publicCalls++; w.WriteHeader(http.StatusNoContent) })
		mux.HandleFunc("POST /receive/capability/uploads", func(w http.ResponseWriter, r *http.Request) { publicWriteCalls++; w.WriteHeader(http.StatusNoContent) })
	})
	s.SetPublicPathPrefixes("/share/", "/receive/")

	crossSite := httptest.NewRequest(http.MethodGet, "http://example.test/api/v1/test-read", nil)
	crossSite.Header.Set("Origin", "http://other.test")
	crossSiteRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(crossSiteRecorder, crossSite)
	if crossSiteRecorder.Code != http.StatusForbidden || managementCalls != 0 {
		t.Fatalf("cross-origin management GET should be rejected: status=%d calls=%d", crossSiteRecorder.Code, managementCalls)
	}

	crossFetch := httptest.NewRequest(http.MethodGet, "http://example.test/api/v1/test-read", nil)
	crossFetch.Header.Set("Sec-Fetch-Site", "cross-site")
	crossFetchRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(crossFetchRecorder, crossFetch)
	if crossFetchRecorder.Code != http.StatusForbidden || managementCalls != 0 {
		t.Fatalf("cross-site management GET should be rejected: status=%d calls=%d", crossFetchRecorder.Code, managementCalls)
	}

	public := httptest.NewRequest(http.MethodGet, "http://example.test/share/capability", nil)
	public.Header.Set("Origin", "http://other.test")
	public.Header.Set("Sec-Fetch-Site", "cross-site")
	publicRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(publicRecorder, public)
	if publicRecorder.Code != http.StatusNoContent || publicCalls != 1 {
		t.Fatalf("public capability navigation should remain available: status=%d calls=%d", publicRecorder.Code, publicCalls)
	}

	publicWrite := httptest.NewRequest(http.MethodPost, "http://example.test/receive/capability/uploads", nil)
	publicWriteRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(publicWriteRecorder, publicWrite)
	if publicWriteRecorder.Code != http.StatusNoContent || publicWriteCalls != 1 {
		t.Fatalf("headerless capability write should remain compatible: status=%d calls=%d", publicWriteRecorder.Code, publicWriteCalls)
	}

	publicWrite = httptest.NewRequest(http.MethodPost, "http://example.test/receive/capability/uploads", nil)
	publicWrite.Header.Set("Origin", "http://other.test")
	publicWrite.Header.Set("Sec-Fetch-Site", "cross-site")
	publicWriteRecorder = httptest.NewRecorder()
	s.http.Handler.ServeHTTP(publicWriteRecorder, publicWrite)
	if publicWriteRecorder.Code != http.StatusForbidden || publicWriteCalls != 1 {
		t.Fatalf("cross-site capability write should be rejected: status=%d calls=%d", publicWriteRecorder.Code, publicWriteCalls)
	}

	publicWrite = httptest.NewRequest(http.MethodPost, "http://example.test/receive/capability/uploads", nil)
	publicWrite.Header.Set("Origin", "http://example.test")
	publicWrite.Header.Set("Sec-Fetch-Site", "same-origin")
	publicWriteRecorder = httptest.NewRecorder()
	s.http.Handler.ServeHTTP(publicWriteRecorder, publicWrite)
	if publicWriteRecorder.Code != http.StatusNoContent || publicWriteCalls != 2 {
		t.Fatalf("same-origin capability write should remain available: status=%d calls=%d", publicWriteRecorder.Code, publicWriteCalls)
	}
}

func TestBrowserSecurityOriginCanonicalization(t *testing.T) {
	for _, test := range []struct {
		name, scheme, left, right string
		valid                     bool
	}{
		{name: "default http port", scheme: "http", left: "example.test", right: "EXAMPLE.TEST:080", valid: true},
		{name: "default https port", scheme: "https", left: "example.test", right: "example.test:443", valid: true},
		{name: "ipv6 default port", scheme: "https", left: "[::1]", right: "[0:0:0:0:0:0:0:1]:443", valid: true},
		{name: "ipv4", scheme: "http", left: "127.0.0.1", right: "127.0.0.1:80", valid: true},
		{name: "bad port", scheme: "http", left: "example.test:65536", right: "", valid: false},
		{name: "unbracketed ipv6", scheme: "http", left: "::1", right: "", valid: false},
		{name: "bad ipv6", scheme: "http", left: "[::1", right: "", valid: false},
		{name: "bad hostname", scheme: "http", left: "example_test", right: "", valid: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			left, leftErr := canonicalAuthority(test.left, test.scheme)
			if !test.valid {
				if leftErr == nil {
					t.Fatalf("invalid authority was accepted: %q", test.left)
				}
				return
			}
			right, rightErr := canonicalAuthority(test.right, test.scheme)
			if leftErr != nil || rightErr != nil || left != right {
				t.Fatalf("equivalent authorities differ: left=%q err=%v right=%q err=%v", left, leftErr, right, rightErr)
			}
		})
	}

	s := NewWithTLS("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v1/test-tls", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	}, TLSConfig{Enabled: true})
	for _, origin := range []string{"https://EXAMPLE.TEST:443", "http://example.test"} {
		request := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/test-tls", nil)
		request.Header.Set("Origin", origin)
		request.Header.Set("Sec-Fetch-Site", "same-origin")
		recorder := httptest.NewRecorder()
		s.http.Handler.ServeHTTP(recorder, request)
		expected := http.StatusForbidden
		if strings.HasPrefix(origin, "https:") {
			expected = http.StatusNoContent
		}
		if recorder.Code != expected {
			t.Fatalf("TLS origin %q status=%d want=%d", origin, recorder.Code, expected)
		}
	}
	httpServer := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v1/test-http", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	})
	httpRequest := httptest.NewRequest(http.MethodPost, "https://example.test/api/v1/test-http", nil)
	httpRequest.Header.Set("Origin", "https://example.test")
	httpRequest.Header.Set("Sec-Fetch-Site", "same-origin")
	httpRecorder := httptest.NewRecorder()
	httpServer.http.Handler.ServeHTTP(httpRecorder, httpRequest)
	if httpRecorder.Code != http.StatusForbidden {
		t.Fatalf("HTTP server must reject an absolute HTTPS origin: status=%d", httpRecorder.Code)
	}
}

func TestBrowserSecurityHeadersAndRedactedLogs(t *testing.T) {
	var log bytes.Buffer
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(&log, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("GET /api/v1/header-success", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
		mux.HandleFunc("GET /api/v1/method-only", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	})
	s.SetPublicPathPrefixes("/share/", "/receive/")

	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "http://example.test/api/v1/header-success", nil),
		httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/missing", nil),
		httptest.NewRequest(http.MethodGet, "http://example.test/api/v1/missing", nil),
		httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/method-only", nil),
	} {
		recorder := httptest.NewRecorder()
		s.http.Handler.ServeHTTP(recorder, request)
		assertSecurityHeaders(t, recorder, baseContentSecurityPolicy)
	}

	request := httptest.NewRequest(http.MethodGet, "http://example.test/share/super-secret-token?access=secret", nil)
	recorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, request)
	if !strings.Contains(log.String(), "<capability>") || strings.Contains(log.String(), "super-secret-token") || strings.Contains(log.String(), "access=secret") {
		t.Fatalf("capability or query leaked into request log: %s", log.String())
	}
	if recorder.Header().Get("X-Request-ID") == "" {
		t.Fatalf("error response lacks request ID header: status=%d headers=%v", recorder.Code, recorder.Header())
	}

	receiveRequest := httptest.NewRequest(http.MethodGet, "http://example.test/receive/receive-secret-token/uploads?access=secret", nil)
	receiveRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(receiveRecorder, receiveRequest)
	logText := log.String()
	if !strings.Contains(logText, "/receive/<capability>/uploads") || strings.Contains(logText, "receive-secret-token") || strings.Contains(logText, "super-secret-token") || strings.Contains(logText, "access=secret") {
		t.Fatalf("share/receive capability or query leaked into request log: %s", logText)
	}
	if receiveRecorder.Header().Get("X-Request-ID") == "" {
		t.Fatalf("receive error response lacks request ID header: %v", receiveRecorder.Header())
	}

	rejected := httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/missing", nil)
	rejected.Header.Set("Origin", "http://evil.test/secret-management-token")
	rejectedRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(rejectedRecorder, rejected)
	assertSecurityHeaders(t, rejectedRecorder, baseContentSecurityPolicy)
	if rejectedRecorder.Code != http.StatusForbidden || !strings.Contains(rejectedRecorder.Body.String(), `"request_id"`) || strings.Contains(rejectedRecorder.Body.String(), "evil.test") || strings.Contains(log.String(), "secret-management-token") || strings.Contains(log.String(), "evil.test") {
		t.Fatalf("origin metadata leaked into request log: %s", log.String())
	}
}

func assertSecurityHeaders(t *testing.T, recorder *httptest.ResponseRecorder, expectedCSP string) {
	t.Helper()
	if recorder.Header().Get("X-Content-Type-Options") != "nosniff" || recorder.Header().Get("Referrer-Policy") != "no-referrer" || recorder.Header().Get("X-Frame-Options") != "DENY" || recorder.Header().Get("Permissions-Policy") != permissionsPolicy || recorder.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" || recorder.Header().Get("Content-Security-Policy") != expectedCSP || recorder.Header().Get("X-Request-ID") == "" {
		t.Fatalf("security headers missing on status %d: %v", recorder.Code, recorder.Header())
	}
	if recorder.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("security middleware must not add CORS allow headers")
	}
}

func TestBrowserSecurityFetchNoneAndOptions(t *testing.T) {
	var calls, optionsCalls int
	s := New("127.0.0.1:0", 0, 0, 0, slog.New(slog.NewTextHandler(io.Discard, nil)), func(mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v1/test-options", func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(http.StatusNoContent) })
		mux.HandleFunc("OPTIONS /api/v1/test-options", func(w http.ResponseWriter, r *http.Request) { optionsCalls++; w.WriteHeader(http.StatusNoContent) })
	})
	request := httptest.NewRequest(http.MethodPost, "http://example.test/api/v1/test-options", nil)
	request.Header.Set("Sec-Fetch-Site", "none")
	recorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent || calls != 1 {
		t.Fatalf("Sec-Fetch-Site none should be compatible: status=%d calls=%d", recorder.Code, calls)
	}
	options := httptest.NewRequest(http.MethodOptions, "http://example.test/api/v1/test-options", nil)
	options.Header.Set("Origin", "https://other.test")
	options.Header.Set("Sec-Fetch-Site", "cross-site")
	optionsRecorder := httptest.NewRecorder()
	s.http.Handler.ServeHTTP(optionsRecorder, options)
	if optionsRecorder.Code != http.StatusForbidden || optionsCalls != 0 || optionsRecorder.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("cross-site OPTIONS should be rejected without CORS: status=%d calls=%d headers=%v", optionsRecorder.Code, optionsCalls, optionsRecorder.Header())
	}

	options = httptest.NewRequest(http.MethodOptions, "http://example.test/api/v1/test-options", nil)
	options.Header.Set("Origin", "http://example.test")
	options.Header.Set("Sec-Fetch-Site", "same-origin")
	optionsRecorder = httptest.NewRecorder()
	s.http.Handler.ServeHTTP(optionsRecorder, options)
	if optionsRecorder.Code != http.StatusNoContent || optionsCalls != 1 {
		t.Fatalf("same-origin OPTIONS should reach the handler: status=%d calls=%d", optionsRecorder.Code, optionsCalls)
	}

	options = httptest.NewRequest(http.MethodOptions, "http://example.test/api/v1/test-options", nil)
	optionsRecorder = httptest.NewRecorder()
	s.http.Handler.ServeHTTP(optionsRecorder, options)
	if optionsRecorder.Code != http.StatusNoContent || optionsCalls != 2 {
		t.Fatalf("headerless OPTIONS should remain compatible: status=%d calls=%d", optionsRecorder.Code, optionsCalls)
	}
}
